import { beforeAll, describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import addFormats from 'ajv-formats';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';


const repoRoot = path.resolve(process.cwd());
const schemasDir = path.join(repoRoot, 'schemas');

const schemaFiles = [
  'ask-plan-grant.v1.json',
  'mcp-admitted-row.v1.json',
  'event.v1.json',
  'event.v2.json',
  'engagement.v1.json',
  'envelope.v1.json',
  'fence.v1.json',
  'fence-request.v1.json',
  'lease.v1.json'
];
const schemas = schemaFiles.map((file) => JSON.parse(fs.readFileSync(path.join(schemasDir, file), 'utf8')));

function makeAjv() {
  const ajv = new Ajv2020({ allErrors: true, strictTypes: false });
  addFormats(ajv);
  for (const schema of schemas) ajv.addSchema(schema);
  return ajv;
}

let validate;
let happyDir;
let refusalDir;
let mintDir;
let promoteDir;
let leaseDir;

function readJSON(p) {
  return JSON.parse(fs.readFileSync(p, 'utf8'));
}

function readJSONL(p) {
  if (!fs.existsSync(p)) return [];
  return fs.readFileSync(p, 'utf8').trim().split(/\r?\n/).filter(Boolean).map((l) => JSON.parse(l));
}

function findOne(dir, matcher) {
  const entries = fs.readdirSync(dir).filter(matcher);
  if (entries.length !== 1) {
    throw new Error(`expected exactly one match in ${dir}, found ${entries.length}: ${entries.join(', ')}`);
  }
  return path.join(dir, entries[0]);
}

function assertValid(schemaId, value, label) {
  const validator = validate[schemaId];
  const ok = validator(value);
  expect(ok ? null : { label, schemaId, errors: validator.errors, value }).toBeNull();
}

beforeAll(() => {
  const ajv = makeAjv();
  validate = Object.fromEntries(schemas.map((schema) => [schema.$id, ajv.compile(schema)]));

  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'pr-conformance-'));
  happyDir = path.join(tmp, 'happy');
  refusalDir = path.join(tmp, 'refusal');
  mintDir = path.join(tmp, 'mint');
  promoteDir = path.join(tmp, 'promote');
  fs.mkdirSync(happyDir, { recursive: true });
  fs.mkdirSync(refusalDir, { recursive: true });
  fs.mkdirSync(mintDir, { recursive: true });
  fs.mkdirSync(promoteDir, { recursive: true });

  const result = spawnSync(
    'go',
    ['test', './internal/peer/engage/...', '-run', 'TestDumpArtifactsForConformance', '-v'],
    {
      cwd: repoRoot,
      encoding: 'utf8',
      timeout: 60000,
      env: {
        ...process.env,
        PEER_CONFORMANCE_DUMP: '1',
        PEER_CONFORMANCE_HAPPY_DIR: happyDir,
        PEER_CONFORMANCE_REFUSAL_DIR: refusalDir,
        PEER_CONFORMANCE_MINT_DIR: mintDir,
        PEER_CONFORMANCE_PROMOTE_DIR: promoteDir
      }
    }
  );
  if (result.status !== 0) {
    throw new Error(`go test dump failed (status ${result.status}):\nstdout:\n${result.stdout}\nstderr:\n${result.stderr}`);
  }

  leaseDir = path.join(tmp, 'lease');
  fs.mkdirSync(leaseDir, { recursive: true });
  const leaseResult = spawnSync(
    'go',
    ['test', './internal/peer/supervisor/...', '-run', 'TestDumpLeaseForConformance', '-v'],
    {
      cwd: repoRoot,
      encoding: 'utf8',
      timeout: 60000,
      env: {
        ...process.env,
        PEER_SUPERVISOR_CONFORMANCE_DUMP: '1',
        PEER_SUPERVISOR_CONFORMANCE_DIR: leaseDir
      }
    }
  );
  if (leaseResult.status !== 0) {
    throw new Error(`go test lease dump failed (status ${leaseResult.status}):\nstdout:\n${leaseResult.stdout}\nstderr:\n${leaseResult.stderr}`);
  }
}, 60000);

