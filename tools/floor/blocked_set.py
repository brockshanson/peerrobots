#!/usr/bin/env python3
"""
blocked_set.py — the fence-aware "expected-blocked set" engine invoked by
floor.sh for --emit-blocked / --expect-blocked (A2) and the go test -json
parser it shares with A3.

Spec: docs/design/owner-decisions-2026-08-17-gate-wave.md (A2, A3, C1, D1,
§3.1-3.5, §V).

Governing invariant (verbatim, also in floor.sh --help):

    observed + blocked ≡ canonical

floor cannot prove a blocked test *would have* passed — crediting it back to
canonical assumes it. What this module proves is that (i) the OBSERVED
failures are exactly the DECLARED ones, (ii) the declaration predates the
lane's own commits and names none of the lane's own files, and (iii)
everything else genuinely ran and passed.

CONTRACT with floor.sh — three subcommands, each prints one JSON object to
stdout and exits 0/1/2 (0 = success, 1 = gate failure, 2 = refusal —
malformed input, procedural violation, or "nothing to credit from"; a
refusal is never a claim about test results). Human-readable diagnostics are
printed to THIS PROCESS's stderr (passed through live by floor.sh, exactly
the pattern floor.sh's own inline `python3 -` heredocs already use for
--expect's dimension/suite diffs) — stdout carries only machine-readable
JSON, so floor.sh can always parse it even when a call also failed loudly.

  go-parse <go_test_json> <go_test_stderr>
      Parses a `go test -json` event stream (one JSON object per line) into
      {go_ok_packages, failing_tests, failed_build_packages, human_tail,
      environment_error}. This is A3's parser: go_ok_packages counts
      package-level {Action:"pass", Test:absent} events, matching the
      semantics of the `grep -c '^ok '` it replaces. A package that reports
      Action:"fail" with Test absent AND never reported a per-test failure
      is a build/vet failure inside `go test` itself (rule: never
      excusable — see reconcile below). human_tail reconstructs a readable
      failure tail from Output events belonging only to packages that
      ultimately failed, so JSON noise never regresses into the floor's
      diagnostic (spec §3.4). environment_error diagnoses GOCACHE / DNS /
      CODEX_SANDBOX fence-probe signatures BY NAME (spec §3.5) — it is
      informational only and never changes an exit code.

  emit --repo-root <path> --sha <sha> --platform <platform>
       --jest-json <path> --go-failing <path> --seat <name> --out <path>
      Writes a floor-blocked/1 manifest scaffold (schema §3.2) from this
      run's OBSERVED failures, with every `cause` left empty for the lane to
      fill in by hand — the one place the human step is non-skippable and
      machine-checked (spec §3.2). Never covers a go build/vet-failed
      package (there is no entry shape for one — it can never be excused).

  reconcile --manifest <declared> --canonical <expect-manifest> --base <ref>
            --repo-root <path> --jest-json <path> --go-failing <path>
            --observed-manifest <this-run's manifest.json>
            [--allow-blocked-recovered]
      The whole A2/C1 pipeline: validate the DECLARED manifest's hygiene,
      refuse anti-laundering violations, compute OBSERVED, diff it against
      DECLARED (excused / unexcused / recovered), and — only if nothing is
      unexcused and nothing is recovered-without-permission — credit the
      excused failures back onto --observed-manifest to produce a
      reconciled manifest that floor.sh feeds, UNCHANGED, to its existing
      --expect comparator (spec §3.3 rule 7 — this module's blast radius
      stops at producing that one file).
"""
import argparse
import copy
import json
import os
import subprocess
import sys

SCHEMA = 'floor-blocked/1'

ALLOWED_TOP_KEYS = {'schema', 'seat', 'emitted_from', 'entries'}
ALLOWED_EMITTED_KEYS = {'sha', 'platform'}
ALLOWED_ENTRY_KEYS = {'toolchain', 'suite', 'tests', 'suite_fails_to_run', 'package', 'cause', 'bead'}


def _git(repo_root, *args):
    return subprocess.run(['git', '-C', repo_root, *args], capture_output=True, text=True)


def _resolve_sha(repo_root, ref):
    r = _git(repo_root, 'rev-parse', ref)
    if r.returncode != 0:
        return None
    return r.stdout.strip()


def _added_modified_files(repo_root, base_ref):
    r = _git(repo_root, 'diff', '--name-only', '--diff-filter=AM', f'{base_ref}...HEAD')
    if r.returncode != 0:
        return None, r.stderr.strip()
    return [line for line in r.stdout.splitlines() if line.strip()], None


