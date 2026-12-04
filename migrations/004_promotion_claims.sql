CREATE TABLE IF NOT EXISTS promotion_claims (
    id BIGSERIAL PRIMARY KEY,
    customer_id TEXT NOT NULL,
    rule_id TEXT NOT NULL,
    quote_id UUID NOT NULL REFERENCES quotes(id),
    status TEXT NOT NULL CHECK (status IN ('reserved', 'redeemed', 'released')),
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (quote_id, rule_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS promotion_claims_one_active_customer_rule
    ON promotion_claims (customer_id, rule_id)
    WHERE status IN ('reserved', 'redeemed');

CREATE INDEX IF NOT EXISTS promotion_claims_customer_active
    ON promotion_claims (customer_id, rule_id, expires_at)
    WHERE status IN ('reserved', 'redeemed');
