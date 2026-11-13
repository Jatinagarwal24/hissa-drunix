// HISSA gateway: REST API over the seven chaincode contracts, a simulated
// UPI AutoPay / NACH collection webhook, and a server-sent-events stream of
// chaincode events for the dashboards.
//
// Every mutating route requires an acting org (?org= or X-Org header); the
// gateway signs with that org's identity, so chaincode access control is
// exercised for real rather than bypassed.

import express from 'express';
import * as path from 'node:path';
import { fileURLToPath } from 'node:url';
import { initFabric, submit, evaluate, listenEvents, orgKeys, orgMap, closeAll } from './fabric.js';

const here = path.dirname(fileURLToPath(import.meta.url));
const app = express();
app.use(express.json());
app.use(express.static(path.join(here, '..', 'public')));

const PORT = process.env.PORT ?? 8080;

function actingOrg(req) {
  const org = req.query.org ?? req.headers['x-org'];
  if (!org) {
    const err = new Error("specify the acting org with ?org= or the X-Org header");
    err.status = 400;
    throw err;
  }
  return String(org);
}

const wrap = (fn) => (req, res) => {
  fn(req, res).catch((err) => {
    const detail = err.details?.map?.((d) => d.message).join('; ') || err.message;
    res.status(err.status ?? 500).json({ error: detail });
  });
};

// Recent chaincode events, kept for dashboards that connect late.
const recentEvents = [];
const sseClients = new Set();

function broadcast(event) {
  recentEvents.push(event);
  if (recentEvents.length > 200) recentEvents.shift();
  const line = `data: ${JSON.stringify(event)}\n\n`;
  for (const res of sseClients) res.write(line);
}

// ---- meta ----
app.get('/api/orgs', (_req, res) => res.json(orgMap()));
app.get('/api/events/recent', (_req, res) => res.json(recentEvents));
app.get('/api/events', (req, res) => {
  res.set({ 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
  res.flushHeaders();
  res.write(`data: ${JSON.stringify({ name: 'connected', at: new Date().toISOString() })}\n\n`);
  sseClients.add(res);
  req.on('close', () => sseClients.delete(res));
});

// ---- CLA ----
app.post('/api/clas', wrap(async (req, res) => {
  const org = actingOrg(req);
  const b = req.body;
  const transient = b.privateTerms
    ? { terms: Buffer.from(JSON.stringify(b.privateTerms)) }
    : undefined;
  await submit(org, 'cla', 'RegisterCLA', [
    b.claID, b.originatorMSP, b.partnerMSP, b.escrowMSP,
    b.originatorShareBps, b.annualRateBps, b.servicingFeeBps,
    b.dlgCapBps, b.escrowAccountRef,
  ], transient);
  res.status(201).json(await evaluate(org, 'cla', 'GetCLA', [b.claID]));
}));

app.get('/api/clas', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'cla', 'ListCLAs') ?? []);
}));

app.get('/api/clas/:id', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'cla', 'GetCLA', [req.params.id]));
}));

app.get('/api/clas/:id/private-terms', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'cla', 'GetPrivateTerms', [req.params.id]));
}));

// ---- loans / tokens ----
app.post('/api/loans', wrap(async (req, res) => {
  const org = actingOrg(req);
  const b = req.body;
  await submit(org, 'token', 'Disburse', [
    b.loanID, b.claID, b.principalPaise, b.emiPaise, b.firstDueDate,
  ]);
  res.status(201).json(await evaluate(org, 'token', 'GetLoan', [b.loanID]));
}));

app.get('/api/loans', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'token', 'ListLoans') ?? []);
}));

app.get('/api/loans/:id', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'token', 'GetLoan', [req.params.id]));
}));

app.get('/api/loans/:id/holders', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'token', 'Holders', [req.params.id]) ?? []);
}));

// ---- collections webhook (simulated NACH / UPI AutoPay) ----
// A real deployment points the NPCI collection callback here; the demo posts
// the same shape by hand. autoSettle runs the waterfall in the same request
// so one webhook shows collection and T+0 settlement together.
app.post('/api/webhook/collection', wrap(async (req, res) => {
  const b = req.body;
  const escrowOrg = b.escrowOrg ?? process.env.HISSA_ESCROW_ORG ?? 'escrow';
  await submit(escrowOrg, 'escrow', 'CreditCollection', [
    b.loanID, b.utr, b.amountPaise, b.source ?? 'NACH',
  ]);
  let settlement = null;
  if (b.autoSettle !== false) {
    // The settlement is endorsed by BOTH lenders' peers, which can trail the
    // collection's block by a moment during bursts; retry until the credit
    // has propagated to every endorser.
    for (let attempt = 1; ; attempt++) {
      try {
        settlement = await submit(escrowOrg, 'settlement', 'ExecuteSettlement', [b.loanID, b.utr]);
        break;
      } catch (err) {
        const msg = err.details?.map?.((d) => d.message).join('; ') || err.message || '';
        if (attempt < 8 && /no collection|MVCC_READ_CONFLICT|mismatch/i.test(msg)) {
          await new Promise((r) => setTimeout(r, 400 * attempt));
          continue;
        }
        throw err;
      }
    }
  }
  res.status(201).json({ credited: true, settlement });
}));

