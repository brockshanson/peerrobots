#!/usr/bin/env python3
"""Verify protected safety tests and comments for lane certification."""
import argparse
import datetime
import hashlib
import json
import os
import re
import subprocess
import sys


TESTS_MANIFEST = "tools/floor/protected-tests.json"
COMMENTS_MANIFEST = "tools/floor/protected-comments.json"
DATE_REFERENCE = re.compile(r"\b\d{4}-\d{2}-\d{2}\b")
MESSAGE_REFERENCE = re.compile(r"\b(?:message|msg)(?:[-_:# ]*id)?[-_:# ]+[A-Za-z0-9][A-Za-z0-9._:-]{3,}\b", re.IGNORECASE)
ASSERTION = re.compile(r"\b(?:t\.(?:Fatal|Error|Errorf)|require\.|assert\.|expect\s*\()")


def emit(value, code=None):
    sys.stdout.write(json.dumps(value, indent=2, sort_keys=True) + "\n")
    if code is not None:
        raise SystemExit(code)


def load_json_path(path, label, errors, required=True):
    try:
        with open(path, encoding="utf-8") as source:
            return json.load(source)
    except FileNotFoundError:
        if required:
            errors.append(f"{label} is missing: {path}")
    except (OSError, UnicodeError, json.JSONDecodeError) as exc:
        errors.append(f"{label} is unreadable: {path}: {exc}")
    return None


def load_json_ref(repo, ref, relpath, label, errors):
    result = subprocess.run(
        ["git", "-C", repo, "show", f"{ref}:{relpath}"], capture_output=True, text=True
    )
    if result.returncode != 0:
        commit = subprocess.run(
            ["git", "-C", repo, "rev-parse", "--verify", f"{ref}^{{commit}}"],
            capture_output=True,
            text=True,
        )
        if commit.returncode != 0:
            errors.append(f"cannot resolve base {ref} while reading {label}: {commit.stderr.strip()}")
            return None, False
        exists = subprocess.run(
            ["git", "-C", repo, "cat-file", "-e", f"{ref}:{relpath}"],
            capture_output=True,
            text=True,
        )
        if exists.returncode != 0:
            return None, False
        errors.append(f"base {label} is unreadable at {ref}:{relpath}: {result.stderr.strip()}")
        return None, True
    try:
        return json.loads(result.stdout), True
    except json.JSONDecodeError as exc:
        errors.append(f"base {label} is invalid at {ref}:{relpath}: {exc}")
        return None, True


def manifest_entries(raw, key, label, errors):
    if raw is None:
        return []
    entries = raw.get(key) if isinstance(raw, dict) else raw
    if not isinstance(entries, list):
        errors.append(f"{label} must contain an array named {key!r}")
        return []
    return entries


def sha256(content):
    return hashlib.sha256(content).hexdigest()


def go_source(source, test_name):
    helper = os.path.join(os.path.dirname(os.path.abspath(__file__)), "protect_ast.go")
    helper_dir = os.path.dirname(helper)
    environment = dict(os.environ)
    environment["GOTOOLCHAIN"] = "local"
    result = subprocess.run(
        ["go", "run", helper, "--", "-", test_name],
        capture_output=True,
        cwd=helper_dir,
        env=environment,
        input=source,
    )
    if result.returncode != 0:
        detail = result.stderr.decode("utf-8", "replace").strip() or "go/ast extractor failed"
        raise ValueError(detail)
    return result.stdout


def go_body(path, test_name):
    with open(path, "rb") as source:
        return go_source(source.read(), test_name)


def skip_js_string(source, index, quote):
    index += 1
    while index < len(source):
        char = source[index]
        if char == "\\":
            index += 2
        elif char == quote:
            return index + 1
        else:
            index += 1
    raise ValueError("unterminated JavaScript string")


def skip_js_template(source, index):
    return skip_js_string(source, index, "`")


def skip_js_comment(source, index):
    if source.startswith("//", index):
        end = source.find("\n", index + 2)
        return len(source) if end < 0 else end + 1
    end = source.find("*/", index + 2)
    if end < 0:
        raise ValueError("unterminated JavaScript block comment")
    return end + 2


