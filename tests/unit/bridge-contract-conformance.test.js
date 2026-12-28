import { beforeAll, describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import addFormats from 'ajv-formats';
import fs from 'fs';
import path from 'path';


const repoRoot = path.resolve(process.cwd());
const schemasDir = path.join(repoRoot, 'schemas');

const schemaFiles = [
  'fence.v1.json',
  'envelope.v1.json',
  'bridge-capability.v1.json',
  'bridge-intent.v1.json',
  'inline-result.v1.json',
  'engagement-receipt.v1.json'
];
const bridgeSchemaIds = [
  'https://peerrobots/schemas/bridge-capability.v1.json',
  'https://peerrobots/schemas/bridge-intent.v1.json',
  'https://peerrobots/schemas/inline-result.v1.json',
  'https://peerrobots/schemas/engagement-receipt.v1.json'
];

const schemas = schemaFiles.map((file) => JSON.parse(fs.readFileSync(path.join(schemasDir, file), 'utf8')));
const fixtures = fs.readFileSync(path.join(schemasDir, 'examples-bridge.v1.jsonl'), 'utf8')
  .trim()
  .split(/\r?\n/)
  .map((line) => JSON.parse(line));

const hasOwn = (value, key) => Object.prototype.hasOwnProperty.call(value, key);
const clone = (value) => JSON.parse(JSON.stringify(value));

let validators;

beforeAll(() => {
  const ajv = new Ajv2020({ allErrors: true, strictTypes: false });
  addFormats(ajv);
  // x-equivalence is the contract's field-classification annotation
  // (bridge-contract.md §6) — declared so strict mode knows it is ours,
  // carrying no validation semantics here (the Go comparator reads the
  // mirrored struct tags).
  ajv.addKeyword('x-equivalence');
  for (const schema of schemas) ajv.addSchema(schema);
  validators = Object.fromEntries(bridgeSchemaIds.map((id) => [id, ajv.compile(ajv.getSchema(id).schema)]));
});

function schemaFor(value) {
  if (hasOwn(value, 'bridge_capability_version')) return validators['https://peerrobots/schemas/bridge-capability.v1.json'];
  if (hasOwn(value, 'bridge_intent_version')) return validators['https://peerrobots/schemas/bridge-intent.v1.json'];
  if (hasOwn(value, 'inline_result_version')) return validators['https://peerrobots/schemas/inline-result.v1.json'];
  if (hasOwn(value, 'receipt_version')) return validators['https://peerrobots/schemas/engagement-receipt.v1.json'];
  throw new Error('Unable to select a bridge schema for fixture');
}

function fixtureWith(key, predicate = () => true) {
  const value = fixtures.find((fixture) => hasOwn(fixture, key) && predicate(fixture));
  if (!value) throw new Error(`Missing fixture for ${key}`);
  return clone(value);
}

describe('bridge contract schemas', () => {
  test('compiles all four bridge schemas', () => {
    for (const id of bridgeSchemaIds) {
      expect(typeof validators[id]).toBe('function');
    }
  });

  test.each(fixtures.map((fixture, index) => [index + 1, fixture]))(
    'validates examples-bridge.v1.jsonl line %i by its declared shape',
    (_lineNumber, fixture) => {
      const validate = schemaFor(fixture);
      const ok = validate(fixture);
      if (!ok) throw new Error(JSON.stringify(validate.errors, null, 2));
      expect(ok).toBe(true);
    }
  );
});

describe('capability document conditionals', () => {
  const validate = () => validators['https://peerrobots/schemas/bridge-capability.v1.json'];

  test('a bridge may narrow the surface but never relabel an effect', () => {
    const doc = fixtureWith('bridge_capability_version');
    doc.tools = doc.tools.filter((t) => t.intent !== 'delegate'); // narrowing: fine
    expect(validate()(doc)).toBe(true);
    doc.tools.push({ name: 'peer_hire', intent: 'delegate', effect: 'engage' }); // relabel: never
    expect(validate()(doc)).toBe(false);
  });

  test('seats is optional and informational (G5)', () => {
    const doc = fixtureWith('bridge_capability_version');
    delete doc.seats;
    expect(validate()(doc)).toBe(true);
  });

  test('seats accepts future names but keeps a conservative wire pattern', () => {
    const doc = fixtureWith('bridge_capability_version');
    doc.seats = ['codex', 'gemini', 'claude', 'copilot'];
    expect(validate()(doc)).toBe(true);
    doc.seats = ['fourth-seat'];
    expect(validate()(doc)).toBe(true);
    for (const invalid of ['Fourth', 'fourth_seat', '4th-seat']) {
      doc.seats = [invalid];
      expect(validate()(doc)).toBe(false);
    }
  });

  test('all eight capability booleans are required — absence is never ambiguous with false', () => {
    const doc = fixtureWith('bridge_capability_version');
    delete doc.capabilities.thread_inspection;
    expect(validate()(doc)).toBe(false);
  });

  test('tool names outside the reserved peer_* namespace are rejected', () => {
    const doc = fixtureWith('bridge_capability_version');
    doc.tools[0].name = 'ask';
    expect(validate()(doc)).toBe(false);
  });
});

describe('intent exchange conditionals', () => {
  const validate = () => validators['https://peerrobots/schemas/bridge-intent.v1.json'];

  test('a nudge without a message is rejected', () => {
    const req = fixtureWith('bridge_intent_version', (v) => v.kind === 'request' && v.intent === 'steer');
    req.params.action = 'nudge';
    delete req.params.message;
    expect(validate()(req)).toBe(false);
  });

  test('ok:true requires both intent and result; error is forbidden', () => {
    const resp = fixtureWith('bridge_intent_version', (v) => v.kind === 'response' && v.ok === true && v.intent === 'consult');
    const noIntent = clone(resp);
    delete noIntent.intent;
    expect(validate()(noIntent)).toBe(false);
    const noResult = clone(resp);
    delete noResult.result;
    expect(validate()(noResult)).toBe(false);
  });

  test('an error response may omit intent (G11: intent_unsupported cannot echo an out-of-enum intent)', () => {
    const resp = fixtureWith('bridge_intent_version', (v) => v.kind === 'response' && v.ok === false && !hasOwn(v, 'intent'));
    expect(validate()(resp)).toBe(true);
  });

  test('ok:false with a result is success-shaped failure — the mcpserver §6.2 rule, rejected structurally', () => {
    const resp = fixtureWith('bridge_intent_version', (v) => v.kind === 'response' && v.ok === false && hasOwn(v, 'intent'));
    resp.result = { anything: true };
    expect(validate()(resp)).toBe(false);
  });

  test('capability_unsupported must name the missing capability', () => {
    const resp = fixtureWith('bridge_intent_version', (v) => v.kind === 'response' && v.ok === false && hasOwn(v, 'intent'));
    resp.error = { code: 'capability_unsupported', message: 'not here' };
    expect(validate()(resp)).toBe(false);
    resp.error.capability = 'thread_inspection';
    expect(validate()(resp)).toBe(true);
  });

  test('error codes are a closed set — precondition_failed is in (G4), garbage is not', () => {
    const resp = fixtureWith('bridge_intent_version', (v) => v.kind === 'response' && v.ok === false && hasOwn(v, 'intent'));
    expect(resp.error.code).toBe('precondition_failed');
    resp.error.code = 'made_up_code';
    expect(validate()(resp)).toBe(false);
  });

  test('an observe result disposition outside the canonical read model is rejected', () => {
    const resp = fixtureWith('bridge_intent_version', (v) => v.kind === 'response' && v.intent === 'observe');
    resp.result.engagements[0].disposition = 'wedged';
    expect(validate()(resp)).toBe(false);
  });

  test('a steer result cannot claim applied:false — an unapplied steer is an error response', () => {
    const resp = {
      bridge_intent_version: '1.0.0',
      kind: 'response',
      intent: 'steer',
      ok: true,
      result: { engagement_id: 'eng_01hzy8v2q3r4s5t6v7w8x9y0za', action: 'nudge', applied: false }
    };
    expect(validate()(resp)).toBe(false);
    resp.result.applied = true;
    expect(validate()(resp)).toBe(true);
  });
});

describe('receipt conditionals', () => {
  const validate = () => validators['https://peerrobots/schemas/engagement-receipt.v1.json'];

  test('a non-success receipt requires a terminal_reason code; success forbids it', () => {
    const receipt = fixtureWith('receipt_version', (v) => v.status === 'success');
    const errored = clone(receipt);
    errored.status = 'error';
    expect(validate()(errored)).toBe(false);
    errored.terminal_reason = 'provider_failed';
    expect(validate()(errored)).toBe(true);
    const successWithReason = clone(receipt);
    successWithReason.terminal_reason = 'provider_failed';
    expect(validate()(successWithReason)).toBe(false);
  });

  test('terminal_reason is a code token, never prose (G8)', () => {
    const receipt = fixtureWith('receipt_version', (v) => v.status === 'success');
    receipt.status = 'error';
    receipt.terminal_reason = 'Provider Error: something broke!';
    expect(validate()(receipt)).toBe(false);
  });

  test('parent_bead_id does not nest inside lineage (G2)', () => {
    const receipt = fixtureWith('receipt_version');
    receipt.lineage.parent_bead_id = 'sample0042';
    expect(validate()(receipt)).toBe(false);
  });

  test('usage carries the envelope availability discipline by reference (G12)', () => {
    const receipt = fixtureWith('receipt_version', (v) => v.usage?.availability === 'reported');
    receipt.usage = { input: 10, output: 5 };
    expect(validate()(receipt)).toBe(false);
  });

  test('model.observed is required-but-nullable and verification is the envelope token set (G9/G10)', () => {
    const receipt = fixtureWith('receipt_version');
    const noObserved = clone(receipt);
    delete noObserved.model.observed;
    expect(validate()(noObserved)).toBe(false);
    const badToken = clone(receipt);
    badToken.model.verification = 'verified';
    expect(validate()(badToken)).toBe(false);
  });

  test('a delegate receipt cannot carry verb ask', () => {
    const receipt = fixtureWith('receipt_version', (v) => v.intent === 'delegate');
    receipt.verb = 'ask';
    expect(validate()(receipt)).toBe(false);
  });

  test('the Go comparator fixture pair is schema-valid on both sides', () => {
    for (const name of ['claude.json', 'codex.json', 'violating-codex.json']) {
      const receipt = JSON.parse(fs.readFileSync(path.join(repoRoot, 'internal/peer/bridge/testdata/receipts', name), 'utf8'));
      const ok = validate()(receipt);
      if (!ok) throw new Error(`${name}: ${JSON.stringify(validate().errors, null, 2)}`);
      expect(ok).toBe(true);
    }
  });
});
