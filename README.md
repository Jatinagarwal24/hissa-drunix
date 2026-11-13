# HISSA

**Tokenised co-lending settlement utility on NPCI DRUNIX.**

Citi x NPCI DRUNIX Hackathon 2026 (Innovation Carnival, challenge CHL-7007). Track: Financial Inclusion.

> Status: working prototype. Idea round cleared 13 Nov 2026. The chaincode, network, gateway and dashboards below run end to end on the DRUNIX test network using the official npcioss images.

## Team

**Prime Minds**, Indian Institute of Technology Gandhinagar

| Member | Role |
| --- | --- |
| Yug Desai | Team lead |
| Anirudh Mittal | Member |
| Jatin Agarwal | Member |
| Harshil Shah | Member |

Pitch deck: [docs/HISSA_Pitch_Deck (1).pdf](docs/HISSA_Pitch_Deck%20%281%29.pdf)

## What it is

In co-lending a bank and an NBFC fund each loan together, typically 80:20. Every EMI has to be split, routed through escrow, and both lenders must carry the same SMA/NPA classification. Today that runs on batch files and spreadsheets, and the RBI Co-Lending Directions 2025 (effective 1 Jan 2026) turn it into a compliance deadline.

HISSA ("hissa" means share) puts each co-lent loan on a DRUNIX network operated by NPCI. The loan is cut into participation units held by the two lenders in their agreed ratio. Collections, splits, classification and transfers settle as shared state that neither lender owns alone and the regulator can read. Think of it as NACH for co-lending.

## What actually runs (prototype)

1. **Seven Go contracts in one chaincode** (`chaincode/hissa`): `cla`, `token`, `escrow`, `settlement`, `classification`, `tle`, `dlg`. The RBI rules are code, not SOPs: the 10 percent retention floor is enforced at origination and on every transfer, classification follows a worst-of rule across lender views, DLG draws are capped at 5 percent of disbursed amount, and every state change needs both lenders' endorsement (`AND('Org1MSP.peer','Org2MSP.peer')`).
2. **Unit tests** covering the full demo flow plus the guard rails: retention floor, duplicate UTR replay, double settlement, partial payment waterfall, access control per MSP.
3. **DRUNIX test network** from the official `npcioss/drunix` images: orderer, a lite peer and committing peer per org, a stateless validation service (VSCC) per org, KeyDB transient store per org, YugabyteDB state store per org. Channel `hissachannel`.
4. **Private data collection** per lender pair. Commercial terms live only on the two lenders' peers; the shared channel carries a salted hash. Both sides are queryable in SQL to prove it.
5. **Node gateway** (`gateway/`) on the Fabric Gateway SDK: REST over all contracts, a simulated UPI AutoPay or NACH collection webhook that credits escrow and settles in the same request, and a server sent events stream of chaincode events.
6. **Role console** (`gateway/public`): one page, four roles. NBFC registers CLAs and disburses, the bank reports DPD and trades exposure, the escrow bank fires collections, and RBI gets a read only portfolio view plus a live SQL console over the YugabyteDB state store.

## Demo flow

Register CLA (private terms via transient) then disburse Rs 5,00,000 at 80:20 (400,000 and 100,000 units). EMI 1 of Rs 12,700 arrives by NACH and settles T+0 through the fees, interest, principal waterfall. The bank books DPD 35 and SMA-1 becomes effective for both books in one block. The NBFC sells 50,000 units to the bank with consent; a sale that would breach the 10 percent floor is rejected by the contract. EMI 2 splits across the new holders automatically. The loan slips to NPA and the bank draws the DLG inside its cap. RBI runs portfolio SQL on committed ledger state.

Run it: `network/demo.sh` executes the whole flow against the live network from the CLI.

## Running the prototype

Prereqs: Docker, Go 1.21 or later, Node 18 or later, jq. On Windows use WSL2 for the network side.

```
# 1. DRUNIX and its binaries (one time)
git clone https://github.com/npci/drunix.git ~/drunix
cd ~/drunix && make peer orderer configtxgen configtxlator osnadmin cryptogen discover

# 2. Four org network (NbfcMSP, BankMSP, EscrowMSP, RbiMSP), channel, chaincode
./network/hissa-net/up4.sh ~/drunix

# 3. End to end flow from the CLI
./network/hissa-net/demo4.sh

# 4. Gateway and dashboards
cd gateway && npm install && npm start
# open http://localhost:8080

# 5. Month start EMI burst across the lite peers and validation services
node gateway/load-test.js 25
```

`network/hissa-net/generate.py` emits the whole network definition (cryptogen inputs, configtx, compose) from one org table, so adding an RE is a one line change. `network/up.sh` and `network/demo.sh` run the same flow on the stock two org DRUNIX test network instead. `gateway/orgs.json` maps roles to MSP identities and peer endpoints; edit paths for your checkout.

## Architecture

| Layer | Choice |
| --- | --- |
| Ledger | DRUNIX (NPCI's Hyperledger Fabric fork), official npcioss images |
| Chaincode | Go, fabric-contract-api-go, seven contracts in one package |
| Endorsement | AND policy across both lender orgs |
| State DB | YugabyteDB per org; regulator and escrow reporting in plain SQL over jsonb state |
| Privacy | Per pair private data collections through the KeyDB transient store |
| Scaling | Lite peers for endorsement, committing peers for validation and commit, stateless VSCC |
| Gateway | Node service on the Fabric Gateway SDK: REST, webhook, SSE events |
| Money | int64 paise everywhere; 1 unit = 1 rupee of principal |

## Why DRUNIX

- **Lite and committing peer separation.** Endorsement scales independently for the month start EMI peak without replicating ledger storage.
- **Stateless validation service.** Absorbs NACH presentation bursts in parallel.
- **YugabyteDB state store.** Values are jsonb, so "all SMA-2 exposures by NBFC" is one SELECT on the observer node. LevelDB cannot query and CouchDB does not aggregate at this scale.
- **KeyDB transient store.** Every loan write carries private data between two lenders; the shared transient store cuts latency on exactly that path.
- **Multi org design.** Mirrors how NPCI runs NACH: neutral operator, members keep their own books.

## The four organisations

`network/hissa-net` runs the production topology: NbfcMSP (originating RE), BankMSP (partner RE), EscrowMSP (escrow bank, which the Directions allow to be a lender too, so it doubles as the TLE buyer in the demo) and RbiMSP (supervisor, reads through its own peer). Every org runs a lite peer, a committing peer and a stateless validation service. The chaincode takes MSP IDs as CLA parameters, so the same contracts also run unchanged on the stock two org test network via `network/up.sh`.

## Repository layout

```
chaincode/hissa/   Go contracts and unit tests
gateway/           Node gateway, REST API, webhook, role console
network/           up/down/demo scripts and the collections config
docs/              Pitch deck
```

## References

- [npci/drunix](https://github.com/npci/drunix) and its [architecture notes](https://github.com/npci/drunix/blob/main/docs/drunix-arch.md)
- [npci/falcon](https://github.com/npci/falcon)
- [RBI Co-Lending Arrangements Directions, 2025](https://www.mondaq.com/india/fund-finance/1679822/rbis-2025-co-lending-regime-balancing-prudence-growth-and-protection)
- [Crisil: NBFC co-lending AUM nearing Rs 1 lakh crore](https://www.crisilratings.com/en/home/newsroom/press-releases/2024/04/nbfc-co-lending-aum-closing-in-on-rs-1-lakh-crore-mark.html)

## License

Apache-2.0
