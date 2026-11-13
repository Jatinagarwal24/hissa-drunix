#!/usr/bin/env bash
# HISSA end-to-end demo flow against the DRUNIX test network.
#
# Role mapping on the 2-org test network (the RBI Directions allow the
# partner bank to run the escrow account):
#   Org1MSP = NBFC, originating RE
#   Org2MSP = partner bank, also escrow bank and TLE buyer
#
# Flow: register CLA -> disburse Rs 5,00,000 at 80:20 -> EMI arrives and
# settles T+0 -> DPD slips, SMA-1 binds both books -> NBFC sells half its
# stake with consent -> next EMI splits across the new holders -> loan goes
# NPA -> DLG invoked within its cap.
set -euo pipefail

DRUNIX_HOME="${DRUNIX_HOME:-$HOME/drunix}"
TESTNET="$DRUNIX_HOME/drunix-network/test-network"
CHANNEL="${CHANNEL:-hissachannel}"
CC="hissa"

cd "$TESTNET"
export PATH="$DRUNIX_HOME/build/bin:$PATH"
export FABRIC_CFG_PATH="$TESTNET/../config"
export CORE_PEER_TLS_ENABLED=true

ORDERER_CA="$TESTNET/organizations/ordererOrganizations/example.com/tlsca/tlsca.example.com-cert.pem"
ORG1_CA="$TESTNET/organizations/peerOrganizations/org1.example.com/tlsca/tlsca.org1.example.com-cert.pem"
ORG2_CA="$TESTNET/organizations/peerOrganizations/org2.example.com/tlsca/tlsca.org2.example.com-cert.pem"

as_nbfc() {
  export CORE_PEER_LOCALMSPID=Org1MSP
  export CORE_PEER_TLS_ROOTCERT_FILE="$ORG1_CA"
  export CORE_PEER_MSPCONFIGPATH="$TESTNET/organizations/peerOrganizations/org1.example.com/users/Admin@org1.example.com/msp"
  export CORE_PEER_ADDRESS=localhost:7051
}

as_bank() {
  export CORE_PEER_LOCALMSPID=Org2MSP
  export CORE_PEER_TLS_ROOTCERT_FILE="$ORG2_CA"
  export CORE_PEER_MSPCONFIGPATH="$TESTNET/organizations/peerOrganizations/org2.example.com/users/Admin@org2.example.com/msp"
  export CORE_PEER_ADDRESS=localhost:9051
}

invoke() {
  local payload="$1"; shift
  peer chaincode invoke -o localhost:7050 \
    --ordererTLSHostnameOverride orderer.example.com \
    --tls --cafile "$ORDERER_CA" \
    -C "$CHANNEL" -n "$CC" \
    --peerAddresses localhost:7051 --tlsRootCertFiles "$ORG1_CA" \
    --peerAddresses localhost:9051 --tlsRootCertFiles "$ORG2_CA" \
    --waitForEvent \
    -c "$payload" "$@" 2>&1 | grep -o 'Chaincode invoke successful.*' || true
}

query() {
  peer chaincode query -C "$CHANNEL" -n "$CC" -c "$1"
}

step() { echo; echo "==== $1 ===="; }

step "1. NBFC registers the co-lending agreement (private terms via transient)"
as_nbfc
TERMS_B64=$(echo -n '{"originatorYield":"19.5%","partnerYield":"16.2%","notes":"demo CLA, terms private to the pair"}' | base64 -w0)
invoke '{"function":"cla:RegisterCLA","Args":["CLA-001","Org1MSP","Org2MSP","Org2MSP","2000","1800","1000","500","ESC-ACC-42"]}' \
  --transient "{\"terms\":\"$TERMS_B64\"}"
query '{"function":"cla:GetCLA","Args":["CLA-001"]}'

step "2. NBFC disburses a Rs 5,00,000 loan; units minted 80:20 at origination"
invoke '{"function":"token:Disburse","Args":["LOAN-H1","CLA-001","50000000","1270000","2026-12-01"]}'
query '{"function":"token:Holders","Args":["LOAN-H1"]}'

step "3. EMI 1 arrives by NACH into escrow and settles T+0 through the waterfall"
as_bank
invoke '{"function":"escrow:CreditCollection","Args":["LOAN-H1","UTR-001","1270000","NACH"]}'
invoke '{"function":"settlement:ExecuteSettlement","Args":["LOAN-H1","UTR-001"]}'
query '{"function":"settlement:GetSettlement","Args":["LOAN-H1","UTR-001"]}'

step "4. Bank books DPD 35; SMA-1 becomes effective for BOTH lenders (worst-of)"
invoke '{"function":"classification:ReportDPD","Args":["LOAN-H1","35","2026-12-15"]}'
as_nbfc
invoke '{"function":"classification:ReportDPD","Args":["LOAN-H1","0","2026-12-15"]}'
query '{"function":"classification:GetClassification","Args":["LOAN-H1"]}'

step "5. TLE: NBFC sells 50,000 units (10%) to the bank, with consent, floor enforced"
invoke '{"function":"tle:ProposeTransfer","Args":["TLE-001","LOAN-H1","Org2MSP","50000","4800000"]}'
as_bank
invoke '{"function":"tle:ConsentTransfer","Args":["TLE-001"]}'
invoke '{"function":"tle:AcceptTransfer","Args":["TLE-001"]}'
query '{"function":"token:Holders","Args":["LOAN-H1"]}'

step "5b. Retention floor check: NBFC trying to sell below 10% is REJECTED by code"
as_nbfc
peer chaincode invoke -o localhost:7050 --ordererTLSHostnameOverride orderer.example.com \
  --tls --cafile "$ORDERER_CA" -C "$CHANNEL" -n "$CC" \
  --peerAddresses localhost:7051 --tlsRootCertFiles "$ORG1_CA" \
  --peerAddresses localhost:9051 --tlsRootCertFiles "$ORG2_CA" \
  -c '{"function":"tle:ProposeTransfer","Args":["TLE-BAD","LOAN-H1","Org2MSP","10000","0"]}' 2>&1 \
  | grep -o "retention floor" && echo "(rejected as expected)"

step "6. EMI 2 settles across the NEW ownership split automatically"
as_bank
invoke '{"function":"escrow:CreditCollection","Args":["LOAN-H1","UTR-002","1270000","UPI-AUTOPAY"]}'
invoke '{"function":"settlement:ExecuteSettlement","Args":["LOAN-H1","UTR-002"]}'
query '{"function":"settlement:GetSettlement","Args":["LOAN-H1","UTR-002"]}'

step "7. Loan slips to NPA; bank invokes the DLG inside its 5% cap"
invoke '{"function":"classification:ReportDPD","Args":["LOAN-H1","95","2027-03-15"]}'
as_nbfc
invoke '{"function":"dlg:RegisterDLG","Args":["CLA-001","FD-REF-9"]}'
as_bank
invoke '{"function":"dlg:InvokeDLG","Args":["CLA-001","LOAN-H1","2000000"]}'
query '{"function":"dlg:GetDLG","Args":["CLA-001"]}'

step "8. Private terms: visible to the lenders, absent from the shared channel"
query '{"function":"cla:GetPrivateTerms","Args":["CLA-001"]}'

echo
echo "Demo complete. RBI supervisory SQL runs directly on the YugabyteDB state store."