def js_call_block(source, test_name):
    pattern = re.compile(r"\b(?:it|test)\s*\(\s*([\"'`])" + re.escape(test_name) + r"\1")
    match = pattern.search(source)
    if not match:
        raise ValueError(f"named Jest block {test_name!r} is absent")
    start = match.start()
    parens = 0
    braces = 0
    index = source.find("(", match.start(), match.end())
    if index < 0:
        raise ValueError(f"named Jest block {test_name!r} has no call")
    while index < len(source):
        char = source[index]
        if char in "\"'":
            index = skip_js_string(source, index, char)
            continue
        if char == "`":
            index = skip_js_template(source, index)
            continue
        if source.startswith("//", index) or source.startswith("/*", index):
            index = skip_js_comment(source, index)
            continue
        if char == "(":
            parens += 1
        elif char == ")":
            parens -= 1
            if parens == 0 and braces == 0:
                return source[start : index + 1].encode()
        elif char == "{":
            braces += 1
        elif char == "}":
            braces -= 1
        index += 1
    raise ValueError(f"named Jest block {test_name!r} is not closed")


def test_body(root, entry):
    path = entry.get("file")
    name = entry.get("name")
    if not isinstance(path, str) or not isinstance(name, str) or not path or not name:
        raise ValueError("protected test needs non-empty file and name")
    full_path = os.path.join(root, path)
    if path.endswith("_test.go"):
        return go_body(full_path, name)
    if path.endswith(".test.js"):
        with open(full_path, encoding="utf-8") as source:
            return js_call_block(source, name)
    raise ValueError(f"protected test {path}:{name} has an unsupported test file extension")


def test_body_ref(repo, ref, entry):
    path = entry.get("file")
    name = entry.get("name")
    if not isinstance(path, str) or not isinstance(name, str) or not path or not name:
        raise ValueError("protected test needs non-empty file and name")
    source = git_file(repo, ref, path)
    if path.endswith("_test.go"):
        return go_source(source, name)
    if path.endswith(".test.js"):
        return js_call_block(source.decode("utf-8"), name)
    raise ValueError(f"protected test {path}:{name} has an unsupported test file extension")


def test_key(entry):
    return (entry.get("file"), entry.get("name"))


def valid_reference(value):
    return isinstance(value, str) and bool(value.strip()) and (bool(DATE_REFERENCE.search(value)) or bool(MESSAGE_REFERENCE.search(value)))


def overrides_by_key(raw, errors):
    result = {}
    for entry in manifest_entries(raw, "overrides", "protected-overrides", errors):
        if not isinstance(entry, dict):
            errors.append("protected override must be an object")
            continue
        kind = entry.get("kind", "test")
        reason = entry.get("reason")
        ruling = entry.get("owner_ruling")
        if not isinstance(reason, str) or not reason.strip():
            errors.append(f"protected override {kind!r} lacks a reason")
        if not valid_reference(ruling):
            errors.append(f"protected override {kind!r} lacks an owner_ruling date or message reference")
        if kind == "test":
            key = ("test", entry.get("file"), entry.get("name"))
            fields = ("candidate_base", "from_sha256", "to_sha256")
        elif kind == "comment":
            key = ("comment", entry.get("file"), entry.get("from_sha256"))
            fields = ("candidate_base", "from_sha256")
        else:
            errors.append(f"protected override has unsupported kind {kind!r}")
            continue
        for field in fields:
            value = entry.get(field)
            width = 40 if field == "candidate_base" else 64
            if not isinstance(value, str) or not re.fullmatch(rf"[0-9a-f]{{{width}}}", value):
                errors.append(f"protected override {key[1]}:{key[2]} has invalid {field}")
        expiry = entry.get("expires")
        try:
            expires_on = datetime.date.fromisoformat(expiry) if isinstance(expiry, str) else None
        except ValueError:
            expires_on = None
        if expires_on is None:
            errors.append(f"protected override {key[1]}:{key[2]} has invalid expires date")
        elif expires_on < datetime.date.today():
            errors.append(f"protected override {key[1]}:{key[2]} expired on {expiry}")
        if key in result:
            errors.append(f"duplicate protected override for {key[1:]}")
        result[key] = entry
    return result


