-- +goose Up

ALTER TABLE token_spend_ledger_details ADD COLUMN IF NOT EXISTS input_image_tokens BIGINT;
ALTER TABLE token_spend_ledger_details ADD COLUMN IF NOT EXISTS input_audio_tokens BIGINT;
ALTER TABLE token_spend_ledger_details ADD COLUMN IF NOT EXISTS output_image_tokens BIGINT;
ALTER TABLE token_spend_ledger_details ADD COLUMN IF NOT EXISTS output_audio_tokens BIGINT;

-- +goose Down

ALTER TABLE token_spend_ledger_details DROP COLUMN IF EXISTS output_audio_tokens;
ALTER TABLE token_spend_ledger_details DROP COLUMN IF EXISTS output_image_tokens;
ALTER TABLE token_spend_ledger_details DROP COLUMN IF EXISTS input_audio_tokens;
ALTER TABLE token_spend_ledger_details DROP COLUMN IF EXISTS input_image_tokens;
