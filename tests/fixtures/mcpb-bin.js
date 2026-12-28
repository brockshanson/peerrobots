/**
 * mcpb-bin.js -- resolves the local, pinned @anthropic-ai/mcpb devDependency
 * binary (package.json/package-lock.json), so tests that pack or unpack a
 * .mcpb bundle never depend on npx reaching the registry or on whatever
 * happens to already be in npm's cache. `npm ci`/`npm install` puts the
 * exact pinned version at node_modules/.bin/mcpb; when that is missing (a
 * partial or production-only install), resolveMcpbBin returns null instead
 * of silently falling back to a network fetch, so callers can skip loudly
 * with a named reason rather than fail with an opaque network error.
 */
import fs from 'fs';
import path from 'path';

/**
 * @param {string} repoRoot - absolute path to the repo root (process.cwd()
 *   when jest runs from the repo root, which is how this project's jest
 *   config resolves rootDir).
 * @returns {string|null} absolute path to the mcpb binary, or null if the
 *   devDependency is not installed.
 */
export function resolveMcpbBin(repoRoot) {
  const bin = path.join(repoRoot, 'node_modules', '.bin', 'mcpb');
  try {
    fs.accessSync(bin, fs.constants.X_OK);
    return bin;
  } catch {
    return null;
  }
}

/**
 * Warns once, with a specific named reason, and returns a jest `test`-shaped
 * function: the real `test` when the binary is present, `test.skip`
 * otherwise. Call this once per file (not per test) so the warning appears
 * once, not once per skipped test.
 */
export function mcpbTestOrSkip(testFn, mcpbBin) {
  if (mcpbBin) {
    return testFn;
  }
  // eslint-disable-next-line no-console
  console.warn(
    'SKIPPING mcpb-dependent tests: node_modules/.bin/mcpb is missing ' +
      '(the @anthropic-ai/mcpb devDependency is not installed -- run `npm ci`). ' +
      'These tests no longer fall back to npx + the network for this.',
  );
  return testFn.skip;
}
