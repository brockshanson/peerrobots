import { describe, expect, test } from '@jest/globals';
import Ajv2020 from 'ajv/dist/2020';
import addFormats from 'ajv-formats';
import fs from 'fs';
import path from 'path';
import runs from '../../tools/mcp-inspector/runs.cjs';

const ajv = new Ajv2020({ allErrors: true, strictTypes: false });
addFormats(ajv);
for (const name of ['fence.v1.json', 'envelope.v1.json', 'peer-result.v1.json', 'peer-ask-output.v1.json', 'peer-status.v1.json']) {
  ajv.addSchema(JSON.parse(fs.readFileSync(path.join(process.cwd(), 'schemas', name), 'utf8')));
}
const validate = ajv.getSchema('https://peerrobots/schemas/peer-status.v1.json');

describe('inspector sample runs', () => {
  test('a hire with no successful copy keeps the failure and has no winner', () => {
    const row = runs.status('failedhire', runs.RUNS.failedhire.id, 100).rows[0];
    expect(row.state).toBe('error');
    expect(row.hire_parent.winner_engagement_id).toBeNull();
    expect(row.hire_parent.gate_source).toBeUndefined();
    expect(row.hire_parent.voice_detail.map(v => v.state)).toEqual(['error', 'error']);
  });

  test.each(Object.keys(runs.RUNS))('%s is what peer status may emit', (name) => {
    const run = runs.RUNS[name];
    for (const t of [0, 5, 64, 100, 190, 450, 600]) {
      for (const id of [run.id, ...run.voices.map((v) => v.id)]) {
        validate(runs.status(name, id, t));
        expect({ id, t, errors: validate.errors }).toEqual({ id, t, errors: null });
      }
    }
  });
});
