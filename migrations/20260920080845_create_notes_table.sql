-- +goose Up
CREATE TABLE notes (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    borrower_name    TEXT NOT NULL,
    borrower_phone   TEXT NOT NULL,
    witness_name     TEXT NOT NULL,
    witness_phone    TEXT NOT NULL,
    principal_amount NUMERIC(12,2) NOT NULL CHECK (principal_amount > 0),
    interest_rate    NUMERIC(6,3) NOT NULL CHECK (interest_rate >= 0),
    interest_type    TEXT NOT NULL CHECK (interest_type IN ('monthly_per_hundred', 'yearly_per_hundred', 'percentage')),
    note_date        DATE NOT NULL,
    description      TEXT NOT NULL DEFAULT '',
    bond_image       BYTEA,
    bond_image_type  TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX notes_user_id_idx ON notes (user_id);

-- +goose Down
DROP TABLE notes;
