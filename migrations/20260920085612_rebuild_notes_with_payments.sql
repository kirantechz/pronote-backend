-- +goose Up
DROP TABLE IF EXISTS notes;

CREATE TABLE notes (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id           BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    borrower_name     TEXT NOT NULL,
    borrower_phone    TEXT NOT NULL,
    witness_name      TEXT NOT NULL,
    witness_phone     TEXT NOT NULL,
    principal_amount  NUMERIC(12,2) NOT NULL CHECK (principal_amount > 0),
    interest_rate     NUMERIC(6,3) NOT NULL CHECK (interest_rate >= 0),
    interest_type     TEXT NOT NULL CHECK (interest_type IN ('monthly_per_hundred', 'yearly_per_hundred', 'percentage')),
    note_date         DATE NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    bond_image        BYTEA,
    bond_image_type   TEXT,
    is_completed      BOOLEAN NOT NULL DEFAULT false,
    completed_at      TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX notes_user_id_idx ON notes (user_id);

CREATE TABLE note_payments (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    note_id      BIGINT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
    amount       NUMERIC(12,2) NOT NULL CHECK (amount > 0),
    payment_type TEXT NOT NULL CHECK (payment_type IN ('interest', 'principal')),
    paid_on      DATE NOT NULL,
    note         TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX note_payments_note_id_idx ON note_payments (note_id);

-- +goose Down
-- Up drops and rebuilds `notes`, so any rows present when Up ran are
-- already gone. Down does not attempt to resurrect the pre-migration
-- schema or its data — it just removes what this migration added.
DROP TABLE IF EXISTS note_payments;
DROP TABLE IF EXISTS notes;
