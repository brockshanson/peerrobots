import { beforeAll, describe, expect, test, afterAll } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import addFormats from 'ajv-formats';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';

const repoRoot = process.cwd();
const schemasDir = path.join(repoRoot, 'schemas');
let validateAsk, validateResult, validateStatus, outputs, timeoutOutputs, dumpDir;

beforeAll(() => {
  const ajv = new Ajv2020({ allErrors: true, strictTypes: false });
  addFormats(ajv);
  for (const name of ['fence.v1.json', 'envelope.v1.json', 'peer-result.v1.json', 'peer-ask-output.v1.json', 'peer-status.v1.json']) {
    ajv.addSchema(JSON.parse(fs.readFileSync(path.join(schemasDir, name), 'utf8')));
  }
  validateAsk = ajv.getSchema('https://peerrobots/schemas/peer-ask-output.v1.json');
  validateResult = ajv.getSchema('https://peerrobots/schemas/peer-result.v1.json');
  validateStatus = ajv.getSchema('https://peerrobots/schemas/peer-status.v1.json');
  dumpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'peer-ask-json-'));
  const result = spawnSync('go', ['test', './cmd/peer', '-run', '^TestAskJSON(CompletedMatchesExactResultReadback|ExecutionErrors|TransactionAndDetached)$', '-count=1', '-json'], {
    cwd: repoRoot,
    env: { ...process.env, PEER_TEST_GEMINI_FENCE_PROBES: '0', PEER_TEST_JSON_DUMP_DIR: dumpDir },
    encoding: 'utf8', timeout: 120000
  });
  if (result.status !== 0) throw new Error(`Go public-handler oracle failed: ${result.stdout}\n${result.stderr}`);
  const completed = result.stdout.split('\n').filter(Boolean).map((line) => JSON.parse(line)).filter((row) => row.Action === 'pass' && row.Test && !row.Test.includes('/'));
  if (completed.length !== 3) throw new Error(`expected 3 public-handler test families, got ${completed.length}`);
  outputs = Object.fromEntries(fs.readdirSync(dumpDir).filter((name) => name.endsWith('.json')).map((name) => [name, JSON.parse(fs.readFileSync(path.join(dumpDir, name), 'utf8'))]));
  if (Object.keys(outputs).length !== 31) throw new Error(`expected 31 real output examples, got ${Object.keys(outputs).length}`);

  const timeoutDumpDir = path.join(dumpDir, 'timeout');
  const timeoutResult = spawnSync('go', ['test', './cmd/peer', '-run', '^TestAskWaitTimeoutObjectsAreRealForConformance$', '-count=1', '-json'], {
    cwd: repoRoot,
    env: { ...process.env, PEER_TEST_GEMINI_FENCE_PROBES: '0', PEER_ASK_WAIT_CONFORMANCE_DUMP_DIR: timeoutDumpDir },
    encoding: 'utf8', timeout: 120000
  });
  if (timeoutResult.status !== 0) throw new Error(`Go timeout-output oracle failed: ${timeoutResult.stdout}\n${timeoutResult.stderr}`);
  timeoutOutputs = Object.fromEntries(fs.readdirSync(timeoutDumpDir).filter((name) => name.endsWith('.json')).map((name) => [name, JSON.parse(fs.readFileSync(path.join(timeoutDumpDir, name), 'utf8'))]));
  if (Object.keys(timeoutOutputs).length !== 2) throw new Error(`expected ask and wait timeout outputs, got ${Object.keys(timeoutOutputs).join(', ')}`);
}, 240000);
afterAll(() => { if (dumpDir) fs.rmSync(dumpDir, { recursive: true, force: true }); });

function assertValid(validate, value) {
  if (!validate(value)) throw new Error(JSON.stringify(validate.errors));
  expect(validate(value)).toBe(true);
}

describe('peer ask JSON public output union', () => {
  test('all actual success/failure/refusal/transaction/detached outputs conform', () => {
    for (const value of Object.values(outputs)) {
      assertValid(validateAsk, value);
      if (Object.hasOwn(value, 'turn')) assertValid(validateResult, value);
    }
  });
  test('checked-in examples cover completed, detached, CLI error and panel branches', () => {
    const examples = fs.readFileSync(path.join(schemasDir, 'examples-peer-ask-output.v1.jsonl'), 'utf8').trim().split('\n').map(JSON.parse);
    expect(examples).toHaveLength(7);
    expect(examples[5].voices).toHaveLength(2);
    for (const value of examples) assertValid(validateAsk, value);
  });
  test('runtime timeout receipts retain the required polling cadence and hint', () => {
    const askTimeout = timeoutOutputs['ask-timeout.json'];
    const waitTimeout = timeoutOutputs['wait-timeout.json'];
    assertValid(validateAsk, askTimeout);
    assertValid(validateStatus, waitTimeout);
    expect(askTimeout.kind).toBe('timeout');
    expect(waitTimeout.rows).toHaveLength(1);

    for (const field of ['next_check_after_seconds', 'hint']) {
      const withoutRequiredField = { ...askTimeout };
      delete withoutRequiredField[field];
      expect(validateAsk(withoutRequiredField)).toBe(false);
    }

    const withoutWaitPollingCadence = JSON.parse(JSON.stringify(waitTimeout));
    delete withoutWaitPollingCadence.freshness.next_check_after_seconds;
    expect(validateStatus(withoutWaitPollingCadence)).toBe(false);
  });
  test('the added honor-disclosure output carries the structured fence downgrade', () => {
    const disclosure = outputs['honor-disclosure.json'];
    expect(disclosure).toBeDefined();
    expect(disclosure.fence?.honor).toEqual(expect.arrayContaining([
      expect.objectContaining({ slat: 'net', honor_reason: 'unmeasured' })
    ]));
    expect(disclosure.warnings).toEqual(expect.arrayContaining([
      expect.stringContaining('fence limit not enforced: net')
    ]));
  });
  test('rejects contradictory digest and model claims and malformed union branches', () => {
    const success = outputs['success.json'];
    const negatives = [
      { ...success, digest_verified: false },
      { ...success, digest_verified: null, response_text: 'unverified' },
      { ...success, digest_verified: null, response_text: 'unverified', unreadable: 'missing' },
      { ...success, model: { ...success.model, observed: 'invented-model' } },
      { ...success, usage: { ...success.usage, input: 0 } },
      { ...success, response: { ...success.response, sha256: 'invalid' } },
      { ...success, extra_wire_field: true },
      { engagement_id: success.engagement_id, response_text: 'invented answer' },
      { kind: 'cli_error', error: { code: 'invented_code', message: 'invalid' } },
      { kind: 'cli_error', error: { code: 'worker_spawn_failed', message: 'missing genuine id' } },
      { kind: 'cli_error', engagement_id: success.engagement_id, error: { code: 'usage_error', message: 'fabricated pre-mint id' } },
      { kind: 'cli_error', turn: 1, error: { code: 'transaction_failed', message: 'fabricated turn' } }
    ];
    const missingResponse = { ...success }; delete missingResponse.response; negatives.push(missingResponse);
    const missingNull = { ...success }; delete missingNull.harvested_at; negatives.push(missingNull);
    for (const value of negatives) expect(validateAsk(value)).toBe(false);
  });
});
