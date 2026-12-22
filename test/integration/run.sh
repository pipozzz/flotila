#!/usr/bin/env bash
# Run the integration tests against a throwaway Nomad + Consul.
#   test/integration/run.sh            API tests + deploying real containers
#   KEEP=1 test/integration/run.sh     leave the agents running afterwards
set -euo pipefail
cd "$(dirname "$0")"
./up.sh
here=$PWD
if [ -z "${KEEP:-}" ]; then trap '"$here/down.sh"' EXIT; fi
cd ../..
# The whole suite takes about 50 minutes; CI runs it in four parts
# (FLOTILA_IT_PART=1/4 .. 4/4, see itSplits in integration_test.go), each
# job stopping at 30 minutes (ci.yml timeout-minutes). Run locally without
# FLOTILA_IT_PART it gets 60.
timeout=60m
if [ -n "${FLOTILA_IT_PART:-}" ]; then timeout=28m; fi
FLOTILA_IT_NOMAD=http://127.0.0.1:34646 go test -count=1 -tags integration -timeout "$timeout" -v ./internal/server -run Integration "$@"
