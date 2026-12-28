import fs from 'fs';
import os from 'os';
import path from 'path';

// floor.sh refuses a go.mod repo without codex on PATH; a fixture repo gets this stub.
let stubDir;

function stubCodexDir() {
  if (!stubDir) {
    stubDir = fs.mkdtempSync(path.join(os.tmpdir(), 'floor-stub-codex-'));
    fs.writeFileSync(path.join(stubDir, 'codex'), '#!/usr/bin/env bash\nexit 0\n', { mode: 0o755 });
    process.on('exit', () => fs.rmSync(stubDir, { recursive: true, force: true }));
  }
  return stubDir;
}

export function pathWithStubCodex(basePath = process.env.PATH) {
  return `${stubCodexDir()}${path.delimiter}${basePath}`;
}
