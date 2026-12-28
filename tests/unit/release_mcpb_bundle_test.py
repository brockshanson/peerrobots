"""The release driver ships peer.mcpb next to the CLI archives (PeerRobots-
sample0224 Task B).

Packages a fixture tag whose tree carries the REAL integrations/claude-desktop
bundle (build.sh, manifest.json, server/launch.mjs) and LICENSE, copied
byte-for-byte from this checkout — so Task C's placeholder gate (build.sh) and
Task B's wiring (package.py) are proven together, not past each other. A fake
`go` stands in for the Go toolchain (as in release_reproducible_test.py), but
`node`/`npx`/`mcpb` are real: there is no reasonable fake for `mcpb validate`
and `mcpb pack` that would still prove anything about the real gate.
"""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
PACKAGE = ROOT / "tools" / "release" / "package.py"
BUNDLE_SRC = ROOT / "integrations" / "claude-desktop"
FAKE_GO = """#!/usr/bin/env bash
set -eu
while [ "$1" != -o ]; do shift; done
printf '%s/%s binary\\n' "$GOOS" "$GOARCH" > "$2"
"""


class ReleaseMcpbBundleTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix="release-mcpb-")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.signing_key = self.root / "release-signing-key"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(self.signing_key)],
                       check=True, capture_output=True)
        self.src = self.root / "src"
        (self.src / "tools" / "release").mkdir(parents=True)
        shutil.copy(PACKAGE, self.src / "tools" / "release" / "package.py")
        (self.src / "tracked").write_text("source\n")

        bundle_dst = self.src / "integrations" / "claude-desktop"
        (bundle_dst / "server").mkdir(parents=True)
        shutil.copy(BUNDLE_SRC / "build.sh", bundle_dst / "build.sh")
        shutil.copy(BUNDLE_SRC / "manifest.json", bundle_dst / "manifest.json")
        shutil.copy(BUNDLE_SRC / "server" / "launch.mjs", bundle_dst / "server" / "launch.mjs")
        (self.src / "LICENSE").write_text("MIT License fixture\n")

        bindir = self.root / "bin"
        bindir.mkdir()
        (bindir / "go").write_text(FAKE_GO)
        (bindir / "go").chmod(0o755)
        self.env = dict(os.environ, PATH=f"{bindir}:{os.environ['PATH']}",
                        GIT_AUTHOR_DATE="2026-10-01T12:00:00Z", GIT_COMMITTER_DATE="2026-10-01T12:00:00Z")
        git = ["git", "-C", str(self.src), "-c", "user.name=F", "-c", "user.email=f@example.test"]
        for argv in (["init", "-q"], ["add", "."], ["commit", "-qm", "fixture"], ["tag", "v9.8.7"]):
            subprocess.run(git + argv, check=True, env=self.env)

    def pack(self, out, *extra_args):
        return subprocess.run(
            ["python3", str(self.src / "tools" / "release" / "package.py"), "--tag", "v9.8.7", "--out", str(out), "--signing-key", str(self.signing_key), *extra_args],
            env=self.env, capture_output=True, text=True,
        )

    def unpack_manifest(self, mcpb_path):
        unpack_dir = self.root / "unpack"
        r = subprocess.run(["npx", "--yes", "@anthropic-ai/mcpb@2.1.2", "unpack", str(mcpb_path), str(unpack_dir)],
                            capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        return json.loads((unpack_dir / "manifest.json").read_text())

    def test_refuses_without_allow_placeholders_naming_the_real_reason(self):
        out = self.root / "out"
        r = self.pack(out)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("stamped public snapshot checkout", r.stderr)
        self.assertFalse(out.exists())

    def test_allow_placeholders_ships_peer_mcpb_with_checksum_in_sha256sums(self):
        out = self.root / "out"
        r = self.pack(out, "--allow-placeholders")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertTrue((out / "peer.mcpb").exists())
        self.assertFalse((out / "peer.mcpb.sha256").exists())
        sums = (out / "SHA256SUMS").read_text()
        import hashlib
        digest = hashlib.sha256((out / "peer.mcpb").read_bytes()).hexdigest()
        self.assertIn(f"{digest}  peer.mcpb\n", sums)

    def test_peer_min_version_stamp_equals_the_tag_passed_through(self):
        out = self.root / "out"
        r = self.pack(out, "--allow-placeholders")
        self.assertEqual(r.returncode, 0, r.stderr)
        manifest = self.unpack_manifest(out / "peer.mcpb")
        self.assertEqual(manifest["version"], "9.8.7")  # build.sh strips the leading 'v'
        self.assertEqual(manifest["server"]["mcp_config"]["env"]["PEER_MIN_VERSION"], "9.8.7")

    def test_dry_run_prints_the_bundle_step_and_builds_nothing(self):
        out = self.root / "out"
        r = self.pack(out, "--dry-run")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("peer.mcpb", r.stdout)
        self.assertIn("build.sh", r.stdout)
        self.assertFalse(out.exists())
        self.assertFalse((self.src / "tracked").with_suffix(".touched").exists())  # nothing else ran either

    def test_dry_run_with_allow_placeholders_names_the_flag_in_the_plan(self):
        out = self.root / "out"
        r = self.pack(out, "--dry-run", "--allow-placeholders")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("--allow-placeholders", r.stdout)
        self.assertFalse(out.exists())


if __name__ == "__main__":
    unittest.main()
