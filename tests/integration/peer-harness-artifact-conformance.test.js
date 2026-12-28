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
  'fence-request.v1.json'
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
let missingDir;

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
  if (!ok) {
    throw new Error(`${label} failed ${schemaId}:\n${JSON.stringify(validator.errors, null, 2)}\nvalue:\n${JSON.stringify(value, null, 2)}`);
  }
  expect(ok).toBe(true);
}

beforeAll(() => {
  const ajv = makeAjv();
  validate = Object.fromEntries(schemas.map((schema) => [schema.$id, ajv.compile(schema)]));

  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'pr-harness-conformance-'));
  happyDir = path.join(tmp, 'happy');
  refusalDir = path.join(tmp, 'refusal');
  missingDir = path.join(tmp, 'missing');
  fs.mkdirSync(happyDir, { recursive: true });
  fs.mkdirSync(refusalDir, { recursive: true });
  fs.mkdirSync(missingDir, { recursive: true });

  const result = spawnSync(
    'go',
    ['test', './internal/peer/driver/harness/...', '-run', 'TestDumpArtifactsForConformance', '-v'],
    {
      cwd: repoRoot,
      encoding: 'utf8',
      timeout: 60000,
      env: {
        ...process.env,
        PEER_CONFORMANCE_DUMP: '1',
        PEER_HARNESS_CONFORMANCE_HAPPY_DIR: happyDir,
        PEER_HARNESS_CONFORMANCE_REFUSAL_DIR: refusalDir,
        PEER_HARNESS_CONFORMANCE_MISSING_DIR: missingDir
      }
    }
  );
  if (result.status !== 0) {
    throw new Error(`go test dump failed (status ${result.status}):\nstdout:\n${result.stdout}\nstderr:\n${result.stderr}`);
  }
}, 60000);

describe('runtime artifacts from the real harness transaction satisfy the contract schemas', () => {
  test('happy path: registry row satisfies engagement.v1.json, seat=harness, driver_tier=session', () => {
    const registryDir = path.join(happyDir, 'registry');
    const rowPath = findOne(registryDir, (f) => f.endsWith('.json'));
    const row = readJSON(rowPath);
    expect(row.state).toBe('idle');
    expect(row.seat).toBe('harness'); // harness.SeatID, was "claude" before the sample0205 ask-seat rename collided with it
    expect(row.driver_tier).toBe('session');
    expect(row.tenure).toBe('bounded');
    assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'happy-path harness registry row');
  });

  test('happy path: envelope satisfies envelope.v1.json and carries the harvest-file content, not the chat message', () => {
    const engagementID = path.basename(findOne(path.join(happyDir, 'registry'), (f) => f.endsWith('.json')), '.json');
    const envPath = path.join(happyDir, 'envelopes', engagementID, '1.json');
    const env = readJSON(envPath);
    expect(env.status).toBe('success');
    assertValid('https://peerrobots/schemas/envelope.v1.json', env, 'happy-path harness envelope');
    const blob = fs.readFileSync(env.response.blob_path, 'utf8');
    expect(blob).toBe('conformance harvest result');
  });

  test('happy path: engagement_started then engagement_captured, both satisfy event.v2.json', () => {
    const events = readJSONL(path.join(happyDir, 'events', 'events.jsonl'));
    expect(events).toHaveLength(2);
    expect(events[0].event_type).toBe('engagement_started');
    expect(events[1].event_type).toBe('engagement_captured');
    for (const ev of events) {
      assertValid('https://peerrobots/schemas/event.v2.json', ev, `happy-path ${ev.event_type} event`);
    }
  });

  test('policy refusal: registry row satisfies engagement.v1.json and reads state error', () => {
    const registryDir = path.join(refusalDir, 'registry');
    const rowPath = findOne(registryDir, (f) => f.endsWith('.json'));
    const row = readJSON(rowPath);
    expect(row.state).toBe('error');
    expect(row.fence_basis).toBe('refused_ceiling');
    assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'refused harness registry row');
  });

  test('policy refusal: turn-0 refusal envelope satisfies envelope.v1.json', () => {
    const engagementID = path.basename(findOne(path.join(refusalDir, 'registry'), (f) => f.endsWith('.json')), '.json');
    const envPath = path.join(refusalDir, 'envelopes', engagementID, '0.json');
    const env = readJSON(envPath);
    expect(env.turn).toBe(0);
    expect(env.status).toBe('refused');
    expect(env.error.code).toBe('harness_policy_violation');
    assertValid('https://peerrobots/schemas/envelope.v1.json', env, 'refused harness envelope');
  });

  test('policy refusal: exactly one engagement_failed event, no engagement_started', () => {
    const events = readJSONL(path.join(refusalDir, 'events', 'events.jsonl'));
    expect(events).toHaveLength(1);
    expect(events[0].event_type).toBe('engagement_failed');
    assertValid('https://peerrobots/schemas/event.v2.json', events[0], 'refused engagement_failed event');
  });

  test('missing harvest: SubagentStop with no result file produces a loud error, never idle', () => {
    const registryDir = path.join(missingDir, 'registry');
    const rowPath = findOne(registryDir, (f) => f.endsWith('.json'));
    const row = readJSON(rowPath);
    expect(row.state).toBe('error');
    assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'missing-harvest registry row');

    const engagementID = path.basename(rowPath, '.json');
    const envPath = path.join(missingDir, 'envelopes', engagementID, '1.json');
    const env = readJSON(envPath);
    expect(env.status).toBe('error');
    expect(env.error.code).toBe('harvest_output_missing');
    expect(env.response).toBeUndefined();
    assertValid('https://peerrobots/schemas/envelope.v1.json', env, 'missing-harvest envelope');
  });
});


test('canonical engagement schema rejects a malformed real harness row', () => {
  const rowPath = findOne(path.join(happyDir, 'registry'), (name) => name.endsWith('.json'));
  const row = readJSON(rowPath);
  assertValid('https://peerrobots/schemas/engagement.v1.json', row, 'real harness row positive control');
  delete row.brief;
  expect(validate['https://peerrobots/schemas/engagement.v1.json'](row)).toBe(false);
});
