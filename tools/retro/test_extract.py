#!/usr/bin/env python3
"""Narrow regression tests for the retrospective extractor."""

from __future__ import annotations

import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent))

from extract import SYNTHETIC_ENGAGEMENT, build_synthetic_fixture, extract_dataset


class PatchIDMatcherTests(unittest.TestCase):
    def test_lane_capture_matches_cherry_picked_landing_by_stable_patch_id(self) -> None:
        """The target copy retains a capture-like subject but is not lane custody."""
        with tempfile.TemporaryDirectory(prefix="peer-retro-patch-id-") as temporary:
            repo, peer, db_path = build_synthetic_fixture(Path(temporary))
            extract_dataset(repo, peer, db_path, ["main"])
            with sqlite3.connect(db_path) as connection:
                row = connection.execute(
                    """
                    SELECT capture_commit, landed_commit, match_kind
                    FROM capture_matches WHERE engagement_id = ?
                    """,
                    (SYNTHETIC_ENGAGEMENT,),
                ).fetchone()
                self.assertIsNotNone(row)
                assert row is not None
                self.assertNotEqual(row[0], row[1])
                self.assertEqual("patch_id", row[2])
                lane = connection.execute(
                    "SELECT 1 FROM git_refs WHERE ref_kind = 'lane' AND engagement_id = ?",
                    (SYNTHETIC_ENGAGEMENT,),
                ).fetchone()
                self.assertIsNotNone(lane)


if __name__ == "__main__":
    unittest.main()
