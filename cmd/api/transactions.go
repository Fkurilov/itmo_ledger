package main

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"simple-ledger.itmo.ru/internal/data"
	"simple-ledger.itmo.ru/internal/validator"
)

const defaultExpiringHorizonDays = 7

type transactionIn struct {
	UserId  string `json:"user_id"`
	Amount  int    `json:"amount"`
	Type    string `json:"type"`
	TTLDays int    `json:"ttl_days,omitempty"`
}

func (app *application) createTransactionHandler(w http.ResponseWriter, r *http.Request) {
	var trxIn transactionIn
	if err := app.readJSON(w, r, &trxIn); err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	id, err := uuid.Parse(trxIn.UserId)

	v := validator.New()
	v.Check(err == nil, "user_id", "must be uuid")
	v.Check(trxIn.Amount > 0, "amount", "must be positive")
	v.Check(validator.IsPermitted(trxIn.Type, "deposit", "withdrawal"), "type", "must be deposit or withdrawal")
	if trxIn.Type == "deposit" {
		v.Check(trxIn.TTLDays > 0, "ttl_days", "deposit requires positive ttl_days")
	}

	if !v.Valid() {
		app.failedValidationResponse(w, r, v.Errors)
		return
	}

	horizon, err := readExpiringHorizon(r)
	if err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	var balance *data.BalanceDetails

	switch trxIn.Type {
	case "deposit":
		balance, err = app.models.Ledger.Deposit(r.Context(), id, trxIn.Amount, trxIn.TTLDays, horizon)
	case "withdrawal":
		balance, err = app.models.Ledger.Withdraw(r.Context(), id, trxIn.Amount, horizon)
	}

	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		case errors.Is(err, data.ErrInsufficientBalance):
			app.badRequestResponse(w, r, err)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	status := http.StatusOK
	if trxIn.Type == "deposit" {
		status = http.StatusCreated
	}

	if err = app.writeJSON(w, status, balance, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func (app *application) showUserBalanceHandler(w http.ResponseWriter, r *http.Request) {
	id, err := app.readIDParam(r)
	if err != nil || id == uuid.Nil {
		app.notFoundResponse(w, r)
		return
	}

	horizon, err := readExpiringHorizon(r)
	if err != nil {
		app.badRequestResponse(w, r, err)
		return
	}

	balance, err := app.models.Ledger.GetBalance(r.Context(), id, horizon)
	if err != nil {
		switch {
		case errors.Is(err, data.ErrRecordNotFound):
			app.notFoundResponse(w, r)
		default:
			app.serverErrorResponse(w, r, err)
		}
		return
	}

	if err = app.writeJSON(w, http.StatusOK, balance, nil); err != nil {
		app.serverErrorResponse(w, r, err)
	}
}

func readExpiringHorizon(r *http.Request) (int, error) {
	value := r.URL.Query().Get("expiring_in_days")
	if value == "" {
		return defaultExpiringHorizonDays, nil
	}

	days, err := strconv.Atoi(value)
	if err != nil || days < 0 {
		return 0, errors.New("expiring_in_days must be a non-negative integer")
	}
	return days, nil
}
