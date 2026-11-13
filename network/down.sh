#!/usr/bin/env bash
# Tears down the DRUNIX test network and removes HISSA state.
set -euo pipefail
DRUNIX_HOME="${1:-$HOME/drunix}"
cd "$DRUNIX_HOME/drunix-network/test-network"
./network.sh down
