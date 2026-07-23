DROP INDEX IF EXISTS github_users_username_lower_idx;

ALTER TABLE github_users
    ADD COLUMN IF NOT EXISTS status VARCHAR(16) NOT NULL DEFAULT 'succeeded',
    ADD COLUMN IF NOT EXISTS error_message TEXT NOT NULL DEFAULT '';

ALTER TABLE github_users
    DROP CONSTRAINT IF EXISTS github_users_status_check;

ALTER TABLE github_users
    ADD CONSTRAINT github_users_status_check
    CHECK (status IN ('pending', 'processing', 'succeeded', 'failed'));

CREATE INDEX IF NOT EXISTS github_users_created_at_idx
    ON github_users (created_at DESC);
