CREATE TABLE IF NOT EXISTS point_entries (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL,
    amount int NOT NULL CHECK (amount > 0),
    remaining int NOT NULL CHECK (remaining >= 0),
    expires_at timestamp(0) with time zone NOT NULL,
    created_at timestamp(0) with time zone NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS point_entries_user_idx ON point_entries (user_id);
CREATE INDEX IF NOT EXISTS point_entries_user_exp_idx ON point_entries (user_id, expires_at);

CREATE TABLE IF NOT EXISTS ledger_transactions (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL,
    type text NOT NULL CHECK (type IN ('deposit', 'withdrawal')),
    amount int NOT NULL CHECK (amount > 0),
    meta jsonb,
    created_at timestamp(0) with time zone NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS ledger_transactions_user_idx ON ledger_transactions (user_id);
