-- Append-only history. The primary key is the idempotency key
-- (drone_id, boot_id, seq), so a redelivered record is skipped with ON CONFLICT DO NOTHING.
-- No foreign keys on these hot tables: the ingest path registers the drone first.

-- +goose Up
CREATE TABLE telemetry (
    drone_id     TEXT NOT NULL,
    boot_id      UUID NOT NULL,
    seq          BIGINT NOT NULL,
    ts           TIMESTAMPTZ NOT NULL, -- device time
    received_at  TIMESTAMPTZ NOT NULL, -- server time
    lat          DOUBLE PRECISION NOT NULL,
    lon          DOUBLE PRECISION NOT NULL,
    alt_m        DOUBLE PRECISION NOT NULL,
    battery_pct  DOUBLE PRECISION NOT NULL,
    signal_dbm   INTEGER NOT NULL,
    motor_temp_c DOUBLE PRECISION NOT NULL,
    op_status    TEXT NOT NULL,
    PRIMARY KEY (drone_id, boot_id, seq)
);
CREATE INDEX telemetry_drone_ts ON telemetry (drone_id, ts DESC);

CREATE TABLE logs (
    drone_id     TEXT NOT NULL,
    boot_id      UUID NOT NULL,
    seq          BIGINT NOT NULL,
    ts           TIMESTAMPTZ NOT NULL,
    received_at  TIMESTAMPTZ NOT NULL,
    source       TEXT NOT NULL CHECK (source IN ('kernel', 'agent')),
    level        SMALLINT NOT NULL CHECK (level BETWEEN 0 AND 4), -- DEBUG 0, INFO 1, WARN 2, ERROR 3, CRITICAL 4
    message      TEXT NOT NULL,
    error_code   INTEGER NOT NULL DEFAULT 0,
    flow_id      TEXT,   -- kernel lines only
    kernel_seq   BIGINT, -- kernel lines only
    lat          DOUBLE PRECISION,
    lon          DOUBLE PRECISION,
    firmware_ver TEXT,
    PRIMARY KEY (drone_id, boot_id, seq)
);
-- The log view reads the newest lines first. Its device search is a substring match, which no
-- B-tree can serve, and an exact drone_id lookup uses the primary key.
CREATE INDEX logs_ts ON logs (ts DESC);

-- +goose Down
DROP TABLE logs;
DROP TABLE telemetry;
