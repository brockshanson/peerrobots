import fs from 'fs';
import path from 'path';

const repoRoot = process.cwd();
const settingsPath = path.join(repoRoot, '.claude', 'settings.json');
const fixturePath = path.join(repoRoot, 'internal', 'peer', 'driver', 'harness', 'testdata', 'workflow-hook-pair-2026-08-05.jsonl');

const describeSettings = fs.existsSync(settingsPath) ? describe : describe.skip;

describeSettings('Workflow boundary hook wiring [skipped without .claude/settings.json]', () => {
  test('wires only the Workflow pre/post commands without altering Agent matching', () => {
    const settings = JSON.parse(fs.readFileSync(settingsPath, 'utf8'));
    const pre = settings.hooks.PreToolUse.filter((entry) => entry.matcher === 'Workflow');
    const post = settings.hooks.PostToolUse.filter((entry) => entry.matcher === 'Workflow');

    expect(pre).toHaveLength(1);
    expect(pre[0].hooks).toEqual([{ type: 'command', command: 'peer harness workflow-pretooluse' }]);
    expect(post).toHaveLength(1);
    expect(post[0].hooks).toEqual([{ type: 'command', command: 'peer harness workflow-posttooluse' }]);
    expect(settings.hooks.PreToolUse.filter((entry) => entry.matcher === 'Agent')).toHaveLength(0);
  });
});

describe('Workflow boundary hook wiring fixture', () => {
  test('the committed fixture is the current wrapped Workflow pre/post pair', () => {
    const records = fs.readFileSync(fixturePath, 'utf8').trim().split('\n').map((line) => JSON.parse(line));

    expect(records).toHaveLength(2);
    for (const record of records) {
      expect(record).toEqual(expect.objectContaining({
        timestamp: expect.any(String),
        session_id: expect.any(String),
        event_type: expect.any(String),
        sequence_number: expect.any(Number),
        project_dir: expect.any(String),
        data: expect.any(Object),
      }));
      expect(record.data.tool_info.tool_name).toBe('Workflow');
      expect(record.data.input.tool_name).toBe('Workflow');
    }
    expect(records.map((record) => record.event_type)).toEqual(['pre_tool_use', 'post_tool_use']);
    expect(records[0].data.input.tool_use_id).toBe('toolu_01GqrtDFUFRJcwC8HqCDUtTr');
    expect(records[1].data.input.tool_use_id).toBe(records[0].data.input.tool_use_id);
    expect(records[1].data.input.tool_response).toEqual(expect.objectContaining({
      status: 'async_launched',
      taskId: 'wuakq9szz',
      taskType: 'local_workflow',
      workflowName: 'hook-coverage-probe',
      runId: 'wf_00c90398-0c6',
      transcriptDir: expect.any(String),
    }));
  });
});
