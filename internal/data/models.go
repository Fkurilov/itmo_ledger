package data

import (
	"database/sql"
	"errors"
)

var (
	ErrRecordNotFound = errors.New("record not found")
)

type Models struct {
	Ledger LedgerModel
}

func NewModels(db *sql.DB) Models {
	return Models{
		Ledger: LedgerModel{DB: db},
	}
}
