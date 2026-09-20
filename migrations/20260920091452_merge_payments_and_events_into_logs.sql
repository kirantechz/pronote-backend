-- +goose Up
DROP TABLE IF EXISTS note_payments;
DROP TABLE IF EXISTS note_events;

CREATE TABLE note_logs (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    note_id      BIGINT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
    log_type     TEXT NOT NULL CHECK (log_type IN ('created', 'updated', 'completed', 'reactivated', 'payment')),
    detail       TEXT NOT NULL DEFAULT '',
    amount       NUMERIC(12,2),
    payment_type TEXT CHECK (payment_type IN ('interest', 'principal')),
    paid_on      DATE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- payment-specific columns are required for a payment row and forbidden otherwise
    CHECK (
        (log_type = 'payment' AND amount IS NOT NULL AND payment_type IS NOT NULL AND paid_on IS NOT NULL)
        OR
        (log_type <> 'payment' AND amount IS NULL AND payment_type IS NULL AND paid_on IS NULL)
    )
);

CREATE INDEX note_logs_note_id_idx ON note_logs (note_id);

-- +goose Down
-- Up drops the previous payments/events tables entirely, so their data is
-- already gone by the time Down would run. Down just removes note_logs.
DROP TABLE IF EXISTS note_logs;
