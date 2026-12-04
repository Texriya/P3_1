CREATE TABLE IF NOT EXISTS quote_returns (
    quote_id UUID NOT NULL REFERENCES quotes(id),
    line_id TEXT NOT NULL,
    refund_amount BIGINT NOT NULL CHECK (refund_amount >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (quote_id, line_id)
);
