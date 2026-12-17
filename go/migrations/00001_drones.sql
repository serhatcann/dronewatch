-- Drone registry and each drone's current state (PLAN.md §3.5, §3.6).

-- +goose Up
CREATE TABLE drones (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    firmware_ver TEXT,
    home_lat     DOUBLE PRECISION,
    home_lon     DOUBLE PRECISION,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One row per drone, updated in place. The columns after connectivity are null until the
-- drone's first frame arrives.
CREATE TABLE drone_state (
    drone_id              TEXT PRIMARY KEY REFERENCES drones (id),
    connectivity          TEXT NOT NULL CHECK (connectivity IN ('ONLINE', 'OFFLINE')),
    op_status             TEXT CHECK (op_status IN ('IDLE', 'IN_FLIGHT', 'RETURNING_TO_BASE', 'LANDED', 'CHARGING', 'FAULT')),
    last_boot_id          UUID,        -- the newest applied frame's run ...
    last_seq              BIGINT,      -- ... and sequence number: ordering within a run
    last_ts               TIMESTAMPTZ, -- device time of the newest applied frame: ordering across runs
    last_seen_at          TIMESTAMPTZ, -- server receive time: liveness
    lat                   DOUBLE PRECISION,
    lon                   DOUBLE PRECISION,
    alt_m                 DOUBLE PRECISION,
    battery_pct           DOUBLE PRECISION,
    signal_dbm            INTEGER,
    motor_temp_c          DOUBLE PRECISION,
    reporting_interval_ms INTEGER,
    version               BIGINT NOT NULL DEFAULT 0, -- +1 on every change; clients keep the highest
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE drone_state;
DROP TABLE drones;
