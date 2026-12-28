import { spawnSync } from 'child_process';
import os from 'os';
import path from 'path';

const sweep = path.resolve(process.cwd(), 'tools/floor/lane_certify_sweep.py');

/** Run the production stale-root sweep used by the lane-certify Jest suites. */
export function sweepLaneCertifyTemps({ tmpdir = os.tmpdir(), repoRoot = process.cwd() } = {}) {
  return spawnSync('python3', [
    '-I', sweep,
    '--tmpdir', tmpdir,
    '--repo-root', repoRoot,
  ], { encoding: 'utf8' });
}
