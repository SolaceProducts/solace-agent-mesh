-- +goose Up
ALTER TABLE eval_run_results ADD COLUMN trace_id TEXT;

-- +goose Down
ALTER TABLE eval_run_results DROP COLUMN trace_id;
