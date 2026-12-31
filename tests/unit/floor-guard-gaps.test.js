import { describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';

const floorSh = path.resolve(process.cwd(), 'tools/floor/floor.sh');

function installIsolatedFloor(root, { jest = false } = {}) {
  const floor = path.join(root, 'tools', 'floor', 'floor.sh');
  fs.mkdirSync(path.dirname(floor), { recursive: true });
  fs.copyFileSync(floorSh, floor);
  fs.chmodSync(floor, 0o755);
  fs.copyFileSync(path.join(path.dirname(floorSh), 'slots.py'), path.join(path.dirname(floor), 'slots.py'));
  if (jest) {
    const fakeJest = path.join(root, 'node_modules', '.bin', 'jest');
    fs.mkdirSync(path.dirname(fakeJest), { recursive: true });
    fs.writeFileSync(
      fakeJest,
      `#!/usr/bin/env bash
for arg in "$@"; do
  case "$arg" in --outputFile=*) output="\${arg#--outputFile=}" ;; esac
done
printf '%s\\n' '{"numPassedTestSuites":1,"numPassedTests":1,"numPendingTestSuites":0,"numPendingTests":0,"testResults":[{"name":"tests/unit/fake.test.js","assertionResults":[{"status":"passed","fullName":"fake"}]}]}' > "$output"
printf '%s\\n' 'Test Suites: 1 passed, 1 total'
printf '%s\\n' 'Tests:       1 passed, 1 total'
`,
      { mode: 0o755 },
    );
  }
  return floor;
}

describe('floor guard gaps', () => {
  test('refuses when no installed Jest exists instead of calling npx', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-no-jest-'));
    try {
      const isolatedFloor = installIsolatedFloor(root);
      const fixtureRoot = path.join(root, 'fixture');
      const trapDir = path.join(root, 'trap-bin');
      const trapLog = path.join(root, 'npx-was-called');
      fs.mkdirSync(fixtureRoot);
      fs.mkdirSync(trapDir);
      fs.writeFileSync(
        path.join(trapDir, 'npx'),
        `#!/usr/bin/env bash\nprintf 'unexpected npx invocation\\n' > "$NPX_TRAP_LOG"\nexit 97\n`,
        { mode: 0o755 },
      );
      // TMPDIR is intentionally inside this worktree. Teach the copied
      // script's resolver to stop at its own root, otherwise its ancestor
      // walk would (correctly) find this checkout's already-installed Jest.
      fs.writeFileSync(
        path.join(trapDir, 'dirname'),
        `#!/usr/bin/env bash
if [ "$2" = "$ISOLATED_FLOOR" ]; then
  /usr/bin/dirname "$@"
else
  printf '/\\n'
fi
`,
        { mode: 0o755 },
      );

      const result = spawnSync(isolatedFloor, ['--repo-root', fixtureRoot, '--no-git', '--json'], {
        encoding: 'utf8',
        env: {
          ...process.env,
          PATH: `${trapDir}${path.delimiter}${process.env.PATH}`,
          NPX_TRAP_LOG: trapLog,
          ISOLATED_FLOOR: isolatedFloor,
        },
      });

      // The trap makes the old npx fallback a deterministic local failure;
      // it cannot contact the registry even while this regression is red.
      expect(fs.existsSync(trapLog)).toBe(false);
      expect(result.status).toBe(2);
      expect(result.stderr).toContain('no installed jest binary');
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  test('a cross-build command override self-declares as synthetic', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-crossbuild-'));
    try {
      const isolatedFloor = installIsolatedFloor(root, { jest: true });
      const fixtureRoot = path.join(root, 'fixture');
      fs.mkdirSync(fixtureRoot);
      const result = spawnSync(
        isolatedFloor,
        [
          '--repo-root', fixtureRoot,
          '--no-git', '--sha', 'deadbeef',
          '--json',
        ],
        {
          encoding: 'utf8',
          env: { ...process.env, FLOOR_GO_CROSSBUILD_CMD: ':' },
        },
      );
      if (!result.stdout) throw new Error(`isolated floor emitted no JSON: ${result.stderr}`);
      const json = JSON.parse(result.stdout);

      expect(json.synthetic).toBe(true);
      expect(json.mutation_anchors).toEqual({
        ok: true,
        status: 'not_applicable',
        compile: false,
        compile_scope: 'none',
        compile_checked: 0,
      });
      expect(result.stderr).toContain('floor: mutation anchors not applicable — synthetic run');
      expect(result.status).toBe(0);
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });
});
