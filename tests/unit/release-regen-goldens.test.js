import { afterEach, describe, expect, test } from '@jest/globals';
import { execFileSync, spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';

const source = process.cwd();
const roots = [];
const git = (repo, ...args) => execFileSync('/usr/bin/git', ['-C', repo, ...args], { encoding: 'utf8', env: { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1', GIT_NO_REPLACE_OBJECTS: '1' } }).trim();
function put(file, text, executable = false) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, text, { mode: executable ? 0o755 : 0o644 });
}
function fixture(realHelper = false) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'peer-regen-test-')); roots.push(tmp);
  const repo = path.join(tmp, 'repo'); fs.mkdirSync(repo);
  git(repo, 'init', '-q'); git(repo, 'config', 'user.name', 'Fixture'); git(repo, 'config', 'user.email', 'fixture@example.invalid');
  for (const name of ['tools/release/regen-goldens.sh', ...(realHelper ? ['demos/build-fixture.sh', 'demos/lib/stub-codex'] : [])]) {
    put(path.join(repo, name), fs.readFileSync(path.join(source, name)), true);
  }
  put(path.join(repo, 'tracked'), 'first\n');
  put(path.join(repo, 'demos/expected/frame.txt'), 'old\n');
  if (!realHelper) {
    put(path.join(repo, 'demos/build-fixture.sh'), `#!/usr/bin/env bash
set -eu
printf '%s\\n' "$PEER_DEMO_TAG" "$PEER_DEMO_MAIN_REF" "$PEER_DEMO_EXPECTED_SHA" > "$E4_LOG"
for dest in src src-main; do
  /usr/bin/git clone -q --no-hardlinks "$PWD" "$PEER_DEMO_ROOT/$dest"
  /usr/bin/git -C "$PEER_DEMO_ROOT/$dest" checkout -q --detach "$PEER_DEMO_MAIN_REF"
done
case "\${E4_MODE:-}" in
  moved) /usr/bin/git tag -f candidate "$E4_OTHER_SHA" >/dev/null ;;
  checkout) /usr/bin/git -C "$PEER_DEMO_ROOT/src-main" checkout -q --detach "$E4_OTHER_SHA" ;;
  dirty) printf tampered > "$PEER_DEMO_ROOT/src/tracked" ;;
  source-head) /usr/bin/git checkout -q --detach "$E4_OTHER_SHA" ;;
  source-dirty) printf tampered > tracked ;;
  source-untracked) printf unexpected > new-file ;;
  source-hidden) /usr/bin/git update-index --assume-unchanged tracked; printf hidden > tracked ;;
  source-status-error) /usr/bin/git config core.bare true ;;
esac
`, true);
    put(path.join(repo, 'demos/verify.sh'), `#!/usr/bin/env bash
set -eu
printf 'verify %s\\n' "\${1:-check}" >> "$E4_LOG"
[ "\${1:-}" != --update ] || printf 'new\\n' > demos/expected/frame.txt
`, true);
  }
  git(repo, 'add', '.'); git(repo, 'commit', '-qm', 'fixture one');
  const sha = git(repo, 'rev-parse', 'HEAD'); git(repo, 'tag', 'candidate'); git(repo, 'tag', '-am', 'annotated candidate', 'annotated');
  put(path.join(repo, 'tracked'), 'second\n'); git(repo, 'add', '.'); git(repo, 'commit', '-qm', 'fixture two');
  const other = git(repo, 'rev-parse', 'HEAD');
  git(repo, 'checkout', '-q', '--detach', sha);
  const root = path.join(tmp, 'sandbox'); fs.mkdirSync(root); put(path.join(root, 'sentinel'), 'keep\n');
  const log = path.join(tmp, 'calls');
  const env = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1', PEER_DEMO_ROOT: root, E4_LOG: log, E4_OTHER_SHA: other };
  return { tmp, repo, sha, other, root, log, env };
}
function run(f, args = ['candidate'], extra = {}) {
  return spawnSync('bash', [path.join(f.repo, 'tools/release/regen-goldens.sh'), ...args], { cwd: f.repo, encoding: 'utf8', env: { ...f.env, ...extra } });
}
function refusedBeforeWrite(f, result) {
  expect(result.status).not.toBe(0);
  expect(fs.readFileSync(path.join(f.root, 'sentinel'), 'utf8')).toBe('keep\n');
  expect(fs.existsSync(f.log)).toBe(false);
  expect(fs.readFileSync(path.join(f.repo, 'demos/expected/frame.txt'), 'utf8')).toBe('old\n');
}
afterEach(() => { for (const root of roots.splice(0)) fs.rmSync(root, { recursive: true, force: true }); });

