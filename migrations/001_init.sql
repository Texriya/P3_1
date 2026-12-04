CREATE TABLE IF NOT EXISTS rule_sets (
    version BIGINT PRIMARY KEY,
    rules JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS active_rule_set (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    version BIGINT REFERENCES rule_sets(version)
);

CREATE TABLE IF NOT EXISTS quotes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    cart JSONB NOT NULL,
    customer_id TEXT NOT NULL,
    branch_id TEXT NOT NULL,
    version BIGINT NOT NULL REFERENCES rule_sets(version),
    total BIGINT NOT NULL CHECK (total >= 0),
    trace JSONB NOT NULL,
    line_allocations JSONB NOT NULL,
    pricing_context JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