def _is_ancestor(repo_root, candidate_sha, base_sha):
    r = _git(repo_root, 'merge-base', '--is-ancestor', candidate_sha, base_sha)
    return r.returncode == 0


def _go_module_prefix(repo_root):
    gomod = os.path.join(repo_root, 'go.mod')
    if not os.path.isfile(gomod):
        return None
    with open(gomod) as f:
        for line in f:
            line = line.strip()
            if line.startswith('module '):
                return line[len('module '):].strip()
    return None


def _go_package_touches_diff(package, module_prefix, diff_files):
    if not module_prefix or not package.startswith(module_prefix):
        return False
    rel = package[len(module_prefix):].lstrip('/')
    for f in diff_files:
        if rel == '':
            if '/' not in f:
                return True
        elif f == rel or f.startswith(rel + '/'):
            return True
    return False


def parse_go_json(go_json_path, stderr_path):
    ok_packages = 0
    failing_tests = []
    package_final_action = {}
    package_has_test_fail = set()
    output_by_pkg = {}

    def add_output(pkg, text):
        output_by_pkg.setdefault(pkg, []).append(text)

    try:
        with open(go_json_path) as f:
            for line in f:
                line = line.strip()
                if not line:
                    continue
                try:
                    ev = json.loads(line)
                except json.JSONDecodeError:
                    continue
                action = ev.get('Action')
                # A compile failure inside `go test` (as opposed to a
                # per-test failure) is reported through a SEPARATE event
                # pair keyed by ImportPath, not Package, with no Test field
                # and no Time field: {"ImportPath":pkg,"Action":"build-output",
                # "Output":"...compiler error..."} followed by
                # {"ImportPath":pkg,"Action":"build-fail"}. The package's
                # own start/output/fail sequence (keyed by Package, same pkg
                # name) still follows and is what package_final_action keys
                # off of — but the actual compiler error text lives ONLY in
                # the build-output line, so human_tail must capture it too or
                # the diagnostic tail reduces to "FAIL pkg [build failed]"
                # with the useful part silently dropped (verified empirically
                # against go1.26.2).
                if action in ('build-output', 'build-fail'):
                    pkg = ev.get('ImportPath')
                    if action == 'build-output':
                        add_output(pkg, ev.get('Output', ''))
                    else:
                        package_final_action[pkg] = 'fail'
                    continue
                pkg = ev.get('Package')
                test = ev.get('Test')
                if action == 'output':
                    add_output(pkg, ev.get('Output', ''))
                elif action == 'fail':
                    if test:
                        failing_tests.append({'package': pkg, 'test': test})
                        package_has_test_fail.add(pkg)
                    else:
                        package_final_action[pkg] = 'fail'
                elif action == 'pass':
                    if test is None:
                        ok_packages += 1
                        package_final_action[pkg] = 'pass'
    except FileNotFoundError:
        pass

    failed_build_packages = sorted(
        p for p, a in package_final_action.items()
        if a == 'fail' and p not in package_has_test_fail
    )

    failing_pkgs = set(package_has_test_fail) | set(failed_build_packages)
    tail_parts = []
    for pkg in sorted(failing_pkgs):
        tail_parts.append(f'--- {pkg} ---\n')
        tail_parts.extend(output_by_pkg.get(pkg, []))
    human_tail = ''.join(tail_parts)
    if not human_tail.strip():
        try:
            with open(stderr_path) as f:
                human_tail = f.read()
        except FileNotFoundError:
            human_tail = ''

    return {
        'go_ok_packages': ok_packages,
        'failing_tests': failing_tests,
        'failed_build_packages': failed_build_packages,
        'human_tail': human_tail,
    }


def classify_environment(human_tail, stderr_text, env):
    text = (human_tail or '') + '\n' + (stderr_text or '')
    lower = text.lower()

    if 'gocache' in lower and (
        'permission denied' in lower or 'read-only file system' in lower or 'operation not permitted' in lower
    ):
        return {
            'kind': 'gocache_denied',
            'message': "redirect GOCACHE to a writable scratch dir; $HOME is outside your fence (codex.go:167-169)",
        }

    net_signatures = (
        'dial tcp', 'no such host', 'i/o timeout', 'proxy.golang.org',
        'temporary failure in name resolution', 'network is unreachable', 'connection refused',
    )
    if any(sig in lower for sig in net_signatures):
        return {
            'kind': 'network_denied',
            'message': "the sandbox denies network; warm the module cache before dispatch",
        }

    if env.get('CODEX_SANDBOX') and ('fence' in lower or 'sandbox_probe' in lower or 'testbehavioralfence' in lower):
        return {
            'kind': 'fence_probes_armed',
            'message': "expected in this seat; declare them with --expect-blocked, they are NOT auto-excused",
        }

    return None


