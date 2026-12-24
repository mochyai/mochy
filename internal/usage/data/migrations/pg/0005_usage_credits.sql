CREATE TABLE usage_credits (
 credit_id TEXT PRIMARY KEY NOT NULL,
 owner TEXT NOT NULL,
 channel_id TEXT NOT NULL,
 amount BIGINT NOT NULL,
 reason TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX usage_credits_owner ON usage_credits(owner,created_at,credit_id);
