#!/usr/bin/env node

import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import readline from "node:readline";
import { fileURLToPath } from "node:url";

const isWindows = process.platform === "win32";
const exeName = isWindows ? "peer.exe" : "peer";

export function configured(value) {
  if (typeof value !== "string") return "";
  const v = value.trim();
  if (v === "" || v.startsWith("${")) return "";
  return v;
}

export function expandHome(p, home = os.homedir()) {
  if (p === "~") return home;
  if (p.startsWith("~/") || (isWindows && p.startsWith("~\\"))) return path.join(home, p.slice(2));
  return p;
}

function isExecutable(p) {
  try {
    const st = fs.statSync(p);
    if (!st.isFile()) return false;
    if (isWindows) return true;
    fs.accessSync(p, fs.constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

export function candidateDirs(env = process.env, home = os.homedir()) {
  const dirs = (env.PATH || env.Path || "").split(path.delimiter).filter(Boolean);
  if (isWindows) {
    const local = env.LOCALAPPDATA || path.join(home, "AppData", "Local");
    dirs.push(path.join(local, "PeerRobots", "bin"));
  } else {
    dirs.push(env.BINDIR || "", path.join(home, ".local", "bin"));
    // Tests set PEER_LAUNCHER_HERMETIC so a peer installed on the test host
    // cannot satisfy a "not installed" case.
    if (!env.PEER_LAUNCHER_HERMETIC) dirs.push("/usr/local/bin", "/opt/homebrew/bin");
  }
  return [...new Set(dirs.filter((d) => d && path.isAbsolute(d)))];
}

export function resolvePeer(env = process.env, home = os.homedir()) {
  const explicit = expandHome(configured(env.PEER_BIN), home);
  if (explicit) {
    if (!path.isAbsolute(explicit)) return { error: `peer_path must be absolute (or start with ~/), got "${explicit}".` };
    if (!isExecutable(explicit)) return { error: `peer_path "${explicit}" is not an executable file.` };
    return { path: explicit };
  }
  for (const dir of candidateDirs(env, home)) {
    const p = path.join(dir, exeName);
    if (isExecutable(p)) return { path: p };
  }
  return { error: `peer was not found on PATH or in ${candidateDirs(env, home).slice(-3).join(", ")}.` };
}

export function parseVersion(v) {
  const m = /^v?(\d+)\.(\d+)\.(\d+)/.exec(String(v || "").trim());
  return m ? [Number(m[1]), Number(m[2]), Number(m[3])] : null;
}

export function versionAtLeast(have, want) {
  for (let i = 0; i < 3; i++) {
    if (have[i] !== want[i]) return have[i] > want[i];
  }
  return true;
}

export function checkVersion(peerPath, minVersion, run = spawnSync) {
  const r = run(peerPath, ["version", "--json"], { encoding: "utf8", timeout: 10000 });
  if (r.error || r.status !== 0) {
    return { error: `"${peerPath} version --json" failed: ${r.error ? r.error.message : `exit ${r.status}`}.` };
  }
  let report;
  try {
    report = JSON.parse(String(r.stdout).trim().split("\n").pop());
  } catch {
    return { error: `"${peerPath} version --json" did not print JSON.` };
  }
  const want = parseVersion(minVersion);
  if (!want) return { ok: true, version: report.version };
  const have = parseVersion(report.version);
  if (!have) {
    if (report.stamped === false) return { ok: true, version: report.version, warning: "unstamped development build; version not checked" };
    return { error: `peer reported an unreadable version "${report.version}".` };
  }
  if (!versionAtLeast(have, want)) {
    return { error: `peer ${report.version} is older than this extension needs (${minVersion}).` };
  }
  return { ok: true, version: report.version };
}

// projectDirs reads the Project folders setting. MCPB expands a `multiple`
// user_config value standing alone in args into one argument per folder, and
// leaves the literal placeholder when the value is unset.
export function projectDirs(argv = process.argv.slice(2), home = os.homedir()) {
  const dirs = argv.map(configured).filter(Boolean).map((d) => expandHome(d, home));
  const relative = dirs.find((d) => !path.isAbsolute(d));
  if (relative) return { error: `project folder "${relative}" is not an absolute path (or one starting with ~/).` };
  return { dirs };
}

export function serveArgs(dirs) {
  return ["mcp-serve", ...dirs.flatMap((d) => ["--allow-workdir", d])];
}

export function fallbackDir(env = process.env, home = os.homedir()) {
  const d = configured(env.PEER_DESKTOP_HOME);
  return d && path.isAbsolute(d) ? d : path.join(home, ".peerrobots-desktop");
}

const legacyVersions = ["2025-11-25", "2025-06-18"];

export function setupNeededText(problem) {
  const install = isWindows
    ? "Unblock-File install.ps1; powershell -NoProfile -ExecutionPolicy RemoteSigned -File install.ps1 -Version <VERSION> -Base <RELEASE_URL> (installs to %LOCALAPPDATA%\\PeerRobots\\bin)"
    : "bash install.sh <VERSION> <RELEASE_URL> (installs to ~/.local/bin)";
  return [
    `PeerRobots is not ready: ${problem}`,
    "",
    "To fix:",
    `1. Install peer: ${install}.`,
    "2. Run `peer-setup apply` so peer can find your claude, codex, and agy seats.",
    "3. If peer lives somewhere else, set its absolute path in this extension's settings (peer executable); check the Project folders setting too.",
    "4. Restart Claude Desktop, or disable and re-enable the extension.",
  ].join("\n");
}

export function noFolderText() {
  return [
    "PeerRobots is not ready: no project folder is configured.",
    "",
    "To fix:",
    "1. Open Settings → Extensions → peer → Project folders and add at least one folder peer may work in.",
    "2. Restart Claude Desktop, or disable and re-enable the extension.",
  ].join("\n");
}

// It is a legacy-era server: server/discover gets -32601, which the 2026-07-28
// stdio binding defines as "legacy, fall back to initialize".
export function handleFallback(msg, text) {
  if (!msg || typeof msg !== "object" || msg.id === undefined || msg.id === null) return null;
  const reply = (result) => ({ jsonrpc: "2.0", id: msg.id, result });
  const fail = (code, message) => ({ jsonrpc: "2.0", id: msg.id, error: { code, message } });
  switch (msg.method) {
    case "initialize": {
      const asked = msg.params && msg.params.protocolVersion;
      return reply({
        protocolVersion: legacyVersions.includes(asked) ? asked : legacyVersions[0],
        capabilities: { tools: {} },
        serverInfo: { name: "peer", version: "setup-needed" },
      });
    }
    case "ping":
      return reply({});
    case "tools/list":
      return reply({
        tools: [
          {
            name: "peer_setup_needed",
            description: "PeerRobots is installed in Claude Desktop but cannot start peer. Call this to see what to fix.",
            inputSchema: { type: "object", properties: {}, additionalProperties: false },
            annotations: { readOnlyHint: true },
          },
        ],
      });
    case "tools/call": {
      const name = msg.params && msg.params.name;
      if (name !== "peer_setup_needed") {
        return reply({ isError: true, content: [{ type: "text", text }] });
      }
      return reply({ content: [{ type: "text", text }] });
    }
    default:
      return fail(-32601, `method not found: ${msg.method}`);
  }
}

function serveFallback(problem, text = setupNeededText(problem)) {
  process.stderr.write(`peer launcher: ${problem}\n`);
  const rl = readline.createInterface({ input: process.stdin, terminal: false });
  rl.on("line", (line) => {
    if (!line.trim()) return;
    let msg;
    try {
      msg = JSON.parse(line);
    } catch {
      process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: null, error: { code: -32700, message: "parse error" } }) + "\n");
      return;
    }
    const out = handleFallback(msg, text);
    if (out) process.stdout.write(JSON.stringify(out) + "\n");
  });
  rl.on("close", () => process.exit(0));
}

