# Dronewatch

A live monitoring system for a fleet of 1,000 drones.

Each drone has two parts. A kernel module (emulated in C) produces low-level events. A Go agent turns those events into logs, adds telemetry (battery, motor temperature, signal, position) and sends everything to a central Go server. The server stores the data in PostgreSQL, raises alerts, sends commands to drones and pushes live updates to a Next.js dashboard.

```text
kmod (C)  ──Unix socket──▶  dronesim (Go, 1,000 agents)  ──HTTP──▶  server (Go)  ──▶  PostgreSQL
                                     ▲                                  │
                                     └──────── commands ────────────────┘

browser  ──▶  gateway (Caddy, :3000)  ──┬──  /api and /ws (REST, WebSocket)  ──▶  server (Go)
                                        └──  every other page             ──▶  web (Next.js)
```

## What it does

- **Kernel module (C):** sends each event as a binary C struct (`timestamp`, `log_level`, `error_code`, `flow_id`, `message`) over a Unix socket.
- **Agent (Go):** turns each struct into a JSON log and adds `drone_id`, `location` and `firmware_ver`. Logs wait in an in-memory ring buffer with two priorities. During a burst, DEBUG logs are dropped first; ERROR and CRITICAL have their own reserved space.
- **Server (Go):** accepts compressed batches of logs and telemetry from 1,000 agents (`POST /v1/ingest`), and streams live updates to browsers over a WebSocket (`/ws`).
- **Telemetry:** each drone reports its position, battery, signal, motor temperature and status. A batch sent twice is stored once. A late batch is kept as history but never overwrites newer data. A drone that is silent for 15 s is marked offline.
- **Alerts:** low battery, high motor temperature and weak signal, with configurable limits. An alert is **Active** until an operator **Acknowledges** it, and becomes **Resolved** on its own once the values are safe again. A drone has at most one open alert of each kind.
- **Commands:** Return to Base and Set Reporting Interval. Each goes **Pending → Delivered → Completed** (or **Failed**), or ends **Timed Out**. The UI never waits for the drone; the status updates live.
- **Simulator:** nominal drones, anomalous drones (the motor overheats, then recovers), flaky-network drones (dropouts, lost replies, late data) and one log-burst drone.
- **Fleet Dashboard (`/`):** counts of online, offline and warning drones and of active alerts; a drone list you can filter; an alert feed with one-click Acknowledge; a live log with Pause/Resume, auto-scroll, severity filters and drone search.
- **Drone Inspector (`/drones/[id]`):** the drone's position, battery and telemetry; a one-hour chart; buttons to send commands, with each command's status shown live.
- **Seed data:** on first start, 1,020 drones, six hours of history, and past alerts and commands, so the charts have data right away.

## Setup

You need Docker with Compose v2, and the Docker engine must be running. Everything else runs in containers. The `make` shortcuts also need `make`.

- **Windows or macOS:** start Docker Desktop and wait until it shows "Engine running".
- **WSL2:** also turn on Docker Desktop → Settings → Resources → WSL integration for your distribution.
- **Linux:** start Docker (`sudo systemctl start docker`).

```sh
docker info                      # fails if the engine isn't running
docker compose up --build        # or: make up
```

The first build takes a few minutes. Then open:

- <http://localhost:3000>: the Fleet Dashboard
- <http://localhost:3000/drones/drn-0002>: the Drone Inspector for one drone

No `.env` file is needed. `.env.example` lists the settings you can change: fleet size, offline window, alert limits, command deadlines and port.

### What you'll see

1,000 drones are simulated live. 20 more (`drn-9001` to `drn-9020`) exist only in the history, so they stay offline. The first four drones always behave the same way:

| Drone | Scenario | What to look for |
| --- | --- | --- |
| `drn-0001` | Nominal | Healthy telemetry |
| `drn-0002` | Anomalous | The motor overheats every 5 minutes: an alert opens, then resolves as it cools |
| `drn-0003` | Flaky network | Goes offline for 30 s every 3 minutes, and loses 10 % of the server's replies |
| `drn-0004` | Log burst | Floods DEBUG logs; the agent drops them, but every ERROR gets through |

The rest of the fleet is 85 % nominal, 10 % anomalous and 5 % flaky (set by `SIM_MIX`).

### Other commands

| Command | What it does |
| --- | --- |
| `make down` | Stop everything and keep the data |
| `make reset` | Stop everything and delete the data; the next start loads the history again |
| `make test` | Run all automated tests in Docker |
| `make lint` | Run the linters for C, Go and TypeScript |
| `make load-test` | With the app running: measure it for 10 minutes, then check that nothing was lost |

