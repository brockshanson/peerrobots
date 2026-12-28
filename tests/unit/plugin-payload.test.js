import { describe, expect, test } from '@jest/globals';
import fs from 'fs';
import path from 'path';


const repoRoot = path.resolve(process.cwd());
const payloadDir = path.join(repoRoot, 'plugin', 'payload');

function readJSON(relPath) {
  return JSON.parse(fs.readFileSync(path.join(payloadDir, relPath), 'utf8'));
}

describe('plugin/payload host-neutral manifest', () => {
  const manifest = readJSON('manifest.json');

  test('carries the fields every host layout copies verbatim', () => {
    expect(manifest.name).toBe('peer');
    expect(typeof manifest.version).toBe('string');
    expect(manifest.version).toMatch(/^\d+\.\d+\.\d+$/);
    expect(typeof manifest.description).toBe('string');
    expect(manifest.description.length).toBeGreaterThan(0);
    expect(manifest.author && typeof manifest.author.name).toBe('string');
  });

  test('name is a bare namespace token (it prefixes every /peer:<cmd> invocation)', () => {
    expect(manifest.name).toMatch(/^[a-z][a-z0-9-]*$/);
  });
});

describe('plugin/payload mcp-servers.json', () => {
  const mcp = readJSON('mcp-servers.json');

  test('registers the peer binary via mcp-serve, not a vendored server', () => {
    expect(mcp.mcpServers).toBeDefined();
    expect(mcp.mcpServers.peer).toEqual({ command: 'peer', args: ['mcp-serve'] });
  });
});

describe('plugin/payload hooks.json', () => {
  const hooks = readJSON('hooks.json');

  test('ships exactly one hook (session-reconcile.sh) — no implicit global hook beyond it (sample-ref0178, D-w9-1: the sibling version-skew hook retired)', () => {
    const events = Object.keys(hooks.hooks || {});
    expect(events).toEqual(['SessionStart']);
    expect(hooks.hooks.SessionStart).toHaveLength(1);
    const commands = hooks.hooks.SessionStart[0].hooks;
    expect(commands).toHaveLength(1);
    expect(commands.map((c) => c.command)).toEqual([
      '{{PLUGIN_ROOT}}/scripts/session-reconcile.sh',
    ]);
  });

  test('every hook command uses the host-neutral plugin-root placeholder, not a baked-in path', () => {
    const raw = fs.readFileSync(path.join(payloadDir, 'hooks.json'), 'utf8');
    expect(raw).toContain('{{PLUGIN_ROOT}}');
    expect(raw).not.toContain('${CLAUDE_PLUGIN_ROOT}');
  });
});

describe('plugin/payload commands/', () => {
  const dir = path.join(payloadDir, 'commands');
  const files = fs.readdirSync(dir).filter((f) => f.endsWith('.md'));

  test('exposes exactly ask, hire, status (council is reserved, not shipped)', () => {
    expect(files.sort()).toEqual(['ask.md', 'hire.md', 'status.md']);
  });

  test.each(files)('%s has frontmatter with a description and no transport-flag teaching', (file) => {
    const content = fs.readFileSync(path.join(dir, file), 'utf8');
    expect(content.startsWith('---\n')).toBe(true);
    const end = content.indexOf('\n---', 4);
    expect(end).toBeGreaterThan(0);
    const frontmatter = content.slice(4, end);
    expect(frontmatter).toMatch(/description:/);
    expect(content).not.toMatch(/\$ARGUMENTS.*--detach/s);
  });
});

describe('plugin/payload has no parent-directory references', () => {
  const textExt = new Set(['.json', '.md', '.sh']);

  function walk(dir) {
    let out = [];
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) out = out.concat(walk(full));
      else out.push(full);
    }
    return out;
  }

  test('no shipped file contains a literal ../ or ..\\ path traversal', () => {
    const offenders = [];
    for (const file of walk(payloadDir)) {
      if (!textExt.has(path.extname(file))) continue;
      const content = fs.readFileSync(file, 'utf8');
      if (content.includes('../') || content.includes('..\\')) {
        offenders.push(path.relative(payloadDir, file));
      }
    }
    expect(offenders).toEqual([]);
  });
});
