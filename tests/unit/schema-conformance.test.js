import { beforeAll, describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import addFormats from 'ajv-formats';
import fs from 'fs';
import path from 'path';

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
  'lease.v1.json',
  'peer-result.v1.json',
  'peer-ask-output.v1.json',
  'peer-status.v1.json'
];

const schemas = schemaFiles.map((file) => JSON.parse(fs.readFileSync(path.join(schemasDir, file), 'utf8')));
const fixtures = fs.readFileSync(path.join(schemasDir, 'examples.v2.jsonl'), 'utf8')
  .trim()
  .split(/\r?\n/)
  .map((line) => JSON.parse(line));
const leaseFixtures = fs.readFileSync(path.join(schemasDir, 'examples-lease.v1.jsonl'), 'utf8')
  .trim()
  .split(/\r?\n/)
  .map((line) => JSON.parse(line));
const peerAskOutputFixtures = fs.readFileSync(path.join(schemasDir, 'examples-peer-ask-output.v1.jsonl'), 'utf8')
  .trim()
  .split(/\r?\n/)
  .map((line) => JSON.parse(line));
const peerStatusFixtures = fs.readFileSync(path.join(schemasDir, 'examples-peer-status.v1.jsonl'), 'utf8')
  .trim()
  .split(/\r?\n/)
  .map((line) => JSON.parse(line));

const hasOwn = (value, key) => Object.prototype.hasOwnProperty.call(value, key);
const clone = (value) => JSON.parse(JSON.stringify(value));

function makeAjv() {
  const ajv = new Ajv2020({ allErrors: true, strictTypes: false });
  addFormats(ajv);
  for (const schema of schemas) ajv.addSchema(schema);
  return ajv;
}

let validators;

beforeAll(() => {
  const ajv = makeAjv();
  validators = Object.fromEntries(schemas.map((schema) => [schema.$id, ajv.compile(schema)]));
});

function schemaFor(value) {
  if (hasOwn(value, 'event_type')) return validators['https://peerrobots/schemas/event.v2.json'];
  if (hasOwn(value, 'envelope_version')) return validators['https://peerrobots/schemas/envelope.v1.json'];
  if (hasOwn(value, 'engagement_schema_version')) return validators['https://peerrobots/schemas/engagement.v1.json'];
  if (hasOwn(value, 'fs')) {
    if (hasOwn(value.fs, 'enforcement')) return validators['https://peerrobots/schemas/fence.v1.json'];
    return validators['https://peerrobots/schemas/fence-request.v1.json'];
  }
  throw new Error('Unable to select a contract schema for fixture');
}

function fixtureWith(key, predicate = () => true) {
  const value = fixtures.find((fixture) => hasOwn(fixture, key) && predicate(fixture));
  if (!value) throw new Error(`Missing fixture for ${key}`);
  return clone(value);
}

describe('PeerRobots contract schemas', () => {
  test('compiles all twelve Draft 2020-12 schemas', () => {
    expect(Object.keys(validators)).toHaveLength(12);
    for (const schema of schemas) {
      expect(typeof validators[schema.$id]).toBe('function');
    }
  });

  test.each(fixtures.map((fixture, index) => [index + 1, fixture]))(
    'validates examples.v2.jsonl line %i by its declared shape',
    (_lineNumber, fixture) => {
      expect(schemaFor(fixture)(fixture)).toBe(true);
    }
  );
});