def path_matches(pattern, relpath):
    regex = ""
    index = 0
    while index < len(pattern):
        char = pattern[index]
        if char == "*" and index + 1 < len(pattern) and pattern[index + 1] == "*":
            if index + 2 < len(pattern) and pattern[index + 2] == "/":
                regex += "(?:.*/)?"
                index += 3
                continue
            regex += ".*"
            index += 2
            continue
        if char == "*":
            regex += "[^/]*"
        elif char == "?":
            regex += "[^/]"
        else:
            regex += re.escape(char)
        index += 1
    return re.fullmatch(regex, relpath) is not None


def protected_patterns(raw, errors):
    patterns = manifest_entries(raw, "files", "protected-comments", errors)
    output = []
    for entry in patterns:
        pattern = entry.get("pattern") if isinstance(entry, dict) else entry
        if not isinstance(pattern, str) or not pattern:
            errors.append("protected comment file entry needs a non-empty pattern")
            continue
        output.append(pattern)
    return output


def comment_blocks(source):
    blocks = []
    index = 0
    state = "normal"
    while index < len(source):
        char = source[index]
        if state == "normal":
            if source.startswith("//", index):
                end = source.find("\n", index)
                end = len(source) if end < 0 else end
                blocks.append(source[index:end].encode())
                index = end
                continue
            if source.startswith("/*", index):
                end = source.find("*/", index + 2)
                if end < 0:
                    break
                end += 2
                blocks.append(source[index:end].encode())
                index = end
                continue
            if char == '"':
                state = "string"
            elif char == "'":
                state = "rune"
            elif char == "`":
                state = "raw"
        elif state in ("string", "rune"):
            if char == "\\":
                index += 2
                continue
            if (state == "string" and char == '"') or (state == "rune" and char == "'"):
                state = "normal"
        elif state == "raw" and char == "`":
            state = "normal"
        index += 1
    return blocks


def git_paths(repo, ref):
    result = subprocess.run(
        ["git", "-C", repo, "ls-tree", "-r", "--name-only", ref], capture_output=True, text=True
    )
    if result.returncode != 0:
        raise ValueError(result.stderr.strip() or f"cannot list {ref}")
    return [line for line in result.stdout.splitlines() if line]


def git_file(repo, ref, relpath):
    result = subprocess.run(
        ["git", "-C", repo, "show", f"{ref}:{relpath}"], capture_output=True
    )
    if result.returncode != 0:
        raise ValueError(result.stderr.decode("utf-8", "replace").strip() or f"cannot read {ref}:{relpath}")
    return result.stdout


def certifier_baseline(root, relpath, label, errors):
    """Use the certifier's policy only for a PeerRobots candidate predating it.

    A fixture or another Go module is not a partial PeerRobots checkout. It has
    no applicable certifier baseline, while a PeerRobots candidate must not
    turn a failed/missing base policy read into an unprotected candidate.
    """
    try:
        with open(os.path.join(root, "go.mod"), encoding="utf-8") as source:
            module = re.search(r"^module\s+(\S+)", source.read(), re.MULTILINE)
    except (OSError, UnicodeError):
        module = None
    if module is None or module.group(1) != "github.com/peerrobots/peerrobots":
        return None
    return load_json_path(
        os.path.join(os.path.dirname(os.path.abspath(__file__)), os.path.basename(relpath)),
        f"certifier {label}",
        errors,
    )


def load_external_overrides(path, errors):
    if path is None:
        return {"overrides": []}
    return load_json_path(path, "operator protected-overrides", errors)


def override_receipt(entry):
    return {
        key: entry[key]
        for key in ("kind", "file", "name", "candidate_base", "from_sha256", "to_sha256", "owner_ruling", "expires", "reason")
        if key in entry
    }


