#!/usr/bin/env bash
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
GEN="$HERE/generated"
DRUNIX_HOME="${DRUNIX_HOME:-/mnt/c/Users/Asus/drunix}"
export PATH="$DRUNIX_HOME/build/bin:$PATH"
export FABRIC_CFG_PATH="$DRUNIX_HOME/drunix-network/config"
export CORE_PEER_TLS_ENABLED=true
export CORE_PEER_LOCALMSPID=NbfcMSP
export CORE_PEER_TLS_ROOTCERT_FILE="$GEN/organizations/peerOrganizations/nbfc.example.com/tlsca/tlsca.nbfc.example.com-cert.pem"
export CORE_PEER_MSPCONFIGPATH="$GEN/organizations/peerOrganizations/nbfc.example.com/users/Admin@nbfc.example.com/msp"
export CORE_PEER_ADDRESS=localhost:7061

echo "== cp.nbfc recent logs =="
docker logs cp.nbfc 2>&1 | tail -5
echo "== channel list on cp.nbfc =="
peer channel list 2>&1 | tail -3
echo "== join attempt =="
peer channel join -b "$GEN/channel-artifacts/hissachannel.block" 2>&1 | tail -4
