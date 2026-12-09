#!/usr/bin/env bash
cd "$(dirname "$0")"
docker rm -f n1 n2 n3 flotila-restic flotila-registry >/dev/null 2>&1
docker network rm flotila-ha >/dev/null 2>&1
rm -f .bootstrap.json
echo "cluster removed (image cache kept in test/ha/.images)"
