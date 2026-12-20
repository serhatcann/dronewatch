# Dronewatch

A live monitoring system for a fleet of 1,000 drones.

Each drone has a kernel module (emulated in C) that produces low-level events, and a Go agent that turns those events into logs, adds telemetry (battery, motor temperature, signal, position), and sends everything to a central Go server. The server stores the data in PostgreSQL, raises alerts, sends commands to drones, and pushes live updates to a Next.js dashboard.

```text
kmod (C)  ──Unix socket──▶  dronesim (Go, 1,000 agents)  ──HTTP──▶  server (Go)  ──▶  PostgreSQL
                                     ▲                                  │
                                     └──────── commands ────────────────┤
                                                                        │ WebSocket
                                        browser  ◀──  gateway :3000  ◀──┘  (and the Next.js app)
```

## What it does

Following the assignment's sections:

### Edge agent (C and Go)

- The C kernel module sends binary events as a C struct with `timestamp`, `log_level`, `error_code`, `flow_id` and `message`, over a Unix socket (the "mock socket").
- The Go agent reads each struct and turns it into a JSON log, adding `drone_id`, `location` and `firmware_ver`.
- Logs wait in a ring-buffered in-memory queue with two priorities. During a burst, DEBUG logs are dropped first; ERROR and CRITICAL are kept.

### Central server (Go)

- `POST /v1/ingest` accepts gzip-compressed batches of logs and telemetry from 1,000 agents at the same time.
- A WebSocket broker (`/ws`) streams live logs to dashboards, filtered by drone ID, severity and source (kernel or agent), plus live drone, alert and command updates.

### Telemetry and idempotency

- Each drone reports its identity, logs, timestamp, coordinates, battery, signal strength, motor temperature and operational status.
- Duplicates are stored once and change nothing; late or old frames are kept as history but can't roll the state back.
- A drone silent for longer than a configurable window (`OFFLINE_AFTER`, 15 s) is marked offline. When it reconnects it sends its backlog and goes back online.

### Alerts

- Configurable thresholds for low battery, high motor temperature and weak signal.
- A breach opens an **Active** alert; further breaches update that same alert (count, latest and peak value) instead of creating new ones.
- An operator can **Acknowledge** it with one click; when telemetry is back within safe bounds it becomes **Resolved** automatically.

### Commands

- Return to Base and Set Reporting Interval, sent to one drone.
- Each moves through Pending → Delivered → Completed or Failed, or ends Timed Out. Sending never blocks the UI; the status updates live.

### Simulator

- Nominal, anomalous (overheating motor that triggers an alert and then recovers) and flaky network (dropouts, lost replies, out-of-order backfill) drones, plus a log-burst drone. Chosen with the `SIM_MIX` environment variable.

### Web interface (Next.js)

- **Fleet Dashboard:** counts of active (online), offline and warning drones and of active alerts; a drone list filterable by status, alerts and ID, showing status, battery and open alerts; an alert feed with a one-click Acknowledge; a live log with Pause/Resume, auto-scroll, severity filters (All, Info, Warn, Critical) and device search. Only the visible log lines are drawn and at most 5,000 are kept, so there is no DOM lag or memory growth.
- **Drone Inspector:** the drone's location, battery and telemetry; a one-hour chart of motor temperature, battery or signal; a command panel showing each command's status live from Pending to Completed or Failed.

### Seed data

On first start: 1,020 drones in Nominal, Warning and Offline states, six hours of telemetry history, and past alerts and commands.

## Setup

You need Docker with Compose v2. Everything else runs in containers.

```sh
docker compose up --build        # or: make up
```

The first build takes a few minutes. Then open:

- <http://localhost:3000>: the Fleet Dashboard
- <http://localhost:3000/drones/drn-0002>: the Drone Inspector (any drone ID works)

No `.env` file is needed. `.env.example` lists the settings you can change (fleet size, offline window, alert thresholds, command deadlines, port).

