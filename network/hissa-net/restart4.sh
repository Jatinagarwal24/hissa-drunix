#!/usr/bin/env bash
# Recovers the four-org HISSA network after a laptop sleep or reboot,
# preserving all ledger state. Run this instead of up4.sh when the
# containers already exist but the dashboard says "ledger unreachable".
#
# Start order matters. A peer that cannot resolve its KeyDB transient store
# at boot panics with "failed to initialise key-value db for kv store", so
# the infrastructure (KeyDB, YugabyteDB, orderer) must be answering before
# any peer starts, and committing peers must be up before the lite peers
# that forward commits to them.
set -uo pipefail

KEYDBS=(keydb-nbfc keydb-bank keydb-escrow keydb-rbi)
CPS=(cp.nbfc cp.bank cp.escrow cp.rbi)
VSS=(vs.nbfc vs.bank vs.escrow vs.rbi)
LPS=(lp.nbfc lp.bank lp.escrow lp.rbi)

start_if_stopped() {
  for n in "$@"; do
    if [ "$(docker inspect -f '{{.State.Running}}' "$n" 2>/dev/null)" != "true" ]; then
      docker start "$n" >/dev/null 2>&1
    fi
  done
}

echo "== stage 1: transient stores, state store, orderer =="
start_if_stopped "${KEYDBS[@]}" yugabyte-hissa orderer.example.com

echo "   waiting for KeyDB to answer..."
for k in "${KEYDBS[@]}"; do
  for _ in $(seq 1 30); do
    if docker exec "$k" keydb-cli ping 2>/dev/null | grep -q PONG; then break; fi
    sleep 2
  done
done
echo "   KeyDB ready"

echo "   waiting for YugabyteDB to answer..."
ready=0
for _ in $(seq 1 40); do
  if docker exec yugabyte-hissa bash -c "cd /home/yugabyte && bin/ysqlsh -h yugabyte-hissa -c 'SELECT 1'" >/dev/null 2>&1; then
    ready=1; break
  fi
  sleep 3
done
if [ "$ready" -ne 1 ]; then
  echo "   YugabyteDB did not come up; check 'docker logs yugabyte-hissa'"
  exit 1
fi
echo "   YugabyteDB ready"

echo "== stage 2: committing peers (they own validation and commit) =="
start_if_stopped "${CPS[@]}"
sleep 20

echo "== stage 3: validation services =="
start_if_stopped "${VSS[@]}"
sleep 5

echo "== stage 4: lite peers (endorsement) and chaincode containers =="
start_if_stopped "${LPS[@]}"
dev=$(docker ps -aq --filter name='dev-peer' --filter status=exited)
if [ -n "$dev" ]; then docker start $dev >/dev/null 2>&1; fi
sleep 20

echo "== verifying nothing crashed on boot =="
bad=()
for n in "${CPS[@]}" "${LPS[@]}" "${VSS[@]}"; do
  if [ "$(docker inspect -f '{{.State.Running}}' "$n" 2>/dev/null)" != "true" ]; then bad+=("$n"); fi
done
if [ "${#bad[@]}" -gt 0 ]; then
  echo "   these did not stay up: ${bad[*]}"
  echo "   retrying them once..."
  docker start "${bad[@]}" >/dev/null 2>&1
  sleep 20
fi

echo
echo "== state =="
docker ps --format '{{.Names}} | {{.Status}}' | sort
echo
echo "Now start the gateway FROM ITS OWN DIRECTORY (it reads ./orgs.json):"
echo "  cd gateway && YB_DB=rbi_state npm start"
