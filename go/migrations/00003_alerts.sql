-- Alert incidents (PLAN.md §3.5, §3.6). The alerting engine arrives in Phase 6.

-- +goose Up
CREATE TABLE alerts (
    id              UUID PRIMARY KEY DEFAULT uuidv7(),
    drone_id        TEXT NOT NULL REFERENCES drones (id),
    type            TEXT NOT NULL, -- LOW_BATTERY, HIGH_MOTOR_TEMP, WEAK_SIGNAL
    severity        TEXT NOT NULL,
    status          TEXT NOT NULL CHECK (status IN ('ACTIVE', 'ACKNOWLEDGED', 'RESOLVED')),
    opened_at       TIMESTAMPTZ NOT NULL,
    last_breach_at  TIMESTAMPTZ NOT NULL,
    breach_count    INTEGER NOT NULL DEFAULT 1,
    threshold       DOUBLE PRECISION NOT NULL,
    trigger_value   DOUBLE PRECISION NOT NULL,
    last_value      DOUBLE PRECISION NOT NULL,
    peak_value      DOUBLE PRECISION NOT NULL,
    acknowledged_at TIMESTAMPTZ,
    acknowledged_by TEXT,
    resolved_at     TIMESTAMPTZ,
    version         BIGINT NOT NULL DEFAULT 0,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- At most one open incident per drone and alert type. An upsert against this index must repeat
-- its predicate: ON CONFLICT (drone_id, type) WHERE status <> 'RESOLVED'.
CREATE UNIQUE INDEX alerts_one_open ON alerts (drone_id, type) WHERE status <> 'RESOLVED';

-- +goose Down
DROP TABLE alerts;
