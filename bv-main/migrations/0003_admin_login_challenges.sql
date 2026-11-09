CREATE TABLE IF NOT EXISTS admin_login_challenges (
    token_hash TEXT PRIMARY KEY,
    ip TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS admin_login_challenges_expiry_idx
    ON admin_login_challenges(expires_at);
