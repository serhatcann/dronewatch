-- Operator commands (PLAN.md §3.5, §3.6). The command service arrives in Phase 7.

-- +goose Up
CREATE TABLE commands (
    id              UUID PRIMARY KEY DEFAULT uuidv7(),
    drone_id        TEXT NOT NULL REFERENCES drones (id),
    type            TEXT NOT NULL CHECK (type IN ('RETURN_TO_BASE', 'SET_REPORTING_INTERVAL')),
    params          JSONB NOT NULL DEFAULT '{}',
    status          TEXT NOT NULL CHECK (status IN ('PENDING', 'DELIVERED', 'COMPLETED', 'FAILED', 'TIMED_OUT')),
    idempotency_key TEXT NOT NULL UNIQUE, -- from the Idempotency-Key header: a repeated POST returns the same command
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_sent_at    TIMESTAMPTZ,
    attempts        INTEGER NOT NULL DEFAULT 0,
    delivered_at    TIMESTAMPTZ,
    completed_at    TIMESTAMPTZ,
    expires_at      TIMESTAMPTZ NOT NULL,
    error           TEXT,
    late_result     JSONB, -- a result that arrived after the command was already terminal
    version         BIGINT NOT NULL DEFAULT 0,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX commands_drone_created ON commands (drone_id, created_at DESC);
-- The timeout sweeper scans only commands that can still expire.
CREATE INDEX commands_expiring ON commands (expires_at) WHERE status IN ('PENDING', 'DELIVERED');

-- +goose Down
DROP TABLE commands;