def cmd_go_parse(args):
    result = parse_go_json(args.go_json, args.go_stderr)
    stderr_text = ''
    try:
        with open(args.go_stderr) as f:
            stderr_text = f.read()
    except FileNotFoundError:
        pass
    result['environment_error'] = classify_environment(result['human_tail'], stderr_text, os.environ)
    print(json.dumps(result, indent=2, sort_keys=True))
    return 0


def observed_jest(jest_json_path, repo_root):
    items = []
    try:
        with open(jest_json_path) as f:
            d = json.load(f)
    except (FileNotFoundError, json.JSONDecodeError):
        return items
    for tr in d.get('testResults', []):
        name = tr.get('name', '')
        if name.startswith(repo_root + '/'):
            name = name[len(repo_root) + 1:]
        if tr.get('status') != 'failed':
            continue
        assertions = tr.get('assertionResults', [])
        if not assertions:
            items.append({'toolchain': 'jest', 'suite': name, 'suite_fails_to_run': True})
            continue
        for a in assertions:
            if a.get('status') == 'failed':
                items.append({'toolchain': 'jest', 'suite': name, 'test': a.get('fullName') or a.get('title')})
    return items


def observed_go(go_failing):
    items = []
    for ft in go_failing.get('failing_tests', []):
        items.append({'toolchain': 'go', 'package': ft['package'], 'test': ft['test']})
    for pkg in go_failing.get('failed_build_packages', []):
        items.append({'toolchain': 'go', 'package': pkg, 'build_failure': True})
    return items


def cmd_emit(args):
    jest_items = observed_jest(args.jest_json, args.repo_root)
    go_failing = {}
    if args.go_failing and os.path.isfile(args.go_failing):
        try:
            with open(args.go_failing) as f:
                go_failing = json.load(f)
        except json.JSONDecodeError:
            go_failing = {}
    go_items = observed_go(go_failing)

    entries = []

    suite_fail_suites = sorted({it['suite'] for it in jest_items if it.get('suite_fails_to_run')})
    test_by_suite = {}
    for it in jest_items:
        if not it.get('suite_fails_to_run'):
            test_by_suite.setdefault(it['suite'], []).append(it['test'])

    for s in suite_fail_suites:
        entries.append({'toolchain': 'jest', 'suite': s, 'suite_fails_to_run': True, 'cause': ''})
    for s in sorted(test_by_suite):
        entries.append({'toolchain': 'jest', 'suite': s, 'tests': test_by_suite[s], 'cause': ''})

    test_by_pkg = {}
    build_fail_pkgs = []
    for it in go_items:
        if it.get('build_failure'):
            build_fail_pkgs.append(it['package'])
        else:
            test_by_pkg.setdefault(it['package'], []).append(it['test'])
    for pkg in sorted(test_by_pkg):
        entries.append({'toolchain': 'go', 'package': pkg, 'tests': test_by_pkg[pkg], 'cause': ''})

    manifest = {
        'schema': SCHEMA,
        'seat': args.seat,
        'emitted_from': {'sha': args.sha, 'platform': args.platform},
        'entries': entries,
    }
    with open(args.out, 'w') as f:
        json.dump(manifest, f, indent=2, sort_keys=True)
        f.write('\n')

    if build_fail_pkgs:
        print(
            f"floor: blocked_set.py emit — {sorted(set(build_fail_pkgs))} failed to build; "
            "a build/vet failure inside `go test` can NEVER be excused (no entry shape for it) — "
            "fix it before dispatch, do not declare it",
            file=sys.stderr,
        )
    print(json.dumps({'ok': True, 'entries_count': len(entries), 'out': args.out}, indent=2, sort_keys=True))
    return 0


