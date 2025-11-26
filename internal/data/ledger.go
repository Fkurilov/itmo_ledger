package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"time"
)

var (
	ErrInsufficientBalance = errors.New("insufficient funds")
)

type LedgerModel struct {
	DB *sql.DB
}

type BalanceDetails struct {
	UserID       uuid.UUID       `json:"user_id"`
	Amount       int             `json:"amount"`
	UpdatedAt    time.Time       `json:"updated_at"`
	ExpiringSoon []ExpiringChunk `json:"expiring_soon,omitempty"`
}

type ExpiringChunk struct {
	ExpiresAt time.Time `json:"expires_at"`
	Amount    int       `json:"amount"`
}

type queryExecutor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (m LedgerModel) Deposit(ctx context.Context, userID uuid.UUID, amount, ttlDays, expiringHorizon int) (*BalanceDetails, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	entryID := uuid.New()
	expiresAt := time.Now().UTC().Add(time.Hour * 24 * time.Duration(ttlDays))

	_, err = tx.ExecContext(ctx, `
		INSERT INTO point_entries (id, user_id, amount, remaining, expires_at)
		VALUES ($1, $2, $3, $3, $4)`,
		entryID, userID, amount, expiresAt,
	)
	if err != nil {
		return nil, err
	}

	meta := map[string]any{
		"ttl_days": ttlDays,
		"entry_id": entryID.String(),
	}
	if err = insertTransaction(ctx, tx, userID, "deposit", amount, meta); err != nil {
		return nil, err
	}

	summary, err := collectBalance(ctx, tx, userID, expiringHorizon)
	if err != nil {
		return nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}

	return summary, nil
}

func (m LedgerModel) Withdraw(ctx context.Context, userID uuid.UUID, amount, expiringHorizon int) (*BalanceDetails, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT id, remaining
		FROM point_entries
		WHERE user_id = $1 AND remaining > 0 AND expires_at > NOW()
		ORDER BY expires_at ASC
		FOR UPDATE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type entry struct {
		id        uuid.UUID
		remaining int
	}

	var (
		available = 0
		entries   []entry
	)

	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.id, &e.remaining); err != nil {
			return nil, err
		}
		available += e.remaining
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if available < amount {
		return nil, ErrInsufficientBalance
	}

	toWithdraw := amount
	for _, e := range entries {
		if toWithdraw <= 0 {
			break
		}

		use := min(toWithdraw, e.remaining)
		_, err = tx.ExecContext(ctx, `
			UPDATE point_entries
			SET remaining = remaining - $2
			WHERE id = $1`, e.id, use)
		if err != nil {
			return nil, err
		}
		toWithdraw -= use
	}

	meta := map[string]any{
		"requested_amount": amount,
	}
	if err = insertTransaction(ctx, tx, userID, "withdrawal", amount, meta); err != nil {
		return nil, err
	}

	summary, err := collectBalance(ctx, tx, userID, expiringHorizon)
	if err != nil {
		return nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}

	return summary, nil
}

func (m LedgerModel) GetBalance(ctx context.Context, userID uuid.UUID, expiringHorizon int) (*BalanceDetails, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	summary, err := collectBalance(ctx, m.DB, userID, expiringHorizon)
	if err != nil {
		return nil, err
	}
	return summary, nil
}

func collectBalance(ctx context.Context, exec queryExecutor, userID uuid.UUID, expiringHorizon int) (*BalanceDetails, error) {
	summary := &BalanceDetails{
		UserID:       userID,
		ExpiringSoon: make([]ExpiringChunk, 0),
	}

	err := exec.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(remaining), 0)
		FROM point_entries
		WHERE user_id = $1 AND expires_at > NOW()`, userID).Scan(&summary.Amount)
	if err != nil {
		return nil, err
	}

	var updated sql.NullTime
	err = exec.QueryRowContext(ctx, `
		SELECT MAX(created_at)
		FROM ledger_transactions
		WHERE user_id = $1`, userID).Scan(&updated)
	if err != nil {
		return nil, err
	}
	if !updated.Valid {
		return nil, ErrRecordNotFound
	}
	summary.UpdatedAt = updated.Time

	if expiringHorizon > 0 {
		rows, err := exec.QueryContext(ctx, `
			SELECT expires_at, SUM(remaining)
			FROM point_entries
			WHERE user_id = $1
			  AND expires_at > NOW()
			  AND expires_at <= NOW() + make_interval(days => $2)
			  AND remaining > 0
			GROUP BY expires_at
			ORDER BY expires_at ASC`, userID, expiringHorizon)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		for rows.Next() {
			var chunk ExpiringChunk
			if err := rows.Scan(&chunk.ExpiresAt, &chunk.Amount); err != nil {
				return nil, err
			}
			summary.ExpiringSoon = append(summary.ExpiringSoon, chunk)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	return summary, nil
}

func insertTransaction(ctx context.Context, exec queryExecutor, userID uuid.UUID, trxType string, amount int, meta map[string]any) error {
	var (
		metaJSON []byte
		err      error
	)

	if meta != nil {
		metaJSON, err = json.Marshal(meta)
		if err != nil {
			return fmt.Errorf("marshal transaction meta: %w", err)
		}
	}

	_, err = exec.ExecContext(ctx, `
		INSERT INTO ledger_transactions (id, user_id, type, amount, meta)
		VALUES ($1, $2, $3, $4, $5)`, uuid.New(), userID, trxType, amount, metaJSON)
	return err
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
