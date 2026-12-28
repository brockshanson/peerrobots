import { beforeAll, afterAll, describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { spawnSync } from 'child_process';

let validate, outputs, dumpDir;
beforeAll(() => {
  const ajv = new Ajv2020({ allErrors: true });
  validate = ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-ledger-output.v1.json', 'utf8')));
  dumpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'peer-ledger-json-'));
  const result = spawnSync('go', ['test', './cmd/peer', '-run', '^TestLedgerJSON(RowsKeepDenominatorsAndSkipMeter|MissingRootEmptyWithoutMutation)$', '-count=1', '-json'], {
    env: { ...process.env, PEER_TEST_GEMINI_FENCE_PROBES: '0', PEER_TEST_LEDGER_JSON_DUMP_DIR: dumpDir }, encoding: 'utf8', timeout: 120000
  });
  if (result.status !== 0) throw new Error(`${result.stdout}\n${result.stderr}`);
  const families = result.stdout.trim().split('\n').map(JSON.parse).filter((row) => row.Action === 'pass' && row.Test && !row.Test.includes('/'));
  if (families.length !== 2) throw new Error(`expected 2 public ledger test families, got ${families.length}`);
  outputs = Object.fromEntries(fs.readdirSync(dumpDir).map((name) => [name, JSON.parse(fs.readFileSync(path.join(dumpDir, name), 'utf8'))]));
  if (Object.keys(outputs).length !== 4) throw new Error(`expected 4 runtime outputs, got ${Object.keys(outputs).length}`);
}, 120000);
afterAll(() => { if (dumpDir) fs.rmSync(dumpDir, { recursive: true, force: true }); });

describe('peer ledger JSON summary schema', () => {
  test('validates public-handler and checked-in empty/mixed examples', () => {
    const examples = fs.readFileSync('schemas/examples-peer-ledger-output.v1.jsonl', 'utf8').trim().split('\n').map(JSON.parse);
    expect(examples).toHaveLength(2);
    for (const value of [...Object.values(outputs), ...examples]) {
      if (!validate(value)) throw new Error(JSON.stringify(validate.errors));
      expect(validate(value)).toBe(true);
    }
    expect(outputs['empty-seats.json']).toEqual([]);
    expect(outputs['seats.json'][0].burn_units.value).toBe(32.5);
    expect(outputs['seats.json'][0].input_output).toEqual({ value: 26, measured: 1, unmeasured: 1 });
    expect(outputs['seats.json'][1].input_output).toEqual({ value: 0, measured: 0, unmeasured: 1 });
  });
  test('rejects erased denominator/null-array and scalar-type contradictions', () => {
    const row = outputs['seats.json'][0];
    const negatives = [null, { rows: [row] }, [{ ...row, flags: null }], [{ ...row, measured_turns: -1 }], [{ ...row, input_output: { ...row.input_output, value: 'unknown' } }], [{ ...row, input_output: { value: 26, measured: 1 } }], [{ ...row, weighted: { ...row.weighted, unmeasured: -1 } }], [{ ...row, burn_units: { ...row.burn_units, value: '32.5' } }], [{ ...row, extra_total: 99 }]];
    for (const value of negatives) expect(validate(value)).toBe(false);
  });
  test('accepts future pools but rejects malformed pool names', () => {
    const row = outputs['seats.json'][0];
    expect(validate([{ ...row, pool: 'fourth-seat' }])).toBe(true);
    for (const invalid of ['Fourth', 'fourth_seat', '4th-seat']) {
      expect(validate([{ ...row, pool: invalid }])).toBe(false);
    }
  });
});