**What you'll see.** Charts and alerts have data right away, from the seeded history. 1,000 drones are simulated live, and 20 more (`drn-9001` to `drn-9020`) exist only in the history and stay offline. The first four drones always behave the same way:

| Drone | Scenario | What to look for |
| --- | --- | --- |
| `drn-0001` | Nominal | Healthy telemetry |
| `drn-0002` | Anomalous | The motor overheats every 5 minutes: an alert opens, then resolves as it cools |
| `drn-0003` | Flaky network | Drops off the network for 30 s every 3 minutes, and loses 10 % of server replies |
| `drn-0004` | Log burst | Floods DEBUG logs; they are dropped at the drone while every ERROR gets through |

The rest of the fleet is 85 % nominal, 10 % anomalous and 5 % flaky.

**Other commands:**

| Command | What it does |
| --- | --- |
| `make down` | Stop the stack, keep the data |
| `make reset` | Stop the stack and delete its data; the next start loads the history again |
| `make test` | All automated tests, in Docker: C, Go (against a temporary PostgreSQL) and web |
| `make lint` | The linters for C, Go and TypeScript |
| `make load-test` | With the stack running: measure it for 10 minutes and check that nothing was lost |

### Automated tests

`make test` runs all 150 tests in Docker; the stack doesn't need to be running. The Go suite starts its own temporary PostgreSQL, so the database tests run against a real database.

| Part | Tests | What they check |
| --- | ---: | --- |
| Kernel-module emulator (C) | 7 | Event counters, the output of each mode, message truncation, dropping events when the socket is full |
| Agent: kernel bridge (Go) | 5 | Decoding frames produced by the C code, severity mapping, socket reconnect, dropping when a buffer is full |
| Agent: queues | 8 | DEBUG dropped first, no ERROR or CRITICAL lost in an outage, bounded telemetry buffer, concurrent producers |
| Agent: shipper | 5 | Retries resend the same bytes, bounded random backoff, `Retry-After`, rejected batches not retried |
| Agent: core | 16 | Turning kernel events into logs, reporting counter gaps and drops, newest telemetry first, running each command once |
| Simulator | 10 | Each scenario behaves as described, outages and lost replies, a simulated drone whose batches the server accepts |
| Server: ingest | 18 | Validation, `503` when every slot is busy, duplicates stored once, late frames change nothing, alert lifecycle, offline detection (against PostgreSQL) |
| Server: state and alerts | 6 | The pure decision logic, as tables of cases |
| Server: liveness | 2 | No drone wrongly marked offline after a database outage or under overload |
| Server: commands | 5 | Allowed status changes, input validation, waking the right long-poll |
| Server: REST API | 8 | Command lifecycle, idempotency key, long-polling, timeouts, read endpoints (against PostgreSQL) |
| Server: WebSocket hub | 7 | Publishing never blocks, filters, a stalled browser doesn't slow the others, origin check |
| Server: seed data | 1 | The history loads as described (against PostgreSQL) |
| Web app | 52 | Live stores and versions, log ring buffer, filters, visible rows, chart series, Acknowledge button, command panel |

Many Go tests are tables of cases, so the number of checks is higher than the number of tests.

## Architecture decisions

### Communication

| Link | Choice | Why |
| --- | --- | --- |
| Kernel module → agent | A Unix socket carrying the raw C struct | The spec allows "a ring buffer or mock socket". The socket keeps the C code small. Each message is exactly one 128-byte `struct kevent`, so no parsing is needed |
| Agent → server | HTTP `POST /v1/ingest`, gzip-compressed JSON batches | Simple, stateless and easy to inspect with curl. gRPC or MQTT would pay off at a much larger scale |
| Server → agent (commands) | HTTP long-polling: the agent asks "any commands?" and the server holds the request open for up to 25 s | The drone opens every connection, which works behind NAT and needs no open port on the drone |
| Server → browser | One WebSocket per tab | The spec asks for WebSockets. The server sends filtered updates in one message every 150 ms, so the page redraws at most about 7 times a second |
| Browser → everything | One address (Caddy gateway on port 3000) | `/api` and `/ws` go to the server, the rest to the web app. No CORS, no server URL baked into the web build |

