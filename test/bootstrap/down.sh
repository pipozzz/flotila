#!/usr/bin/env bash
docker rm -f -v bs1 bs2 bs3 bs4 flotila-bs-registry >/dev/null 2>&1
docker network rm flotila-bs >/dev/null 2>&1
echo "bootstrap test nodes removed"
