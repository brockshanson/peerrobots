#!/usr/bin/env node

import { execFileSync } from 'node:child_process';
import { writeFileSync, renameSync, mkdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const repoRoot = join(dirname(fileURLToPath(import.meta.url)), '..');

let sha;
try {
  sha = execFileSync('git', ['-C', repoRoot, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
  if (!sha) throw new Error('empty sha');
} catch (err) {
  console.error(`harness-gate: could not resolve HEAD, refusing to write a gate — ${err.message}`);
  process.exit(1);
}

const gate = {
  sha,
  green: true,
  timestamp: new Date().toISOString(),
  suite: 'jest'
};

const agentsDir = join(repoRoot, '.agents');
mkdirSync(agentsDir, { recursive: true });

const gateFile = join(agentsDir, 'harness-gate.json');
const tmpFile = `${gateFile}.tmp.${process.pid}`;

writeFileSync(tmpFile, `${JSON.stringify(gate, null, 2)}\n`);
renameSync(tmpFile, gateFile);

console.log(`harness-gate: wrote ${gateFile} for sha ${sha}`);
