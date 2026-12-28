import { describe, expect, test } from '@jest/globals';
import { spawn } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';


const repoRoot = path.resolve(process.cwd());
const bundleDir = path.join(repoRoot, 'integrations', 'claude-desktop');
const launcher = path.join(bundleDir, 'server', 'launch.mjs');
const launcherSource = fs.readFileSync(launcher, 'utf8');
const manifest = JSON.parse(fs.readFileSync(path.join(bundleDir, 'manifest.json'), 'utf8'));
const toolsList = JSON.parse(
  fs.readFileSync(path.join(repoRoot, 'internal', 'peer', 'mcpserver', 'testdata', 'tools-list.json'), 'utf8'),
);

const posixOnly = process.platform === 'win32' ? test.skip : test;

function tmpdir() {
  return fs.mkdtempSync(path.join(os.tmpdir(), 'peer-desktop-'));
}

function fakePeer(dir, version) {
  const p = path.join(dir, 'peer');
  fs.writeFileSync(
    p,
    [
      '#!/bin/sh',
      'if [ "$1" = version ]; then',
      `  printf '%s\\n' '{"stamped":true,"version":"${version}","commit":"x","dirty":false}'`,
      '  exit 0',
      'fi',
      'if [ "$1" = mcp-serve ]; then pwd > "$PEER_FAKE_CWD"; printf "%s\\n" "$@" > "$PEER_FAKE_CWD.args"; exec /bin/cat; fi',
      'exit 2',
    ].join('\n'),
  );
  fs.chmodSync(p, 0o755);
  return p;
}

function run(env, messages, args = []) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [launcher, ...args], { env: { ...env, PEER_LAUNCHER_HERMETIC: '1' }, stdio: ['pipe', 'pipe', 'pipe'] });
    const timer = setTimeout(() => child.kill('SIGKILL'), 5000);
    let out = '';
    let err = '';
    child.stdout.on('data', (d) => (out += d));
    child.stderr.on('data', (d) => (err += d));
    child.on('error', reject);
    child.on('close', (code) => {
      clearTimeout(timer);
      const lines = out.split('\n').filter(Boolean).map((l) => JSON.parse(l));
      resolve({ code, lines, stderr: err });
    });
    for (const m of messages) child.stdin.write(JSON.stringify(m) + '\n');
    child.stdin.end();
  });
}

const handshake = [
  { jsonrpc: '2.0', id: 1, method: 'server/discover', params: { _meta: { 'io.modelcontextprotocol/protocolVersion': '2026-07-28' } } },
  { jsonrpc: '2.0', id: 2, method: 'initialize', params: { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 't', version: '0' } } },
  { jsonrpc: '2.0', method: 'notifications/initialized' },
  { jsonrpc: '2.0', id: 3, method: 'tools/list' },
  { jsonrpc: '2.0', id: 4, method: 'tools/call', params: { name: 'peer_setup_needed', arguments: {} } },
];

describe('Claude Desktop Extension manifest', () => {
  test('declares exactly the tools peer mcp-serve lists', () => {
    expect(manifest.tools.map((t) => t.name).sort()).toEqual(toolsList.tools.map((t) => t.name).sort());
    expect(manifest.tools_generated).toBe(false);
  });

  test('carries the fields mcpb requires and launches the bundled launcher', () => {
    for (const k of ['manifest_version', 'name', 'version', 'description', 'author', 'server']) {
      expect(manifest).toHaveProperty(k);
    }
    expect(manifest.server.type).toBe('node');
    expect(manifest.server.entry_point).toBe('server/launch.mjs');
    expect(fs.existsSync(path.join(bundleDir, manifest.server.entry_point))).toBe(true);
    expect(manifest.server.mcp_config.args).toEqual(['${__dirname}/server/launch.mjs', '${user_config.project_dirs}']);
  });

  test('asks for project folders, which become --allow-workdir', () => {
    // mcpb 2.1.2 shared/config.ts replaceVariables expands a `multiple` value
    // that stands alone in args into one argument per entry.
    const dirs = manifest.user_config.project_dirs;
    expect(dirs).toMatchObject({ type: 'directory', multiple: true });
  });

  test('project folders is optional (sample-ref0175.14.30.2): Desktop may start the server with none chosen', () => {
    expect(manifest.user_config.project_dirs.required).not.toBe(true);
  });

  test('lists Windows (ruling 2026-10-28) alongside macOS and Linux', () => {
    expect(manifest.compatibility.platforms.sort()).toEqual(['darwin', 'linux', 'win32']);
  });

  test('gives Windows users a non-interactive install command with every mandatory argument', () => {
    expect(launcherSource).toContain('Unblock-File install.ps1; powershell -NoProfile -ExecutionPolicy RemoteSigned');
    expect(launcherSource).toContain('-Version <VERSION> -Base <RELEASE_URL>');
    expect(launcherSource).not.toContain('powershell -ExecutionPolicy Bypass -File install.ps1');
  });

  test('mcp_config uses only variables the mcpb validator accepts', () => {
    // mcpb 2.1.2 src/node/validate.ts VALID_VARIABLE_PATTERN: ${HOME} and
    // friends are documented but rejected here; they belong in user_config defaults.
    const allowed = /^\$\{(__dirname|pathSeparator|\/|user_config\..+)\}$/;
    const strings = JSON.stringify(manifest.server.mcp_config).match(/\$\{[^}]+\}/g) || [];
    for (const s of strings) expect(s).toMatch(allowed);
    for (const s of strings.filter((v) => v.startsWith('${user_config.'))) {
      expect(manifest.user_config).toHaveProperty(s.slice('${user_config.'.length, -1));
    }
  });

  test('asks for no secrets: seats use their own logins', () => {
    for (const opt of Object.values(manifest.user_config)) expect(opt.sensitive).not.toBe(true);
  });
});

