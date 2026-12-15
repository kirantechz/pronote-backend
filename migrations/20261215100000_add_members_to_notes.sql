-- +goose Up
ALTER TABLE notes ADD COLUMN members TEXT[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE notes DROP COLUMN members;
