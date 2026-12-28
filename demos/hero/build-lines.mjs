import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
const here = path.dirname(fileURLToPath(import.meta.url));
const check = process.argv.includes("--check");
const from = process.argv[2] && !process.argv[2].startsWith("--") ? process.argv[2] : path.join(here, "expected");
const read = f => readFileSync(path.join(from, f), "utf8").replace(/\n$/, "").split("\n");
const L = {
  ask: read("ask-command.txt")[0],
  answer: read("ask-stdout.txt"),
  askHidden: read("ask-stderr.txt").length,
  result: read("result-command.txt")[0],
};
const id = L.result.split(" ").pop();
L.status = read("status-command.txt")[0];
const st = read("status.txt"), mine = st.findIndex(l => l.startsWith(id));
const all = read("result.txt"), start = all.indexOf(L.answer[0]), to = start + L.answer.length;
if (mine < 0) throw new Error(`status.txt does not list ${id}`);
if (start < 0 || all.slice(start, to).join() !== L.answer.join()) throw new Error("result does not repeat the answer");
L.statusHead = st.slice(0, mine); L.statusRow = st.slice(mine);
L.head = all.slice(0, start - 1); L.rule = all[start - 1]; L.foot = all.slice(to + 1);
for (const s of ["the seat can write only inside its engagement worktree", "the seat can open only the project",
  "commands the seat runs cannot open network connections", "tokens and keys in your shell environment are not passed to it"])
  if (!read("help-seats-why.txt").some(l => l.includes(s))) throw new Error(`fence claim changed: ${s}`);
if (!check) writeFileSync(path.join(here, "lines.js"), `window.__LINES = ${JSON.stringify(L)};\n`);
