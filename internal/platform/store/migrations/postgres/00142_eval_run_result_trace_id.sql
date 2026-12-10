-- +goose Up
ALTER TABLE eval_run_results ADD COLUMN IF NOT EXISTS trace_id TEXT;

-- +goose Down
ALTER TABLE eval_run_results DROP COLUMN IF EXISTS trace_id;
