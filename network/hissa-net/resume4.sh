#!/usr/bin/env bash
# Resumes a partially brought-up four-org network: restarts any exited peers,
# joins all peers to the channel, and runs the chaincode lifecycle. Safe to
# re-run; every step is idempotent.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
DRUNIX_HOME="${1:-${DRUNIX_HOME:-/mnt/c/Users/Asus/drunix}}"
GEN="$HERE/generated"
CHANNEL="hissachannel"
CC_NAME="hissa"
CC_PATH="$REPO/chaincode/hissa"
CC_VERSION="${CC_VERSION:-1.0}"
CC_SEQUENCE="${CC_SEQUENCE:-1}"
CC_POLICY="AND('NbfcMSP.peer','BankMSP.peer')"

export PATH="$DRUNIX_HOME/build/bin:$PATH"
export FABRIC_CFG_PATH="$DRUNIX_HOME/drunix-network/config"
ORDERER_CA="$GEN/organizations/ordererOrganizations/example.com/tlsca/tlsca.example.com-cert.pem"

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

step "Restart any exited containers"
exited=$(docker ps -aq --filter label=service=drunix --filter status=exited)
if [ -n "$exited" ]; then docker start $exited; sleep 8; fi
docker ps --format '{{.Names}} | {{.Status}}' | sort

step "Join all peers to the channel"
for org in "${ORG_KEYS[@]}"; do
  for port in "${CP_PORT[$org]}" "${LP_PORT[$org]}"; do
    as_org "$org" "$port"
    if peer channel list 2>/dev/null | grep -q "^$CHANNEL\$"; then
      echo "$org :$port already joined"
      continue
    fi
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
if [ ! -f "$GEN/$CC_NAME.tar.gz" ]; then
  cd "$CC_PATH" && GO111MODULE=on go mod vendor && cd "$HERE"
  peer lifecycle chaincode package "$GEN/$CC_NAME.tar.gz" \
    --path "$CC_PATH" --lang golang --label "${CC_NAME}_${CC_VERSION}"
fi

step "Install chaincode on each org's lite peer"
for org in "${ORG_KEYS[@]}"; do
  as_org "$org" "${LP_PORT[$org]}"
  if ! peer lifecycle chaincode queryinstalled 2>/dev/null | grep -q "${CC_NAME}_${CC_VERSION}"; then
    echo "installing on $org (builds in ccenv, takes a minute)..."
    peer lifecycle chaincode install "$GEN/$CC_NAME.tar.gz"
  else
    echo "$org already has ${CC_NAME}_${CC_VERSION}"
  fi
done

as_org nbfc "${LP_PORT[nbfc]}"
PACKAGE_ID=$(peer lifecycle chaincode queryinstalled --output json | jq -r ".installed_chaincodes[] | select(.label==\"${CC_NAME}_${CC_VERSION}\") | .package_id")
echo "package id: $PACKAGE_ID"

step "Approve for all four orgs"
# Lifecycle approvals run against the committing peers: the _lifecycle system
# chaincode lives on every peer, and the CP commits blocks itself, so its
# deliver stream (which approveformyorg waits on) is reliable.
for org in "${ORG_KEYS[@]}"; do
  as_org "$org" "${CP_PORT[$org]}"
  if peer lifecycle chaincode checkcommitreadiness --channelID "$CHANNEL" --name "$CC_NAME" \
      --version "$CC_VERSION" --sequence "$CC_SEQUENCE" --signature-policy "$CC_POLICY" \
      --collections-config "$GEN/collections.json" --output json 2>/dev/null \
      | jq -e ".approvals.${MSP[$org]} == true" >/dev/null; then
    echo "${MSP[$org]} already approved"
    continue
  fi
  peer lifecycle chaincode approveformyorg -o localhost:7050 \
    --ordererTLSHostnameOverride orderer.example.com --tls --cafile "$ORDERER_CA" \
    --channelID "$CHANNEL" --name "$CC_NAME" --version "$CC_VERSION" \
    --package-id "$PACKAGE_ID" --sequence "$CC_SEQUENCE" \
    --signature-policy "$CC_POLICY" \
    --collections-config "$GEN/collections.json"
  echo "approved by ${MSP[$org]}"
done

step "Commit the chaincode definition"
as_org nbfc "${CP_PORT[nbfc]}"
if peer lifecycle chaincode querycommitted --channelID "$CHANNEL" --name "$CC_NAME" 2>/dev/null | grep -q "Version: $CC_VERSION"; then
  echo "already committed"
else
  peer lifecycle chaincode commit -o localhost:7050 \
    --ordererTLSHostnameOverride orderer.example.com --tls --cafile "$ORDERER_CA" \
    --channelID "$CHANNEL" --name "$CC_NAME" --version "$CC_VERSION" --sequence "$CC_SEQUENCE" \
    --signature-policy "$CC_POLICY" --collections-config "$GEN/collections.json" \
    --peerAddresses "localhost:${CP_PORT[nbfc]}" --tlsRootCertFiles "$GEN/organizations/peerOrganizations/nbfc.example.com/tlsca/tlsca.nbfc.example.com-cert.pem" \
    --peerAddresses "localhost:${CP_PORT[bank]}" --tlsRootCertFiles "$GEN/organizations/peerOrganizations/bank.example.com/tlsca/tlsca.bank.example.com-cert.pem" \
    --peerAddresses "localhost:${CP_PORT[escrow]}" --tlsRootCertFiles "$GEN/organizations/peerOrganizations/escrow.example.com/tlsca/tlsca.escrow.example.com-cert.pem"
fi

peer lifecycle chaincode querycommitted --channelID "$CHANNEL" --name "$CC_NAME"
echo
echo "HISSA four-org network ready on $CHANNEL"
