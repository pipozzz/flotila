#!/usr/bin/env bash
# probe.sh <host> <path> <outfile>: hit both edges every 0.5s, log "ts edge code".
host=$1 path=$2 out=$3
while true; do
  for port in 28443 29443; do
    code=$(curl -sk -m 2 -o /dev/null -w "%{http_code}" -H 'Authorization: Bearer hatoken' \
      --resolve "$host:$port:127.0.0.1" "https://$host:$port$path")
    echo "$(date +%s) $port $code"
  done
  sleep 0.5
done > "$out"
