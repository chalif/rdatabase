#!/usr/bin/env bash
# End-to-end check against real Redis and ClickHouse.
# Requires: curl, python3, Redis at $REDIS_ADDR, ClickHouse HTTP at $CLICKHOUSE_URL.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

REDIS_ADDR="${REDIS_ADDR:-127.0.0.1:6379}"
CLICKHOUSE_URL="${CLICKHOUSE_URL:-http://127.0.0.1:8123}"
PORT="${E2E_PORT:-18089}"
CH_DB="${E2E_CH_DB:-rd_e2e}"
REDIS_DB="${E2E_REDIS_DB:-13}"
PREFIX="rde2e_$$"
KEY="e2e-$$"
BASE="http://127.0.0.1:${PORT}"
LOG="$ROOT/.tmp/e2e.log"
mkdir -p "$ROOT/.tmp"

cleanup() {
  if [[ -n "${SERVER_PID:-}" ]]; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  curl -sS "$CLICKHOUSE_URL/" --data-binary "DROP DATABASE IF EXISTS \`$CH_DB\`" >/dev/null 2>&1 || true
}
trap cleanup EXIT

if ! curl -fsS "$CLICKHOUSE_URL/ping" >/dev/null; then
  echo "ClickHouse is not reachable at $CLICKHOUSE_URL" >&2
  exit 1
fi
if [[ ! -x bin/rdatabase ]]; then
  echo "bin/rdatabase not found; run 'make build' first" >&2
  exit 1
fi

curl -sS "$CLICKHOUSE_URL/" --data-binary "DROP DATABASE IF EXISTS \`$CH_DB\`" >/dev/null

RDB_SERVER_ADDR="127.0.0.1:${PORT}" \
RDB_API_KEYS="$KEY" \
RDB_REDIS_ADDR="$REDIS_ADDR" \
RDB_REDIS_DB="$REDIS_DB" \
RDB_REDIS_PREFIX="$PREFIX" \
RDB_CLICKHOUSE_URL="$CLICKHOUSE_URL" \
RDB_CLICKHOUSE_DATABASE="$CH_DB" \
RDB_CLICKHOUSE_TABLE=events \
RDB_CLICKHOUSE_TTL_DAYS=30 \
RDB_CLICKHOUSE_TIMEOUT=5s \
RDB_FLUSH_INTERVAL=1s \
RDB_FLUSH_BATCH_SIZE=2 \
RDB_FLUSH_MAX_BATCHES=5 \
RDB_BUFFER_HOT_RETENTION=1s \
RDB_BUFFER_CLEANUP_INTERVAL=1s \
RDB_LOG_LEVEL=debug \
./bin/rdatabase >"$LOG" 2>&1 &
SERVER_PID=$!

for _ in $(seq 1 60); do
  if curl -fsS "$BASE/healthz" >/dev/null 2>&1; then break; fi
  sleep 0.25
done
if ! curl -fsS "$BASE/healthz" >/dev/null; then
  echo "server did not start; log:" >&2
  cat "$LOG" >&2
  exit 1
fi

api() {
  curl -sS -H "X-API-Key: $KEY" -H 'Content-Type: application/json' "$@"
}

echo "1. create batch"
BATCH=$(api -X POST "$BASE/v1/events/batch" -d '{
  "events": [
    {"id":"e2e-1","type":"signup","user_id":"u1","timestamp":"2026-11-29T12:00:00Z","properties":{"plan":"pro"}},
    {"id":"e2e-2","type":"purchase","user_id":"u1","timestamp":"2026-11-29T12:01:00Z","properties":{"amount":10}},
    {"id":"e2e-3","type":"signup","user_id":"u2","timestamp":"2026-11-29T12:02:00Z"}
  ]
}')
python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert len(d["events"])==3, d' "$BATCH"

echo "2. wait for flush"
for _ in $(seq 1 40); do
  COUNT=$(curl -sS "$CLICKHOUSE_URL/?database=$CH_DB" --data-binary "SELECT count() FROM events FINAL WHERE id LIKE 'e2e-%'")
  if [[ "$COUNT" == "3" ]]; then break; fi
  sleep 0.5
done
if [[ "${COUNT:-0}" != "3" ]]; then
  echo "expected 3 warehouse rows, got ${COUNT:-0}; log:" >&2
  cat "$LOG" >&2
  exit 1
fi

echo "3. read from warehouse after hot eviction"
sleep 2
EVENT=$(api "$BASE/v1/events/e2e-2")
python3 -c 'import json,sys; e=json.loads(sys.argv[1]); assert e["id"]=="e2e-2" and e["version"]==1, e' "$EVENT"

echo "4. update with If-Match"
UPDATED=$(api -X PATCH "$BASE/v1/events/e2e-2" -H 'If-Match: "1"' -d '{"properties":{"amount":20}}')
python3 -c 'import json,sys; e=json.loads(sys.argv[1]); assert e["version"]==2 and e["properties"]["amount"]==20, e' "$UPDATED"

echo "5. stale update must fail"
CODE=$(curl -sS -o /dev/null -w '%{http_code}' -X PATCH -H "X-API-Key: $KEY" -H 'Content-Type: application/json' -H 'If-Match: "1"' -d '{"type":"nope"}' "$BASE/v1/events/e2e-2")
[[ "$CODE" == "412" ]] || { echo "expected 412, got $CODE" >&2; exit 1; }

echo "6. analytics overlays dirty update"
COUNT_JSON=$(api "$BASE/v1/analytics/count?group_by=type&from=2026-11-01T00:00:00Z&to=2026-12-01T00:00:00Z")
python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert d["total"]==3, d' "$COUNT_JSON"

echo "7. delete and verify tombstone"
CODE=$(curl -sS -o /dev/null -w '%{http_code}' -X DELETE -H "X-API-Key: $KEY" -H 'If-Match: "2"' "$BASE/v1/events/e2e-2")
[[ "$CODE" == "204" ]] || { echo "delete expected 204, got $CODE" >&2; exit 1; }
CODE=$(curl -sS -o /dev/null -w '%{http_code}' -H "X-API-Key: $KEY" "$BASE/v1/events/e2e-2")
[[ "$CODE" == "404" ]] || { echo "expected 404 after delete, got $CODE" >&2; exit 1; }

echo "8. wait for tombstone flush"
for _ in $(seq 1 40); do
  DELETED=$(curl -sS "$CLICKHOUSE_URL/?database=$CH_DB" --data-binary "SELECT is_deleted FROM events FINAL WHERE id='e2e-2'")
  if [[ "$DELETED" == "1" ]]; then break; fi
  sleep 0.5
done
[[ "${DELETED:-0}" == "1" ]] || { echo "tombstone not flushed; log:" >&2; cat "$LOG" >&2; exit 1; }

echo "9. custom id cannot resurrect deleted event"
CODE=$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "X-API-Key: $KEY" -H 'Content-Type: application/json' -d '{"id":"e2e-2","type":"signup"}' "$BASE/v1/events")
[[ "$CODE" == "409" ]] || { echo "expected 409, got $CODE" >&2; exit 1; }

echo "10. metrics and stats"
api "$BASE/v1/stats" | python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["warehouse"]["ok"] is True, d'
curl -fsS -H "X-API-Key: $KEY" "$BASE/metrics" | grep -q rdatabase_flushed_events_total

echo "E2E OK (log: $LOG)"