### Database

One PostgreSQL database. Its constraints do much of the correctness work:

- **Every record has a natural key**, `(drone_id, boot_id, seq)`: the drone, the agent run (a new ID each time the agent starts), and a counter within that run. It is the primary key of the `telemetry` and `logs` tables, and inserts use `ON CONFLICT DO NOTHING`, so a record sent twice is stored once.
- **`drone_state`** holds one row per drone: online or offline, the latest telemetry, and a `version` number that goes up on every change. The dashboard reads this table, not the history.
- **`alerts`** holds one row per incident. A unique index allows at most one open alert per drone and alert type.
- **`commands`** holds each command with its status and deadline. The UI sends a unique `Idempotency-Key` with each command, and the column is unique, so if a request is retried (say, after a lost reply) the server returns the first command instead of creating a second.
- **Every status change is a conditional update**, such as `UPDATE … SET status = 'DELIVERED' WHERE status = 'PENDING'`. If two things race, the database lets exactly one win.

### Concurrency

- **One database transaction per batch.** It starts by locking the drone's `drone_state` row, so two batches from the same drone are applied one after the other. Batches from different drones run in parallel.
- **A limit on parallel work.** At most 16 batches are stored at once. When all 16 slots are busy, the server answers `503` with `Retry-After` right away instead of queueing, and the agent sends the same batch again later.
- **Nothing blocks on a slow consumer.** After storing a batch, the server hands the updates to the WebSocket hub without waiting. Each browser has its own bounded queue; a slow browser loses its own updates (and is told to reload them), and nobody else waits for it.
- **Every queue has a fixed size and a rule for when it is full.**

### Component separation and state

- **One shared contract.** The agent, simulator and server are one Go module and share their message types (`go/internal/contracts`); the web app mirrors them in `web/lib/contracts.ts`.
- **Decisions are pure functions, I/O stays at the edges.** Which frame may change a drone's state (`state.Apply`) and how frames open or resolve alerts (`alerts.Evaluate`) are plain functions with no database or clock, tested with tables of cases. The store runs them inside the transaction.
- **Each server part has one job:** `ingest` (accept batches), `store` (all SQL), `liveness` (offline detection), `alerts`, `commands`, `hub` (WebSocket), `api` (REST).
- **Where state lives:**
  - **PostgreSQL** is the source of truth for everything.
  - **The agent** holds only what hasn't been sent yet (bounded queues).
  - **The browser** loads a snapshot over REST, then applies live WebSocket updates to three small stores (drones, alerts, commands) read with React's `useSyncExternalStore`. Each update has a `version`, and a store only accepts a newer one. After a reconnect the browser reloads its snapshots. Log lines live in a ring buffer outside React, and the log view redraws at most every 150 ms. Filters are plain component state.

## Resilience strategy

### Telemetry edge cases

| Situation | What happens |
| --- | --- |
| **Duplicate** (a retry after a lost reply) | The agent resends exactly the same batch. The natural key makes the second copy a no-op: no extra rows, no extra alert, no extra update on screen |
| **Out of order** (a delayed batch arrives late) | A frame only updates the drone's current state if it is newer: a higher counter in the same run, or a later timestamp across runs. An older frame is stored as history and changes nothing |
| **Stale** (backfill after an outage) | The agent sends its newest frame first, so the dashboard shows the present at once, then the older frames as history. Old frames never open or close alerts |
| **Bad input** | Body size limits (also after decompression), validation, timestamps too far in the future rejected. `400` tells the agent not to resend |

In the browser, every update carries the `version` number, and the UI keeps the highest it has seen. A slow REST response can't overwrite newer live data.

### Offline detection and recovery