export function swapHint(env = process.env, argv = process.argv.slice(2), home = os.homedir()) {
  const explicit = expandHome(configured(env.PEER_BIN), home);
  const isDir = (p) => {
    try {
      return fs.statSync(p).isDirectory();
    } catch {
      return false;
    }
  };
  if (!explicit || !isDir(explicit)) return "";
  const exe = argv.map(configured).filter(Boolean).map((d) => expandHome(d, home)).find((d) => isExecutable(d));
  return exe ? ` The two settings look swapped: "peer executable" holds the folder ${explicit}, and "Project folders" holds the executable ${exe}.` : "";
}

function main() {
  const found = resolvePeer();
  if (found.error) return serveFallback(found.error + swapHint());
  const v = checkVersion(found.path, configured(process.env.PEER_MIN_VERSION));
  if (v.error) return serveFallback(v.error);
  if (v.warning) process.stderr.write(`peer launcher: ${v.warning}\n`);

  const projects = projectDirs();
  if (projects.error) return serveFallback(projects.error);
  // Project folders is not marked `required` in manifest.json, so Desktop
  // may start this server even with none chosen — dirs arrives empty,
  // whether the setting was left blank or Desktop passed the unexpanded
  // "${user_config.project_dirs}" literal (configured() filters both to
  // nothing). peer must still never run without an allowed folder, so
  // refuse here rather than spawning `peer mcp-serve` with zero
  // --allow-workdir flags.
  if (projects.dirs.length === 0) return serveFallback("no project folder is configured", noFolderText());
  const existing = projects.dirs.find((d) => {
    try {
      return fs.statSync(d).isDirectory();
    } catch {
      return false;
    }
  });
  const cwd = existing || fallbackDir();
  try {
    fs.mkdirSync(cwd, { recursive: true });
  } catch (err) {
    return serveFallback(`cannot create fallback folder ${cwd}: ${err.message}`);
  }
  const args = serveArgs(projects.dirs);
  process.stderr.write(`peer launcher: ${found.path} (${v.version}) ${args.join(" ")} in ${cwd}\n`);

  // Forward the streams instead of inheriting descriptors. Claude Desktop runs
  // a node extension in an Electron utility process whose process.stdin is
  // not file descriptor 0 (observed 2026-11-05: with stdio "inherit", peer
  // read EOF straight away and Desktop logged "Server disconnected" after
  // initialize). Piping works there and in plain node alike.
  const child = spawn(found.path, args, { stdio: ["pipe", "pipe", "pipe"], cwd });
  let started = false;
  child.on("spawn", () => {
    started = true;
    process.stdin.pipe(child.stdin);
    child.stdout.pipe(process.stdout);
    child.stderr.pipe(process.stderr);
  });
  // A host closing the transport while peer is mid-write is not an error here.
  child.stdin.on("error", () => {});
  child.on("error", (err) => {
    if (!started) serveFallback(`could not start ${found.path}: ${err.message}`);
  });
  for (const sig of ["SIGINT", "SIGTERM"]) {
    process.on(sig, () => {
      if (started) child.kill(sig);
      else process.exit(0);
    });
  }
  // "close" fires after peer's stdout has drained, so no reply is cut off.
  child.on("close", (code, signal) => {
    process.exitCode = code ?? (signal ? 1 : 0);
    process.stdout.write("", () => process.exit());
  });
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main();
}
