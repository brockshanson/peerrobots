import { describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import path from 'path';

const pythonTests = path.resolve(process.cwd(), 'tests/unit/mutate_engine_speed_test.py');

function runPythonTest(name) {
  return spawnSync('python3', [pythonTests, `MutationEngineSpeedTests.${name}`], {
    encoding: 'utf8',
    timeout: 120000,
  });
}

function proves(name) {
  const result = runPythonTest(name);
  if (result.status !== 0) throw new Error(result.stderr + result.stdout);
  expect(result.status).toBe(0);
}

describe('mutation speed mechanisms', () => {
  test('slots replace Git admin state before a stable path is reused', () => {
    proves('test_slot_reuse_replaces_worktree_and_git_administration_at_its_stable_path');
  });

  test('slot refresh leaves the pool available to other workers', () => {
    proves('test_slot_refresh_does_not_hold_the_pool_lock');
  });

  test('a refresh exception retires its reserved slot', () => {
    proves('test_slot_refresh_exception_retires_the_reserved_holder');
  });

  test('a slot that fails clean verification is retired before retry', () => {
    proves('test_slot_that_fails_clean_verification_is_retired_before_retry');
  });

  test('a bad -run selection falls back to the whole package', () => {
    proves('test_bad_run_pattern_falls_back_to_the_whole_package');
  });

  test('nested floor tests reuse the outer Go cache', () => {
    proves('test_jest_runner_forwards_the_outer_go_cache_to_nested_floor');
  });

  test('a timed-out runner kills its whole process group', () => {
    proves('test_runner_timeout_kills_the_entire_process_group');
  });

  test('a normally exiting runner cannot leave a child in its slot', () => {
    proves('test_runner_normal_exit_kills_a_lingering_child_before_slot_reuse');
  });

  test('a child holding inherited streams cannot make a completed runner time out', () => {
    proves('test_runner_returns_when_a_child_keeps_the_parent_standard_streams_open');
  });

  test('a runner owns a group without detaching its nested session', () => {
    proves('test_runner_owns_a_process_group_without_becoming_a_session_leader');
  });

  test('the runner interrupt lock is reentrant for its signal handler', () => {
    proves('test_runner_interrupt_lock_is_reentrant_for_the_signal_handler');
  });

  test('an engine interrupt kills registered runner process groups', () => {
    proves('test_runner_interrupt_kills_registered_runner_process_groups');
  });

  test('an interrupt keeps killing groups after one permission error', () => {
    proves('test_interrupt_kills_remaining_groups_after_one_permission_error');
  });

  test('a refused kill passes on macOS only when the group has ended', () => {
    proves('test_a_refused_kill_passes_on_macos_only_when_the_group_has_ended');
  });

  test('a main-thread runner registers before a pending interrupt can run', () => {
    proves('test_runner_registers_a_main_thread_child_before_delivering_a_pending_interrupt');
  });

  test('runner process-group isolation requires a supported Python', () => {
    proves('test_runner_refuses_posix_process_group_isolation_on_old_python');
  });

  test('a runner communicate exception kills its process group', () => {
    proves('test_runner_exception_kills_its_process_group');
  });

  test('a runner exception retires its slot before reuse', () => {
    proves('test_runner_exception_retires_the_slot_before_it_can_be_reused');
  });

  test('Go -run patterns quote expected tests and subtests literally', () => {
    proves('test_go_run_pattern_derives_literal_test_and_subtest_selection');
  });

  test('whole-package mode suppresses selective Go execution', () => {
    proves('test_full_package_mode_disables_selective_go_runs_and_baseline_selection');
  });

  test('tagged Go entries pass their build tags and get their own baseline', () => {
    proves('test_tagged_go_entries_pass_their_tags_and_get_their_own_baseline');
  });

  test('selective Go baselines and mutants use the identical -run pattern', () => {
    proves('test_selective_go_baseline_and_mutant_use_the_identical_run_pattern');
  });

  test('uncached Go mutants pass expect_fail to their selective runner', () => {
    proves('test_uncached_go_mutant_passes_expect_fail_to_the_selective_runner');
  });

  test('each uncached mutant reports elapsed time', () => {
    proves('test_each_uncached_mutant_reports_elapsed_time');
  });

  test('cache retains clean kills and invalidates every declared key input', () => {
    proves('test_cache_keeps_only_clean_kills_and_invalidates_every_declared_input');
  });

  test('cache keys fingerprint the current mutated-file contents', () => {
    proves('test_cache_key_changes_when_the_mutated_file_contents_change');
  });

  test('last-green chooses the newest clean ancestor and refuses blocked mode', () => {
    proves('test_last_green_chooses_the_nearest_clean_ancestor_and_refuses_blocked_mode');
  });

  test('last-green independently rejects every nonreceipt fixture', () => {
    proves('test_last_green_rejects_each_nonreceipt_fixture_independently');
  });

  test('whole-package Go baselines union packages unless serialized', () => {
    proves('test_whole_package_go_baselines_union_packages_unless_serialized');
  });

  test('union baselines fail closed when their evidence is incomplete', () => {
    proves('test_union_baseline_fails_closed_for_missing_events_build_failure_dirty_tree_and_import_mismatch');
  });

  test('a mutant starts as soon as its own baseline is green', () => {
    proves('test_a_mutant_starts_as_soon_as_its_own_baseline_is_green');
  });

  test('jest runs only the registered test, by its exact name', () => {
    proves('test_jest_runs_only_the_registered_test_by_its_exact_name');
  });

  test('jest runs the whole file when the registered test did not run', () => {
    proves('test_jest_runs_the_whole_file_when_the_registered_test_did_not_run');
  });

  test('parallel baselines never overlap on one package or spec file', () => {
    proves('test_parallel_baselines_never_overlap_on_one_target');
  });
});