### Automated tests

`make test` runs 150 tests in Docker. The app doesn't need to be running. The Go tests start their own temporary PostgreSQL, so database code is tested against a real database.

| Part | Tests | What they check |
| --- | ---: | --- |
| Kernel module (C) | 7 | Event counters, each simulated mode, long messages, dropping events when the socket is full |
| Agent (Go) | 34 | Reading the C struct, turning events into logs, dropping DEBUG first, keeping ERRORs, retrying the same batch, running each command once |
| Simulator (Go) | 10 | Each scenario, network faults, a simulated drone whose data the server accepts |
| Server (Go) | 47 | Duplicates stored once, late data ignored, "busy" replies under load, alert and command lifecycles, offline detection, WebSocket filters, a slow browser not slowing others |
| Web app | 52 | Live data stores, log buffer and filters, drawing only visible rows, charts, Acknowledge button, command panel |

## Architecture decisions

### Communication

| Link | Choice | Why |
| --- | --- | --- |
| Kernel module → agent | A Unix socket; each message is one 128-byte C struct | The spec allows "a ring buffer or mock socket". The socket keeps message boundaries, so each read returns exactly one event |
| Agent → server | HTTP `POST /v1/ingest` with compressed JSON batches | Plain HTTP is simple and easy to test by hand. gRPC would only pay off with far more drones |
| Server → agent (commands) | The agent asks "any commands?", and the server keeps the question open for up to 25 s, answering as soon as a command arrives | The drone always starts the connection, so it never has to accept connections from outside |
| Server → browser | One WebSocket per browser tab | The spec asks for WebSockets. The server groups updates and sends them every 150 ms, so the page redraws at most about 7 times a second |
| Browser → app | One address: a Caddy gateway on port 3000 | `/api` and `/ws` go to the server, everything else to the web app. The browser talks to one origin, so no CORS setup is needed |

### Database

One PostgreSQL database. Duplicates, one-open-alert-per-type and status changes are enforced by the database itself:

- **Every record has a unique key: `(drone_id, boot_id, seq)`.** That is the drone, the agent run (a new ID each time the agent starts) and a counter within that run. Inserts skip a record whose key already exists (`ON CONFLICT DO NOTHING`), so a record sent twice is stored once.
- **`drone_state`** has one row per drone: online or offline, latest telemetry, and a `version` number that goes up on every change. The dashboard reads this table, not the full history.
- **`alerts`** has one row per incident. A unique index allows only one open alert per drone and alert type.
- **`commands`** stores each command with its status and deadline. Each request from the UI carries a unique key, so if the request is sent again, the server returns the first command instead of creating a second.
- **Every status change only happens from the expected status,** for example `UPDATE … SET status = 'DELIVERED' WHERE status = 'PENDING'`. If two changes happen at once, exactly one wins.

### Concurrency

- **One transaction per batch.** It first locks the drone's row in `drone_state`, so two batches from the same drone are saved one after the other. Batches from different drones are saved in parallel.
- **At most 16 batches are saved at once.** When all 16 slots are busy, the server answers `503` ("busy, try again") right away instead of making requests wait in line. The agent then resends the same batch.
- **No one waits for a slow browser.** Each browser has its own fixed-size queue. If a browser falls behind, only its updates are dropped and it is told to reload its data.

### Code structure and state

- **Shared message types.** The agent, simulator and server are one Go module and share their message types (`go/internal/contracts`). The web app has matching TypeScript types (`web/lib/contracts.ts`).
- **Decisions are kept apart from the database.** Two plain functions make the key decisions: whether a frame may update a drone's state (`state.Apply`), and whether it opens or resolves an alert (`alerts.Evaluate`). They don't touch the database or the clock, and are tested with tables of cases.
- **Each server package has one job:** `ingest`, `store` (all SQL), `liveness` (offline detection), `alerts`, `commands`, `hub` (WebSocket) and `api` (REST).
- **Where data lives:**
  - **PostgreSQL** is the single source of truth.
  - **The agent** only holds data that hasn't been sent yet.
  - **The browser** loads a snapshot over REST, then applies live updates. It keeps drones, alerts and commands in small stores outside React (read with `useSyncExternalStore`). A store accepts an update only if its `version` is newer, so a slow REST reply can't overwrite newer live data. After a reconnect, the browser reloads its snapshots. Log lines are kept in a ring buffer, and the log view redraws at most every 150 ms.

