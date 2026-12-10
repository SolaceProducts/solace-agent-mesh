-- +goose Up

ALTER TABLE tool_packages ADD COLUMN upload_number INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tool_packages ADD COLUMN load_failed_upload INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tool_packages ADD COLUMN tool_list_hash TEXT;
ALTER TABLE tool_packages ADD COLUMN known_tool_names TEXT;
ALTER TABLE skills ADD COLUMN upload_number INTEGER NOT NULL DEFAULT 0;
ALTER TABLE skills ADD COLUMN load_failed_upload INTEGER NOT NULL DEFAULT 0;
ALTER TABLE skills ADD COLUMN load_failed_reason TEXT;
ALTER TABLE skills ADD COLUMN tool_list_hash TEXT;
ALTER TABLE skills ADD COLUMN known_tool_names TEXT;
ALTER TABLE tool_packages ADD COLUMN bucket_hash TEXT;
ALTER TABLE skills ADD COLUMN bucket_hash TEXT;
ALTER TABLE tool_packages ADD COLUMN load_failed_hash TEXT;
ALTER TABLE skills ADD COLUMN load_failed_hash TEXT;
ALTER TABLE tools ADD COLUMN owner_kind TEXT;
ALTER TABLE tools ADD COLUMN owner_name TEXT;
UPDATE tool_packages SET upload_number = 1 WHERE content_hash IS NOT NULL AND upload_number = 0;
UPDATE skills SET upload_number = 1 WHERE content_hash IS NOT NULL AND upload_number = 0;
UPDATE tool_packages SET bucket_hash = content_hash WHERE bucket_hash IS NULL;
UPDATE skills SET bucket_hash = content_hash WHERE bucket_hash IS NULL;

-- +goose Down

ALTER TABLE tools DROP COLUMN owner_name;
ALTER TABLE tools DROP COLUMN owner_kind;
ALTER TABLE skills DROP COLUMN load_failed_hash;
ALTER TABLE tool_packages DROP COLUMN load_failed_hash;
ALTER TABLE skills DROP COLUMN bucket_hash;
ALTER TABLE tool_packages DROP COLUMN bucket_hash;
ALTER TABLE skills DROP COLUMN known_tool_names;
ALTER TABLE skills DROP COLUMN tool_list_hash;
ALTER TABLE skills DROP COLUMN load_failed_reason;
ALTER TABLE skills DROP COLUMN load_failed_upload;
ALTER TABLE skills DROP COLUMN upload_number;
ALTER TABLE tool_packages DROP COLUMN known_tool_names;
ALTER TABLE tool_packages DROP COLUMN tool_list_hash;
ALTER TABLE tool_packages DROP COLUMN load_failed_upload;
ALTER TABLE tool_packages DROP COLUMN upload_number;
