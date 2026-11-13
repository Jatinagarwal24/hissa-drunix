#!/usr/bin/env bash
# Brings up the HISSA four-org DRUNIX network and deploys the chaincode.
#
# Orgs: NbfcMSP (originating RE), BankMSP (partner RE), EscrowMSP (escrow
# bank), RbiMSP (supervisor, read-only by convention). Each org runs a lite
# peer, a committing peer and a stateless VSCC; one shared YugabyteDB holds a
# logical database per org; one KeyDB per org is the transient store.
#
# Usage: ./up4.sh [DRUNIX_HOME]
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
DRUNIX_HOME="${1:-${DRUNIX_HOME:-/mnt/c/Users/Asus/drunix}}"
GEN="$HERE/generated"
CHANNEL="hissachannel"
CC_NAME="hissa"
CC_PATH="$REPO/chaincode/hissa"
CC_VERSION="1.0"
CC_SEQUENCE="1"
CC_POLICY="AND('NbfcMSP.peer','BankMSP.peer')"

export PATH="$DRUNIX_HOME/build/bin:$PATH"
export FABRIC_CFG_PATH="$DRUNIX_HOME/drunix-network/config"

ORDERER_CA="$GEN/organizations/ordererOrganizations/example.com/tlsca/tlsca.example.com-cert.pem"
ORDERER_ADMIN_CERT="$GEN/organizations/ordererOrganizations/example.com/orderers/orderer.example.com/tls/server.crt"
ORDERER_ADMIN_KEY="$GEN/organizations/ordererOrganizations/example.com/orderers/orderer.example.com/tls/server.key"

ORG_KEYS=(nbfc bank escrow rbi)
declare -A MSP=( [nbfc]=NbfcMSP [bank]=BankMSP [escrow]=EscrowMSP [rbi]=RbiMSP )
declare -A LP_PORT=( [nbfc]=7051 [bank]=9051 [escrow]=11051 [rbi]=12051 )
declare -A CP_PORT=( [nbfc]=7061 [bank]=9061 [escrow]=11061 [rbi]=12061 )

as_org() {
  local org="$1" port="$2"
  export CORE_PEER_TLS_ENABLED=true
  export CORE_PEER_LOCALMSPID="${MSP[$org]}"
  export CORE_PEER_TLS_ROOTCERT_FILE="$GEN/organizations/peerOrganizations/$org.example.com/tlsca/tlsca.$org.example.com-cert.pem"
  export CORE_PEER_MSPCONFIGPATH="$GEN/organizations/peerOrganizations/$org.example.com/users/Admin@$org.example.com/msp"
  export CORE_PEER_ADDRESS="localhost:$port"
}

step() { echo; echo "==== $1 ===="; }

step "Generate configuration"
python3 "$HERE/generate.py"
mkdir -p "$GEN/peercfg"
cp "$DRUNIX_HOME/drunix-network/test-network/compose/docker/peercfg/core.yaml" "$GEN/peercfg/core.yaml"

step "Stop anything from a previous run"
docker rm -f $(docker ps -aq --filter label=service=drunix) 2>/dev/null || true
docker rm -f $(docker ps -aq --filter name='dev-peer*') 2>/dev/null || true
# The stock 2-org network's DB containers carry no service label.
docker rm -f yugabyte-org1 yugabyte-org2 hlf_keydb_org1msp hlf_keydb_org2msp 2>/dev/null || true
docker volume prune -f >/dev/null 2>&1 || true

step "Generate crypto material"
rm -rf "$GEN/organizations"
cryptogen generate --config="$GEN/crypto-config/crypto-config-orderer.yaml" --output="$GEN/organizations"
for org in "${ORG_KEYS[@]}"; do
  cryptogen generate --config="$GEN/crypto-config/crypto-config-$org.yaml" --output="$GEN/organizations"
done

step "Generate channel genesis block"
mkdir -p "$GEN/channel-artifacts"
FABRIC_CFG_PATH="$GEN/configtx" configtxgen -profile HissaChannel \
  -outputBlock "$GEN/channel-artifacts/$CHANNEL.block" -channelID "$CHANNEL"

step "Start the shared YugabyteDB and create per-org databases"
# docker.exe through the WSL shim cannot resolve /mnt/c/... file args; run
# compose with a relative path from inside the generated directory instead.
(cd "$GEN" && docker-compose -f compose.yaml up -d yugabyte-hissa)
echo "waiting for YugabyteDB to accept connections..."
for i in $(seq 1 60); do
  if docker exec yugabyte-hissa bash -c "cd /home/yugabyte && bin/ysqlsh -h yugabyte-hissa -c 'SELECT 1' " >/dev/null 2>&1; then break; fi
  sleep 3
