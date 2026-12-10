CREATE TABLE IF NOT EXISTS reports (
    id text PRIMARY KEY,
    idempotency_key text NOT NULL UNIQUE,
    request_hash text NOT NULL,
    input jsonb NOT NULL,
    status text NOT NULL CHECK (status IN ('queued', 'done')),
    result jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS reports_queued_idx
    ON reports (created_at, id)
    WHERE status = 'queued';
