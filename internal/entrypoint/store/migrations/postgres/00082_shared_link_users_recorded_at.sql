-- +goose Up
ALTER TABLE shared_link_users ADD COLUMN IF NOT EXISTS recorded_at BIGINT;
UPDATE shared_links SET general_access = 'invited'
 WHERE general_access = 'organization'
   AND share_id IN (SELECT u.share_id
                      FROM shared_link_users u
                      JOIN shared_links l ON l.share_id = u.share_id
                     WHERE u.user_email <> 'invite-only@placeholder.invalid'
                       AND u.added_at > COALESCE(l.general_access_set_at, 0));
UPDATE shared_link_users SET recorded_at = added_at WHERE recorded_at IS NULL;

-- +goose Down
ALTER TABLE shared_link_users DROP COLUMN IF EXISTS recorded_at;