describe('release transcript regeneration', () => {
  test('requires one explicit existing commit tag before writes', () => {
    for (const args of [[], ['candidate', 'extra'], ['missing'], ['HEAD'], ['master'], ['candidate^{}'], ['refs/tags/candidate']]) {
      const f = fixture(); refusedBeforeWrite(f, run(f, args));
    }
    const f = fixture(); refusedBeforeWrite(f, run(f, [f.sha]));
    const blob = git(f.repo, 'rev-parse', 'HEAD:tracked'); git(f.repo, 'tag', 'blob', blob);
    refusedBeforeWrite(f, run(f, ['blob']));
  });
  test('refuses a different clean HEAD before fixture or golden writes', () => {
    const f = fixture(); git(f.repo, 'checkout', '-q', '--detach', f.other);
    const result = run(f); refusedBeforeWrite(f, result);
    expect(result.stderr).toContain('check out the candidate commit');
  });
  test('refuses tracked and untracked dirt despite hiding configuration', () => {
    for (const kind of ['tracked', 'untracked', 'assume', 'skip']) {
      const f = fixture();
      git(f.repo, 'config', 'status.showUntrackedFiles', 'no'); git(f.repo, 'config', 'diff.ignoreSubmodules', 'all');
      if (kind === 'untracked') put(path.join(f.repo, 'new-file'), 'new');
      else {
        if (kind === 'assume') git(f.repo, 'update-index', '--assume-unchanged', 'tracked');
        if (kind === 'skip') git(f.repo, 'update-index', '--skip-worktree', 'tracked');
        put(path.join(f.repo, 'tracked'), 'dirty');
      }
      refusedBeforeWrite(f, run(f));
    }
  });
  test('fails closed when source status cannot be inspected', () => {
    const f = fixture(); git(f.repo, 'config', 'core.bare', 'true');
    const result = run(f); refusedBeforeWrite(f, result);
    expect(result.stderr).toContain('cannot inspect source cleanliness');
  });
  test('preserves the tag name and freezes both sources for lightweight and annotated tags', () => {
    for (const tag of ['candidate', 'annotated']) {
      const f = fixture();
      // Replacement objects must not silently substitute another source tree.
      git(f.repo, 'replace', f.sha, f.other);
      const result = run(f, [tag]);
      expect(result.status).toBe(0);
      expect(fs.readFileSync(f.log, 'utf8')).toBe(`${tag}\n${f.sha}\n${f.sha}\nverify --update\nverify check\n`);
      expect(git(path.join(f.root, 'src'), 'rev-parse', 'HEAD')).toBe(f.sha);
      expect(git(path.join(f.root, 'src-main'), 'rev-parse', 'HEAD')).toBe(f.sha);
      expect(fs.readFileSync(path.join(f.root, 'src/tracked'), 'utf8')).toBe('first\n');
      expect(result.stdout).toContain(`Frozen commit (peer and peer-setup): ${f.sha}`);
      expect(result.stdout).toContain('+new');
    }
  });
  test('rechecks original checkout custody after fixture build before recording', () => {
    for (const mode of ['source-head', 'source-dirty', 'source-untracked', 'source-hidden', 'source-status-error']) {
      const f = fixture(); const result = run(f, ['candidate'], { E4_MODE: mode });
      expect(result.status).not.toBe(0);
      expect(fs.readFileSync(f.log, 'utf8')).not.toContain('verify');
      expect(fs.readFileSync(path.join(f.repo, 'demos/expected/frame.txt'), 'utf8')).toBe('old\n');
      expect(result.stderr).toMatch(/check out the candidate commit|changes present|flags must be cleared|cannot inspect source cleanliness/);
    }
  });
  test('refuses moved tags, wrong checkouts and dirty checkouts before recording', () => {
    for (const mode of ['moved', 'checkout', 'dirty']) {
      const f = fixture(); const result = run(f, ['candidate'], { E4_MODE: mode });
      expect(result.status).not.toBe(0);
      expect(fs.readFileSync(f.log, 'utf8')).not.toContain('verify');
      expect(fs.readFileSync(path.join(f.repo, 'demos/expected/frame.txt'), 'utf8')).toBe('old\n');
    }
  });
});