describe('runtime artifacts from the real Ask() transaction satisfy the contract schemas', () => {
  test('happy path: registry row satisfies engagement.v1.json', () => {
    const registryDir = path.join(happyDir, 'registry');
    const rowPath = findOne(registryDir, (f) => f.endsWith('.json'));
    const row = readJSON(rowPath);
    expect(row.state).toBe('idle');
    assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'happy-path registry row');
  });

  test('happy path: envelope satisfies envelope.v1.json', () => {
    const engagementID = path.basename(findOne(path.join(happyDir, 'registry'), (f) => f.endsWith('.json')), '.json');
    const envPath = path.join(happyDir, 'envelopes', engagementID, '1.json');
    const env = readJSON(envPath);
    expect(env.status).toBe('success');
    assertValid('https://peerrobots/schemas/envelope.v1.json', env, 'happy-path envelope');
  });

  test('happy path: engagement_started ... engagement_captured, all satisfy event.v2.json', () => {
    const events = readJSONL(path.join(happyDir, 'events', 'events.jsonl'));
    // The supervisor lease bracket is wired into the launch
    // path, so a run may emit lease_renewed between the terminal pair. The
    // count is NOT fixed: it depends on how many renewal ticks fire, which is a
    // function of wall-clock duration. Assert the invariant that actually holds
    expect(events.length).toBeGreaterThanOrEqual(2);
    expect(events[0].event_type).toBe('engagement_started');
    expect(events[events.length - 1].event_type).toBe('engagement_captured');
    const interior = events.slice(1, -1).map((e) => e.event_type);
    expect(interior.every((t) => t === 'lease_renewed')).toBe(true);
    for (const ev of events) {
      assertValid('https://peerrobots/schemas/event.v2.json', ev, `happy-path ${ev.event_type} event`);
    }
  });

  test('fence refusal: registry row satisfies engagement.v1.json and reads state error', () => {
    const registryDir = path.join(refusalDir, 'registry');
    const rowPath = findOne(registryDir, (f) => f.endsWith('.json'));
    const row = readJSON(rowPath);
    expect(row.state).toBe('error');
    assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'refusal registry row');
  });

  test('fence refusal: turn-0 refusal envelope satisfies envelope.v1.json', () => {
    const engagementID = path.basename(findOne(path.join(refusalDir, 'registry'), (f) => f.endsWith('.json')), '.json');
    const envPath = path.join(refusalDir, 'envelopes', engagementID, '0.json');
    const env = readJSON(envPath);
    expect(env.turn).toBe(0);
    expect(env.status).toBe('refused');
    expect(env.error.code).toBe('fence_violation');
    assertValid('https://peerrobots/schemas/envelope.v1.json', env, 'refusal envelope');
  });

  test('fence refusal: exactly one engagement_failed event, no engagement_started, and it satisfies event.v2.json', () => {
    const events = readJSONL(path.join(refusalDir, 'events', 'events.jsonl'));
    expect(events).toHaveLength(1);
    expect(events[0].event_type).toBe('engagement_failed');
    assertValid('https://peerrobots/schemas/event.v2.json', events[0], 'refusal engagement_failed event');
  });

  test('mint time: the just-Created row already carries fence + fence_basis and satisfies engagement.v1.json', () => {
    const rowPath = path.join(mintDir, 'mint-row.json');
    const row = readJSON(rowPath);
    expect(row.state).toBe('minting');
    expect(row.fence).toBeTruthy();
    expect(row.fence_basis).toBe('applied');
    assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'mint-time registry row');
  });

  test('promote: the promoted row carries tenure resumable and satisfies engagement.v1.json', () => {
    const rowPath = path.join(promoteDir, 'promoted-row.json');
    const row = readJSON(rowPath);
    expect(row.tenure).toBe('resumable');
    expect(row.bead_id).toBe('PeerRobots-conformance-dump');
    assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'promoted registry row');
  });
});

describe('runtime lease sidecar from a real supervisor.Start() satisfies lease.v1.json', () => {
  test('the produced lease satisfies lease.v1.json and carries the first renewal', () => {
    const leasePath = path.join(leaseDir, 'lease.json');
    const lease = readJSON(leasePath);
    expect(lease.renewal_count).toBe(1);
    expect(lease.engagement_id).toBe('eng_conformance_dump');
    assertValid('https://peerrobots/schemas/lease.v1.json', lease, 'supervisor-produced lease');
  });
});


test('canonical engagement schema rejects a malformed real Ask row', () => {
  const rowPath = findOne(path.join(happyDir, 'registry'), (name) => name.endsWith('.json'));
  const row = readJSON(rowPath);
  assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'real Ask row positive control');
  delete row.brief;
  expect(validate['https://peerrobots/schemas/engagement.v1.json'](row)).toBe(false);
});
