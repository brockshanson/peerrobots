import { execFileSync } from 'child_process';

export function hasGit(repoRoot) {
  const verdict = process.env.PEER_TEST_GIT_PRESENT;
  if (verdict !== undefined) {
    if (verdict === '1') return true;
    if (verdict === '0') return false;
    throw new Error(`PEER_TEST_GIT_PRESENT must be "0" or "1" if set, got: ${JSON.stringify(verdict)}`);
  }
  try {
    execFileSync('git', ['-C', repoRoot, 'rev-parse', '--is-inside-work-tree'], {
      stdio: ['ignore', 'pipe', 'pipe']
    });
    return true;
  } catch {
    return false;
  }
}

export function gitTest(testFn, repoRoot, name, fn, timeout) {
  if (hasGit(repoRoot)) {
    testFn(name, fn, timeout);
    return;
  }
  if (process.env.PEER_TEST_REQUIRE_GIT === '1') {
    testFn(
      name,
      () => {
        throw new Error(
          `PEER_TEST_REQUIRE_GIT=1: refusing to skip a git-dependent test — no .git found under ${repoRoot}`
        );
      },
      timeout
    );
    return;
  }
  testFn.skip(`${name} [skipped: no .git in this checkout]`, fn, timeout);
}