- A drone is **offline** when the server hasn't stored anything from it for 15 s (`OFFLINE_AFTER`), or 3 times its reporting interval if that is longer. A check runs every second, using the server's clock, not the drone's.
- **The server only judges drones while it can see them.** After the server starts, after the database was unreachable, or after a period when most batches were turned away with `503`, every drone gets a fresh 15 s before it can be marked offline. Without this, a short problem on the server's side would mark the whole fleet offline for no reason.
- **While the server is unreachable,** the agent keeps the last 300 telemetry frames and its log queues, and retries with a growing random delay (0.5 s up to 10 s). The randomness stops 1,000 drones from retrying at the same moment.
- **When the drone comes back,** its next stored batch marks it online again, and it sends the newest data first, then the backlog.
- **When the agent restarts,** it gets a new run ID, so its counters can't clash with the previous run.

### Command timeouts

A command moves through **Pending → Delivered → Completed or Failed**, or ends **Timed Out**.

- Clicking a button creates the command and returns at once (Pending). The command panel then follows its status live.
- The command stays Pending until the drone confirms it got it, so a lost delivery is simply retried. The drone remembers recent command IDs, so it never runs a command twice.
- If a command isn't delivered within 30 s, or the drone doesn't report a result within 30 s after delivery, a background check marks it Timed Out. A command to an offline drone times out this way.
- The drone can refuse a command (for example, Return to Base while it is already charging at base), which shows as Failed with its reason.

### Backpressure: what happens when a stage is full

| Stage | Size | When full |
| --- | --- | --- |
| Kernel socket | The socket buffer | The kernel module drops the event; the agent sees a gap in the event counter and reports it |
| Agent log queue | 512 important (ERROR, CRITICAL) + 256 other | DEBUG is dropped first (once the queue is half full), then INFO and WARN. ERROR and CRITICAL are kept; only in a long outage is the oldest one dropped, and that loss is reported |
| Agent telemetry | 300 frames | The oldest frame is dropped |
| Server | 16 batches at once | `503`; the agent retries |
| WebSocket | 1,024 updates per browser | Updates are dropped and the browser reloads its data |
| Log view | 5,000 lines | The oldest lines are dropped; only visible rows are drawn |

## Containers

`docker compose up --build` starts everything:

| Service | What it is | Starts after |
| --- | --- | --- |
| `postgres` | PostgreSQL 18 | — |
| `init` | Runs once: creates the tables and loads the history, then exits | `postgres` is healthy |
| `server` | The Go server | `init` finished; healthy once it can reach the database |
| `kmod` | The C kernel-module emulator | — |
| `dronesim` | 1,000 Go agents | `server` and `kmod` are healthy |
| `web` | The Next.js app | — |
| `gateway` | Caddy, the only port exposed (3000) | `server` is healthy |

Images run as a non-root user, and every version is pinned. Restarting keeps the data; `make reset` starts fresh.

## Trade-offs

### How the spec was read

- **"Total active"** means drones that are online.
- **Alert recovery** uses a second, safer threshold: a motor alert opens above 80 °C and resolves at 75 °C or below. A reading that hovers around 80 °C can't open and close the alert over and over. While an alert is open, new breaches update it (count, peak) instead of creating new alerts.
- **Drone status:** Offline if not connected, else Warning if it has an open alert, else Nominal.
- **The log filter "Critical"** shows ERROR and CRITICAL.
- **Commands** have five states: the spec's Pending, Delivered, Failed and Timed Out, plus Completed.
- **Simulator scenarios** are set by an environment variable (`SIM_MIX`), with four fixed demo drones. The anomalous scenario overheats the motor; the low-battery and weak-signal rules exist and are tested, but no scenario triggers them.

### Prioritized

What the spec grades: no duplicates, correct ordering, defined behaviour whenever something is full, non-blocking concurrency, alert and command lifecycles enforced by the database, offline detection that survives outages, and a dashboard that stays fast with 1,000 drones. All of it is tested: unit tests for the decision logic, integration tests against a real PostgreSQL, a C-to-Go test of the binary format, and the load test.

### Left out