def valid_test_override(override, base_entry, base_hash, candidate_entry, actual, base, errors):
    if override is None:
        return False
    key = f"{base_entry.get('file')}:{base_entry.get('name')}"
    if override.get("candidate_base") != base:
        errors.append(f"protected override targets a different candidate base: {key}")
        return False
    if override.get("from_sha256") != base_hash:
        errors.append(f"protected override from_sha256 does not match base: {key}")
        return False
    if base_hash == override.get("to_sha256"):
        errors.append(f"protected override is stale because base already has to_sha256: {key}")
        return False
    if candidate_entry is None or actual is None:
        errors.append(f"protected override cannot permit a missing test: {key}")
        return False
    if candidate_entry.get("sha256") != override.get("to_sha256"):
        errors.append(f"protected override to_sha256 does not match candidate manifest: {key}")
        return False
    if actual != override.get("to_sha256"):
        errors.append(f"protected override to_sha256 does not match candidate test: {key}")
        return False
    return True


def valid_comment_override(override, relpath, digest, base, errors):
    if override is None:
        return False
    if override.get("candidate_base") != base:
        errors.append(f"protected comment override targets a different candidate base: {relpath}:{digest}")
        return False
    if override.get("from_sha256") != digest:
        errors.append(f"protected comment override from_sha256 does not match base comment: {relpath}:{digest}")
        return False
    return True


