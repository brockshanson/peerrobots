import { describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import path from 'path';

const pythonTests = path.resolve(process.cwd(), 'tests/unit/mutate_engine_env_test.py');

function runPythonTest(name) {
  return spawnSync('python3', [pythonTests, `MutationRunnerEnvironmentTests.${name}`], {
    encoding: 'utf8',
    timeout: 120000,
  });
}

describe('mutation engine compiler receipts', () => {
  test('explicit Go build failure retains its compiler diagnostic', () => {
    const result = runPythonTest('test_build_failed_go_mutant_has_a_distinct_non_proof_result');
    expect(result.status).toBe(0, result.stderr + result.stdout);
  });

  test('all-refused probes do not hide another package failure', () => {
    const result = runPythonTest('test_all_refused_probe_does_not_make_another_package_green');
    expect(result.status).toBe(0, result.stderr + result.stdout);
  });
});