## Resilience strategy

### Telemetry edge cases

| Case | What happens |
| --- | --- |
| **Duplicate** (the agent retries after a lost reply) | The agent resends exactly the same batch. The unique key makes the second copy do nothing: no new rows, no new alert, no change on screen |
| **Out of order** (an old batch arrives late) | A frame updates the drone's current state only if it is newer: a higher counter in the same run, or a later time across runs. Older frames are saved as history only |
| **Backlog after an outage** | The agent sends its newest frame first, so the dashboard shows the present at once, then the older frames as history. Old frames never open or close alerts |
| **Bad input** | Size limits (before and after decompression), field checks, and times too far in the future are rejected with `400`, which tells the agent not to resend |

### Offline detection and recovery

- **A drone is offline** when the server hasn't saved anything from it for 15 s (or 3 times its reporting interval, if that is longer). The check runs every second and uses the server's clock, not the drone's.
- **Server-side problems don't mark drones offline.** After the server starts, after the database was down, or while most batches are being answered `503`, every drone gets a fresh 15 s before it can be marked offline.
- **While the server can't be reached,** the agent keeps its last 300 telemetry frames and its log queues. It retries after a random wait that grows from 0.5 s up to 10 s. The randomness keeps 1,000 drones from retrying at the same moment.
- **When the drone is back,** its next saved batch marks it online. It sends the newest data first, then the backlog.
- **When the agent restarts,** it gets a new run ID, so its counters never clash with the previous run.

### Command timeouts

A command goes **Pending → Delivered → Completed or Failed**, or ends **Timed Out**.

- Clicking a button creates the command and returns at once as Pending. The command panel then shows status changes live.
- A command stays Pending until the drone confirms it received it, so a lost delivery is simply sent again. The drone remembers recent command IDs and never runs a command twice.
- A command that isn't delivered within 30 s, or has no result 30 s after delivery, is marked Timed Out. This is how a command to an offline drone ends.
- A drone can refuse a command (for example, Return to Base while it is already charging at base). It then shows as Failed, with the reason.

### Backpressure: when a buffer is full

| Where | Size | When full |
| --- | --- | --- |
| Kernel socket | The socket buffer | The kernel module drops the event; the agent sees a gap in the event counter and reports it |
| Agent log queue | 512 for ERROR and CRITICAL, 256 for the rest | DEBUG is dropped first (once the queue is half full), then INFO and WARN. ERROR and CRITICAL are kept; only in a long outage is the oldest one dropped, and that loss is reported |
| Agent telemetry | 300 frames | The oldest frame is dropped |
| Server | 16 batches at once | `503`; the agent retries |
| WebSocket | 1,024 updates per browser | Updates are dropped and the browser reloads its data |
| Log view | 5,000 lines | The oldest lines are dropped; only visible lines are drawn |

## Containers

`docker compose up --build` starts every service in its own container:

| Service | What it is | Starts after |
| --- | --- | --- |
| `postgres` | PostgreSQL 18 | — |
| `init` | Creates the tables and loads the history, then exits | `postgres` is healthy |
| `server` | The Go server | `init` has finished |
| `kmod` | The C kernel-module emulator | — |
| `dronesim` | 1,000 Go agents | `server` and `kmod` are healthy |
| `web` | The Next.js app | — |
| `gateway` | Caddy, the only service with a port open to the host (3000) | `server` is healthy and `web` has started |

The images built here (`server`, `dronesim`, `kmod`, `web`) run as a non-root user, and every image version is pinned. Data survives a restart; `make reset` starts fresh.

## Trade-offs

### How I read the spec

- **"Total active"** means drones that are online.
- **Alerts open and close at different limits.** For example, a motor alert opens above 80 °C and resolves at 75 °C or below. A reading that hovers around 80 °C can't open and close the alert again and again.
- **Drone status:** Offline if the server hasn't heard from it within the offline window, otherwise Warning if it has an open alert, otherwise Nominal.
- **The "Critical" log filter** shows ERROR and CRITICAL.
- **Commands have five states:** the spec's Pending, Delivered, Failed and Timed Out, plus Completed.
- **Simulator scenarios** are set with `SIM_MIX`. The anomalous scenario triggers motor alerts. The low-battery and weak-signal rules exist and are tested, but no simulated drone triggers them.

### What I prioritized

Correct data under failure: no duplicates, correct ordering, a defined rule whenever a buffer is full, no blocking between parts, alert and command lifecycles enforced by the database, and offline detection that survives server and database outages. These are covered by unit tests, database tests, a test that Go reads the C struct correctly, and the load test.