describe('contract conditionals reject contradictions', () => {
  test('driver_tier alone does not constrain tenure — scope does', () => {
    const engagement = fixtureWith('engagement_schema_version');
    engagement.driver_tier = 'session';
    engagement.tenure = 'resumable';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(true);
  });

  test('a resumable engagement must carry a continuation', () => {
    const engagement = fixtureWith('engagement_schema_version');
    delete engagement.continuation;
    engagement.tenure = 'resumable';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('a bounded engagement need not carry a continuation', () => {
    const engagement = fixtureWith('engagement_schema_version');
    delete engagement.continuation;

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(true);
  });

  test('an owning_session-scoped continuation cannot be resumable', () => {
    const engagement = fixtureWith('engagement_schema_version');
    engagement.tenure = 'resumable';
    engagement.continuation.scope = 'owning_session';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('a none-scoped continuation cannot be resumable', () => {
    const engagement = fixtureWith('engagement_schema_version');
    engagement.tenure = 'resumable';
    engagement.continuation.kind = 'none';
    engagement.continuation.id = null;
    engagement.continuation.scope = 'none';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('an any_session-scoped continuation may be resumable', () => {
    const engagement = fixtureWith('engagement_schema_version');
    engagement.tenure = 'resumable';
    engagement.continuation.scope = 'any_session';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(true);
  });

  test('a retired engagement requires its retirement audit fields', () => {
    const engagement = fixtureWith('engagement_schema_version');
    engagement.state = 'retired';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('a minting engagement cannot carry a non-null continuation', () => {
    const engagement = fixtureWith('engagement_schema_version');
    engagement.state = 'minting';
    engagement.turns = 0;

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('a minting engagement cannot have completed turns', () => {
    const engagement = fixtureWith('engagement_schema_version');
    engagement.state = 'minting';
    engagement.continuation = { kind: 'none', id: null };
    engagement.turns = 1;

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('an engagement must carry its durable brief reference', () => {
    const engagement = fixtureWith('engagement_schema_version');
    delete engagement.brief;

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('a no_invocation parent cannot be state minting', () => {
    const engagement = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    engagement.state = 'minting';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('a no_invocation parent may be invoking, idle, or error, never anything else', () => {
    const engagement = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    engagement.state = 'retired';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('gate_claimed_by requires voice_engagement_ids', () => {
    const engagement = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    delete engagement.voice_engagement_ids;

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('gate_claimed_by requires gate_claimed_at (no torn writes)', () => {
    const engagement = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    delete engagement.gate_claimed_at;

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('winner_engagement_id requires state idle and gate_source', () => {
    const engagement = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    engagement.state = 'invoking';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('gate_claimed_by admits the peer-hire-finish sentinel and nothing else non-eng', () => {
    const ok = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    ok.gate_claimed_by = 'peer-hire-finish';
    expect(validators['https://peerrobots/schemas/engagement.v1.json'](ok)).toBe(true);

    const bad = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    bad.gate_claimed_by = 'somebody-else';
    expect(validators['https://peerrobots/schemas/engagement.v1.json'](bad)).toBe(false);
  });

  test('gate_claimed_by admits the peer-hire-kill sentinel (sample-ref0029 Lane B)', () => {
    const ok = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    ok.gate_claimed_by = 'peer-hire-kill';
    expect(validators['https://peerrobots/schemas/engagement.v1.json'](ok)).toBe(true);
  });

  test('winner_engagement_id without gate_source is rejected', () => {
    const engagement = fixtureWith('engagement_schema_version', (value) => value.fence_basis === 'no_invocation');
    delete engagement.gate_source;

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('an unverified envelope cannot claim an observed model', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    envelope.model.verification = 'unverified';

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('an observed envelope must name its observation source', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    delete envelope.model.source;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('credits billing keeps token diagnostics and pins an integer native unit', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    envelope.envelope_version = '4.1.0';
    envelope.usage = {
      availability: 'reported', input: 2794, output: 45, thinking: 0, cache_read: 5120, cache_write: 0,
      provider_billed: { unit: 'ai_credit', nano_amount: 35310000, status: 'complete', premium_request_cost: 1 },
      billing: { mode: 'credits', evidence: 'usage_report', observed: '--usage-output-file' },
      charged_micros: null, list_equivalent_micros: null, list_basis: null
    };
    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(true);

    const fractionalNano = clone(envelope);
    fractionalNano.usage.provider_billed.nano_amount = 35310000.5;
    expect(validators['https://peerrobots/schemas/envelope.v1.json'](fractionalNano)).toBe(false);

    const v400 = clone(envelope);
    v400.envelope_version = '4.0.0';
    delete v400.usage.provider_billed;
    expect(validators['https://peerrobots/schemas/envelope.v1.json'](v400)).toBe(true);
  });

  test('an error envelope must include an error object', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    envelope.status = 'error';
    delete envelope.error;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('a successful envelope must include a response object', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    delete envelope.response;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('a response blob path cannot be null', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    envelope.response.blob_path = null;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('a response blob path is required', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    delete envelope.response.blob_path;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('a response must name its blob store', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    delete envelope.response.store;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('an envelope must carry the fence it ran under', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    delete envelope.fence;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('a concrete continuation kind cannot have a null identifier', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    envelope.continuation.id = null;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('reported usage requires integer input and output counters', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    envelope.usage.input = null;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('unreported usage requires every counter to be null', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.usage?.availability === 'unreported');
    envelope.usage.input = 0;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('a session-tier envelope cannot carry a thread continuation', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.driver_tier === 'session');
    envelope.continuation.kind = 'thread';

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('every fence slat must declare its enforcement', () => {
    const fence = fixtureWith('fs');
    delete fence.net.enforcement;

    expect(validators['https://peerrobots/schemas/fence.v1.json'](fence)).toBe(false);
  });

  test('an engagement_started event requires its top-level engagement ID', () => {
    const event = fixtureWith('event_type', (value) => value.event_type === 'engagement_started');
    delete event.engagement_id;

    expect(validators['https://peerrobots/schemas/event.v2.json'](event)).toBe(false);
  });

  test('a 2.10.0 dev-build started event carries a nonempty build version and skipped ledger marker', () => {
    const event = fixtureWith('schema_version', (value) => value.schema_version === '2.10.0');

    expect(event.event_type).toBe('engagement_started');
    expect(event.data.build.version).toBe('development');
    expect(event.data.ledger).toBe('skipped-dev-build');
    expect(validators['https://peerrobots/schemas/event.v2.json'](event)).toBe(true);
  });

  test('an empty dev-build version is rejected by the event contract', () => {
    const event = fixtureWith('schema_version', (value) => value.schema_version === '2.10.0');
    event.data.build.version = '';

    expect(validators['https://peerrobots/schemas/event.v2.json'](event)).toBe(false);
  });

  test('engagement event payloads cannot duplicate the canonical engagement ID', () => {
    const event = fixtureWith('event_type', (value) => value.event_type === 'engagement_started');
    event.data.engagement_id = event.engagement_id;

    expect(validators['https://peerrobots/schemas/event.v2.json'](event)).toBe(false);
  });

  test('an engagement_started event accepts an optional parent_engagement_id', () => {
    const event = fixtureWith('event_type', (value) => value.event_type === 'engagement_started' && hasOwn(value, 'parent_engagement_id'));

    expect(validators['https://peerrobots/schemas/event.v2.json'](event)).toBe(true);
  });

  test('a malformed parent_engagement_id is rejected', () => {
    const event = fixtureWith('event_type', (value) => value.event_type === 'engagement_started' && hasOwn(value, 'parent_engagement_id'));
    event.parent_engagement_id = 'not-a-valid-id';

    expect(validators['https://peerrobots/schemas/event.v2.json'](event)).toBe(false);
  });

  test('an engagement_failed event requires its envelope reference', () => {
    const event = fixtureWith('event_type', (value) => value.event_type === 'engagement_failed');
    delete event.data.envelope_ref;

    expect(validators['https://peerrobots/schemas/event.v2.json'](event)).toBe(false);
  });

  test('a fence request must declare every slat', () => {
    const request = fixtureWith('fs', (value) => !hasOwn(value.fs, 'enforcement'));
    delete request.secrets;

    expect(validators['https://peerrobots/schemas/fence-request.v1.json'](request)).toBe(false);
  });

  test('an envelope must carry fence_basis', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    delete envelope.fence_basis;

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('fence_basis is a closed set on the envelope', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
    envelope.fence_basis = 'made_up_value';

    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
  });

  test('a refused envelope may declare fence_basis refused_ceiling', () => {
    const envelope = fixtureWith('envelope_version', (value) => value.status === 'refused');

    expect(envelope.fence_basis).toBe('refused_ceiling');
    expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(true);
  });

  test('an engagement row must carry fence_basis', () => {
    const engagement = fixtureWith('engagement_schema_version');
    delete engagement.fence_basis;

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('fence_basis is a closed set on the engagement row', () => {
    const engagement = fixtureWith('engagement_schema_version');
    engagement.fence_basis = 'made_up_value';

    expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
  });

  test('every slat accepts the degenerate "unknown" mode', () => {
    const fence = fixtureWith('fs');
    for (const slat of ['fs', 'ledger', 'net', 'services', 'secrets']) {
      const degenerate = clone(fence);
      for (const s of ['fs', 'ledger', 'net', 'services', 'secrets']) {
        degenerate[s] = { mode: 'unknown', enforcement: 'honor' };
      }
      expect(validators['https://peerrobots/schemas/fence.v1.json'](degenerate)).toBe(true);
    }
  });

  test('"unknown" is not a valid fence-request mode', () => {
    const request = fixtureWith('fs', (value) => !hasOwn(value.fs, 'enforcement'));
    request.fs = { mode: 'unknown' };

    expect(validators['https://peerrobots/schemas/fence-request.v1.json'](request)).toBe(false);
  });

  test('a slat may declare enforcement "brokered"', () => {
    const fence = clone(fixtureWith('fs'));
    fence.ledger = {
      mode: 'write',
      enforcement: 'brokered',
      detail: 'seat writes intents to .peerrobots/ledger-intents.jsonl; orchestrator applies on harvest'
    };

    expect(validators['https://peerrobots/schemas/fence.v1.json'](fence)).toBe(true);
  });

  test('enforcement remains a closed set — "brokered" is accepted, garbage is not', () => {
    const fence = clone(fixtureWith('fs'));
    fence.ledger = { mode: 'write', enforcement: 'made_up_enforcement' };

    expect(validators['https://peerrobots/schemas/fence.v1.json'](fence)).toBe(false);
  });

  describe('continuation.scope (sample-ref0080)', () => {
    test('an envelope continuation must carry scope', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
      delete envelope.continuation.scope;

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
    });

    test('scope is a closed set', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'success');
      envelope.continuation.scope = 'made_up_value';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
    });

    test('kind:none requires scope:none', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.continuation.kind === 'none');
      envelope.continuation.scope = 'any_session';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
    });

    test('scope:none requires kind:none — the other half of the biconditional', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'success' && value.continuation.kind !== 'none');
      envelope.continuation.scope = 'none';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
    });

    test('a non-none kind may assert owning_session — kind no longer implies scope', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'success' && value.continuation.kind === 'thread');
      envelope.continuation.scope = 'owning_session';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(true);
    });

    test('flipping driver_tier to session does not force scope — kind/scope are orthogonal to tier', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.continuation.kind === 'none');
      envelope.driver_tier = 'session';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(true);
    });
  });

  describe('fence_basis cross-field conditionals (sample-ref0064 item 3)', () => {
    test('fence_basis=refused_ceiling requires status=refused', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'refused');
      envelope.status = 'error';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
    });

    test('status=refused with fence_basis=applied stays legitimate (the converse does not hold)', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'refused');
      envelope.fence_basis = 'applied';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(true);
    });

    test('fence_basis=refused_ceiling requires turn=0', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'refused');
      envelope.turn = 1;

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
    });

    test('any fence slat mode "unknown" requires fence_basis=refused_ceiling', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'refused');
      envelope.fence.net = { mode: 'unknown', enforcement: 'honor' };
      envelope.fence_basis = 'applied';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
    });

    test('an engagement row: fence_basis=refused_ceiling requires state=error', () => {
      const engagement = fixtureWith('engagement_schema_version');
      engagement.fence_basis = 'refused_ceiling';
      engagement.state = 'idle';

      expect(validators['https://peerrobots/schemas/engagement.v1.json'](engagement)).toBe(false);
    });

    test('the degenerate profile — five unknown slats, refused_ceiling, turn 0, refused — validates', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'refused');
      for (const slat of ['fs', 'ledger', 'net', 'services', 'secrets']) {
        envelope.fence[slat] = { mode: 'unknown', enforcement: 'honor' };
      }
      envelope.fence_basis = 'refused_ceiling';
      envelope.status = 'refused';
      envelope.turn = 0;

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(true);
    });
  });

  describe('error.provider_handle (sample-ref0080 A3 manifest addition)', () => {
    test('an error envelope may carry provider_handle', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'error' && hasOwn(value.error, 'provider_handle'));

      expect(envelope.error.provider_handle).toEqual(expect.any(String));
      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(true);
    });

    test('provider_handle carries no pattern constraint — any non-empty string shape is accepted', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'error');
      envelope.error.provider_handle = 'agy-conversation-id-not-uuid-shaped';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(true);
    });

    test('an unknown sibling property under error still fails — unevaluatedProperties:false survived being opened', () => {
      const envelope = fixtureWith('envelope_version', (value) => value.status === 'error');
      envelope.error.session_id = 'should-not-be-here';

      expect(validators['https://peerrobots/schemas/envelope.v1.json'](envelope)).toBe(false);
    });
  });

  describe('engagement_retired artifacts (sample-ref0225)', () => {
    const eventValidator = () => validators['https://peerrobots/schemas/event.v2.json'];
    const withArtifacts = () =>
      fixtureWith('event_type', (value) => value.event_type === 'engagement_retired' && value.data.artifacts);

    test('an old engagement_retired with no artifacts still validates — the field is additive-optional', () => {
      const event = withArtifacts();
      delete event.data.artifacts;

      expect(eventValidator()(event)).toBe(true);
    });

    test('an artifact kind outside {bundle, tar} is rejected — response/log are receipt kinds a retirement cannot produce', () => {
      const event = withArtifacts();
      event.data.artifacts[0].kind = 'response';

      expect(eventValidator()(event)).toBe(false);
    });

    test('an artifact with no sha256 is rejected — the path alone is host-variant and carries no custody', () => {
      const event = withArtifacts();
      delete event.data.artifacts[0].sha256;

      expect(eventValidator()(event)).toBe(false);
    });

    test('a malformed sha256 is rejected', () => {
      const event = withArtifacts();
      event.data.artifacts[0].sha256 = 'not-a-digest';

      expect(eventValidator()(event)).toBe(false);
    });

    test('an extra key inside an artifact is rejected — unevaluatedProperties:false', () => {
      const event = withArtifacts();
      event.data.artifacts[0].size_bytes = 4096;

      expect(eventValidator()(event)).toBe(false);
    });
  });

  describe('sample-ref0053 new event branches reject contradictions', () => {
    const eventValidator = () => validators['https://peerrobots/schemas/event.v2.json'];

    test('lease_state_changed with state "dead" is rejected — closed enum', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'lease_state_changed');
      event.data.state = 'dead';

      expect(eventValidator()(event)).toBe(false);
    });

    test('stall_warning missing cli_pid is rejected — required set', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'stall_warning');
      delete event.data.cli_pid;

      expect(eventValidator()(event)).toBe(false);
    });

    test('stall_warning with an extra data key is rejected — unevaluatedProperties:false', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'stall_warning');
      event.data.extra_undeclared_field = 'boom';

      expect(eventValidator()(event)).toBe(false);
    });

    test('lease_renewed missing lease_expires_at is rejected — required set', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'lease_renewed');
      delete event.data.lease_expires_at;

      expect(eventValidator()(event)).toBe(false);
    });

    test('lease_renewed with clock_source outside the closed enum is rejected', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'lease_renewed');
      event.data.clock_source = 'ntp';

      expect(eventValidator()(event)).toBe(false);
    });

    test('lease_state_changed missing pid_alive is rejected — the evidence bit is required, not derivable', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'lease_state_changed');
      delete event.data.pid_alive;

      expect(eventValidator()(event)).toBe(false);
    });

    test('telemetry_silent REJECTS kill_command via unevaluatedProperties:false', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'telemetry_silent');
      event.data.kill_command = 'kill -TERM 74801';

      expect(eventValidator()(event)).toBe(false);
    });

    test('telemetry_silent validates with no kill_command — it is absent from the required set', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'telemetry_silent');
      expect(hasOwn(event.data, 'kill_command')).toBe(false);

      expect(eventValidator()(event)).toBe(true);
    });

    test('telemetry_silent rejects signal_kind other than "observation" — a payload cannot promote itself to a verdict', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'telemetry_silent');
      event.data.signal_kind = 'verdict';

      expect(eventValidator()(event)).toBe(false);
    });

    test('telemetry_silent rejects an observation outside the closed enum', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'telemetry_silent');
      event.data.observation = 'process_is_hung';

      expect(eventValidator()(event)).toBe(false);
    });

    test('telemetry_silent validates without seconds_since_raw_line — absent means "no line ever observed", distinct from zero', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'telemetry_silent');
      delete event.data.seconds_since_raw_line;
      event.data.observation = 'no_decoded_event_no_raw_output';

      expect(eventValidator()(event)).toBe(true);
    });

    test('telemetry_silent missing seconds_since_decoded_event is rejected — the required clock', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'telemetry_silent');
      delete event.data.seconds_since_decoded_event;

      expect(eventValidator()(event)).toBe(false);
    });

    test('the archived stall_warning branch STILL validates, kill_command and all', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'stall_warning');
      expect(event.data.kill_command).toBeDefined();

      expect(eventValidator()(event)).toBe(true);
    });

    test('the positive fixtures for all three branches validate (sanity companion to the negatives above)', () => {
      for (const type of ['workflow_terminated', 'stall_warning', 'telemetry_silent', 'lease_renewed', 'lease_state_changed']) {
        const event = fixtureWith('event_type', (value) => value.event_type === type);
        expect(eventValidator()(event)).toBe(true);
      }
    });
  });

  describe('sample-ref0203 agent_message_observed', () => {
    const eventValidator = () => validators['https://peerrobots/schemas/event.v2.json'];

    test('the archived agent_response branch STILL validates, content and all (D1, deprecated-but-valid)', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'agent_response');
      expect(event.data.content).toBeDefined();
      expect(eventValidator()(event)).toBe(true);
    });

    test('the positive agent_message_observed fixture validates', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'agent_message_observed');
      expect(eventValidator()(event)).toBe(true);
    });

    test('a content key smuggled into agent_message_observed is rejected — unevaluatedProperties:false', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'agent_message_observed');
      event.data.content = 'the prose this branch exists to keep out';
      expect(eventValidator()(event)).toBe(false);
    });

    test('missing sha256 is rejected — required set', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'agent_message_observed');
      delete event.data.sha256;
      expect(eventValidator()(event)).toBe(false);
    });

    test('a malformed sha256 is rejected', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'agent_message_observed');
      event.data.sha256 = 'not-64-hex';
      expect(eventValidator()(event)).toBe(false);
    });

    test('sequence below 1 is rejected — 1-based', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'agent_message_observed');
      event.data.sequence = 0;
      expect(eventValidator()(event)).toBe(false);
    });
  });

  describe('event.v2 delegation_id (schema 2.9.0)', () => {
    const eventValidator = () => validators['https://peerrobots/schemas/event.v2.json'];

    test('a well-formed delegation_id validates on an otherwise-ordinary event', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'engagement_started');
      event.delegation_id = 'dlg_01234567890123456789012345';
      expect(eventValidator()(event)).toBe(true);
    });

    test('an existing fixture with no delegation_id still validates — additive-optional', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'engagement_started');
      expect(hasOwn(event, 'delegation_id')).toBe(false);
      expect(eventValidator()(event)).toBe(true);
    });

    test('a malformed delegation_id is rejected', () => {
      const event = fixtureWith('event_type', (value) => value.event_type === 'engagement_started');
      event.delegation_id = 'not-a-delegation-id';
      expect(eventValidator()(event)).toBe(false);
    });
  });
});

