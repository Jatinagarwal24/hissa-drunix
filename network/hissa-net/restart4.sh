#!/usr/bin/env bash
# Recovers the four-org network after a laptop sleep or Docker restart,
# WITHOUT losing any ledger state. Run this instead of up4.sh when the
# containers already exist but the dashboard says "ledger unreachable".
set -uo pipefail

echo "== starting any stopped network containers =="
docker start $(docker ps -aq --filter label=service=drunix --filter status=exited) 2>/dev/null
docker start $(docker ps -aq --filter name='dev-peer*' --filter status=exited) 2>/dev/null

echo "== waiting for YugabyteDB to answer =="
for i in $(seq 1 40); do
  if docker exec yugabyte-hissa bash -c "cd /home/yugabyte && bin/ysqlsh -h yugabyte-hissa -c 'SELECT 1'" >/dev/null 2>&1; then
    echo "YugabyteDB ready"
    break
  fi
  sleep 3
done

echo "== restarting peers so they rebuild their DB connection pools =="
docker restart lp.nbfc lp.bank lp.escrow lp.rbi cp.nbfc cp.bank cp.escrow cp.rbi >/dev/null
sleep 12

echo "== state =="
docker ps --format '{{.Names}} | {{.Status}}' | sort
echo
echo "Recovered. Restart the gateway (cd gateway && npm start) if it was down."
