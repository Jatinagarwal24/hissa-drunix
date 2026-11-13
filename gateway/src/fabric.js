// Fabric Gateway SDK connection layer. One gateway connection per
// organisation, built from orgs.json, so every API call is signed by the
// org actually performing it: the escrow bank credits collections, the
// NBFC disburses, RBI only reads.

import * as grpc from '@grpc/grpc-js';
import { connect, hash, signers } from '@hyperledger/fabric-gateway';
import * as crypto from 'node:crypto';
import { promises as fs } from 'node:fs';
import * as path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const configPath = process.env.HISSA_ORGS_CONFIG ?? path.join(here, '..', 'orgs.json');

const CHANNEL = process.env.HISSA_CHANNEL ?? 'hissachannel';
const CHAINCODE = process.env.HISSA_CHAINCODE ?? 'hissa';

const connections = new Map(); // orgKey -> { gateway, network, client }

async function firstFile(dir) {
  const files = await fs.readdir(dir);
  if (files.length === 0) throw new Error(`no files in ${dir}`);
  return path.join(dir, files[0]);
}

async function connectOrg(orgKey, cfg) {
  const tlsRootCert = await fs.readFile(cfg.tlsCertPath);
  const client = new grpc.Client(cfg.peerEndpoint, grpc.credentials.createSsl(tlsRootCert), {
    'grpc.ssl_target_name_override': cfg.peerHostAlias,
  });

  const certPath = cfg.certPath.endsWith('.pem') ? cfg.certPath : await firstFile(cfg.certPath);
  const keyPath = cfg.keyPath.endsWith('.pem') || cfg.keyPath.endsWith('_sk') ? cfg.keyPath : await firstFile(cfg.keyPath);
  const credentials = await fs.readFile(certPath);
  const privateKeyPem = await fs.readFile(keyPath);
  const privateKey = crypto.createPrivateKey(privateKeyPem);

  const gateway = connect({
    client,
    identity: { mspId: cfg.mspId, credentials },
    signer: signers.newPrivateKeySigner(privateKey),
    hash: hash.sha256,
    evaluateOptions: () => ({ deadline: Date.now() + 5000 }),
    endorseOptions: () => ({ deadline: Date.now() + 15000 }),
    submitOptions: () => ({ deadline: Date.now() + 10000 }),
    commitStatusOptions: () => ({ deadline: Date.now() + 60000 }),
  });

  const network = gateway.getNetwork(CHANNEL);
  connections.set(orgKey, { gateway, network, client, mspId: cfg.mspId });
  console.log(`[fabric] connected as ${orgKey} (${cfg.mspId}) via ${cfg.peerEndpoint}`);
}

export async function initFabric() {
  const raw = await fs.readFile(configPath, 'utf8');
  const orgs = JSON.parse(raw);
  for (const [orgKey, cfg] of Object.entries(orgs)) {
    await connectOrg(orgKey, cfg);
    if (cfg.eventPeerEndpoint) {
      await connectOrg(`${orgKey}#events`, {
        ...cfg,
        peerEndpoint: cfg.eventPeerEndpoint,
        peerHostAlias: cfg.eventPeerHostAlias ?? cfg.peerHostAlias,
      });
    }
  }
  return [...connections.keys()].filter((k) => !k.includes('#'));
}

export function orgKeys() {
  return [...connections.keys()];
}

// orgMap returns {orgKey: mspId} for every configured org.
export function orgMap() {
  const map = {};
  for (const [key, conn] of connections) {
    if (!key.includes('#')) map[key] = conn.mspId;
  }
  return map;
}

export function mspOf(orgKey) {
  return getConn(orgKey).mspId;
}

function getConn(orgKey) {
  const conn = connections.get(orgKey);
  if (!conn) throw new Error(`unknown org '${orgKey}'; configured orgs: ${[...connections.keys()].join(', ')}`);
  return conn;
}

function contractFor(orgKey, contractName) {
  return getConn(orgKey).network.getContract(CHAINCODE, contractName);
}

const dec = new TextDecoder();

// submit sends a transaction for ordering as the given org.
export async function submit(orgKey, contractName, fn, args = [], transientData) {
  const contract = contractFor(orgKey, contractName);
  const result = await contract.submit(fn, {
    arguments: args.map(String),
    transientData,
  });
  const text = dec.decode(result);
  return text ? JSON.parse(text) : null;
}

// evaluate runs a read-only query as the given org.
export async function evaluate(orgKey, contractName, fn, args = []) {
  const contract = contractFor(orgKey, contractName);
  const result = await contract.evaluateTransaction(fn, ...args.map(String));
  const text = dec.decode(result);
  return text ? JSON.parse(text) : null;
}

// listenEvents streams chaincode events to the callback until aborted.
// Events come from a committing peer: in DRUNIX the lite peer endorses but
// does not commit blocks, so the block event stream lives on the CP. An org
// config may carry eventPeerEndpoint/eventPeerHostAlias pointing there; the
// listener prefers the first org that has one.
export async function listenEvents(onEvent, signal) {
  let eventsOrg = [...connections.keys()].find((k) => k.endsWith('#events'));
  if (!eventsOrg) [eventsOrg] = connections.keys();
  const { network } = getConn(eventsOrg);
  const events = await network.getChaincodeEvents(CHAINCODE, { signal });
  try {
    for await (const event of events) {
      let payload = null;
      try {
        payload = JSON.parse(dec.decode(event.payload));
      } catch {
        payload = dec.decode(event.payload);
      }
      onEvent({
        name: event.eventName,
        txId: event.transactionId,
        block: event.blockNumber.toString(),
        payload,
        at: new Date().toISOString(),
      });
    }
  } catch (err) {
    if (!signal?.aborted) throw err;
  } finally {
    events.close();
  }
}

export function closeAll() {
  for (const { gateway, client } of connections.values()) {
    gateway.close();
    client.close();
  }
  connections.clear();
}
