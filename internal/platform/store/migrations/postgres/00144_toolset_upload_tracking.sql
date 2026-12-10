-- +goose Up

ALTER TABLE tool_packages ADD COLUMN IF NOT EXISTS upload_number INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tool_packages ADD COLUMN IF NOT EXISTS load_failed_upload INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tool_packages ADD COLUMN IF NOT EXISTS tool_list_hash TEXT;
ALTER TABLE tool_packages ADD COLUMN IF NOT EXISTS known_tool_names TEXT;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS upload_number INTEGER NOT NULL DEFAULT 0;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS load_failed_upload INTEGER NOT NULL DEFAULT 0;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS load_failed_reason TEXT;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS tool_list_hash TEXT;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS known_tool_names TEXT;
ALTER TABLE tool_packages ADD COLUMN IF NOT EXISTS bucket_hash TEXT;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS bucket_hash TEXT;
ALTER TABLE tool_packages ADD COLUMN IF NOT EXISTS load_failed_hash TEXT;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS load_failed_hash TEXT;
ALTER TABLE tools ADD COLUMN IF NOT EXISTS owner_kind TEXT;
ALTER TABLE tools ADD COLUMN IF NOT EXISTS owner_name TEXT;
UPDATE tool_packages SET upload_number = 1 WHERE content_hash IS NOT NULL AND upload_number = 0;
UPDATE skills SET upload_number = 1 WHERE content_hash IS NOT NULL AND upload_number = 0;
UPDATE tool_packages SET bucket_hash = content_hash WHERE bucket_hash IS NULL;
UPDATE skills SET bucket_hash = content_hash WHERE bucket_hash IS NULL;

-- +goose Down

ALTER TABLE tools DROP COLUMN IF EXISTS owner_name;
ALTER TABLE tools DROP COLUMN IF EXISTS owner_kind;
ALTER TABLE skills DROP COLUMN IF EXISTS load_failed_hash;
ALTER TABLE tool_packages DROP COLUMN IF EXISTS load_failed_hash;
ALTER TABLE skills DROP COLUMN IF EXISTS bucket_hash;
ALTER TABLE tool_packages DROP COLUMN IF EXISTS bucket_hash;
ALTER TABLE skills DROP COLUMN IF EXISTS known_tool_names;
ALTER TABLE skills DROP COLUMN IF EXISTS tool_list_hash;
ALTER TABLE skills DROP COLUMN IF EXISTS load_failed_reason;
ALTER TABLE skills DROP COLUMN IF EXISTS load_failed_upload;
ALTER TABLE skills DROP COLUMN IF EXISTS upload_number;
ALTER TABLE tool_packages DROP COLUMN IF EXISTS known_tool_names;
ALTER TABLE tool_packages DROP COLUMN IF EXISTS tool_list_hash;
ALTER TABLE tool_packages DROP COLUMN IF EXISTS load_failed_upload;
ALTER TABLE tool_packages DROP COLUMN IF EXISTS upload_number;
