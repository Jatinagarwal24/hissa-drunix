#!/usr/bin/env bash
# Brings up the DRUNIX test network and deploys the HISSA chaincode.
#
# Prereqs (one-time):
#   git clone https://github.com/npci/drunix.git ~/drunix
#   cd ~/drunix && make peer orderer configtxgen configtxlator osnadmin cryptogen discover
#
# Usage: ./up.sh [DRUNIX_HOME] [HISSA_REPO]
set -euo pipefail

DRUNIX_HOME="${1:-$HOME/drunix}"
HISSA_REPO="${2:-$(cd "$(dirname "$0")/.." && pwd)}"
TESTNET="$DRUNIX_HOME/drunix-network/test-network"
CHANNEL="hissachannel"

# Both lenders must endorse every state change: that is the trust model of
# co-lending, expressed as the chaincode endorsement policy.
ENDORSEMENT="AND('Org1MSP.peer','Org2MSP.peer')"

if [ ! -d "$TESTNET" ]; then
  echo "DRUNIX test network not found at $TESTNET" >&2
  exit 1
fi

cd "$TESTNET"

./network.sh down || true
./network.sh up createChannel -c "$CHANNEL"

./network.sh deployCC \
  -c "$CHANNEL" \
  -ccn hissa \
  -ccp "$HISSA_REPO/chaincode/hissa" \
  -ccl go \
  -ccep "$ENDORSEMENT" \
  -cccg "$HISSA_REPO/network/collections_config.json"

echo
echo "HISSA network is up: channel=$CHANNEL chaincode=hissa"
echo "Run $HISSA_REPO/network/demo.sh to execute the end-to-end demo flow."
