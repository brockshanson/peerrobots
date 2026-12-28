import { beforeAll, describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import addFormats from 'ajv-formats';
import fs from 'fs';
import path from 'path';


const repoRoot = path.resolve(process.cwd());
const schemasDir = path.join(repoRoot, 'schemas');

const schemaFiles = fs.readdirSync(schemasDir).filter((f) => f.endsWith('.json')).sort();
const readSchema = (file) => JSON.parse(fs.readFileSync(path.join(schemasDir, file), 'utf8'));

const FENCE_ID = 'https://peerrobots/schemas/fence.v1.json';
const ENVELOPE_ID = 'https://peerrobots/schemas/envelope.v1.json';
const REQUEST_ID = 'https://peerrobots/schemas/fence-request.v1.json';

let validate;

beforeAll(() => {
  const ajv = new Ajv2020({ allErrors: true, strictTypes: false });
  addFormats(ajv);
  for (const file of schemaFiles) ajv.addSchema(readSchema(file));
  validate = {
    fence: ajv.getSchema(FENCE_ID),
    envelope: ajv.getSchema(ENVELOPE_ID),
    request: ajv.getSchema(REQUEST_ID)
  };
});

const baseFence = () => ({
  fs: { mode: 'readonly', enforcement: 'enforced' },
  ledger: { mode: 'none', enforcement: 'enforced' },
  net: { mode: 'deny', enforcement: 'honor' },
  services: { mode: 'deny', enforcement: 'enforced' },
  secrets: { mode: 'inherit', enforcement: 'honor' }
});

const honestHalves = () => [
  { name: 'net-local', mode: 'deny', enforcement: 'enforced', enforced_by: 'peer' },
  { name: 'net-mediated', mode: 'deny', enforcement: 'honor', enforced_by: 'none' }
];

const errText = (fn) => JSON.stringify(fn.errors);

describe('fence.v1.json sub_claims (sample-ref0013)', () => {
  test('the field is OPTIONAL: every pre-change profile still validates unchanged', () => {
    expect(validate.fence(baseFence())).toBe(true);
  });

  test('a decomposed net slat validates', () => {
    const doc = baseFence();
    doc.net.sub_claims = honestHalves();
    expect(validate.fence(doc)).toBe(true);
  });

  test('a PARTIAL decomposition is rejected', () => {
    const doc = baseFence();
    doc.net.sub_claims = [honestHalves()[0]];
    expect(validate.fence(doc)).toBe(false);
    expect(errText(validate.fence)).toContain('minItems');
  });

  test('an empty sub_claims array is rejected rather than read as "no claim"', () => {
    const doc = baseFence();
    doc.net.sub_claims = [];
    expect(validate.fence(doc)).toBe(false);
  });

  test('every one of name/mode/enforcement/enforced_by is required', () => {
    for (const key of ['name', 'mode', 'enforcement', 'enforced_by']) {
      const doc = baseFence();
      doc.net.sub_claims = honestHalves();
      delete doc.net.sub_claims[0][key];
      expect({ key, valid: validate.fence(doc) }).toEqual({ key, valid: false });
    }
  });

  test('enforced_by is a CLOSED set, and it is not the enforcement lattice', () => {
    for (const enforcer of ['none', 'peer', 'provider']) {
      const doc = baseFence();
      doc.net.sub_claims = honestHalves();
      doc.net.sub_claims[0].enforced_by = enforcer;
      expect({ enforcer, valid: validate.fence(doc) }).toEqual({ enforcer, valid: true });
    }
    for (const bogus of ['openai', 'anthropic', 'kernel', 'enforced', '']) {
      const doc = baseFence();
      doc.net.sub_claims = honestHalves();
      doc.net.sub_claims[0].enforced_by = bogus;
      expect({ bogus, valid: validate.fence(doc) }).toEqual({ bogus, valid: false });
    }
  });

  test('name is closed to the halves that actually exist', () => {
    const doc = baseFence();
    doc.net.sub_claims = honestHalves();
    doc.net.sub_claims[0].name = 'net-telepathic';
    expect(validate.fence(doc)).toBe(false);
  });

  test('enforcement reuses the parent slat lattice, not a parallel enum', () => {
    for (const e of ['enforced', 'brokered', 'honor']) {
      const doc = baseFence();
      doc.net.sub_claims = honestHalves();
      doc.net.sub_claims[0].enforcement = e;
      expect({ e, valid: validate.fence(doc) }).toEqual({ e, valid: true });
    }
    const doc = baseFence();
    doc.net.sub_claims = honestHalves();
    doc.net.sub_claims[0].enforcement = 'sandboxed';
    expect(validate.fence(doc)).toBe(false);
  });

  test('unknown keys inside a sub-claim are rejected', () => {
    const doc = baseFence();
    doc.net.sub_claims = honestHalves();
    doc.net.sub_claims[0].enforcer = 'peer';
    expect(validate.fence(doc)).toBe(false);
  });

  test('scope accepts a list of targets today and rejects empty strings', () => {
    const doc = baseFence();
    doc.net.sub_claims = honestHalves();
    doc.net.sub_claims[0].scope = ['api.github.com', 'pkg.go.dev'];
    expect(validate.fence(doc)).toBe(true);

    doc.net.sub_claims[0].scope = [''];
    expect(validate.fence(doc)).toBe(false);
  });

  test('sub_claims lives on $defs/slat, so no slat is structurally barred from it', () => {
    const doc = baseFence();
    doc.fs.sub_claims = honestHalves();
    expect(validate.fence(doc)).toBe(true);
  });
});

describe('honor_reason', () => {
  test('the field is OPTIONAL: old profiles still validate unchanged', () => {
    expect(validate.fence(baseFence())).toBe(true);
  });

  test('each of the five values validates on a slat', () => {
    for (const reason of ['unset', 'unbuilt', 'unmeasured', 'underived', 'structural']) {
      const doc = baseFence();
      doc.net.honor_reason = reason;
      expect({ reason, valid: validate.fence(doc) }).toEqual({ reason, valid: true });
    }
  });

  test('honor_reason is a CLOSED set — an unknown word is rejected', () => {
    const doc = baseFence();
    doc.net.honor_reason = 'unknown-word';
    expect(validate.fence(doc)).toBe(false);
    expect(errText(validate.fence)).toContain('enum');
  });

  test('honor_reason validates on a sub-claim too, reusing the same five-value enum', () => {
    const doc = baseFence();
    const halves = honestHalves();
    halves[1].honor_reason = 'unbuilt'; // net-mediated is the honor half
    doc.net.sub_claims = halves;
    expect(validate.fence(doc)).toBe(true);
  });

  test('honor_reason on a sub-claim is the SAME closed set — an unknown word is rejected there too', () => {
    const doc = baseFence();
    const halves = honestHalves();
    halves[1].honor_reason = 'unknown-word';
    doc.net.sub_claims = halves;
    expect(validate.fence(doc)).toBe(false);
  });

  test('an enforced slat may ALSO carry honor_reason at the schema level — the pairing obligation is Go, not JSON', () => {
    const doc = baseFence();
    doc.fs.honor_reason = 'unmeasured'; // fs is enforced in baseFence
    expect(validate.fence(doc)).toBe(true);
  });
});

describe('the asymmetry is the ruling (sample-ref0086 Option B)', () => {
  test('fence-request.v1.json gained NOTHING and still requires exactly five slats', () => {
    const request = readSchema('fence-request.v1.json');
    expect(request.required.sort()).toEqual(['fs', 'ledger', 'net', 'secrets', 'services']);
    expect(JSON.stringify(request.properties)).not.toContain('sub_claim');
  });

  test('a request carrying sub_claims is REFUSED', () => {
    const req = {
      fs: { mode: 'readonly' },
      ledger: { mode: 'none' },
      net: { mode: 'deny', sub_claims: honestHalves() },
      services: { mode: 'deny' },
      secrets: { mode: 'deny' }
    };
    expect(validate.request(req)).toBe(false);
  });
});

describe('envelope.v1.json degenerate-profile conditional survives the addition', () => {
  const envelopeFixture = () => {
    const lines = fs.readFileSync(path.join(schemasDir, 'examples.v2.jsonl'), 'utf8').trim().split(/\r?\n/);
    for (const line of lines) {
      const doc = JSON.parse(line);
      if (doc.envelope_version && doc.fence && doc.fence_basis === 'applied') return doc;
    }
    throw new Error('no applied-fence envelope fixture in examples.v2.jsonl');
  };

  const refusedFixture = () => {
    const lines = fs.readFileSync(path.join(schemasDir, 'examples.v2.jsonl'), 'utf8').trim().split(/\r?\n/);
    for (const line of lines) {
      const doc = JSON.parse(line);
      if (doc.envelope_version && doc.fence && doc.fence_basis === 'refused_ceiling') return doc;
    }
    throw new Error('no refused_ceiling envelope fixture in examples.v2.jsonl');
  };

  test('the fixture itself validates, or nothing below means anything', () => {
    expect(validate.envelope(envelopeFixture())).toBe(true);
  });

  test('a decomposed, fully-determined fence does not trip the unknown branch', () => {
    const doc = envelopeFixture();
    doc.fence.net.sub_claims = honestHalves();
    const ok = validate.envelope(doc);
    expect(errText(validate.envelope)).not.toContain('sub_claims');
    expect(ok).toBe(true);
  });

  test('the unknown-mode implication still fires on a decomposed slat', () => {
    const doc = envelopeFixture();
    doc.fence.net = { mode: 'unknown', enforcement: 'honor', sub_claims: honestHalves() };
    expect(validate.envelope(doc)).toBe(false);
    expect(errText(validate.envelope)).toContain('fence_basis');
    expect(errText(validate.envelope)).not.toContain('sub_claims');
  });

  test('a real refused_ceiling fixture accepts a decomposed unknown slat', () => {
    const doc = refusedFixture();
    doc.fence.net = { mode: 'unknown', enforcement: 'honor', sub_claims: honestHalves() };
    expect(validate.envelope(doc)).toBe(true);
  });
});

describe('schema version convention', () => {
  const SEMVER = /^\d+\.\d+\.\d+$/;
  const COMMENT_VERSION = /^schema-version:\s*(\d+\.\d+\.\d+)\b/;

  // These accepted wire discriminators are not document semver fields.
  // Unknown *_version definitions stay visible to the gate, including omitted
  // type declarations and union types; do not infer exemption from non-string.
  const isCodecDiscriminator = (name, def) => (
    name === 'grant_version' && Number.isInteger(def.const) && def.const > 0 &&
      (def.type === undefined || def.type === 'integer')
  ) || (
    name === 'status_version' && def.type === 'string' && def.pattern === '^v[12]:[0-9a-f]+$'
  ) || (
    name === 'engagement_schema_version' && def.type === 'object' && def.additionalProperties === false &&
      def.properties?.encoding?.const === 'peer.mcp-admitted-row.v1' &&
      typeof def.properties?.version?.const === 'string' &&
      Array.isArray(def.required) && def.required.includes('encoding') && def.required.includes('version')
  ) || (
    // seat_version (4.4.0) names an observed THIRD-PARTY executable's
    // version — null when unknown — never this document's own schema
    // version; its shape has no const/pattern to pin like the others above.
    name === 'seat_version' && Array.isArray(def.type) && def.type.length === 2 &&
      def.type.includes('string') && def.type.includes('null')
  );
  const versionExamplesAreValid = (def) => {
    if (!Array.isArray(def.examples) || def.examples.length === 0) return false;
    if (def.type !== 'object') return def.examples.every((v) => typeof v === 'string' && SEMVER.test(v));
    const properties = def.properties ?? {};
    if (def.additionalProperties !== false || JSON.stringify(Object.keys(properties).sort()) !== '["encoding","version"]' ||
        JSON.stringify([...(def.required ?? [])].sort()) !== '["encoding","version"]' ||
        typeof properties.encoding?.const !== 'string' || properties.encoding.const.length === 0 ||
        typeof properties.version?.const !== 'string' || !SEMVER.test(properties.version.const)) return false;
    const valid = new Ajv2020({ strict: true }).compile(def);
    return def.examples.every((v) => valid(v) && typeof v?.version === 'string' && SEMVER.test(v.version));
  };

  const signalsFor = (schema) => {
    const fields = Object.entries(schema.properties ?? {})
      .filter(([name, def]) => name.endsWith('_version') && !isCodecDiscriminator(name, def))
      .map(([name, def]) => ({ kind: 'field', name, versions: def.examples ?? [] }));
    const comment = typeof schema.$comment === 'string' ? COMMENT_VERSION.exec(schema.$comment) : null;
    return {
      fields,
      comment: comment ? comment[1] : null
    };
  };

  const codecExamples = () => [
    ['grant_version', { const: 2 }],
    ['grant_version', { type: 'integer', const: 2 }],
    ['engagement_schema_version', readSchema('mcp-admitted-row.v1.json').properties.engagement_schema_version]
  ];
  test('codec discriminators do not masquerade as document semver fields', () => {
    for (const [name, def] of codecExamples()) {
      expect(signalsFor({ properties: { [name]: def }, $comment: 'schema-version: 1.0.0' }))
        .toEqual({ fields: [], comment: '1.0.0' });
    }
  });

  test('codec discriminators alone cannot supply a document version', () => {
    for (const [name, def] of codecExamples()) {
      const { fields, comment } = signalsFor({ properties: { [name]: def } });
      expect(fields.length > 0 || comment !== null).toBe(false);
    }
  });

  test('omitted and union string document versions retain valid semver signals', () => {
    for (const def of [
      { const: '1.2.3', examples: ['1.2.3'] },
      { type: ['string'], examples: ['1.2.3'] }
    ]) {
      const signals = signalsFor({ properties: { document_version: def } });
      expect(signals.fields).toEqual([{ kind: 'field', name: 'document_version', versions: ['1.2.3'] }]);
      expect(signals.fields[0].versions.every((version) => SEMVER.test(version))).toBe(true);
      expect(signals.comment).toBeNull();
    }
  });

  test('omitted union and unknown version definitions cannot hide invalid or competing signals', () => {
    for (const def of [
      { const: 'bad-version', examples: ['bad-version'] },
      { type: ['string'], examples: ['bad-version'] },
      { type: 'object', examples: ['bad-version'] },
      { type: 'integer', const: 2, examples: ['bad-version'] },
      { examples: ['bad-version'] }
    ]) {
      const signals = signalsFor({ properties: { document_version: def }, $comment: 'schema-version: 1.0.0' });
      expect(signals.fields).toEqual([{ kind: 'field', name: 'document_version', versions: ['bad-version'] }]);
      expect(signals.fields[0].versions.every((version) => SEMVER.test(version))).toBe(false);
      expect(signals.fields.length > 0 && signals.comment !== null).toBe(true);
    }
  });

  test('string document signals preserve invalid and competing versions', () => {
    const signals = signalsFor({
      properties: { document_version: { type: 'string', examples: ['invalid-semver'] } },
      $comment: 'schema-version: 1.0.0'
    });
    expect(signals.fields).toEqual([{ kind: 'field', name: 'document_version', versions: ['invalid-semver'] }]);
    expect(signals.fields[0].versions.every((version) => SEMVER.test(version))).toBe(false);
    expect(signals.comment).toBe('1.0.0');
    expect(signals.fields.length > 0 && signals.comment !== null).toBe(true);
  });

  test.each(schemaFiles)('%s carries a version signal', (file) => {
    const { fields, comment } = signalsFor(readSchema(file));
    expect(fields.length > 0 || comment !== null).toBe(true);
  });

  test.each(schemaFiles)('%s does not carry TWO competing signals for its own version', (file) => {
    const { fields, comment } = signalsFor(readSchema(file));
    if (comment !== null) {
      expect({ file, fields: fields.map((f) => f.name) }).toEqual({ file, fields: [] });
    }
  });

  test.each(schemaFiles)('%s version values parse as semver', (file) => {
    const { fields, comment } = signalsFor(readSchema(file));
    if (comment !== null) expect(comment).toMatch(SEMVER);
    for (const field of fields) {
      expect({ file, name: field.name, versions: field.versions.length > 0 }).toEqual({
        file, name: field.name, versions: true
      });
      expect(versionExamplesAreValid(readSchema(file).properties[field.name])).toBe(true);
    }
  });

  const versionTuple = () => ({
    type: 'object', additionalProperties: false, required: ['encoding', 'version'],
    properties: { encoding: { const: 'fixture.row.v1' }, version: { const: '2.3.4' } },
    examples: [{ encoding: 'fixture.row.v1', version: '2.3.4' }]
  });

  test('structured document examples satisfy the actual tagged version definition', () => {
    expect(versionExamplesAreValid(versionTuple())).toBe(true);
    for (const examples of [[], ['2.3.4'], [{}], [{version:'2.3.4'}], [{encoding:'wrong',version:'2.3.4'}], [{encoding:'fixture.row.v1',version:'2.3.4',extra:true}], [{encoding:'fixture.row.v1',version:'2.3'}]]) {
      expect(versionExamplesAreValid({...versionTuple(), examples})).toBe(false);
    }
  });

  test('structured document definitions cannot admit an open or ambiguous tuple', () => {
    for (const change of [
      {additionalProperties:true}, {required:['version']},
      {properties:{...versionTuple().properties, extra:{type:'string'}}},
      {properties:{encoding:{const:''},version:{const:'2.3.4'}}},
      {properties:{encoding:{const:'fixture.row.v1'},version:{const:'2.3'}}}
    ]) expect(versionExamplesAreValid({...versionTuple(), ...change})).toBe(false);
  });

  test('scalar semver and fragment signal rules remain explicit', () => {
    expect(versionExamplesAreValid({type:'string', examples:['2.3.4']})).toBe(true);
    for (const examples of [[], ['2.3'], [2], [{}]]) expect(versionExamplesAreValid({type:'string',examples})).toBe(false);
    expect(signalsFor({$comment:'schema-version: 2.3.4'})).toEqual({fields:[],comment:'2.3.4'});
    const competing=signalsFor({$comment:'schema-version: 2.3.4',properties:{schema_version:{examples:['2.3.4']}}});
    expect(competing.fields).toHaveLength(1); expect(competing.comment).toBe('2.3.4');
  });

  test('the $id namespace is frozen: every schema still lives at .v1.json', () => {
    for (const file of schemaFiles) {
      const schema = readSchema(file);
      if (file === 'event.v2.json') continue; // the one deliberate namespace fork
      expect({ file, id: schema.$id }).toEqual({ file, id: `https://peerrobots/schemas/${file}` });
    }
  });

  test('fence.v1.json records 3.2.0 for the honor_reason addition', () => {
    const { comment } = signalsFor(readSchema('fence.v1.json'));
    expect(comment).toBe('3.2.0');
  });
});
