# Recovers the four-org HISSA network after a laptop sleep or reboot,
# preserving all ledger state. Pure Windows PowerShell + Docker Desktop;
# does not need WSL (useful when the WSL service itself is unhappy).
#
# Start order matters. A peer that cannot resolve its KeyDB transient store
# at boot panics with "failed to initialise key-value db for kv store", so
# the infrastructure (KeyDB, YugabyteDB, orderer) must be answering before
# any peer starts, and committing peers must be up before lite peers point
# at them.
#
# Usage: powershell -ExecutionPolicy Bypass -File restart4.ps1

$ErrorActionPreference = "Continue"

function Start-IfStopped($names) {
    foreach ($n in $names) {
        $state = docker inspect -f '{{.State.Running}}' $n 2>$null
        if ($state -ne "true") { docker start $n | Out-Null }
    }
}

$keydbs  = @("keydb-nbfc", "keydb-bank", "keydb-escrow", "keydb-rbi")
$cps     = @("cp.nbfc", "cp.bank", "cp.escrow", "cp.rbi")
$lps     = @("lp.nbfc", "lp.bank", "lp.escrow", "lp.rbi")
$vss     = @("vs.nbfc", "vs.bank", "vs.escrow", "vs.rbi")

Write-Host "== stage 1: transient stores, state store, orderer =="
Start-IfStopped ($keydbs + @("yugabyte-hissa", "orderer.example.com"))

Write-Host "   waiting for KeyDB to answer..."
foreach ($k in $keydbs) {
    foreach ($i in 1..30) {
        $r = docker exec $k keydb-cli ping 2>$null
        if ($r -match "PONG") { break }
        Start-Sleep -Seconds 2
    }
}
Write-Host "   KeyDB ready"

Write-Host "   waiting for YugabyteDB to answer..."
$ready = $false
foreach ($i in 1..40) {
    $r = docker exec yugabyte-hissa bash -c "cd /home/yugabyte && bin/ysqlsh -h yugabyte-hissa -c 'SELECT 1'" 2>$null
    if ($r -match "1 row") { $ready = $true; break }
    Start-Sleep -Seconds 3
}
if (-not $ready) { Write-Host "   YugabyteDB did not come up; check 'docker logs yugabyte-hissa'"; exit 1 }
Write-Host "   YugabyteDB ready"

Write-Host "== stage 2: committing peers (they own validation and commit) =="
Start-IfStopped $cps
Start-Sleep -Seconds 20

Write-Host "== stage 3: validation services =="
Start-IfStopped $vss
Start-Sleep -Seconds 5

Write-Host "== stage 4: lite peers (endorsement) and chaincode containers =="
Start-IfStopped $lps
$dev = docker ps -aq --filter "name=dev-peer" --filter status=exited
if ($dev) { docker start $dev | Out-Null }
Start-Sleep -Seconds 20

Write-Host "== verifying nothing crashed on boot =="
$bad = @()
foreach ($n in ($cps + $lps + $vss)) {
    $state = docker inspect -f '{{.State.Running}}' $n 2>$null
    if ($state -ne "true") { $bad += $n }
}
if ($bad.Count -gt 0) {
    Write-Host "   these did not stay up: $($bad -join ', ')"
    Write-Host "   retrying them once..."
    foreach ($n in $bad) { docker start $n | Out-Null }
    Start-Sleep -Seconds 20
}

Write-Host ""
Write-Host "== state =="
docker ps --format "{{.Names}} | {{.Status}}" | Sort-Object
Write-Host ""
Write-Host "Now start the gateway FROM ITS OWN DIRECTORY (it reads ./orgs.json):"
Write-Host "  cd gateway; `$env:YB_DB='rbi_state'; npm start"
