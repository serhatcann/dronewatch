#!/usr/bin/env bash
# The load test (`make load-test`). The simulator is the load: run it against
# the stack that `make up` started, with its default 1,000 drones. For 10 minutes (or the number
# of seconds given as the first argument) it samples `docker stats`, then prints README tables:
# CPU and memory per service, rows stored per second, and the server's load-shed counts. Last, it
# checks two things in what the simulator stored, and fails if either doesn't hold:
#   - flaky drones lose nothing: every run of every flaky drone has no gap in its telemetry or
#     log sequence numbers;
#   - the burst drone (drn-0004) keeps every ERROR and CRITICAL: its drop reports show DEBUG
#     shed, and never an ERROR or CRITICAL.
set -euo pipefail
cd "$(dirname "$0")/.."

DURATION=${1:-600}  # seconds
SAMPLE_EVERY=30     # seconds between docker stats samples
SETTLE='2 minutes'  # a flaky drone's backfill after an outage arrives within this

if [ -z "$(docker compose ps --status running -q server)" ]; then
  echo "load-test: the stack isn't running; start it with 'make up' first" >&2
  exit 1
fi

# sql runs the query on stdin in the postgres container and prints rows as a|b|c.
sql() {
  docker compose exec -T postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v ON_ERROR_STOP=1 -Atq'
}

# The fleet as dronesim was started with.
sim_env() {
  docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$(docker compose ps -q dronesim)" | sed -n "s/^$1=//p"
}
drones=$(sim_env SIM_DRONES)
mix=$(sim_env SIM_MIX)

