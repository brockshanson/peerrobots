import { afterEach, beforeEach, describe, expect, test } from '@jest/globals';
import { spawnSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';

const script = path.resolve(process.cwd(), 'tools/floor/rough.sh');

describe('tests on a computer unlike this one', () => {
  let root;
  beforeEach(() => { root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'floor-rough-'))); });
  afterEach(() => { fs.rmSync(root, { recursive: true, force: true }); });
  const run = (command) => spawnSync(script, ['sh', '-c', command], { encoding: 'utf8', env: { ...process.env, ROUGH_DIR: root } });

  test('the temporary folder is a link to a name with a space', () => {
    expect(run('test -L "$TMPDIR" && cd "$TMPDIR" && pwd -P').stdout).toMatch(/\/real temp\n$/);
  });

  test('Git finds nobody to commit as', () => {
    expect(run('git config --get user.email; ls -A "$HOME"').stdout).toBe('');
  });

  test('the exit status is kept and nothing is left behind', () => {
    expect(run('mkdir "$TMPDIR/shut" && chmod 500 "$TMPDIR/shut"; exit 7').status).toBe(7);
    expect(fs.readdirSync(root)).toEqual([]);
  });
});
