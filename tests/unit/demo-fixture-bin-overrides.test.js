import { describe, expect, test } from '@jest/globals';
import fs from 'fs';
import path from 'path';

const buildFixtureSh = path.resolve(process.cwd(), 'demos/build-fixture.sh');

const PIN_GATE_BIN_OVERRIDES = ['PEER_AGY_BIN', 'PEER_COPILOT_BIN'];

function unsetLine() {
  const src = fs.readFileSync(buildFixtureSh, 'utf8');
  const heredoc = src.match(/cat > "\$ROOT\/env\.sh" <<EOF\n([\s\S]*?)\nEOF/);
  if (!heredoc) {
    throw new Error('could not find the env.sh heredoc in demos/build-fixture.sh');
  }
  const unset = heredoc[1].match(/^unset .*$/m);
  if (!unset) {
    throw new Error('env.sh heredoc has no unset line');
  }
  return unset[0];
}

describe('demos/build-fixture.sh env.sh unset list', () => {
  test(`unsets ${PIN_GATE_BIN_OVERRIDES.join(' and ')}, not just the seat/env vars it already covered`, () => {
    const names = unsetLine().split(/\s+/).slice(1);
    for (const required of PIN_GATE_BIN_OVERRIDES) {
      expect(names).toContain(required);
    }
  });
});
