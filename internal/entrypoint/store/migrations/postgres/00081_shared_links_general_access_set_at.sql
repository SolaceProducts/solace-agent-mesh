-- +goose Up
ALTER TABLE shared_links ADD COLUMN IF NOT EXISTS general_access_set_at BIGINT;
UPDATE shared_links
SET general_access_set_at = GREATEST(updated_time, COALESCE((SELECT MAX(u.added_at) FROM shared_link_users u WHERE u.share_id = shared_links.share_id), 0))
WHERE general_access = 'organization';

-- +goose Down
ALTER TABLE shared_links DROP COLUMN IF EXISTS general_access_set_at;