def validate_manifest(manifest):
    errors = []
    if not isinstance(manifest, dict):
        return ['manifest is not a JSON object']

    extra = set(manifest.keys()) - ALLOWED_TOP_KEYS
    if extra:
        errors.append(f'unknown top-level key(s): {sorted(extra)}')

    if manifest.get('schema') != SCHEMA:
        errors.append(f"unknown schema: {manifest.get('schema')!r} (expected {SCHEMA!r})")

    emitted = manifest.get('emitted_from')
    if not isinstance(emitted, dict):
        errors.append('emitted_from missing or not an object')
    else:
        extra_e = set(emitted.keys()) - ALLOWED_EMITTED_KEYS
        if extra_e:
            errors.append(f'unknown emitted_from key(s): {sorted(extra_e)}')
        if not emitted.get('sha'):
            errors.append('emitted_from.sha missing or empty')

    entries = manifest.get('entries')
    if not isinstance(entries, list):
        errors.append('entries missing or not a list')
        entries = []

    for i, e in enumerate(entries):
        if not isinstance(e, dict):
            errors.append(f'entries[{i}] is not an object')
            continue
        extra_k = set(e.keys()) - ALLOWED_ENTRY_KEYS
        if extra_k:
            errors.append(f'entries[{i}]: unknown key(s): {sorted(extra_k)}')

        cause = e.get('cause')
        if not isinstance(cause, str) or not cause.strip():
            errors.append(f'entries[{i}]: cause is empty or missing — every entry must say why (spec §3.2)')

        tc = e.get('toolchain')
        if tc not in ('jest', 'go'):
            errors.append(f'entries[{i}]: toolchain must be "jest" or "go", got {tc!r}')
            continue

        has_tests = 'tests' in e
        has_stfr = 'suite_fails_to_run' in e

        if tc == 'jest':
            if not e.get('suite'):
                errors.append(f'entries[{i}]: jest entry missing suite')
            if has_tests == has_stfr:
                errors.append(f'entries[{i}]: exactly one of tests/suite_fails_to_run required (jest)')
            if has_stfr and e.get('suite_fails_to_run') is not True:
                errors.append(f'entries[{i}]: suite_fails_to_run must be true if present')
            if has_tests and not (isinstance(e.get('tests'), list) and e['tests']):
                errors.append(f'entries[{i}]: tests must be a non-empty list')
        else:
            if not e.get('package'):
                errors.append(f'entries[{i}]: go entry missing package')
            if has_stfr:
                errors.append(f'entries[{i}]: suite_fails_to_run is not valid for go entries')
            if not (isinstance(e.get('tests'), list) and e['tests']):
                errors.append(f'entries[{i}]: go entry requires a non-empty tests list')

    return errors


def _jest_declared_covers(entry, item):
    if entry.get('suite') != item.get('suite'):
        return False
    if item.get('suite_fails_to_run'):
        return entry.get('suite_fails_to_run') is True
    if entry.get('suite_fails_to_run'):
        return False
    return item.get('test') in (entry.get('tests') or [])


def _go_declared_covers(entry, item):
    if item.get('build_failure'):
        return False  # rule 5: never excusable, regardless of the manifest.
    if entry.get('package') != item.get('package'):
        return False
    test = item.get('test', '')
    for name in entry.get('tests', []):
        if test == name or test.startswith(name + '/'):
            return True
    return False


def diff_observed_declared(observed, declared_entries):
    unexcused = []
    excused = []
    for item in observed:
        matched = False
        if item['toolchain'] == 'jest':
            matched = any(
                e['toolchain'] == 'jest' and _jest_declared_covers(e, item) for e in declared_entries
            )
        else:
            matched = any(
                e['toolchain'] == 'go' and _go_declared_covers(e, item) for e in declared_entries
            )
        (excused if matched else unexcused).append(item)

    recovered = []
    for e in declared_entries:
        if e['toolchain'] == 'jest':
            if e.get('suite_fails_to_run'):
                found = any(
                    i['toolchain'] == 'jest' and i.get('suite_fails_to_run') and i['suite'] == e['suite']
                    for i in observed
                )
                if not found:
                    recovered.append({'toolchain': 'jest', 'suite': e['suite'], 'suite_fails_to_run': True})
            else:
                for name in e.get('tests', []):
                    found = any(
                        i['toolchain'] == 'jest' and not i.get('suite_fails_to_run')
                        and i['suite'] == e['suite'] and i.get('test') == name
                        for i in observed
                    )
                    if not found:
                        recovered.append({'toolchain': 'jest', 'suite': e['suite'], 'test': name})
        else:
            for name in e.get('tests', []):
                found = any(
                    i['toolchain'] == 'go' and not i.get('build_failure') and i.get('package') == e.get('package')
                    and (i.get('test') == name or i.get('test', '').startswith(name + '/'))
                    for i in observed
                )
                if not found:
                    recovered.append({'toolchain': 'go', 'package': e['package'], 'test': name})

    return excused, unexcused, recovered


