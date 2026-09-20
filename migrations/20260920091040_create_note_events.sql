-- +goose Up
CREATE TABLE note_events (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    note_id    BIGINT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL CHECK (event_type IN ('created', 'updated', 'completed', 'reactivated')),
    detail     TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX note_events_note_id_idx ON note_events (note_id);

-- +goose Down
DROP TABLE IF EXISTS note_events;