describe('peer status and result output contracts', () => {
  test('hire details accept v1 rows and type-check seat and observed timing when present', () => {
    const validate = validators['https://peerrobots/schemas/peer-status.v1.json'];
    const report = clone(peerStatusFixtures[1]);
    const detail = {
      engagement_id: 'eng_voice', state: 'idle', terminal: true, branch: 'hire/eng_voice',
      lease_state: null, pid: null, has_output: true, failure_reason: null, age_seconds: 23
    };
    Object.assign(report.rows[0], {
      engagement_id: 'eng_parent', name: 'hire-parent', seat: 'orchestrator', verb: 'hire', turns: 0,
      hire_parent: {
        voices: 1, voice_engagement_ids: [detail.engagement_id], voice_detail: [detail],
        gate_claimed_by: detail.engagement_id, winner_engagement_id: detail.engagement_id, stuck: false
      }
    });
    expect(validate(report)).toBe(true);
    detail.seat = 'codex';
    detail.timing = { turn: 1, started_at: '2026-12-20T01:00:00Z' };
    expect(validate(report)).toBe(true);
    detail.seat = null;
    expect(validate(report)).toBe(false);
    detail.seat = 'codex';
    delete detail.timing.started_at;
    expect(validate(report)).toBe(false);
    delete detail.timing;
    delete detail.state;
    expect(validate(report)).toBe(false);
  });

  test('checked-in output examples validate, retaining admission only for fan-out rows', () => {
    const validateAsk = validators['https://peerrobots/schemas/peer-ask-output.v1.json'];
    const validateStatus = validators['https://peerrobots/schemas/peer-status.v1.json'];

    for (const value of peerAskOutputFixtures) expect(validateAsk(value)).toBe(true);
    for (const value of peerStatusFixtures) expect(validateStatus(value)).toBe(true);

    expect(hasOwn(peerAskOutputFixtures[0], 'admission')).toBe(false);
    expect(peerAskOutputFixtures[1].admission).toEqual({
      plan_id: 'eng_parent', role: 'child', member_index: 0, charged_units: 1, grant_version: 2
    });
    expect(peerStatusFixtures[0].rows.map((row) => row.admission.role)).toEqual(['parent', 'child']);
    expect(hasOwn(peerStatusFixtures[1].rows[0], 'admission')).toBe(false);
  });
});

