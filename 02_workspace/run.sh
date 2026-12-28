#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
export GOPROXY=off
export PORT="${PORT:-8080}"
export PICKUP_PORT="${PICKUP_PORT:-8081}"
export DATA_DIR="${DATA_DIR:-$PWD/runtime-data}"
export SEED_FILE="${SEED_FILE:-$PWD/data/seed.json}"
bin="$(mktemp -d)"
order_pid=""
pickup_pid=""
cleanup() {
  trap - EXIT INT TERM
  for pid in "$order_pid" "$pickup_pid"; do
    if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi
  done
  wait 2>/dev/null || true
  rm -rf "$bin"
}
trap cleanup EXIT
trap 'exit 0' INT TERM
go build -o "$bin/order" ./cmd/order
go build -o "$bin/pickup" ./cmd/pickup
"$bin/pickup" &
pickup_pid=$!
ready=0
for _ in $(seq 1 100); do
  if python3 -c 'import os,urllib.request; urllib.request.urlopen("http://127.0.0.1:"+os.environ["PICKUP_PORT"]+"/health",timeout=.2)' 2>/dev/null; then
    ready=1
    break
  fi
  if ! kill -0 "$pickup_pid" 2>/dev/null; then exit 1; fi
  sleep .1
done
if [ "$ready" != 1 ]; then echo "pickup service did not start" >&2; exit 1; fi
"$bin/order" &
order_pid=$!
set +e
wait -n "$order_pid" "$pickup_pid"
status=$?
exit "$status"