app.get('/api/loans/:id/escrow', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'escrow', 'GetEscrow', [req.params.id]));
}));

app.get('/api/loans/:id/collections', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'escrow', 'ListCollections', [req.params.id]) ?? []);
}));

// ---- settlement ----
app.post('/api/loans/:id/settle', wrap(async (req, res) => {
  const org = actingOrg(req);
  res.json(await submit(org, 'settlement', 'ExecuteSettlement', [req.params.id, req.body.utr]));
}));

app.get('/api/loans/:id/settlements/:utr', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'settlement', 'GetSettlement', [req.params.id, req.params.utr]));
}));

app.get('/api/rtgs/:date/:msp', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'settlement', 'GetRTGSNet', [req.params.date, req.params.msp]));
}));

// ---- classification ----
app.post('/api/loans/:id/dpd', wrap(async (req, res) => {
  const org = actingOrg(req);
  res.json(await submit(org, 'classification', 'ReportDPD', [
    req.params.id, req.body.dpd, req.body.asOfDate,
  ]));
}));

app.get('/api/loans/:id/classification', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'classification', 'GetClassification', [req.params.id]));
}));

// ---- TLE ----
app.post('/api/transfers', wrap(async (req, res) => {
  const org = actingOrg(req);
  const b = req.body;
  await submit(org, 'tle', 'ProposeTransfer', [
    b.transferID, b.loanID, b.buyerMSP, b.units, b.pricePaise ?? 0,
  ]);
  res.status(201).json(await evaluate(org, 'tle', 'GetTransfer', [b.transferID]));
}));

app.post('/api/transfers/:id/consent', wrap(async (req, res) => {
  const org = actingOrg(req);
  await submit(org, 'tle', 'ConsentTransfer', [req.params.id]);
  res.json(await evaluate(org, 'tle', 'GetTransfer', [req.params.id]));
}));

app.post('/api/transfers/:id/accept', wrap(async (req, res) => {
  const org = actingOrg(req);
  await submit(org, 'tle', 'AcceptTransfer', [req.params.id]);
  res.json(await evaluate(org, 'tle', 'GetTransfer', [req.params.id]));
}));

app.post('/api/transfers/:id/reject', wrap(async (req, res) => {
  const org = actingOrg(req);
  await submit(org, 'tle', 'RejectTransfer', [req.params.id]);
  res.json(await evaluate(org, 'tle', 'GetTransfer', [req.params.id]));
}));

app.get('/api/transfers/:id', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'tle', 'GetTransfer', [req.params.id]));
}));

// ---- DLG ----
app.post('/api/dlg/:claID', wrap(async (req, res) => {
  const org = actingOrg(req);
  await submit(org, 'dlg', 'RegisterDLG', [req.params.claID, req.body.collateralRef ?? '']);
  res.status(201).json(await evaluate(org, 'dlg', 'GetDLG', [req.params.claID]));
}));

app.post('/api/dlg/:claID/invoke', wrap(async (req, res) => {
  const org = actingOrg(req);
  res.json(await submit(org, 'dlg', 'InvokeDLG', [
    req.params.claID, req.body.loanID, req.body.amountPaise,
  ]));
}));

app.get('/api/dlg/:claID', wrap(async (req, res) => {
  res.json(await evaluate(actingOrg(req), 'dlg', 'GetDLG', [req.params.claID]));
}));

// ---- RBI supervisory SQL (YugabyteDB state store) ----
app.post('/api/rbi/sql', wrap(async (req, res) => {
  const { runSupervisoryQuery } = await import('./sql.js');
  res.json(await runSupervisoryQuery(req.body.sql ?? ''));
}));

app.get('/api/rbi/tables', wrap(async (_req, res) => {
  const { listStateTables } = await import('./sql.js');
  res.json(await listStateTables());
}));

// ---- startup ----
const abort = new AbortController();

initFabric()
  .then((orgs) => {
    console.log(`[fabric] orgs ready: ${orgs.join(', ')}`);
    listenEvents(broadcast, abort.signal).catch((err) =>
      console.error('[fabric] event stream failed:', err.message));
    app.listen(PORT, () => console.log(`[hissa] gateway listening on :${PORT}`));
  })
  .catch((err) => {
    console.error('failed to initialise Fabric connections:', err);
    process.exit(1);
  });

process.on('SIGINT', () => { abort.abort(); closeAll(); process.exit(0); });
process.on('SIGTERM', () => { abort.abort(); closeAll(); process.exit(0); });
