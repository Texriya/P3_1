CREATE INDEX IF NOT EXISTS quotes_created_at_id
    ON quotes (created_at, id);
