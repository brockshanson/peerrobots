/**
 * build-fixture-repo.js — scaffolds a tiny, throwaway git repository that
 * `tools/floor/floor.sh --repo-root <it>` can run against for real: real git,
 * real jest (the same installed copy floor.sh itself resolves, via
 * FLOOR_REPO_ROOT/--repo-root — see floor.sh's resolve_default_jest_cmd()),
 * no FLOOR_*_CMD overrides, so `synthetic` stays false and
 * `--require-mutation-proof` is never refused for being synthetic.
 *
 * WHY A REAL REPO INSTEAD OF STUBBED COMMANDS: floor's testability seam
 * (FLOOR_JEST_CMD / FLOOR_MUTATE_JEST_CMD / …) is DELIBERATELY also the
 * forgery seam (spec §V, "the testability seam"), and floor refuses
 * --require-mutation-proof outright whenever any of those overrides is set
 * (§V8). tests/unit/floor-mutation.test.js exists to prove the mutation-proof
 * ALGORITHM works correctly under contrived bad cases (missing coverage,
 * surviving mutant, expect_fail mismatch, the deliberately-vacuous test) —
 * which means those tests cannot use the override seam without triggering the
 * very refusal they are trying to get past. A tiny REAL fixture repo sidesteps
 * this cleanly: it is not a fake, so nothing needs to be declared synthetic.
 *
 * The fixture repo has no go.mod (floor.sh skips go build/vet/test when one
 * is absent — an honest report of "nothing to build", not a faked result) and
 * a bare package.json with no jest.config.js, so jest's own default rootDir
 * inference (nearest package.json above cwd) bounds collection to the
 * fixture directory without floor needing any extra config-scoping flag —
 * which matters because a config-scoping flag would itself have been another
 * seam to have to declare synthetic or defend.
 */
import { execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';

/**
 * @param {object} opts
 * @param {Record<string,string>} opts.baseFiles - path (repo-relative) -> content, committed first.
 * @param {Record<string,string>} opts.headFiles - path (repo-relative) -> content, added/overwritten
 *   in a second commit on top of baseFiles. Use this for "the new test file(s)
 *   under gate" plus any mutation manifest that describes how to break them.
 * @param {boolean} opts.ownGit - default true. false builds the returned
 *   `repoRoot` with NO .git of its own (baseFiles/headFiles are written but
 *   never committed; baseSha/headSha come back null) — spec-sample0199-sample0200-sample0201.md
 *   §V's "an option to build it with no .git of its own", for probe D /
 *   L1(a)'s false-receipt scenario and its cousins.
 * @param {'committed'|'uncommitted'|null} opts.ancestorGit - default null (no
 *   ancestor repo). Nests `repoRoot` two levels inside a SEPARATE, FOREIGN git
 *   repo that `.gitignore`s the nested subtree — spec-sample0199-sample0200-sample0201.md §V's
 *   "an option to place the tree under an ancestor repo" (probe A/B's setup).
 *   'committed': the ancestor has a real commit, so `git rev-parse HEAD` from
 *   inside `repoRoot` resolves to the ANCESTOR's sha (probe B's mechanism,
 *   sample0201's real trigger). 'uncommitted': the ancestor is `git init`'d but has
 *   no commits (probe B2's cell — `--is-inside-work-tree` true, `rev-parse
 *   HEAD` fails).
 * @returns {{ repoRoot: string, baseSha: string|null, headSha: string|null,
 *   ancestorRoot: string|null, cleanupRoot: string }} cleanupRoot is always
 *   the top-level tmpdir to remove (== repoRoot unless ancestorGit is set, in
 *   which case it is the ancestor's own root, one level above repoRoot).
 */
export function buildFixtureRepo({ baseFiles = {}, headFiles = {}, ownGit = true, ancestorGit = null } = {}) {
  const containerRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-fixture-'));
  try {
    return buildFixtureRepoAt(containerRoot, { baseFiles, headFiles, ownGit, ancestorGit });
  } catch (error) {
    cleanupFixtureRepo(containerRoot);
    throw error;
  }
}

function buildFixtureRepoAt(containerRoot, { baseFiles, headFiles, ownGit, ancestorGit }) {
  let ancestorRoot = null;
  let repoRoot = containerRoot;

  if (ancestorGit) {
    ancestorRoot = containerRoot;
    repoRoot = path.join(ancestorRoot, 'nested', 'tree');
    fs.mkdirSync(repoRoot, { recursive: true });

    const agit = (...args) => execFileSync('git', ['-C', ancestorRoot, ...args], { encoding: 'utf8' });
    agit('init', '-q');
    agit('config', 'user.email', 'floor-fixture-ancestor@example.invalid');
    agit('config', 'user.name', 'floor fixture ancestor');
    // The ancestor .gitignores the nested subtree — this is what makes
    // `git status` from the ancestor's side clean even though `repoRoot`
    // holds its own untracked (or separately committed) files, matching
    // probe A/B/D's actual reproduction shape.
    writeFiles(ancestorRoot, { '.gitignore': 'nested/\n' });
    if (ancestorGit === 'committed') {
      writeFiles(ancestorRoot, { 'ancestor-file.txt': 'ancestor\n' });
      agit('add', '-A');
      agit('commit', '-q', '-m', 'ancestor base');
    }
    // 'uncommitted' deliberately stops here: `.git` exists (so
    // `--is-inside-work-tree` is true) but there is no commit for
    // `rev-parse HEAD` to resolve (probe B2's cell).
  }

  const git = (...args) => execFileSync('git', ['-C', repoRoot, ...args], { encoding: 'utf8' });

  if (ownGit) {
    git('init', '-q');
    git('config', 'user.email', 'floor-fixture@example.invalid');
    git('config', 'user.name', 'floor fixture');
  }
  // A fixture commit under test must never be scooped up by whatever hook
  // discipline the REAL repo enforces on itself (this repo's own
  // scripts/install-hooks.sh is opt-in per checkout, so a tmpdir has none —
  // this is just belt-and-braces documentation of that fact, no-op today).

  writeFiles(repoRoot, {
    'package.json': JSON.stringify({ name: 'floor-fixture', private: true, version: '0.0.0' }, null, 2) + '\n',
    ...baseFiles
  });

  let baseSha = null;
  let headSha = null;

  if (ownGit) {
    git('add', '-A');
    git('commit', '-q', '-m', 'base');
    baseSha = git('rev-parse', 'HEAD').trim();

    if (Object.keys(headFiles).length > 0) {
      writeFiles(repoRoot, headFiles);
      git('add', '-A');
      git('commit', '-q', '-m', 'head');
    }
    headSha = git('rev-parse', 'HEAD').trim();
  } else if (Object.keys(headFiles).length > 0) {
    writeFiles(repoRoot, headFiles);
  }

  return { repoRoot, baseSha, headSha, ancestorRoot, cleanupRoot: ancestorRoot ?? repoRoot };
}

function writeFiles(root, files) {
  for (const [rel, content] of Object.entries(files)) {
    const abs = path.join(root, rel);
    fs.mkdirSync(path.dirname(abs), { recursive: true });
    fs.writeFileSync(abs, content);
  }
}

export function cleanupFixtureRepo(repoRoot) {
  try {
    fs.rmSync(repoRoot, { recursive: true, force: true });
  } catch {
    // best-effort
  }
}