function realBoundary(f, mode = '', overrides = {}) {
  const bin = path.join(f.tmp, 'bin'); fs.mkdirSync(bin);
  put(path.join(bin, 'go'), '#!/usr/bin/env bash\n[ "$1" = env ] && { printf /tmp/offline-module-cache; exit 0; }\necho forbidden-build >> "$E4_LOG"; exit 99\n', true);
  put(path.join(bin, 'make'), '#!/usr/bin/env bash\nprintf "make\\n" >> "$E4_LOG"\n/usr/bin/git -C "$PEER_DEMO_ROOT/src" rev-parse HEAD >> "$E4_LOG"\n/usr/bin/git -C "$PEER_DEMO_ROOT/src-main" rev-parse HEAD >> "$E4_LOG"\nexit 73\n', true);
  put(path.join(bin, 'git'), `#!/usr/bin/env bash
/usr/bin/git "$@" || exit $?
case "$*" in
  *'checkout --quiet --detach'*)
    if [ "$2" = "$PEER_DEMO_ROOT/src-main" ]; then
      case "\${E4_MODE:-}" in
        moved) /usr/bin/git -C "$E4_REPO" tag -f candidate "$E4_OTHER_SHA" >/dev/null ;;
        checkout) /usr/bin/git -C "$2" checkout -q --detach "$E4_OTHER_SHA" ;;
      esac
    fi ;;
esac
`, true);
  return spawnSync('bash', [path.join(f.repo, 'demos/build-fixture.sh')], { cwd: f.repo, encoding: 'utf8', env: { ...f.env, PATH: `${bin}:${process.env.PATH}`, PEER_DEMO_TAG: 'candidate', PEER_DEMO_MAIN_REF: f.sha, PEER_DEMO_EXPECTED_SHA: f.sha, E4_MODE: mode, E4_REPO: f.repo, ...overrides } });
}
describe('real demo helper release boundary (no build or provider)', () => {
  test('accepts the tag name with both exact sources before first make', () => {
    const f = fixture(true); const result = realBoundary(f);
    expect(result.status).toBe(73); // Fake make deliberately stops before installing.
    expect(fs.readFileSync(f.log, 'utf8')).toBe(`make\n${f.sha}\n${f.sha}\n`);
  });
  test('rejects SHA-as-tag and preexisting source mismatch without erasing fixture', () => {
    for (const overrides of [{ PEER_DEMO_TAG: 'SHA' }, { PEER_DEMO_EXPECTED_SHA: 'wrong' }, { PEER_DEMO_MAIN_REF: 'HEAD' }]) {
      const f = fixture(true);
      if (overrides.PEER_DEMO_TAG === 'SHA') overrides.PEER_DEMO_TAG = f.sha;
      refusedBeforeWrite(f, realBoundary(f, '', overrides));
    }
  });
  test('rejects moved tag and wrong checkout before any build', () => {
    for (const mode of ['moved', 'checkout']) {
      const f = fixture(true); const result = realBoundary(f, mode);
      expect(result.status).toBe(1);
      expect(result.stderr).toMatch(/moved during fixture checkout|does not equal expected commit/);
      expect(fs.existsSync(f.log)).toBe(false);
    }
  });
});
