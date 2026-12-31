import { describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import path from 'path';

const pythonTests = path.resolve(process.cwd(), 'tests/unit/mutate_engine_shared_build_test.py');

function proves(name) {
  const result = spawnSync('python3', [pythonTests, `SharedBuildTests.${name}`], {
    encoding: 'utf8',
    timeout: 170000,
  });
  if (result.status !== 0) throw new Error(result.stderr + result.stdout);
  expect(result.status).toBe(0);
}

describe('shared mutation build', () => {
  test('gives every mutant the verdict a rebuild gives it', () => {
    proves('test_every_verdict_matches_a_rebuild');
  }, 180000);

  test('says so when a changed tree turns the shared build off', () => {
    proves('test_a_changed_tree_turns_the_shared_build_off_and_says_so');
  }, 180000);

  test('says so when the shared build fails', () => {
    proves('test_a_build_that_fails_says_the_shared_build_is_off');
  }, 180000);

  test('tries a test that failed under load again once the tests have ended', () => {
    proves('test_a_test_that_failed_under_load_is_tried_again_in_the_shared_build');
  }, 180000);

  test('gives a test that failed under load a full turn next', () => {
    proves('test_a_test_that_failed_under_load_gets_a_full_turn_next');
  });

  test('credits only a clean kill', () => {
    proves('test_only_a_clean_kill_is_credited');
  });

  test('keeps its kills only while git merely locked the build tree', () => {
    proves('test_the_build_tree_may_only_be_locked');
  });

  test('repairs a checkout only when a test just added to it', () => {
    proves('test_a_checkout_is_repaired_only_when_a_test_just_added_to_it');
  });
});
