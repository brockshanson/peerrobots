import { describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import fs from 'fs';
import path from 'path';

const repoRoot = path.resolve(process.cwd());
const schema = JSON.parse(fs.readFileSync(path.join(repoRoot, 'schemas', 'findings.v1.json'), 'utf8'));
const examples = fs.readFileSync(path.join(repoRoot, 'schemas', 'examples-findings.v1.jsonl'), 'utf8')
  .trim()
  .split(/\r?\n/)
  .map((line) => JSON.parse(line));
const validate = new Ajv2020({ allErrors: true, strictTypes: false }).compile(schema);
const clone = (value) => JSON.parse(JSON.stringify(value));

describe('findings.v1.json', () => {
  test('every example Build emits validates', () => {
    expect(examples.map((e) => e.status)).toEqual(['parsed', 'parsed', 'unparseable', 'no_answer']);
    for (const example of examples) {
      expect([validate(example), validate.errors]).toEqual([true, null]);
    }
  });

  test('a failed parse can never read as a clean result', () => {
    const unparseable = clone(examples[2]);
    unparseable.findings = [];
    expect(validate(unparseable)).toBe(false);
    const noError = clone(examples[2]);
    delete noError.error;
    expect(validate(noError)).toBe(false);
    const parsedWithError = clone(examples[1]);
    parsedWithError.error = 'x';
    expect(validate(parsedWithError)).toBe(false);
    const parsedWithoutResponse = clone(examples[1]);
    parsedWithoutResponse.response = null;
    expect(validate(parsedWithoutResponse)).toBe(false);
  });

  test('a finding keeps its shape', () => {
    for (const mutate of [
      (f) => { f.severity = 'urgent'; },
      (f) => { f.line = 0; },
      (f) => { f.claim = ''; },
      (f) => { delete f.file; },
      (f) => { f.extra = 1; },
    ]) {
      const doc = clone(examples[0]);
      mutate(doc.findings[0]);
      expect(validate(doc)).toBe(false);
    }
  });
});
