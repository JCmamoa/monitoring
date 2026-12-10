ALTER TABLE reports
    DROP CONSTRAINT IF EXISTS reports_status_check;

ALTER TABLE reports
    ADD CONSTRAINT reports_status_check
    CHECK (status IN ('queued', 'done', 'failed'));

ALTER TABLE reports
    ADD COLUMN IF NOT EXISTS attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_error text;

CREATE TABLE IF NOT EXISTS report_outbox (
    id bigserial PRIMARY KEY,
    report_id text NOT NULL UNIQUE REFERENCES reports(id) ON DELETE CASCADE,
    event_type text NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    last_error text,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz
);

CREATE INDEX IF NOT EXISTS report_outbox_pending_idx
    ON report_outbox (next_attempt_at, id)
    WHERE published_at IS NULL;

CREATE INDEX IF NOT EXISTS reports_queued_idx
    ON reports (created_at, id)
    WHERE status = 'queued';