def verify(root, base, overrides_path=None):
    errors = []
    candidate_tests_raw = load_json_path(os.path.join(root, TESTS_MANIFEST), "protected-tests", errors, required=False)
    base_tests_raw, base_has_tests_manifest = load_json_ref(root, base, TESTS_MANIFEST, "protected-tests", errors)
    candidate_comments_raw = load_json_path(os.path.join(root, COMMENTS_MANIFEST), "protected-comments", errors, required=False)
    base_comments_raw, base_has_comments_manifest = load_json_ref(root, base, COMMENTS_MANIFEST, "protected-comments", errors)
    tests_use_certifier_baseline = False
    comments_use_certifier_baseline = False
    if base_tests_raw is None and not base_has_tests_manifest:
        base_tests_raw = certifier_baseline(root, TESTS_MANIFEST, "protected-tests", errors)
        tests_use_certifier_baseline = base_tests_raw is not None
    if base_comments_raw is None and not base_has_comments_manifest:
        base_comments_raw = certifier_baseline(root, COMMENTS_MANIFEST, "protected-comments", errors)
        comments_use_certifier_baseline = base_comments_raw is not None
    base_has_policy = base_tests_raw is not None or base_comments_raw is not None
    if base_has_tests_manifest and candidate_tests_raw is None:
        errors.append("candidate removed protected-tests.json")
    if base_has_comments_manifest and candidate_comments_raw is None:
        errors.append("candidate removed protected-comments.json")
    if candidate_tests_raw is None and candidate_comments_raw is None and not base_has_policy:
        return {
            "ok": True,
            "status": "not_configured",
            "protected_tests": {"checked": 0},
            "protected_comments": {"checked": 0},
            "overrides_applied": [],
            "errors": [],
        }
    overrides = overrides_by_key(load_external_overrides(overrides_path, errors) or {"overrides": []}, errors)
    candidate_tests = manifest_entries(
        base_tests_raw if tests_use_certifier_baseline else candidate_tests_raw or {"tests": []},
        "tests",
        "protected-tests",
        errors,
    )
    base_tests = manifest_entries(base_tests_raw or {"tests": []}, "tests", "protected-tests", errors)
    candidate_by_key = {}
    for entry in candidate_tests:
        if not isinstance(entry, dict):
            errors.append("protected test entry must be an object")
            continue
        key = test_key(entry)
        if key in candidate_by_key:
            errors.append(f"duplicate protected test entry for {key[0]}:{key[1]}")
        candidate_by_key[key] = entry
    base_by_key = {}
    for entry in base_tests:
        if not isinstance(entry, dict):
            errors.append("base protected test entry must be an object")
            continue
        base_by_key[test_key(entry)] = entry
    actual_by_key = {}
    for key, entry in candidate_by_key.items():
        expected = entry.get("sha256")
        if not isinstance(expected, str) or not re.fullmatch(r"[0-9a-f]{64}", expected):
            errors.append(f"protected test has invalid sha256: {key[0]}:{key[1]}")
            continue
        try:
            actual = sha256(test_body(root, entry))
        except (OSError, ValueError) as exc:
            errors.append(f"protected test is absent or unreadable: {key[0]}:{key[1]}: {exc}")
            continue
        actual_by_key[key] = actual
        if actual != expected:
            errors.append(f"protected test hash does not match manifest: {key[0]}:{key[1]}")
    applied_overrides = []
    applied_keys = set()
    for key, base_entry in base_by_key.items():
        candidate_entry = candidate_by_key.get(key)
        actual = actual_by_key.get(key)
        override = overrides.get(("test", *key))
        try:
            base_hash = sha256(test_body_ref(root, base, base_entry))
        except (OSError, UnicodeError, ValueError) as exc:
            errors.append(f"baseline protected test is absent or unreadable: {key[0]}:{key[1]}: {exc}")
            continue
        if candidate_entry is None:
            errors.append(f"protected test disappeared without override: {key[0]}:{key[1]}")
            valid_test_override(override, base_entry, base_hash, None, None, base, errors)
            continue
        if candidate_entry.get("reason") != base_entry.get("reason"):
            errors.append(f"protected test rationale changed: {key[0]}:{key[1]}")
        changed = candidate_entry.get("sha256") != base_hash or actual != base_hash
        permitted = valid_test_override(override, base_entry, base_hash, candidate_entry, actual, base, errors)
        if changed and not permitted:
            errors.append(f"protected test body changed without override: {key[0]}:{key[1]}")
        if permitted:
            applied_overrides.append(override_receipt(override))
            applied_keys.add(("test", *key))
    candidate_patterns = protected_patterns(
        base_comments_raw if comments_use_certifier_baseline else candidate_comments_raw or {"files": []},
        errors,
    )
    base_patterns = protected_patterns(base_comments_raw or candidate_comments_raw or {"files": []}, errors)
    checked_comments = 0
    try:
        base_paths = git_paths(root, base)
    except ValueError as exc:
        errors.append(f"cannot inspect protected comments: {exc}")
        base_paths = []
    for relpath in base_paths:
        if not any(path_matches(pattern, relpath) for pattern in base_patterns):
            continue
        try:
            before = comment_blocks(git_file(root, base, relpath).decode("utf-8"))
        except (UnicodeError, ValueError) as exc:
            errors.append(f"cannot read protected comments in {relpath}: {exc}")
            continue
        try:
            with open(os.path.join(root, relpath), encoding="utf-8") as source:
                after = source.read()
        except (OSError, UnicodeError):
            after = ""
        for block in before:
            checked_comments += 1
            digest = sha256(block)
            if block.decode("utf-8") not in after:
                key = ("comment", relpath, digest)
                override = overrides.get(key)
                if valid_comment_override(override, relpath, digest, base, errors):
                    applied_overrides.append(override_receipt(override))
                    applied_keys.add(key)
                else:
                    errors.append(f"protected safety comment shrank or disappeared without override: {relpath}:{digest}")
    for key in overrides:
        if key[0] == "test" and key[1:] not in base_by_key:
            errors.append(f"protected override names no baseline test: {key[1]}:{key[2]}")
        elif key not in applied_keys:
            errors.append(f"protected override did not apply to a changed protected item: {key[1]}:{key[2]}")
    return {
        "ok": not errors,
        "status": "configured",
        "protected_tests": {"checked": len(candidate_by_key), "baseline": len(base_by_key)},
        "protected_comments": {"checked": checked_comments, "patterns": candidate_patterns},
        "overrides_applied": applied_overrides,
        "errors": errors,
    }


