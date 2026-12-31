import { describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import fs from 'fs';
import path from 'path';

const repoRoot = path.resolve(process.cwd());
const schema = JSON.parse(fs.readFileSync(path.join(repoRoot, 'schemas', 'judge.v1.json'), 'utf8'));
const examples = fs.readFileSync(path.join(repoRoot, 'schemas', 'examples-judge.v1.jsonl'), 'utf8')
  .trim()
  .split(/\r?\n/)
  .map((line) => JSON.parse(line));
const validate = new Ajv2020({ allErrors: true, strictTypes: false, strictRequired: false }).compile(schema);
const changed = (index, change) => {
  const doc = JSON.parse(JSON.stringify(examples[index]));
  change(doc);
  return validate(doc);
};

describe('judge.v1.json', () => {
  test('every example Build emits validates', () => {
    expect(examples.map((e) => [e.status, e.verdict])).toEqual([
      ['parsed', 'revise'], ['parsed', 'accept'], ['unparseable', null], ['no_answer', null],
    ]);
    for (const example of examples) {
      expect([validate(example), validate.errors]).toEqual([true, null]);
    }
  });

  test('a failed parse can never carry a verdict', () => {
    expect(changed(2, (d) => { d.verdict = 'accept'; })).toBe(false);
    expect(changed(2, (d) => { d.checks = []; })).toBe(false);
    expect(changed(2, (d) => { delete d.error; })).toBe(false);
    expect(changed(1, (d) => { d.error = 'x'; })).toBe(false);
    expect(changed(1, (d) => { d.verdict = null; })).toBe(false);
  });

  test('a check keeps its shape', () => {
    for (const change of [
      (c) => { c.result = 'wrong'; },
      (c) => { c.line = 0; },
      (c) => { c.reason = ''; },
      (c) => { delete c.file; },
      (c) => { c.extra = 1; },
    ]) {
      expect(changed(0, (d) => change(d.checks[0]))).toBe(false);
    }
  });
});
