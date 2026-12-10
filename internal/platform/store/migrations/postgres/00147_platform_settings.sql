-- +goose Up
CREATE TABLE IF NOT EXISTS platform_settings (
    key          TEXT    PRIMARY KEY,
    bool_value   BOOLEAN,
    int_value    BIGINT,
    text_value   TEXT,
    created_by   TEXT    NOT NULL DEFAULT '',
    updated_by   TEXT    NOT NULL DEFAULT '',
    created_time BIGINT  NOT NULL DEFAULT 0,
    updated_time BIGINT  NOT NULL DEFAULT 0,
    CHECK ((CASE WHEN bool_value IS NULL THEN 0 ELSE 1 END)
         + (CASE WHEN int_value  IS NULL THEN 0 ELSE 1 END)
         + (CASE WHEN text_value IS NULL THEN 0 ELSE 1 END) = 1)
);

-- +goose Down
DROP TABLE IF EXISTS platform_settings;