done
for org in "${ORG_KEYS[@]}"; do
  docker exec yugabyte-hissa bash -c "cd /home/yugabyte && bin/ysqlsh -h yugabyte-hissa -c 'CREATE DATABASE ${org}_state'" 2>/dev/null \
    || echo "database ${org}_state already exists"
done

step "Start the network (orderer, 4x LP+CP+VSCC, 4x KeyDB)"
(cd "$GEN" && docker-compose -f compose.yaml up -d)
sleep 10
docker ps --format '{{.Names}} | {{.Status}}' | sort

step "Join the orderer to the channel"
osnadmin channel join --channelID "$CHANNEL" \
  --config-block "$GEN/channel-artifacts/$CHANNEL.block" \
  -o localhost:7053 --ca-file "$ORDERER_CA" \
  --client-cert "$ORDERER_ADMIN_CERT" --client-key "$ORDERER_ADMIN_KEY"

step "Join all peers to the channel"
for org in "${ORG_KEYS[@]}"; do
  for port in "${CP_PORT[$org]}" "${LP_PORT[$org]}"; do
    as_org "$org" "$port"
    for attempt in 1 2 3 4 5 6 7 8; do
      out=$(peer channel join -b "$GEN/channel-artifacts/$CHANNEL.block" 2>&1) && { echo "joined $org peer on :$port"; break; }
      if echo "$out" | grep -qi "already exists"; then
        echo "$org :$port already joined"
        break
      fi
      sleep 5
      [ "$attempt" = 8 ] && { echo "FAILED to join $org :$port"; echo "$out" | tail -3; exit 1; }
    done
  done
done

step "Package chaincode"
cd "$CC_PATH" && GO111MODULE=on go mod vendor && cd "$HERE"
rm -f "$GEN/$CC_NAME.tar.gz"
peer lifecycle chaincode package "$GEN/$CC_NAME.tar.gz" \
  --path "$CC_PATH" --lang golang --label "${CC_NAME}_${CC_VERSION}"

step "Install chaincode on each org's lite peer"
for org in "${ORG_KEYS[@]}"; do
  as_org "$org" "${LP_PORT[$org]}"
  if ! peer lifecycle chaincode queryinstalled 2>/dev/null | grep -q "${CC_NAME}_${CC_VERSION}"; then
    echo "installing on $org (builds in ccenv, takes a minute)..."
    peer lifecycle chaincode install "$GEN/$CC_NAME.tar.gz"
  fi
done

as_org nbfc "${LP_PORT[nbfc]}"
PACKAGE_ID=$(peer lifecycle chaincode queryinstalled --output json | jq -r ".installed_chaincodes[] | select(.label==\"${CC_NAME}_${CC_VERSION}\") | .package_id")
echo "package id: $PACKAGE_ID"

step "Approve for all four orgs"
for org in "${ORG_KEYS[@]}"; do
  as_org "$org" "${LP_PORT[$org]}"
  peer lifecycle chaincode approveformyorg -o localhost:7050 \
    --ordererTLSHostnameOverride orderer.example.com --tls --cafile "$ORDERER_CA" \
    --channelID "$CHANNEL" --name "$CC_NAME" --version "$CC_VERSION" \
    --package-id "$PACKAGE_ID" --sequence "$CC_SEQUENCE" \
    --signature-policy "$CC_POLICY" \
    --collections-config "$GEN/collections.json"
  echo "approved by ${MSP[$org]}"
done

step "Commit the chaincode definition"
as_org nbfc "${LP_PORT[nbfc]}"
peer lifecycle chaincode commit -o localhost:7050 \
  --ordererTLSHostnameOverride orderer.example.com --tls --cafile "$ORDERER_CA" \
  --channelID "$CHANNEL" --name "$CC_NAME" --version "$CC_VERSION" --sequence "$CC_SEQUENCE" \
  --signature-policy "$CC_POLICY" --collections-config "$GEN/collections.json" \
  --peerAddresses "localhost:${LP_PORT[nbfc]}" --tlsRootCertFiles "$GEN/organizations/peerOrganizations/nbfc.example.com/tlsca/tlsca.nbfc.example.com-cert.pem" \
  --peerAddresses "localhost:${LP_PORT[bank]}" --tlsRootCertFiles "$GEN/organizations/peerOrganizations/bank.example.com/tlsca/tlsca.bank.example.com-cert.pem" \
  --peerAddresses "localhost:${LP_PORT[escrow]}" --tlsRootCertFiles "$GEN/organizations/peerOrganizations/escrow.example.com/tlsca/tlsca.escrow.example.com-cert.pem"

peer lifecycle chaincode querycommitted --channelID "$CHANNEL" --name "$CC_NAME"

echo
echo "HISSA four-org network is up: NbfcMSP, BankMSP, EscrowMSP, RbiMSP on $CHANNEL"
