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
# The whole suite takes about 30 minutes; CI runs it in two halves
# (FLOTILA_IT_PART=1/2 and 2/2, see itSplit in integration_test.go), each
# job stopping at 30 minutes (ci.yml timeout-minutes). Run locally without
# FLOTILA_IT_PART it gets 60.
timeout=60m
if [ -n "${FLOTILA_IT_PART:-}" ]; then timeout=28m; fi
FLOTILA_IT_NOMAD=http://127.0.0.1:34646 go test -count=1 -tags integration -timeout "$timeout" -v ./internal/server -run Integration "$@"
