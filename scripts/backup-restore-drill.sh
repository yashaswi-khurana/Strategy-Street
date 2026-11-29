#!/usr/bin/env bash
set -euo pipefail

# End-to-end TimescaleDB backup & restore verification drill.
# Dumps the source database, restores into a fresh TimescaleDB container,
# and verifies candle counts and paper ledger counts match exactly.

SOURCE_DB_URL="${DATABASE_URL:-postgres://postgres:postgres@localhost:5433/strategystreet?sslmode=disable}"
IMAGE="${TIMESCALE_IMAGE:-timescale/timescaledb:2.15.3-pg16}"
CONTAINER_NAME="ss-restore-drill-$$"
DUMP_FILE="$(mktemp /tmp/ss-backup-XXXXXX.dump)"

cleanup() {
  rm -f "$DUMP_FILE"
  docker rm -f "$CONTAINER_NAME" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "==> 1. Recording source row counts..."
SRC_CANDLES=$(psql "$SOURCE_DB_URL" -tAc "SELECT count(*) FROM candles_1m;")
SRC_LEDGER=$(psql "$SOURCE_DB_URL" -tAc "SELECT count(*) FROM paper_ledger_events;")
echo "    Source: candles_1m=${SRC_CANDLES}, paper_ledger_events=${SRC_LEDGER}"

echo "==> 2. Dumping source database to ${DUMP_FILE}..."
pg_dump --format=custom --no-owner --no-acl "$SOURCE_DB_URL" -f "$DUMP_FILE"

echo "==> 3. Starting fresh TimescaleDB container ${CONTAINER_NAME}..."
docker run -d --name "$CONTAINER_NAME" \
  -e POSTGRES_USER=postgres \
  -e POSTGRES_PASSWORD=postgres \
  -e POSTGRES_DB=strategystreet \
  -p 15432:5432 \
  "$IMAGE" >/dev/null

for i in $(seq 1 30); do
  if docker exec "$CONTAINER_NAME" pg_isready -U postgres -d strategystreet >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

TARGET_DB_URL="postgres://postgres:postgres@localhost:15432/strategystreet?sslmode=disable"

echo "==> 4. Restoring dump into fresh container..."
pg_restore --no-owner --no-acl --dbname="$TARGET_DB_URL" "$DUMP_FILE" || true

echo "==> 5. Verifying restored row counts..."
DST_CANDLES=$(psql "$TARGET_DB_URL" -tAc "SELECT count(*) FROM candles_1m;")
DST_LEDGER=$(psql "$TARGET_DB_URL" -tAc "SELECT count(*) FROM paper_ledger_events;")
echo "    Restored: candles_1m=${DST_CANDLES}, paper_ledger_events=${DST_LEDGER}"

if [ "$SRC_CANDLES" != "$DST_CANDLES" ]; then
  echo "FAIL: candles_1m mismatch (source=${SRC_CANDLES}, restored=${DST_CANDLES})" >&2
  exit 1
fi
if [ "$SRC_LEDGER" != "$DST_LEDGER" ]; then
  echo "FAIL: paper_ledger_events mismatch (source=${SRC_LEDGER}, restored=${DST_LEDGER})" >&2
  exit 1
fi

echo "PASS: backup/restore drill verified exact match."
