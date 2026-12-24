-- Delegated test tokens (ADR 0007): the limits a token was minted with, keyed
-- by the token id (the token string itself, so the token stays a pure function
-- of scenario and suffix). A token minted without limits has no row. Purely
-- additive: nothing existing is altered besides one nullable column.
CREATE TABLE token_limits (
    token              text        PRIMARY KEY,
    currency           text        NOT NULL DEFAULT '' CHECK (currency = '' OR currency ~ '^[A-Z]{3}$'),
    max_amount_minor   bigint      NOT NULL DEFAULT 0 CHECK (max_amount_minor >= 0),
    expires_in_seconds bigint      NOT NULL DEFAULT 0 CHECK (expires_in_seconds >= 0),
    minted_at          timestamptz NOT NULL,
    expires_at         timestamptz,
    CHECK (max_amount_minor = 0 OR currency <> ''),
    CHECK (currency <> '' OR max_amount_minor > 0 OR expires_in_seconds > 0)
);

-- The id of the limited token a hold was placed with; NULL when the token
-- carried no limits (every hold placed before this migration).
ALTER TABLE provider_authorizations ADD COLUMN limit_token text;
