// Month-start EMI burst simulation.
//
// Disburses a pool of loans under one CLA, then fires every EMI collection
// concurrently through the gateway webhook. Every transaction is endorsed by
// BOTH lenders' lite peers (the AND policy), validated by the stateless VSCC
// services and committed by the committing peers — so the numbers printed at
// the end are honest end-to-end figures for the DRUNIX scaling story.
//
// Usage: node load-test.js [loans] [gatewayUrl]
//   e.g. node load-test.js 25 http://localhost:8080

const LOANS = Number(process.argv[2] ?? 25);
const BASE = process.argv[3] ?? 'http://localhost:8080';
const CLA = 'CLA-LOAD';
const PRINCIPAL_PAISE = 50_000_000; // Rs 5,00,000
const EMI_PAISE = 1_270_000;        // Rs 12,700

async function api(path, org, body) {
  const res = await fetch(`${BASE}${path}?org=${org}`, {
    method: body ? 'POST' : 'GET',
    headers: { 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new Error(`${path}: ${data?.error ?? res.statusText}`);
  return data;
}

function quantile(sorted, q) {
  const idx = Math.min(sorted.length - 1, Math.floor(q * sorted.length));
  return sorted[idx];
}

async function main() {
  const orgs = await api('/api/orgs', 'rbi');
  console.log(`gateway orgs: ${JSON.stringify(orgs)}`);
  const run = Date.now().toString(36);

  // One CLA for the pool (idempotent across reruns via unique id suffix).
  const claID = `${CLA}-${run}`;
  await api('/api/clas', 'nbfc', {
    claID, originatorMSP: orgs.nbfc, partnerMSP: orgs.bank, escrowMSP: orgs.escrow,
    originatorShareBps: 2000, annualRateBps: 1800, servicingFeeBps: 1000,
    dlgCapBps: 500, escrowAccountRef: 'ESC-LOAD',
    privateTerms: { notes: 'load test CLA' },
  });
  console.log(`CLA ${claID} registered`);

  console.log(`disbursing ${LOANS} loans of Rs 5,00,000...`);
  const t0 = Date.now();
  const loanIDs = [];
  // Disbursals run sequentially: every Disburse updates the CLA's cumulative
  // disbursed counter (it feeds the DLG cap), so parallel mints of the same
  // CLA would only trade commits for MVCC retries. The EMI burst below is the
  // hot path and touches disjoint keys, so it runs fully concurrent.
  for (let j = 0; j < LOANS; j++) {
    const loanID = `LOAN-LOAD-${run}-${j}`;
    loanIDs.push(loanID);
    // Cross-org commit propagation is asynchronous: the partner's endorsing
    // peer can briefly trail by a block, which surfaces as an MVCC conflict
    // or an endorsement mismatch. A short backoff and retry absorbs it.
    for (let attempt = 1; ; attempt++) {
      try {
        await api('/api/loans', 'nbfc', {
          loanID, claID, principalPaise: PRINCIPAL_PAISE,
          emiPaise: EMI_PAISE, firstDueDate: '2026-12-01',
        });
        break;
      } catch (err) {
        if (attempt >= 5) throw err;
        await new Promise(r => setTimeout(r, 400 * attempt));
      }
    }
    process.stdout.write(`  ${loanIDs.length}/${LOANS}\r`);
  }
  const disburseMs = Date.now() - t0;
  console.log(`\ndisbursed ${LOANS} loans in ${(disburseMs / 1000).toFixed(1)}s (${(LOANS / (disburseMs / 1000)).toFixed(1)} tx/s)`);

  console.log(`firing ${LOANS} EMI collections CONCURRENTLY (credit + waterfall settle each)...`);
  const t1 = Date.now();
  const latencies = [];
  const results = await Promise.allSettled(loanIDs.map(async (loanID, i) => {
    const s = Date.now();
    await api('/api/webhook/collection', 'escrow', {
      loanID, utr: `UTR-${run}-${i}`, amountPaise: EMI_PAISE, source: i % 2 ? 'NACH' : 'UPI-AUTOPAY',
    });
    latencies.push(Date.now() - s);
  }));
  const burstMs = Date.now() - t1;

  const ok = results.filter(r => r.status === 'fulfilled').length;
  const failed = results.length - ok;
  for (const r of results.filter(r => r.status === 'rejected').slice(0, 3)) {
    console.error('sample failure:', r.reason?.message ?? r.reason);
  }
  latencies.sort((a, b) => a - b);
  const committedTx = ok * 2; // each webhook = one credit tx + one settle tx

  console.log('');
  console.log('==== EMI burst results ====');
  console.log(`collections settled : ${ok}/${LOANS}${failed ? ` (${failed} failed)` : ''}`);
  console.log(`wall clock          : ${(burstMs / 1000).toFixed(1)}s for ${committedTx} committed transactions`);
  console.log(`throughput          : ${(committedTx / (burstMs / 1000)).toFixed(1)} tx/s end to end`);
  console.log(`latency per webhook : p50 ${quantile(latencies, 0.5)}ms | p90 ${quantile(latencies, 0.9)}ms | max ${latencies.at(-1)}ms`);
  console.log('');
  console.log('every transaction: endorsed by both lenders\' lite peers (AND policy),');
  console.log('validated by the stateless VSCC services, committed by the committing peers,');
  console.log('private data via KeyDB, state readable in SQL on YugabyteDB.');
}

main().catch((err) => { console.error(err.message); process.exit(1); });
