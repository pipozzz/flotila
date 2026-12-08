# Shared helpers for HA tests. Source after exporting NOMAD_ADDR/NOMAD_TOKEN.
wait_healthy() { # all 3 servers alive, 3 clients ready; fails loudly
  for i in $(seq 1 ${1:-60}); do
    [ "$(nomad server members 2>/dev/null | grep -c ' alive ')" = 3 ] &&
    [ "$(nomad node status -t '{{range .}}{{if eq .Status "ready"}}x{{end}}{{end}}' 2>/dev/null)" = xxx ] && return 0
    sleep 3
  done
  echo "TIMEOUT: cluster not healthy" >&2; return 1
}
