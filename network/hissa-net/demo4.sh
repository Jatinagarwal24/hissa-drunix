#!/usr/bin/env bash
# HISSA end-to-end demo on the four-org network.
#
#   NbfcMSP   originating RE (20%)
#   BankMSP   partner RE (80%), later sells 30% of the loan
#   EscrowMSP escrow bank, also the RE buying that 30%
#   RbiMSP    supervisor, reads through its own peer
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
GEN="$HERE/generated"
DRUNIX_HOME="${DRUNIX_HOME:-/mnt/c/Users/Asus/drunix}"
CHANNEL="hissachannel"
CC="hissa"

export PATH="$DRUNIX_HOME/build/bin:$PATH"
export FABRIC_CFG_PATH="$DRUNIX_HOME/drunix-network/config"
export CORE_PEER_TLS_ENABLED=true

ORDERER_CA="$GEN/organizations/ordererOrganizations/example.com/tlsca/tlsca.example.com-cert.pem"
NBFC_CA="$GEN/organizations/peerOrganizations/nbfc.example.com/tlsca/tlsca.nbfc.example.com-cert.pem"
BANK_CA="$GEN/organizations/peerOrganizations/bank.example.com/tlsca/tlsca.bank.example.com-cert.pem"

as() {
  local org="$1" msp="$2" port="$3"
  export CORE_PEER_LOCALMSPID="$msp"
  export CORE_PEER_TLS_ROOTCERT_FILE="$GEN/organizations/peerOrganizations/$org.example.com/tlsca/tlsca.$org.example.com-cert.pem"
  export CORE_PEER_MSPCONFIGPATH="$GEN/organizations/peerOrganizations/$org.example.com/users/Admin@$org.example.com/msp"
  export CORE_PEER_ADDRESS="localhost:$port"
}
as_nbfc()   { as nbfc   NbfcMSP   7051;  }
as_bank()   { as bank   BankMSP   9051;  }
as_escrow() { as escrow EscrowMSP 11051; }
as_rbi()    { as rbi    RbiMSP    12051; }

invoke() {
  local payload="$1"; shift
  peer chaincode invoke -o localhost:7050 \
    --ordererTLSHostnameOverride orderer.example.com \
    --tls --cafile "$ORDERER_CA" \
    -C "$CHANNEL" -n "$CC" \
    --peerAddresses localhost:7051 --tlsRootCertFiles "$NBFC_CA" \
    --peerAddresses localhost:9051 --tlsRootCertFiles "$BANK_CA" \
    --waitForEvent \
    -c "$payload" "$@" 2>&1 | grep -o 'Chaincode invoke successful.*' || true
}

query() { peer chaincode query -C "$CHANNEL" -n "$CC" -c "$1"; }
step() { echo; echo "==== $1 ===="; }

step "1. NBFC registers the CLA; escrow bank is its own org now"
as_nbfc
TERMS_B64=$(echo -n '{"originatorYield":"19.5%","partnerYield":"16.2%","notes":"terms private to the lender pair"}' | base64 -w0)
invoke '{"function":"cla:RegisterCLA","Args":["CLA-001","NbfcMSP","BankMSP","EscrowMSP","2000","1800","1000","500","ESC-ACC-42"]}' \
  --transient "{\"terms\":\"$TERMS_B64\"}"

step "2. Disburse Rs 5,00,000 at 80:20"
invoke '{"function":"token:Disburse","Args":["LOAN-H1","CLA-001","50000000","1270000","2026-12-01"]}'
query '{"function":"token:Holders","Args":["LOAN-H1"]}'

step "3. EMI 1 arrives; only the ESCROW org can credit collections"
as_escrow
invoke '{"function":"escrow:CreditCollection","Args":["LOAN-H1","UTR-001","1270000","NACH"]}'
invoke '{"function":"settlement:ExecuteSettlement","Args":["LOAN-H1","UTR-001"]}'
query '{"function":"settlement:GetSettlement","Args":["LOAN-H1","UTR-001"]}'

step "3b. Access control: the BANK trying to credit escrow is REJECTED"
as_bank
peer chaincode invoke -o localhost:7050 --ordererTLSHostnameOverride orderer.example.com \
  --tls --cafile "$ORDERER_CA" -C "$CHANNEL" -n "$CC" \
  --peerAddresses localhost:7051 --tlsRootCertFiles "$NBFC_CA" \
  --peerAddresses localhost:9051 --tlsRootCertFiles "$BANK_CA" \
  -c '{"function":"escrow:CreditCollection","Args":["LOAN-H1","UTR-BAD","100","NACH"]}' 2>&1 \
  | grep -o "not authorised for this transaction" && echo "(rejected as expected)"

step "4. Bank books DPD 35; worst-of binds both lenders"
invoke '{"function":"classification:ReportDPD","Args":["LOAN-H1","35","2026-12-15"]}'
as_nbfc
invoke '{"function":"classification:ReportDPD","Args":["LOAN-H1","0","2026-12-15"]}'
query '{"function":"classification:GetClassification","Args":["LOAN-H1"]}'

step "5. TLE: bank sells 30% (150,000 units) to the escrow bank's lending arm"
as_bank
invoke '{"function":"tle:ProposeTransfer","Args":["TLE-001","LOAN-H1","EscrowMSP","150000","14500000"]}'
as_nbfc
invoke '{"function":"tle:ConsentTransfer","Args":["TLE-001"]}'
as_escrow
invoke '{"function":"tle:AcceptTransfer","Args":["TLE-001"]}'
query '{"function":"token:Holders","Args":["LOAN-H1"]}'

step "6. EMI 2 now splits THREE ways, pro rata, automatically"
invoke '{"function":"escrow:CreditCollection","Args":["LOAN-H1","UTR-002","1270000","UPI-AUTOPAY"]}'
invoke '{"function":"settlement:ExecuteSettlement","Args":["LOAN-H1","UTR-002"]}'
query '{"function":"settlement:GetSettlement","Args":["LOAN-H1","UTR-002"]}'

step "7. NPA and DLG inside the 5% cap"
as_bank
invoke '{"function":"classification:ReportDPD","Args":["LOAN-H1","95","2027-03-15"]}'
as_nbfc
invoke '{"function":"dlg:RegisterDLG","Args":["CLA-001","FD-REF-9"]}'
as_bank
invoke '{"function":"dlg:InvokeDLG","Args":["CLA-001","LOAN-H1","2000000"]}'

step "8. RBI reads the whole book through ITS OWN peer"
as_rbi
query '{"function":"token:ListLoans","Args":[]}'
query '{"function":"classification:GetClassification","Args":["LOAN-H1"]}'

step "8b. Privacy: RBI asking for the lenders' private terms is refused"
peer chaincode query -C "$CHANNEL" -n "$CC" \
  -c '{"function":"cla:GetPrivateTerms","Args":["CLA-001"]}' 2>&1 \
  | grep -o "not authorised for this transaction" && echo "(refused as expected; RBI sees the hash, not the terms)"

echo
echo "Four-org demo complete."