### What I left out

| Left out | What that means today | What I would add |
| --- | --- | --- |
| Security | Anyone who can reach the app can use it, and the server doesn't check which drone is sending | A login for operators and a secret token for each drone |
| More than one server | Live updates to browsers and new-command notices to drones are kept in one server's memory, so only one server can run | Share them between servers (see [Scaling](#scaling-past-10000-drones)) |
| Deleting old data | Telemetry and logs are kept forever | A daily job that deletes data older than a set number of days |
| Saving unsent data to disk | If the agent process stops, the data it hasn't sent yet is lost | Write the agent's queues to disk |
| Metrics | The server doesn't report its own load; the load test measures it from outside | A metrics endpoint for a monitoring tool |
| End-to-end tests and CI | Each part is tested alone; the whole running app is only tested by the load test and the drills | Tests against the running app, browser tests of both pages, and `make test` on every push |
| Mobile layout | The UI is built for desktop screens | A layout for small screens |

### Known limits

- At 1,000 drones, PostgreSQL uses about one CPU core. When it slows down (for example while flushing changes to disk), batches get `503` and are retried. Nothing is lost, but the dashboard can lag while the slowdown lasts.
- In a long database outage, the burst drone can fill its ERROR queue and drop some ERRORs. These losses are counted and reported.

### Scaling past 10,000 drones

At 10,000 drones the server would receive about 5,000 batches a second. What would break first, and the fix:

1. **PostgreSQL.** First, write each batch to the database in one step instead of one record at a time. Next, split the history tables by day, so old data can be deleted a whole day at a time. Later, move telemetry and logs to a database built for large amounts of time-ordered data, and keep PostgreSQL for drones, alerts and commands.
2. **The server.** Run several copies behind a load balancer. Saving data is already safe with several copies, because duplicate and ordering checks happen in the database. Two parts live in one server's memory today: the WebSocket hub and the wake-up for drones waiting for commands. They would change so that each copy tells the others about every change, and each copy then updates its own browsers and wakes its own waiting drones.
3. **The UI.** Each browser asks only for the drones it is showing, and the server does search and paging, so no browser holds the whole fleet.

Further out: a durable queue in front of the database would accept batches right away and save them as fast as the database can, so a slow database delays saving instead of turning drones away. Each drone would also keep one connection open instead of making a new HTTP request for every batch.

## Results

### Load test

`make load-test` on a fresh start: 1,000 drones for 10 minutes, on one laptop (WSL2 with Docker Desktop). 100 % means one CPU core.

| Service | CPU average | CPU peak | Memory peak |
| --- | ---: | ---: | ---: |
| dronesim (1,000 agents) | 70 % | 86 % | 336 MiB |
| server | 79 % | 93 % | 87 MiB |
| postgres | 106 % | 127 % | 384 MiB |
| kmod | 3 % | 6 % | 3 MiB |
| gateway | 0.2 % | 0.8 % | 22 MiB |
| web | 0 % | 0 % | 49 MiB |

| Measure | Result |
| --- | ---: |
| Drones online at the end | 997 of 1,020 (the 20 history-only drones, plus flaky drones in a planned outage) |
| Telemetry rows saved per second | 465 |
| Log rows saved per second | 478 |
| Batches answered `503` and retried | 1,902 (about 3 a second, out of about 500) |
| Live updates dropped for slow browsers | 0 |
| Drones wrongly marked offline | 0 |

The script then checks the saved data:

- **Nothing lost:** in each of the 999 agent runs, the telemetry and log counters have no gaps. The burst drone is left out, because it drops DEBUG on purpose. **Pass.**
- **Every ERROR kept:** the burst drone dropped 1,108,271 DEBUG lines and saved all 12,152 of its ERROR and CRITICAL lines. **Pass.**

### Chaos drills

Run by hand with 1,000 drones:

| Drill | Result |
| --- | --- |
| Stop the server for 60 s | No crash. The dashboard showed Reconnecting, then Live. Agents retried. No drone wrongly marked offline, no telemetry lost |
| Stop PostgreSQL for 30 s | No crash. The live connection stayed up, and the server answered `503` within a few seconds. No drone wrongly marked offline, no telemetry lost. The burst drone dropped 216 ERROR logs once its queue was full, all reported |
| Freeze PostgreSQL for 40 s (`docker compose pause postgres`) | About 12,000 batches got `503` and were retried. No drone wrongly marked offline |