describe('lease.v1.json — sidecar lease record contract', () => {
  const leaseValidator = () => validators['https://peerrobots/schemas/lease.v1.json'];

  test('the hand-authored fixture validates — a fixture proves the shape is satisfiable', () => {
    expect(leaseFixtures).toHaveLength(1);
    expect(leaseValidator()(clone(leaseFixtures[0]))).toBe(true);
  });

  test('unevaluatedProperties:false rejects an unknown field (e.g. a row-shaped "state")', () => {
    const lease = clone(leaseFixtures[0]);
    lease.state = 'invoking';
    expect(leaseValidator()(lease)).toBe(false);
  });

  for (const field of [
    'lease_schema_version',
    'engagement_id',
    'pid',
    'host',
    'clock_source',
    'renewed_at',
    'lease_expires_at',
    'lease_ttl_seconds',
    'renewal_count'
  ]) {
    test(`missing required field "${field}" is rejected`, () => {
      const lease = clone(leaseFixtures[0]);
      delete lease[field];
      expect(leaseValidator()(lease)).toBe(false);
    });
  }

  test('clock_source outside the closed enum is rejected', () => {
    const lease = clone(leaseFixtures[0]);
    lease.clock_source = 'ntp';
    expect(leaseValidator()(lease)).toBe(false);
  });

  test('renewal_count below the schema minimum (1) is rejected — a lease that never renewed emits nothing rather than a zero', () => {
    const lease = clone(leaseFixtures[0]);
    lease.renewal_count = 0;
    expect(leaseValidator()(lease)).toBe(false);
  });
});


