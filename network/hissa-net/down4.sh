#!/usr/bin/env bash
# Tears down the HISSA four-org network.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
(cd "$HERE/generated" && docker-compose -f compose.yaml down --volumes --remove-orphans) 2>/dev/null || true
docker rm -f $(docker ps -aq --filter label=service=drunix) 2>/dev/null || true
docker rm -f $(docker ps -aq --filter name='dev-peer*') 2>/dev/null || true
echo "down"