def refresh(root, overrides_path):
    errors = []
    manifest_path = os.path.join(root, TESTS_MANIFEST)
    manifest = load_json_path(manifest_path, "protected-tests", errors)
    overrides = overrides_by_key(load_external_overrides(overrides_path, errors), errors)
    entries = manifest_entries(manifest or {"tests": []}, "tests", "protected-tests", errors)
    by_key = {test_key(entry): entry for entry in entries if isinstance(entry, dict)}
    refreshed = []
    for key, entry in by_key.items():
        if ("test", *key) not in overrides:
            continue
        try:
            entry["sha256"] = sha256(test_body(root, entry))
        except (OSError, ValueError) as exc:
            errors.append(f"cannot refresh {key[0]}:{key[1]}: {exc}")
            continue
        refreshed.append(f"{key[0]}:{key[1]}")
    for key in overrides:
        if key[0] == "test" and key[1:] not in by_key:
            errors.append(f"protected override names no manifest test: {key[1]}:{key[2]}")
    if not errors:
        with open(manifest_path, "w", encoding="utf-8") as destination:
            json.dump(manifest, destination, indent=2, sort_keys=True)
            destination.write("\n")
    emit({"ok": not errors, "refreshed": refreshed, "errors": errors}, 0 if not errors else 1)


def module_path(root):
    try:
        with open(os.path.join(root, "go.mod"), encoding="utf-8") as source:
            match = re.search(r"^module\s+(\S+)", source.read(), re.MULTILINE)
    except (OSError, UnicodeError):
        return None
    return match.group(1) if match else None


def package_for_test(root, file_name):
    module = module_path(root)
    if module is None:
        return None
    directory = os.path.dirname(file_name)
    return module if not directory else f"{module}/{directory}"


def go_test_files_for_directory(root, directory, errors):
    package = "." if not directory else f"./{directory}"
    environment = dict(os.environ)
    environment["GOTOOLCHAIN"] = "local"
    result = subprocess.run(
        ["go", "list", "-json", package],
        cwd=root,
        env=environment,
        capture_output=True,
        text=True,
    )
    if result.returncode != 0:
        detail = result.stderr.strip() or result.stdout.strip() or "go list failed"
        errors.append(f"cannot determine host applicability for {package}: {detail}")
        return None
    try:
        listed = json.loads(result.stdout)
    except json.JSONDecodeError as exc:
        errors.append(f"cannot parse go list output for {package}: {exc}")
        return None
    names = set()
    for field in ("TestGoFiles", "XTestGoFiles"):
        files = listed.get(field, [])
        if not isinstance(files, list) or not all(isinstance(file_name, str) for file_name in files):
            errors.append(f"go list returned invalid {field} for {package}")
            return None
        names.update(files)
    import_path = listed.get("ImportPath")
    if not isinstance(import_path, str) or not import_path:
        errors.append(f"go list returned no ImportPath for {package}")
        return None
    return {"package": import_path, "files": names}


def verify_test_runs(root, base, go_test_output):
    errors = []
    manifest, has_base_manifest = load_json_ref(root, base, TESTS_MANIFEST, "protected-tests", errors)
    if manifest is None and not has_base_manifest:
        manifest = certifier_baseline(root, TESTS_MANIFEST, "protected-tests", errors)
    if manifest is None:
        emit({"ok": not errors, "status": "not_configured", "checked": 0, "errors": errors}, 0 if not errors else 1)
    entries = manifest_entries(manifest, "tests", "protected-tests", errors)
    passed = set()
    skipped = set()
    try:
        with open(go_test_output, encoding="utf-8") as source:
            for line in source:
                try:
                    event = json.loads(line)
                except json.JSONDecodeError:
                    continue
                package = event.get("Package")
                name = event.get("Test")
                if not isinstance(package, str) or not isinstance(name, str):
                    continue
                if event.get("Action") == "pass":
                    passed.add((package, name))
                elif event.get("Action") == "skip":
                    skipped.add((package, name))
    except (OSError, UnicodeError) as exc:
        errors.append(f"cannot read go_test output: {exc}")
    checked = 0
    not_applicable_on_host = []
    package_files = {}
    for entry in entries:
        if not isinstance(entry, dict) or not str(entry.get("file", "")).endswith("_test.go"):
            continue
        checked += 1
        file_name = entry.get("file", "")
        directory = os.path.dirname(file_name)
        if directory not in package_files:
            package_files[directory] = go_test_files_for_directory(root, directory, errors)
        host_package = package_files[directory]
        if host_package is None:
            continue
        package = host_package["package"]
        if os.path.basename(file_name) not in host_package["files"]:
            not_applicable_on_host.append({
                "file": file_name,
                "name": entry.get("name"),
                "package": package,
                "reason": "test file excluded by host GOOS/GOARCH",
            })
            continue
        key = (package, entry.get("name"))
        if key not in passed:
            state = "SKIP" if key in skipped else "missing"
            errors.append(f"protected test did not PASS ({state}): {entry.get('file')}:{entry.get('name')}")
    emit({
        "ok": not errors,
        "status": "checked",
        "checked": checked,
        "not_applicable_on_host": not_applicable_on_host,
        "errors": errors,
    }, 0 if not errors else 1)


