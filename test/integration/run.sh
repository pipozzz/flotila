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
# The whole suite takes about 20 minutes on CI; the job itself stops at 30
# (ci.yml timeout-minutes).
FLOTILA_IT_NOMAD=http://127.0.0.1:34646 go test -count=1 -tags integration -timeout 28m -v ./internal/server -run Integration "$@"
