"""Release archives are byte-reproducible.

Packages the same tag twice, under different umasks, clocks and TZ, and
compares SHA256SUMS. A fake `go` stands in for the toolchain (as in
tests/unit/wave-g-release.test.js), so only the archive layer is under test.
"""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import time
import unittest
import zipfile

ROOT = Path(__file__).resolve().parents[2]
PACKAGE = ROOT / "tools" / "release" / "package.py"
BUNDLE_SRC = ROOT / "integrations" / "claude-desktop"
FAKE_GO = """#!/usr/bin/env bash
set -eu
while [ "$1" != -o ]; do shift; done
printf '%s/%s binary\\n' "$GOOS" "$GOARCH" > "$2"
"""


class ReleaseReproducibleTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix="release-repro-")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.signing_key = self.root / "release-signing-key"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(self.signing_key)],
                       check=True, capture_output=True)
        self.src = self.root / "src"
        (self.src / "tools" / "release").mkdir(parents=True)
        shutil.copy(PACKAGE, self.src / "tools" / "release" / "package.py")
        for name in ("install.sh", "install.ps1"):
            shutil.copy(PACKAGE.with_name(name), self.src / "tools" / "release" / name)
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
        self.epoch = int(subprocess.check_output(["git", "-C", str(self.src), "log", "-1", "--format=%ct"], env=self.env))

    def pack(self, out, umask, tz):
        def pre():
            os.umask(umask)
        env = dict(self.env, TZ=tz)
        subprocess.run(["python3", str(self.src / "tools" / "release" / "package.py"), "--tag", "v9.8.7", "--out", str(out), "--binaries-only", "--signing-key", str(self.signing_key)],
                       check=True, env=env, preexec_fn=pre, capture_output=True)
        return (out / "SHA256SUMS").read_text()

    def test_checksum_signature_verifies_and_rejects_tampering_and_wrong_namespace(self):
        out = self.root / "signed"
        self.pack(out, 0o022, "UTC")
        source = json.loads((out / "SOURCE.json").read_text())
        self.assertFalse(source["unsigned"])
        allowed_signers = self.root / "allowed_signers"
        public_key = subprocess.check_output(["ssh-keygen", "-y", "-f", str(self.signing_key)], text=True).strip()
        allowed_signers.write_text(f"release@peerrobots {public_key}\n")

        def verify(checksums, namespace="peerrobots-release"):
            return subprocess.run(
                ["ssh-keygen", "-Y", "verify", "-f", str(allowed_signers),
                 "-I", "release@peerrobots", "-n", namespace,
                 "-s", str(out / "SHA256SUMS.sig")],
                input=checksums, text=True, capture_output=True,
            )

        sums = (out / "SHA256SUMS").read_text()
        self.assertEqual(verify(sums).returncode, 0)
        self.assertNotEqual(verify(sums + "tampered\n").returncode, 0)
        self.assertNotEqual(verify(sums, "wrong-namespace").returncode, 0)

    def test_release_docs_describe_available_signatures_without_historical_claims(self):
        guide = (ROOT / "docs" / "verify-a-download.md").read_text()
        release_docs = (ROOT / "docs" / "reference" / "build-and-release.md").read_text()
        self.assertIn("If both `SHA256SUMS` and `SHA256SUMS.sig` are present", guide)
        self.assertIn("allowed_signers", guide)
        for document in (guide, release_docs):
            self.assertNotIn("Releases cut before", document)
            self.assertNotIn("Checksum signatures apply only to releases cut after", document)

    def test_make_release_without_signing_key_fails_clearly(self):
        result = subprocess.run(["make", "release", "SIGNING_KEY="], cwd=ROOT, text=True, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("SIGNING_KEY is required", result.stderr)

    def test_two_runs_are_byte_identical(self):
        a = self.pack(self.root / "a", 0o022, "UTC")
        time.sleep(1.1)  # a different wall clock for every mtime the builder would record
        b = self.pack(self.root / "b", 0o077, "America/Denver")
        self.assertEqual(len(a.splitlines()), 9)
        a_lines = dict(line.split('  ', 1)[::-1] for line in a.splitlines())
        b_lines = dict(line.split('  ', 1)[::-1] for line in b.splitlines())
        self.assertEqual(set(a_lines), set(b_lines))
        for name in a_lines:
            if name == 'peer.mcpb':
                continue
            self.assertEqual(a_lines[name], b_lines[name], name)

    def test_member_metadata_comes_from_the_commit(self):
        out = self.root / "m"
        self.pack(out, 0o027, "UTC")
        with tarfile.open(out / "peer_v9.8.7_linux_amd64.tar.gz") as tf:
            members = tf.getmembers()
            self.assertEqual([m.name for m in members], ["peer", "peer-setup"])
            for m in members:
                self.assertEqual((m.uid, m.gid, m.uname, m.gname, m.mode, m.mtime), (0, 0, "", "", 0o755, self.epoch))
        raw = (out / "peer_v9.8.7_linux_amd64.tar.gz").read_bytes()
        self.assertEqual(int.from_bytes(raw[4:8], "little"), self.epoch)  # gzip MTIME
        self.assertEqual(raw[3] & 0x08, 0)  # no FNAME
        with zipfile.ZipFile(out / "peer_v9.8.7_windows_amd64.zip") as zf:
            for info in zf.infolist():
                self.assertEqual(info.date_time, time.gmtime(self.epoch)[:6])
                self.assertEqual(info.external_attr >> 16, 0o100755)


if __name__ == "__main__":
    unittest.main()