def assertion_changes(root, base, candidate):
    result = subprocess.run(
        ["git", "-C", root, "diff", "--no-color", "--unified=0", base, candidate, "--"],
        capture_output=True,
        text=True,
    )
    if result.returncode != 0:
        emit({"ok": False, "changes": [], "error": result.stderr.strip() or "git diff failed"}, 1)
    changes = []
    path = None
    old_line = new_line = None
    for raw in result.stdout.splitlines():
        if raw.startswith("--- a/"):
            path = raw[6:]
            continue
        if raw.startswith("+++ b/"):
            path = raw[6:]
            continue
        if raw.startswith("@@ "):
            match = re.match(r"@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@", raw)
            if match:
                old_line, new_line = int(match.group(1)), int(match.group(2))
            continue
        if old_line is None or new_line is None or path is None:
            continue
        if raw.startswith("-"):
            if (path.endswith("_test.go") or path.endswith(".test.js")) and ASSERTION.search(raw[1:]):
                changes.append({"file": path, "line": old_line, "change": "removed", "text": raw[1:]})
            old_line += 1
        elif raw.startswith("+"):
            if (path.endswith("_test.go") or path.endswith(".test.js")) and ASSERTION.search(raw[1:]):
                changes.append({"file": path, "line": new_line, "change": "added", "text": raw[1:]})
            new_line += 1
        elif raw.startswith(" "):
            old_line += 1
            new_line += 1
    emit({"ok": True, "changes": changes})


def hash_test(root, file_name, test_name):
    entry = {"file": file_name, "name": test_name}
    emit({"file": file_name, "name": test_name, "sha256": sha256(test_body(root, entry))})


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    verify_parser = commands.add_parser("verify")
    verify_parser.add_argument("--base", required=True)
    verify_parser.add_argument("--overrides")
    verify_parser.add_argument("root")
    refresh_parser = commands.add_parser("refresh")
    refresh_parser.add_argument("--overrides", required=True)
    refresh_parser.add_argument("root")
    runs_parser = commands.add_parser("runs")
    runs_parser.add_argument("--base", required=True)
    runs_parser.add_argument("--go-test-output", required=True)
    runs_parser.add_argument("root")
    assertions_parser = commands.add_parser("assertions")
    assertions_parser.add_argument("--base", required=True)
    assertions_parser.add_argument("--candidate", required=True)
    assertions_parser.add_argument("root")
    hash_parser = commands.add_parser("hash")
    hash_parser.add_argument("root")
    hash_parser.add_argument("file")
    hash_parser.add_argument("name")
    args = parser.parse_args()
    if args.command == "verify":
        result = verify(os.path.abspath(args.root), args.base, args.overrides)
        emit(result, 0 if result["ok"] else 1)
    if args.command == "refresh":
        refresh(os.path.abspath(args.root), args.overrides)
    if args.command == "runs":
        verify_test_runs(os.path.abspath(args.root), args.base, args.go_test_output)
        return
    if args.command == "assertions":
        assertion_changes(os.path.abspath(args.root), args.base, args.candidate)
        return
    hash_test(os.path.abspath(args.root), args.file, args.name)


if __name__ == "__main__":
    main()
