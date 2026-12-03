ALTER TABLE provider_authorizations DROP COLUMN IF EXISTS limit_token;
DROP TABLE IF EXISTS token_limits;