# The flaky drones' IDs, as a SQL array. This mirrors sim.Mix.For: drn-0001 … drn-0004 are the
# demo drones (drn-0003 is the flaky one); the rest repeat the mix as one block.
block=()
IFS=, read -ra parts <<<"${mix// /}"
for part in "${parts[@]}"; do
  for ((k = 0; k < ${part#*:}; k++)); do block+=("${part%%:*}"); done
done
flaky="'drn-0003'"
for ((i = 5; i <= drones; i++)); do
  if [ "${block[(i - 1) % ${#block[@]}]}" = flaky ]; then flaky+=",'$(printf 'drn-%04d' "$i")'"; fi
done

# Rows inserted so far, from PostgreSQL's statistics: a count(*) would scan tables that hold days
# of rows, and slow ingest enough to cause the 503s this script measures.
inserted() {
  sql <<<"SELECT sum(n_tup_ins) FILTER (WHERE relname = 'telemetry'), sum(n_tup_ins) FILTER (WHERE relname = 'logs') FROM pg_stat_user_tables"
}

start=$(sql <<<"SELECT now()")
IFS='|' read -r tel0 logs0 < <(inserted)
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
stats=$(mktemp)
trap 'rm -f "$stats"' EXIT

echo "load-test: $drones drones for ${DURATION}s, a docker stats sample every ${SAMPLE_EVERY}s" >&2
end=$((SECONDS + DURATION))
while ((SECONDS < end)); do
  docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' $(docker compose ps -q) >>"$stats"
  left=$((end - SECONDS))
  if ((left > 0)); then sleep $((left < SAMPLE_EVERY ? left : SAMPLE_EVERY)); fi
  printf . >&2
done
echo >&2

# Read the load figures now, before the checks below put load of their own on the database.
secs=$(sql <<<"SELECT extract(epoch FROM now() - '$start'::timestamptz)::int")
IFS='|' read -r tel1 logs1 < <(inserted)
IFS='|' read -r online total < <(sql <<<"SELECT count(*) FILTER (WHERE connectivity = 'ONLINE'), (SELECT count(*) FROM drones) FROM drone_state")
# The server logs "load shed" every 10 s in which it shed ingest requests or dropped WebSocket
# events; the counts are per window, so they add up.
shedlog=$(docker compose logs --no-log-prefix --since "$since" server | grep '"msg":"load shed"' || true)
shed=$(grep -o '"ingest_503":[0-9]*' <<<"$shedlog" | awk -F: '{s += $2} END {print s + 0}')
wsdrop=$(grep -o '"ws_events_dropped":[0-9]*' <<<"$shedlog" | awk -F: '{s += $2} END {print s + 0}')

echo "## Load test: $drones drones for ${DURATION}s, $(date -u '+%Y-%m-%d %H:%M UTC')"
echo
echo "| Service | CPU avg | CPU peak | Memory peak |"
echo "| --- | ---: | ---: | ---: |"
# Names are dronewatch-<service>-1; memory is "<used> / <limit>" in B, KiB, MiB or GiB.
awk '{
  svc = $1; sub(/^dronewatch-/, "", svc); sub(/-[0-9]+$/, "", svc)
  cpu = $2; sub(/%/, "", cpu); cpu += 0 # a number, or > would compare strings
  mem = $3; unit = mem; sub(/[A-Za-z]+$/, "", mem); sub(/^[0-9.]+/, "", unit)
  mib = mem * (unit == "GiB" ? 1024 : unit == "KiB" ? 1 / 1024 : unit == "B" ? 1 / 1048576 : 1)
  n[svc]++; sum[svc] += cpu
  if (cpu > peak[svc]) peak[svc] = cpu
  if (mib > mempeak[svc]) mempeak[svc] = mib
} END {
  for (s in n) printf "| %s | %.1f%% | %.1f%% | %.0f MiB |\n", s, sum[s] / n[s], peak[s], mempeak[s]
}' "$stats" | sort

echo
echo "| Measure | Value |"
echo "| --- | ---: |"
echo "| Drones online at the end | $online of $total |"
echo "| Telemetry rows stored per second | $(((tel1 - tel0) / secs)) |"
echo "| Log rows stored per second | $(((logs1 - logs0) / secs)) |"
echo "| Ingest requests shed with 503 (retried by the agents) | $shed ($((shed * 60 / secs)) a minute) |"
echo "| WebSocket events dropped for slow clients | $wsdrop |"
echo

failed=0

# Flaky drones lose nothing. For each run (drone_id, boot_id) that sent anything during the test,
# take the newest seq received at least $SETTLE before now: after an outage the agent sends its
# newest frame first and backfills the rest, and by now the backfill has arrived. Every seq from
# 1 up to it must be stored once (the primary key rules out duplicates).
gaps() {
  sql <<SQL
WITH runs AS (
  SELECT drone_id, boot_id, max(seq) AS upto FROM $1
  WHERE drone_id IN ($flaky) AND received_at >= '$start' AND received_at < now() - interval '$SETTLE'
  GROUP BY 1, 2
)
SELECT r.drone_id, r.boot_id, r.upto, count(x.seq)
FROM runs r JOIN $1 x ON x.drone_id = r.drone_id AND x.boot_id = r.boot_id AND x.seq <= r.upto
GROUP BY 1, 2, 3
SQL
}
for table in telemetry logs; do
  rows=$(gaps "$table")
  runs=$(grep -c . <<<"$rows" || true)
  bad=$(awk -F'|' '$3 != $4' <<<"$rows")
  if ((runs == 0)); then
    echo "FAIL flaky drones lose nothing ($table): no run to check; run for longer than $SETTLE"
    failed=1
  elif [ -n "$bad" ]; then
    echo "FAIL flaky drones lose nothing ($table): runs with gaps (drone|boot|newest seq|rows):"
    echo "$bad"
    failed=1
  else
    echo "PASS flaky drones lose nothing ($table): $runs runs, no gap in seq"
  fi
done

# The burst drone keeps every ERROR and CRITICAL. Its agent reports what it dropped every 10 s:
# "agent dropped records under backpressure debug=… info=… warn=… error=… critical=… telemetry=…".
IFS='|' read -r reports debug errcrit kept < <(sql <<SQL
SELECT count(*),
       coalesce(sum(substring(message FROM 'debug=(\d+)')::bigint), 0),
       coalesce(sum(substring(message FROM 'error=(\d+)')::bigint + substring(message FROM 'critical=(\d+)')::bigint), 0),
       (SELECT count(*) FROM logs WHERE drone_id = 'drn-0004' AND received_at >= '$start' AND level >= 3)
FROM logs
WHERE drone_id = 'drn-0004' AND source = 'agent' AND received_at >= '$start'
  AND message LIKE 'agent dropped records under backpressure %'
SQL
)
if ((reports > 0 && debug > 0 && errcrit == 0)); then
  echo "PASS burst drone keeps ERROR and CRITICAL: $reports drop reports, $debug DEBUG shed, 0 ERROR or CRITICAL lost, $kept ERROR or CRITICAL stored"
else
  echo "FAIL burst drone keeps ERROR and CRITICAL: $reports drop reports, $debug DEBUG shed, $errcrit ERROR or CRITICAL lost"
  failed=1
fi

exit "$failed"
