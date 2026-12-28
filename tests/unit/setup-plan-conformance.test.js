import { beforeAll, describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import addFormats from 'ajv-formats';
import fs from 'fs';
import path from 'path';

const repoRoot = path.resolve(process.cwd());
const schemaPath = path.join(repoRoot, 'schemas', 'setup-plan.v1.json');
const fixturePath = path.join(repoRoot, 'schemas', 'examples-setup-plan.v1.jsonl');

const schema = JSON.parse(fs.readFileSync(schemaPath, 'utf8'));
const fixtures = fs.readFileSync(fixturePath, 'utf8')
  .trim()
  .split(/\r?\n/)
  .filter((line) => line.length > 0)
  .map((line) => JSON.parse(line));

let validate;

beforeAll(() => {
  const ajv = new Ajv2020({ allErrors: true, strictTypes: false });
  addFormats(ajv);
  validate = ajv.compile(schema);
});

describe('setup-plan.v1.json', () => {
  test('the fixture file is not empty', () => {
    expect(fixtures.length).toBeGreaterThan(0);
  });

  test.each(fixtures.map((f, i) => [i, f.preset, f]))(
    'fixture %i (preset %s) validates',
    (_i, _preset, plan) => {
      const ok = validate(plan);
      if (!ok) {
        throw new Error(`plan failed validation:\n${JSON.stringify(validate.errors, null, 2)}`);
      }
      expect(ok).toBe(true);
    }
  );

  test('an undescribed top-level field is rejected', () => {
    const plan = { ...fixtures[0], surprise_field: 'x' };
    expect(validate(plan)).toBe(false);
  });

  test('an undescribed step field is rejected', () => {
    const plan = JSON.parse(JSON.stringify(fixtures[0]));
    plan.steps[0].surprise_field = 'x';
    expect(validate(plan)).toBe(false);
  });

  test('a non-sha256 digest is rejected', () => {
    expect(validate({ ...fixtures[0], digest: 'not-a-digest' })).toBe(false);
    expect(validate({ ...fixtures[0], digest: 'ABC123'.repeat(11) })).toBe(false);
  });

  test('an unknown state is rejected', () => {
    const plan = JSON.parse(JSON.stringify(fixtures[0]));
    plan.detection.hosts[0].state = 'probably-fine';
    expect(validate(plan)).toBe(false);
  });

  test('an unknown effect is rejected', () => {
    const plan = JSON.parse(JSON.stringify(fixtures[0]));
    plan.steps[0].effect = 'delete';
    expect(validate(plan)).toBe(false);
  });

  test('an unknown preset is rejected', () => {
    expect(validate({ ...fixtures[0], preset: 'everything' })).toBe(false);
  });

  test('capability pattern admits a new host but not nonsense', () => {
    const plan = JSON.parse(JSON.stringify(fixtures[0]));
    plan.capabilities = ['runtime', 'bridge.somenewhost'];
    plan.steps = plan.steps.filter((s) => s.capability === 'runtime');
    expect(validate(plan)).toBe(true);

    plan.capabilities = ['bridge.'];
    expect(validate(plan)).toBe(false);
  });

  test('a required field cannot be omitted', () => {
    const plan = JSON.parse(JSON.stringify(fixtures[0]));
    delete plan.recommended_reason;
    expect(validate(plan)).toBe(false);
  });
});
