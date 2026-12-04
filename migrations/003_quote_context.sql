ALTER TABLE quotes
    ADD COLUMN IF NOT EXISTS pricing_context JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE quotes
    ALTER COLUMN id SET DEFAULT gen_random_uuid();
