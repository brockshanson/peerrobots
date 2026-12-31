import fs from 'fs';
import path from 'path';

const here = __dirname;
const corpusRoot = path.resolve(here, '../../testdata/replay');
const cases = [
  'fast-single-answer',
  'deadline-before-publication',
  'mixed-panel-repeated-seat-refusal',
  'missing-log-renewed-lease',
  'two-projects-unrelated-alert',
  'changed-answer-page-two',
  'metadata-overview-64-voices',
  'hire-parent-child-only-change-moves-version',
  'status-clock-tick-only-refresh-unchanged'
];

function readCorpus() {
  return cases.map((name) => {
    const file = path.join(corpusRoot, name, 'payload.v1.json');
    return JSON.parse(fs.readFileSync(file, 'utf8'));
  });
}

function continuationCalls(value, found = []) {
  if (Array.isArray(value)) {
    value.forEach((item) => continuationCalls(item, found));
    return found;
  }
  if (!value || typeof value !== 'object') return found;
  if (value.next_call) found.push({ call: value.next_call, actions: value.next_actions });
  Object.values(value).forEach((item) => continuationCalls(item, found));
  return found;
}

describe('replay corpus', () => {
  test('all nine versioned cases are available to non-Go interface readers', () => {
    const docs = readCorpus();
    expect(docs.map((doc) => doc.case)).toEqual(cases);
    for (const doc of docs) {
      expect(doc.replay_version).toBe('peer-replay.v1');
      expect(doc.summary).toEqual(expect.any(String));
      expect(doc.steps.length).toBeGreaterThan(0);
      for (const step of doc.steps) {
        expect(step.permitted_next_actions).toEqual(expect.any(Array));
        expect(step.wire).toEqual(expect.any(Object));
        expect(step.human).toEqual(expect.any(String));
      }
    }
  });

  test('an overview describes each voice once, without provider text or paths', () => {
    const overview = readCorpus().find(doc => doc.case === 'metadata-overview-64-voices')
      .steps[0].wire.structuredContent;
    expect(overview.counts).toEqual({requested: 64, admitted: 64, answered: 64});
    expect(overview.slots).toHaveLength(64);
    expect(new Set(overview.slots.map(slot => slot.engagement_id)).size).toBe(64);
    expect(JSON.stringify(overview)).not.toMatch(/"response_text"|"blob_path"/);
  });

  test('conditional status advances on a child change and stays current on a clock tick', () => {
    const byCase = Object.fromEntries(readCorpus().map(doc => [doc.case, doc.steps.map(s => s.wire.structuredContent)]));
    const [open, done] = byCase['hire-parent-child-only-change-moves-version'];
    expect(open.status_version).not.toEqual(done.status_version);
    expect(done.rows[0].hire_parent.voice_detail[0].state).toBe('idle');
    const [first, later] = byCase['status-clock-tick-only-refresh-unchanged'];
    expect(first.status_version).toBe(later.status_version);
    expect(later.unchanged).toBe(true);
    expect(later.rows).toEqual([]);
    expect(later.freshness.checked_at).not.toBe(first.freshness.checked_at);
  });

  test('replay corpus continuation actions stay executable with peer_result', () => {
    const calls = readCorpus().flatMap((doc) => continuationCalls(doc));
    expect(calls).toHaveLength(1);
    for (const { call, actions } of calls) {
      expect(call).toEqual({
        tool: 'peer_result',
        arguments: expect.objectContaining({
          id: expect.stringMatching(/^eng_/),
          turn: expect.any(Number),
          offset: expect.any(Number),
          max_bytes: expect.any(Number),
          expected_sha256: expect.stringMatching(/^[0-9a-f]{64}$/)
        })
      });
      expect(actions).toEqual([call]);
    }
  });

  test('missing, deadline, and changed-answer states retain their distinct recovery boundaries', () => {
    const byCase = Object.fromEntries(readCorpus().map((doc) => [doc.case, doc]));
    expect(byCase['deadline-before-publication'].steps[0].wire.structuredContent.wait.ended).toBe('deadline');
    expect(byCase['missing-log-renewed-lease'].steps[0].wire.structuredContent.event_log_missing).toBe(true);
    expect(byCase['missing-log-renewed-lease'].steps[0].wire.structuredContent.rows[0].lease.renewal_count).toBe(7);
    expect(byCase['changed-answer-page-two'].steps[1].wire.isError).toBe(true);
    expect(byCase['changed-answer-page-two'].steps[1].human).toMatch(/stale continuation/);
  });
});
