CREATE TABLE IF NOT EXISTS github_users (
    id TEXT PRIMARY KEY,
    github_username VARCHAR(39) NOT NULL,
    name VARCHAR(100) NOT NULL DEFAULT '',
    bio VARCHAR(500) NOT NULL DEFAULT '',
    avatar_url TEXT NOT NULL DEFAULT '',
    profile_url TEXT NOT NULL DEFAULT '',
    company VARCHAR(100) NOT NULL DEFAULT '',
    location VARCHAR(100) NOT NULL DEFAULT '',
    blog TEXT NOT NULL DEFAULT '',
    email VARCHAR(254) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS github_users_username_lower_idx
    ON github_users (LOWER(github_username));
