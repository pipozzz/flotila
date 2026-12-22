#!/usr/bin/env bash
docker rm -f -v bs1 bs2 bs3 bs4 flotila-bs-registry flotila-bs-hcloud flotila-bs-restic $(docker ps -aq --filter label=flotila-bs=autoscaled) >/dev/null 2>&1
docker network rm flotila-bs flotila-bs-pub >/dev/null 2>&1
echo "bootstrap test nodes removed"