- The kernel module is **emulated** in user space (same binary struct, over a socket).
- **No login** for operators and **no authentication** for drones.
- **One server instance**; the WebSocket hub and the command wake-up live in its memory.
- **JSON**, not protobuf; **PostgreSQL** for logs, not a log store; **no data retention** job.
- **Drone buffers live in memory**: what's queued is lost if the agent process exits.
- **No metrics endpoint**: the load test measures from outside.
- **No end-to-end test suite and no CI.** Next steps: a test suite against the running stack, a Playwright test of both pages, and GitHub Actions running `make test`.
- **The UI targets desktop screens**; no mobile layout.

### Known limits

- At 1,000 drones PostgreSQL uses about one CPU core. When it slows down (for example during a checkpoint, when it flushes changes to disk), batches get `503` and are retried. Nothing is lost, but the dashboard can lag behind for as long as the slowdown lasts.
- In a long database outage, the burst drone can fill its ERROR queue and drop some ERRORs. They are counted and reported.

### Scaling past 10,000 drones

At 10,000 drones the server receives about 5,000 batches a second. What would break first, and the fix:

1. **PostgreSQL.** Cheaper writes first (bulk `COPY` instead of one insert per record), then tables split by time so old data can be dropped cheaply, then dedicated stores for time series (TimescaleDB) and logs (ClickHouse or Loki).
2. **The server.** It can run as several copies behind a load balancer, because ordering and duplicate checks already live in the database. The WebSocket hub and the command wake-up would move to a shared message bus (PostgreSQL `LISTEN/NOTIFY`, then NATS or Redis).
3. **The UI.** Subscribe only to the drones on screen, and let the server do search and paging.

Further out, a partitioned log such as Kafka would sit in front of the database, and MQTT or gRPC streams would replace per-batch HTTP requests.

## Results

### Load test

`make load-test` on a fresh stack: 1,000 drones for 10 minutes, on one laptop (WSL2 with Docker Desktop).

| Service | CPU average | CPU peak | Memory peak |
| --- | ---: | ---: | ---: |
| dronesim (1,000 agents) | 70 % | 86 % | 336 MiB |
| server | 79 % | 93 % | 87 MiB |
| postgres | 106 % | 127 % | 384 MiB |
| kmod | 3 % | 6 % | 3 MiB |
| gateway | 0.2 % | 0.8 % | 22 MiB |
| web | 0 % | 0 % | 49 MiB |

100 % means one CPU core.

| Measure | Result |
| --- | ---: |
| Drones online at the end | 997 of 1,020 (the 20 history-only drones, plus flaky drones in an outage) |
| Telemetry rows stored per second | 465 |
| Log rows stored per second | 478 |
| Batches answered `503` and retried | 1,902 (about 3 a second, out of about 500) |
| Live updates dropped for slow browsers | 0 |
| Drones wrongly marked offline | 0 (the only offline transitions were the flaky drones' planned outages) |

The script then checks the stored data:

- **Nothing lost:** for each of the 999 agent runs, the telemetry and log counters have no gaps. (The burst drone is left out, because it drops DEBUG on purpose.) **Pass.**
- **Every ERROR kept:** the burst drone dropped 1,108,271 DEBUG lines and stored all 12,152 of its ERROR and CRITICAL lines. **Pass.**

### Chaos drills

Run by hand with 1,000 drones:

| Drill | Result |
| --- | --- |
| Stop the server for 60 s | No crash. The dashboard showed Reconnecting, then Live. Agents retried; no drone was wrongly marked offline; no telemetry lost |
| Stop PostgreSQL for 30 s | No crash. The live connection stayed up. Ingest and the REST API answered `503` within a few seconds; no drone was wrongly marked offline; no telemetry lost. The burst drone dropped 216 ERROR logs once its queue was full, all reported |
| Freeze PostgreSQL for 40 s (`docker compose pause postgres`) | About 12,000 batches got `503` and were retried. No drone was wrongly marked offline |