describe('Claude Desktop Extension launcher', () => {
  test('serves peer_setup_needed when peer is not installed', async () => {
    const home = tmpdir();
    const r = await run({ HOME: home, PATH: '', PEER_BIN: '${user_config.peer_path}' }, handshake);
    const byId = Object.fromEntries(r.lines.map((l) => [l.id, l]));
    expect(byId[1].error.code).toBe(-32601);
    expect(byId[2].result.protocolVersion).toBe('2025-06-18');
    expect(byId[3].result.tools.map((t) => t.name)).toEqual(['peer_setup_needed']);
    expect(byId[4].result.isError).toBeUndefined();
    expect(byId[4].result.content[0].text).toMatch(/peer was not found/);
    expect(byId[4].result.content[0].text).toMatch(/peer-setup apply/);
    expect(r.lines).toHaveLength(4); // the notification gets no reply
    expect(r.code).toBe(0);
  });

  test('rejects a relative peer_path instead of guessing', async () => {
    const r = await run({ HOME: tmpdir(), PATH: '', PEER_BIN: 'peer' }, handshake.slice(3));
    expect(r.lines[1].result.content[0].text).toMatch(/must be absolute/);
  });

  posixOnly('passes each project folder as --allow-workdir and runs in the first', async () => {
    const home = tmpdir();
    const bin = tmpdir();
    fakePeer(bin, 'v0.37.0');
    const a = tmpdir();
    const b = tmpdir();
    const cwdFile = path.join(home, 'cwd');
    const ping = { jsonrpc: '2.0', id: 9, method: 'ping' };
    const r = await run({ HOME: home, PATH: bin, PEER_FAKE_CWD: cwdFile }, [ping], [a, b]);
    expect(r.lines).toEqual([ping]);
    expect(fs.readFileSync(cwdFile + '.args', 'utf8').trim().split('\n')).toEqual(['mcp-serve', '--allow-workdir', a, '--allow-workdir', b]);
    expect(fs.realpathSync(fs.readFileSync(cwdFile, 'utf8').trim())).toBe(fs.realpathSync(a));
  });

  posixOnly('expands a leading ~/ in peer_path and project folders', async () => {
    const home = tmpdir();
    fs.mkdirSync(path.join(home, 'bin'));
    fs.mkdirSync(path.join(home, 'proj'));
    fakePeer(path.join(home, 'bin'), 'v0.37.0');
    const cwdFile = path.join(home, 'cwd');
    const ping = { jsonrpc: '2.0', id: 9, method: 'ping' };
    const r = await run({ HOME: home, PATH: '', PEER_BIN: '~/bin/peer', PEER_FAKE_CWD: cwdFile }, [ping], ['~/proj']);
    expect(r.lines).toEqual([ping]);
    expect(fs.readFileSync(cwdFile + '.args', 'utf8').trim().split('\n')).toEqual(['mcp-serve', '--allow-workdir', path.join(home, 'proj')]);
  });

  posixOnly('relays stdio when process.stdin is not file descriptor 0 (Desktop utility process)', async () => {
    // Claude Desktop runs the launcher in an Electron utility process whose
    // process.stdin is a stream, not fd 0. Model that: fd 0 is /dev/null and
    // the messages arrive only through a replaced process.stdin.
    const home = tmpdir();
    const bin = tmpdir();
    fakePeer(bin, 'v0.37.0');
    const proj = tmpdir();
    const ping = { jsonrpc: '2.0', id: 7, method: 'ping' };
    const shim = path.join(tmpdir(), 'shim.mjs');
    fs.writeFileSync(
      shim,
      [
        "import { PassThrough } from 'node:stream';",
        'const s = new PassThrough();',
        "Object.defineProperty(process, 'stdin', { value: s, configurable: true });",
        'process.argv[1] = process.env.LAUNCHER;',
        'await import(process.env.LAUNCHER_URL);',
        's.end(process.env.MSG);',
      ].join('\n'),
    );
    const out = await new Promise((resolve, reject) => {
      const child = spawn(process.execPath, [shim, proj], {
        env: {
          HOME: home,
          PATH: bin,
          PEER_LAUNCHER_HERMETIC: '1',
          PEER_FAKE_CWD: path.join(home, 'cwd'),
          LAUNCHER: launcher,
          LAUNCHER_URL: 'file://' + launcher,
          MSG: JSON.stringify(ping) + '\n',
        },
        stdio: ['ignore', 'pipe', 'pipe'],
      });
      // A launcher that stops relaying stdin never lets the fake peer see EOF,
      // so the child would hang past jest's timeout and keep the worker alive
      // (the floor's mutation runner then times out instead of seeing a fail).
      // Kill it inside the test budget so that case fails fast and cleanly.
      const timer = setTimeout(() => child.kill('SIGKILL'), 5000);
      let o = '';
      child.stdout.on('data', (d) => (o += d));
      child.on('error', reject);
      child.on('close', () => {
        clearTimeout(timer);
        resolve(o);
      });
    });
    expect(out.split('\n').filter(Boolean).map((l) => JSON.parse(l))).toEqual([ping]);
  });

  posixOnly('names a swap between peer_path and project folders', async () => {
    const proj = tmpdir();
    const exe = fakePeer(tmpdir(), 'v0.37.0');
    const r = await run({ HOME: tmpdir(), PATH: '', PEER_BIN: proj }, handshake.slice(3), [exe]);
    expect(r.lines[1].result.content[0].text).toMatch(/look swapped/);
  });

  test('refuses a relative project folder with peer_setup_needed', async () => {
    const bin = tmpdir();
    if (process.platform !== 'win32') fakePeer(bin, 'v0.37.0');
    const r = await run({ HOME: tmpdir(), PATH: bin }, handshake.slice(3), ['relative/dir']);
    expect(r.lines[1].result.content[0].text).toMatch(/not an absolute path|not found/);
  });

  posixOnly('execs peer mcp-serve in the fallback folder with stdio passed through', async () => {
    const home = tmpdir();
    const bin = tmpdir();
    fakePeer(bin, 'v0.35.1');
    const cwdFile = path.join(home, 'cwd');
    const ping = { jsonrpc: '2.0', id: 9, method: 'ping' };
    const configured = path.join(home, 'not-yet-created');
    const r = await run(
      { HOME: home, PATH: bin, PEER_MIN_VERSION: '0.35.0', PEER_DESKTOP_HOME: '${user_config.fallback_dir}', PEER_FAKE_CWD: cwdFile },
      [ping],
      [configured],
    );
    expect(r.lines).toEqual([ping]);
    expect(fs.realpathSync(fs.readFileSync(cwdFile, 'utf8').trim())).toBe(
      fs.realpathSync(path.join(home, '.peerrobots-desktop')),
    );
    expect(fs.readFileSync(cwdFile + '.args', 'utf8').trim().split('\n')).toEqual(['mcp-serve', '--allow-workdir', configured]);
    expect(r.stderr).toMatch(/mcp-serve --allow-workdir .* in /);
  });

  posixOnly('uses an explicit absolute peer_path over PATH', async () => {
    const home = tmpdir();
    const explicit = fakePeer(tmpdir(), '0.36.0');
    const cwdFile = path.join(home, 'cwd');
    const dir = path.join(home, 'chosen');
    const configured = path.join(home, 'proj'); // configured, just absent on disk
    const r = await run(
      { HOME: home, PATH: '', PEER_BIN: explicit, PEER_DESKTOP_HOME: dir, PEER_FAKE_CWD: cwdFile },
      [{ jsonrpc: '2.0', id: 1, method: 'ping' }],
      [configured],
    );
    expect(r.lines).toHaveLength(1);
    expect(fs.realpathSync(fs.readFileSync(cwdFile, 'utf8').trim())).toBe(fs.realpathSync(dir));
  });

  test('serves peer_setup_needed naming the exact Desktop setting when no project folder is configured', async () => {
    const bin = tmpdir();
    if (process.platform !== 'win32') fakePeer(bin, 'v0.37.0');
    const r = await run({ HOME: tmpdir(), PATH: bin }, handshake.slice(3), []);
    const text = r.lines[1].result.content[0].text;
    expect(text).toMatch(/no project folder is configured/);
    expect(text).toMatch(/Open Settings → Extensions → peer → Project folders and add at least one folder peer may work in\./);
    expect(r.lines[1].result.isError).toBeUndefined();
    expect(r.code).toBe(0);
  });

  test('also serves peer_setup_needed when Desktop passes the unexpanded project_dirs literal', async () => {
    // Observed shape for an unset `multiple` setting on some hosts (see
    // configured()'s own comment): the literal template string itself,
    // rather than an empty arg list.
    const bin = tmpdir();
    if (process.platform !== 'win32') fakePeer(bin, 'v0.37.0');
    const r = await run({ HOME: tmpdir(), PATH: bin }, handshake.slice(3), ['${user_config.project_dirs}']);
    expect(r.lines[1].result.content[0].text).toMatch(/no project folder is configured/);
  });

  posixOnly('falls back when peer is older than PEER_MIN_VERSION', async () => {
    const bin = tmpdir();
    fakePeer(bin, 'v0.34.9');
    const r = await run({ HOME: tmpdir(), PATH: bin, PEER_MIN_VERSION: '0.35.0' }, handshake.slice(3));
    expect(r.lines[1].result.content[0].text).toMatch(/v0\.34\.9 is older than this extension needs \(0\.35\.0\)/);
  });
});
