-- +goose Up

ALTER TABLE token_spend_ledger_details ADD COLUMN input_image_tokens INTEGER;
ALTER TABLE token_spend_ledger_details ADD COLUMN input_audio_tokens INTEGER;
ALTER TABLE token_spend_ledger_details ADD COLUMN output_image_tokens INTEGER;
ALTER TABLE token_spend_ledger_details ADD COLUMN output_audio_tokens INTEGER;

-- +goose Down

ALTER TABLE token_spend_ledger_details DROP COLUMN output_audio_tokens;
ALTER TABLE token_spend_ledger_details DROP COLUMN output_image_tokens;
ALTER TABLE token_spend_ledger_details DROP COLUMN input_audio_tokens;
ALTER TABLE token_spend_ledger_details DROP COLUMN input_image_tokens;