describe('PeerRobots ask-plan grant schema', () => {
  function grant() {
    return {
      grant_version: 2, kind: 'ask_plan', plan_id: 'eng_plan',
      admitted_at: '2026-10-17T00:00:00Z', mode: 'enforced',
      limit: 24, window_seconds: 3600, count_before: 0, count_after: 2,
      count_unit: 'admitted_planned_provider_start', pool_scope: 'workspace_initial_starts',
      charged_units: 2, slots: [{ id: 'eng_first', role: 'ask_0' }, { id: 'eng_second', role: 'ask_1' }],
      request_sha256: 'a'.repeat(64)
    };
  }
  const schemaId = 'https://peerrobots/schemas/ask-plan-grant.v1.json';
  test('validates canonical ordered child grant', () => {
    expect(validators[schemaId](grant())).toBe(true);
  });
  test('rejects malformed or unknown ask-plan custody', () => {
    const changes = [
      (g) => { delete g.request_sha256; },
      (g) => { g.request_sha256 = 'a'.repeat(63); },
      (g) => { g.request_sha256 = 'A'.repeat(64); },
      (g) => { g.request_sha256 = 'g'.repeat(64); },
      (g) => { g.request_sha256 = null; },
      (g) => { g.unexpected = true; },
      (g) => { g.slots[0].unexpected = true; },
      (g) => { g.slots[0].role = 'voice_0'; },
      (g) => { g.slots[0].id = '../escape'; },
      (g) => { g.slots = []; },
      (g) => { g.grant_version = 1; },
      (g) => { g.kind = 'mcp_hire'; },
      (g) => { g.charged_units = 0; }
    ];
    for (const change of changes) {
      const value = grant();
      change(value);
      expect(validators[schemaId](value)).toBe(false);
    }
  });
});
