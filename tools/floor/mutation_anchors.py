"""Shared source-anchor validation for floor mutation tables.

Both the delta-scoped mutation engine and the unconditional table sweep must
resolve and count an anchor the same way.  A mismatch here would let one gate
call a table healthy while the other rejects the same entry.
"""
import os
import re


def go_import_paths(pkg_dirs, _cwd=None):
    """Import paths for package directories, from the nearest go.mod.

    Deliberately not `go list`: deriving the path from go.mod's module line
    keeps the runner invocation count (and env custody) exactly what it was —
    the only go processes the engine starts are the test runs themselves.
    Returns None if any directory has no go.mod above it, in which case the
    caller runs whole packages as before.
    """
    paths = []
    for d in pkg_dirs:
        here = os.path.realpath(d)
        mod_dir = here
        while not os.path.isfile(os.path.join(mod_dir, 'go.mod')):
            parent = os.path.dirname(mod_dir)
            if parent == mod_dir:
                return None
            mod_dir = parent
        module = None
        try:
            with open(os.path.join(mod_dir, 'go.mod')) as f:
                for line in f:
                    m = re.match(r'^\s*module\s+"?([^\s"]+)"?', line)
                    if m:
                        module = m.group(1)
                        break
        except OSError:
            return None
        if not module:
            return None
        rel = os.path.relpath(here, mod_dir)
        paths.append(module if rel == '.' else module + '/' + rel.replace(os.sep, '/'))
    return paths


def check_anchor(repo_root, entry):
    """Read one anchor and report whether it occurs exactly once.

    The result deliberately retains the source text for mutate_engine's later
    replacement work.  ``file`` resolution and the default text encoding are
    the engine's historical behavior, now shared with the whole-table check.
    """
    if not isinstance(entry, dict):
        return {"error": "entry is not an object"}

    file_rel = entry.get("file")
    find_text = entry.get("find")
    if not isinstance(file_rel, str) or not isinstance(find_text, str):
        return {
            "file": file_rel if isinstance(file_rel, str) else None,
            "error": "entry needs string file and find fields",
        }

    source_path = os.path.join(repo_root, file_rel)
    if not os.path.isfile(source_path):
        return {
            "file": file_rel,
            "error": f"{file_rel} does not exist under {repo_root}",
        }

    try:
        with open(source_path, encoding="utf-8") as source_file:
            original = source_file.read()
    except (OSError, UnicodeError) as exc:
        return {
            "file": file_rel,
            "error": f"cannot read {file_rel} as UTF-8: {exc}",
        }
    matches = original.count(find_text)
    if matches != 1:
        return {
            "file": file_rel,
            "matches": matches,
            "error": f"anchor not unique in {file_rel} (found {matches}x) — mutation table has rotted",
        }

    return {
        "file": file_rel,
        "matches": matches,
        "original": original,
        "error": None,
    }