def credit_back(observed_manifest, excused, canonical):
    m = copy.deepcopy(observed_manifest)
    m.setdefault('suites', {})

    excused_test_suites = {it['suite'] for it in excused if it['toolchain'] == 'jest' and not it.get('suite_fails_to_run')}
    suite_fail_credited = set()

    for item in excused:
        if item['toolchain'] == 'jest' and item.get('suite_fails_to_run'):
            name = item['suite']
            canon_count = canonical.get('suites', {}).get(name)
            if canon_count is None:
                return None, (
                    f'cannot credit blocked suite {name!r} — it is absent from the canonical --expect manifest, '
                    'nothing to credit from (spec §3.3 rule 6)'
                ), None
            m['suites'][name] = canon_count
            m['jest_tests'] = m.get('jest_tests', 0) + canon_count
            m['jest_suites'] = m.get('jest_suites', 0) + 1
            suite_fail_credited.add(name)

    for item in excused:
        if item['toolchain'] == 'jest' and not item.get('suite_fails_to_run'):
            name = item['suite']
            if name in suite_fail_credited:
                continue
            m['suites'][name] = m['suites'].get(name, 0) + 1
            m['jest_tests'] = m.get('jest_tests', 0) + 1

    unexcused_test_suites = set()  # filled by caller via a second pass below when needed
    return m, None, excused_test_suites


def credit_back_full(observed_manifest, excused, unexcused, canonical):
    m, err, excused_test_suites = credit_back(observed_manifest, excused, canonical)
    if err:
        return None, err
    unexcused_test_suites = {
        it['suite'] for it in unexcused if it['toolchain'] == 'jest' and not it.get('suite_fails_to_run')
    }
    for name in excused_test_suites - unexcused_test_suites:
        m['jest_suites'] = m.get('jest_suites', 0) + 1

    unexcused_go_pkgs = {it['package'] for it in unexcused if it['toolchain'] == 'go'}
    excused_go_pkgs = {it['package'] for it in excused if it['toolchain'] == 'go'}
    for pkg in excused_go_pkgs - unexcused_go_pkgs:
        m['go_ok_packages'] = m.get('go_ok_packages', 0) + 1

    return m, None


def _fmt_jest_item(it):
    if it.get('suite_fails_to_run'):
        return f"jest suite fails to run: {it['suite']}"
    return f"jest test: {it['suite']} :: {it.get('test')}"


def _fmt_go_item(it):
    if it.get('build_failure'):
        return f"go build/vet failure in package: {it['package']} (never excusable)"
    return f"go test: {it['package']} :: {it.get('test')}"


def _fmt_item(it):
    return _fmt_jest_item(it) if it['toolchain'] == 'jest' else _fmt_go_item(it)


