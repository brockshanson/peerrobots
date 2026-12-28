#!/usr/bin/env python3
"""Unit tests for the standard-library-only Stranger Lab extractor."""

from __future__ import annotations

import importlib.util
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


LAB = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("stranger_lab_extract", LAB / "extract.py")
assert SPEC is not None and SPEC.loader is not None
extractor = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = extractor
SPEC.loader.exec_module(extractor)
REPO = LAB.parents[1]


class ExtractorTests(unittest.TestCase):
    def test_real_docs_are_fully_accounted_for(self) -> None:
        """total_shell_blocks must match an independent fence count, not a magic number that drifts as the docs change."""
        with tempfile.TemporaryDirectory() as temp:
            temp_path = Path(temp)
            manifest = temp_path / "manifest.json"
            runner = temp_path / "steps.sh"
            record = extractor.extract(REPO, runner, manifest, ["README.md", "SETUP.md"])

            fence_pattern = re.compile(r"^\s*```\s*(?:bash|sh|shell)\b", re.MULTILINE)
            expected_total = sum(
                len(fence_pattern.findall((REPO / doc).read_text(encoding="utf-8")))
                for doc in ("README.md", "SETUP.md")
            )
            self.assertGreater(expected_total, 0)
            self.assertEqual(record["total_shell_blocks"], expected_total)
            self.assertEqual(record["total_shell_blocks"], record["selected_blocks"] + record["skipped_blocks"])
            self.assertTrue(runner.is_file())
            self.assertTrue((temp_path / ".stranger-lab-blocks").is_dir())
            self.assertEqual(json.loads(manifest.read_text(encoding="utf-8")), record)

            entries = {entry["id"]: entry for entry in record["blocks"]}
            self.assertTrue(any(entry["action"] == "run" for entry in entries.values()))
            self.assertTrue(any(entry["reason"] == "requires_real_credentials" for entry in entries.values()))
            self.assertTrue(any(entry["reason"] == "would_make_a_real_provider_call" for entry in entries.values()))
            self.assertTrue(any(entry["reason"] == "documentation_placeholder_or_example" for entry in entries.values()))

            self.assertTrue(
                any(
                    entry["stand_in"] == "lab_stages_a_locally_built_release_in_place_of_the_releases_page_download"
                    for entry in entries.values()
                ),
                "the Quick Start installer block should be marked as depending on a staged stand-in release",
            )

    def test_classifier_keeps_safe_shell_and_excludes_credentialed_example(self) -> None:
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / "README.md").write_text(
                "# Install\n```sh\nprintf 'safe\\n'\n```\n\n# Seats\n```bash\ncodex login\n```\n",
                encoding="utf-8",
            )
            (root / "SETUP.md").write_text(
                "# Example\n```sh\npeer ask codex 'hello'\n```\n",
                encoding="utf-8",
            )
            record = extractor.extract(root, root / "steps.sh", root / "manifest.json", ["README.md", "SETUP.md"])
            actions = [(entry["action"], entry["reason"]) for entry in record["blocks"]]
            self.assertEqual(
                actions,
                [
                    ("run", None),
                    ("skip", "requires_real_credentials"),
                    ("skip", "would_make_a_real_provider_call"),
                ],
            )
            self.assertIn("run_block 'block-001'", (root / "steps.sh").read_text(encoding="utf-8"))

    def test_unterminated_fence_is_a_hard_error(self) -> None:
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / "README.md").write_text("```bash\necho no close\n", encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "unterminated shell fence"):
                extractor.read_blocks(root, ["README.md"])

    def test_non_shell_fences_do_not_create_headings_or_shell_blocks(self) -> None:
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / "README.md").write_text(
                "# Actual heading\n```powershell\n# This is code, not a heading\n```\n```sh\necho safe\n```\n",
                encoding="utf-8",
            )
            blocks = extractor.read_blocks(root, ["README.md"])
            self.assertEqual(len(blocks), 1)
            self.assertEqual(blocks[0].heading, "Actual heading")

    def test_generated_runner_records_one_result_per_safe_block(self) -> None:
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / "README.md").write_text("# Install\n```sh\nprintf 'hello stranger'\n```\n", encoding="utf-8")
            output = root / "out" / "steps.sh"
            result_file = root / "results.jsonl"
            log_dir = root / "logs"
            extractor.extract(root, output, root / "manifest.json", ["README.md"])
            environment = os.environ | {
                "STRANGER_LAB_RESULT_FILE": str(result_file),
                "STRANGER_LAB_LOG_DIR": str(log_dir),
                "STRANGER_LAB_WORKDIR": str(root),
            }
            completed = subprocess.run(["bash", str(output)], cwd=root, env=environment, capture_output=True, text=True)
            self.assertEqual(completed.returncode, 0, completed.stderr)
            results = [json.loads(line) for line in result_file.read_text(encoding="utf-8").splitlines()]
            self.assertEqual([(result["id"], result["status"], result["exit_code"]) for result in results], [("block-001", "pass", 0)])
            self.assertEqual((log_dir / "block-001.log").read_text(encoding="utf-8"), "hello stranger")

    def test_a_failing_first_command_fails_the_block_even_when_a_later_export_succeeds(self) -> None:
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / "README.md").write_text(
                "# Install\n```sh\nfalse\nexport STRANGER_LAB_TEST_VAR=set\n```\n",
                encoding="utf-8",
            )
            output = root / "out" / "steps.sh"
            result_file = root / "results.jsonl"
            log_dir = root / "logs"
            extractor.extract(root, output, root / "manifest.json", ["README.md"])
            environment = os.environ | {
                "STRANGER_LAB_RESULT_FILE": str(result_file),
                "STRANGER_LAB_LOG_DIR": str(log_dir),
                "STRANGER_LAB_WORKDIR": str(root),
            }
            completed = subprocess.run(["bash", str(output)], cwd=root, env=environment, capture_output=True, text=True)
            self.assertEqual(completed.returncode, 0, completed.stderr)
            results = [json.loads(line) for line in result_file.read_text(encoding="utf-8").splitlines()]
            self.assertEqual(len(results), 1)
            self.assertEqual(results[0]["id"], "block-001")
            self.assertEqual(results[0]["status"], "fail")
            self.assertNotEqual(results[0]["exit_code"], 0)


class PinnedReleaseInstallTests(unittest.TestCase):
    def test_a_releases_download_block_is_skipped_with_its_reason(self) -> None:
        """The README's pinned install fetches from the published release, which a clean offline container has no way to reach."""
        block = extractor.Block(
            id="b1",
            document="README.md",
            start_line=1,
            end_line=3,
            heading="Install",
            language="sh",
            content="curl -fsSLO https://github.com/brockshanson/peerrobots/releases/download/v1.0.0/install.sh\n",
        )
        self.assertEqual(
            extractor.skip_reason(block),
            "requires_the_published_release_not_in_the_lab",
        )

    def test_the_directory_install_still_runs(self) -> None:
        block = extractor.Block(
            id="b2",
            document="README.md",
            start_line=1,
            end_line=3,
            heading="Install",
            language="sh",
            content='bash ./install.sh v1.0.0 "$PWD"\n',
        )
        self.assertIsNone(extractor.skip_reason(block))
        self.assertIsNotNone(extractor.stand_in_reason(block))


if __name__ == "__main__":
    unittest.main()

