
import { describe, expect, test } from '@jest/globals';


const REQUIRED_MODULES = ['ajv/dist/2020', 'ajv-formats'];

describe('schema-conformance toolchain resolves (sample-ref0012)', () => {
  test.each(REQUIRED_MODULES)('%s resolves from node_modules', (moduleId) => {
    let resolvedPath;
    let resolveError;
    try {
      resolvedPath = require.resolve(moduleId);
    } catch (err) {
      resolveError = err;
    }

    if (resolveError) {
      throw new Error(
        `Cannot resolve '${moduleId}'. This means tests/unit/schema-conformance.test.js ` +
        `and its integration siblings will NOT run — jest reports that as a passing ` +
        `summary with fewer suites, not a failure, so this explicit check exists to ` +
        `catch it. Likely cause: '${moduleId.split('/')[0]}' (or one of its transitive ` +
        'deps — fast-deep-equal, fast-uri, json-schema-traverse, require-from-string) ' +
        'is missing from the untracked node_modules/ tree in this checkout. Original ' +
        `resolution error: ${resolveError.message}`
      );
    }

    expect(typeof resolvedPath).toBe('string');
    expect(resolvedPath.length).toBeGreaterThan(0);
  });
});