def cmd_reconcile(args):
    def refuse(msg):
        print(f'floor: --expect-blocked refused — {msg}', file=sys.stderr)
        print(json.dumps({'ok': False, 'refusal': msg}, indent=2, sort_keys=True))
        return 2

    try:
        with open(args.manifest) as f:
            manifest = json.load(f)
    except FileNotFoundError:
        return refuse(f'--expect-blocked manifest not found: {args.manifest}')
    except json.JSONDecodeError as e:
        return refuse(f'--expect-blocked manifest is not valid JSON: {e}')

    errors = validate_manifest(manifest)
    if errors:
        for e in errors:
            print(f'floor: --expect-blocked manifest hygiene — {e}', file=sys.stderr)
        return refuse('manifest failed hygiene validation (see lines above)')

    try:
        with open(args.canonical) as f:
            canonical = json.load(f)
    except (FileNotFoundError, json.JSONDecodeError) as e:
        return refuse(f'--expect canonical manifest unreadable: {e}')

    base_sha = _resolve_sha(args.repo_root, args.base)
    if not base_sha:
        return refuse(f'--base does not resolve to a commit: {args.base}')

    manifest_sha = manifest['emitted_from']['sha']
    if not _is_ancestor(args.repo_root, manifest_sha, base_sha):
        return refuse(
            f'emitted_from.sha ({manifest_sha}) is not an ancestor of --base ({args.base} = {base_sha}) — '
            're-emit at (or before) base; a manifest emitted after the lane\'s own commits could launder its own red'
        )

    diff_files, diff_err = _added_modified_files(args.repo_root, args.base)
    if diff_files is None:
        return refuse(f'could not compute the base...HEAD diff: {diff_err}')
    diff_set = set(diff_files)
    module_prefix = _go_module_prefix(args.repo_root)

    for e in manifest['entries']:
        if e['toolchain'] == 'jest' and e['suite'] in diff_set:
            return refuse(
                f"entry names {e['suite']!r}, which is in the lane's own diff against --base ({args.base}) — "
                'a manifest may not excuse the lane\'s own work'
            )
        if e['toolchain'] == 'go' and _go_package_touches_diff(e['package'], module_prefix, diff_set):
            return refuse(
                f"entry names package {e['package']!r}, whose files are in the lane's own diff against "
                f"--base ({args.base}) — a manifest may not excuse the lane's own work"
            )

    jest_items = observed_jest(args.jest_json, args.repo_root)
    go_failing = {}
    if args.go_failing and os.path.isfile(args.go_failing):
        try:
            with open(args.go_failing) as f:
                go_failing = json.load(f)
        except json.JSONDecodeError:
            go_failing = {}
    observed = jest_items + observed_go(go_failing)

    excused, unexcused, recovered = diff_observed_declared(observed, manifest['entries'])

    with open(args.observed_manifest) as f:
        observed_manifest = json.load(f)

    reconciled, credit_err = credit_back_full(observed_manifest, excused, unexcused, canonical)
    if credit_err:
        return refuse(credit_err)

    for it in unexcused:
        print(f'floor: --expect-blocked — UNEXCUSED (not in the declared set): {_fmt_item(it)}', file=sys.stderr)
    for it in recovered:
        print(f'floor: --expect-blocked — RECOVERED (declared but not observed failing): {_fmt_item(it)}', file=sys.stderr)

    fence = {
        'schema': manifest.get('schema'),
        'seat': manifest.get('seat'),
        'emitted_from': manifest.get('emitted_from'),
        'entries': excused,
        'unexcused': unexcused,
        'recovered': recovered,
        'allow_blocked_recovered': bool(args.allow_blocked_recovered),
    }

    ok = not unexcused and (not recovered or args.allow_blocked_recovered)
    result = {
        'ok': ok,
        'refusal': None,
        'fence': fence,
        'reconciled_manifest': reconciled if ok else None,
    }
    print(json.dumps(result, indent=2, sort_keys=True))

    if not ok:
        if unexcused:
            print('floor: --expect-blocked gate failure — observed red outside the declared set', file=sys.stderr)
        if recovered and not args.allow_blocked_recovered:
            print(
                'floor: --expect-blocked gate failure — declared entr(y/ies) recovered (now passing); '
                're-emit the manifest, or pass --allow-blocked-recovered to accept it explicitly',
                file=sys.stderr,
            )
        return 1
    return 0


def main():
    p = argparse.ArgumentParser(prog='blocked_set.py')
    sub = p.add_subparsers(dest='cmd', required=True)

    gp = sub.add_parser('go-parse')
    gp.add_argument('go_json')
    gp.add_argument('go_stderr')
    gp.set_defaults(func=cmd_go_parse, go_json_attr=None)

    em = sub.add_parser('emit')
    em.add_argument('--repo-root', required=True)
    em.add_argument('--sha', required=True)
    em.add_argument('--platform', required=True)
    em.add_argument('--jest-json', required=True)
    em.add_argument('--go-failing', default='')
    em.add_argument('--seat', default='unknown')
    em.add_argument('--out', required=True)
    em.set_defaults(func=cmd_emit)

    rc = sub.add_parser('reconcile')
    rc.add_argument('--manifest', required=True)
    rc.add_argument('--canonical', required=True)
    rc.add_argument('--base', required=True)
    rc.add_argument('--repo-root', required=True)
    rc.add_argument('--jest-json', required=True)
    rc.add_argument('--go-failing', default='')
    rc.add_argument('--observed-manifest', required=True)
    rc.add_argument('--allow-blocked-recovered', action='store_true')
    rc.set_defaults(func=cmd_reconcile)

    args = p.parse_args()
    if args.cmd == 'go-parse':
        sys.exit(cmd_go_parse(argparse.Namespace(go_json=args.go_json, go_stderr=args.go_stderr)))
    sys.exit(args.func(args))


if __name__ == '__main__':
    main()
