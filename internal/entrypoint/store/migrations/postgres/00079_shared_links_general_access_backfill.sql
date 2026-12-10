-- +goose Up
UPDATE shared_links SET general_access = 'invited'
WHERE general_access IS NULL
  AND share_id IN (SELECT u.share_id FROM shared_link_users u);

-- +goose Down
