#!/usr/bin/env bash
docker rm -f -v n1 n2 n3 n4 flotila-bs-registry >/dev/null 2>&1
docker network rm flotila-bs >/dev/null 2>&1
echo "bootstrap test nodes removed"
