#!/usr/bin/env bash
# Stop the agents from up.sh and remove their state (jobs, volumes).
cd "$(dirname "$0")"
RUN=$PWD/.run
export NOMAD_ADDR=http://127.0.0.1:34646
# Stop jobs first so their containers do not outlive the agent.
if curl -sf $NOMAD_ADDR/v1/status/leader >/dev/null 2>&1; then
  for ns in default flotila-system flotila-ops; do
    for j in $(curl -sf "$NOMAD_ADDR/v1/jobs?namespace=$ns" | python3 -c 'import json,sys; print(" ".join(j["ID"] for j in json.load(sys.stdin)))' 2>/dev/null); do
      curl -sf -X DELETE "$NOMAD_ADDR/v1/job/$j?namespace=$ns&purge=true" >/dev/null
    done
  done
  sleep 3
fi
# The agent's plugin processes (logmon, docker_logger, executor) are its
# children; they outlive it, and orphans of earlier runs piled up and
# spun the CPU. Note them before the agent goes.
plugins=""
for a in $(pgrep -f "nomad agent -dev -config $RUN/nomad.hcl"); do
  plugins="$plugins $(pgrep -P "$a" | tr '\n' ' ')"
done
# Only the agents started with this state dir.
${SUDO:-} pkill -f "nomad agent -dev -config $RUN/nomad.hcl" 2>/dev/null
[ -f "$RUN/consul.pid" ] && kill "$(cat "$RUN/consul.pid")" 2>/dev/null
# Wait for both to exit before removing their state.
for i in $(seq 30); do
  pgrep -f "nomad agent -dev -config $RUN/nomad.hcl" >/dev/null ||
    { [ -f "$RUN/consul.pid" ] && kill -0 "$(cat "$RUN/consul.pid")" 2>/dev/null; } || break
  sleep 1
done
# shellcheck disable=SC2086 # a list of pids
[ -n "${plugins// /}" ] && ${SUDO:-} kill $plugins 2>/dev/null
# Containers of allocations the agent had not stopped yet (jobs purged a
# moment before) outlive it, and dangling-container GC is off (up.sh). Only
# this agent's containers mount something under its state dir.
if command -v docker >/dev/null 2>&1; then
  for c in $(docker ps -aq 2>/dev/null); do
    if docker inspect -f '{{range .Mounts}}{{.Source}} {{end}}' "$c" 2>/dev/null | grep -qF "$RUN/"; then
      docker rm -f "$c" >/dev/null 2>&1
    fi
  done
fi
# On Linux Nomad leaves tmpfs mounts (secrets, private) in alloc dirs.
if [ -r /proc/mounts ]; then
  awk -v run="$RUN/" 'index($2, run) == 1 {print $2}' /proc/mounts | sort -r |
    while read -r m; do ${SUDO:-} umount "$m" 2>/dev/null || ${SUDO:-} umount -l "$m"; done
fi
${SUDO:-} rm -rf "$RUN" 2>/dev/null
# Containers write files as root into volumes and alloc dirs; without sudo
# remove those through a container.
if [ -d "$RUN" ] && command -v docker >/dev/null 2>&1; then
  docker run --rm -v "$RUN:/run-state" busybox:1.37 sh -c 'rm -rf /run-state/* /run-state/.[!.]*' >/dev/null 2>&1
  rm -rf "$RUN"
fi
