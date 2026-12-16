#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""The engine behind hack/check-go-test-timeouts.sh (see that file for the why).

Findings, each naming file:line:
  1. a `go test` that runs tests (not -c / -list) with no explicit -timeout;
  2. a job that runs tests (a `go test` step, or a hack script that runs one) with no
     timeout-minutes;
  3. a -timeout that is not at least RESERVE_MIN minutes below the limit of every job that
     can reach it (the job's own steps, and any hack script a job runs, transitively).

A deliberate exception is a trailing `# timeout-ok: <reason>` on the go test line (or the
first line of a continued command); the reason is mandatory.
"""
import glob
import os
import re
import sys

import yaml

RESERVE_MIN = 5  # setup, artifact upload and the goroutine dump must fit under the job limit
GO_TEST = re.compile(r'(?:^|[;&|(]|\bthen\b|\bdo\b|\belse\b|\bif\b|!|\{)\s*(?:[A-Za-z_][A-Za-z0-9_]*=\S*\s+)*(?:timeout\s+\S+\s+)?go\s+test\b')
# a `go test` that never runs a test: compile-only or listing
NO_RUN = re.compile(r'(?:^|\s)-(?:c|list)(?:\s|=|$)')
TIMEOUT = re.compile(r'(?:^|\s)--?timeout[= ]\s*("?)([^\s");|&]+)\1')
NL = chr(10)
OK_MARK = re.compile(r'#\s*timeout-ok:\s*(\S.*)$')
GO_DUR = re.compile(r'(\d+(?:\.\d+)?)(h|m|s|ms)')


def minutes(spec):
    """Minutes in a go duration, or None. ${VAR:-20m} yields its default."""
    m = re.fullmatch(r'\$\{[A-Za-z_]+:-([^}]+)\}', spec)
    if m:
        spec = m.group(1)
    if spec == '0':
        return float('inf')
    parts = GO_DUR.findall(spec)
    if not parts or ''.join(a + b for a, b in parts) != spec:
        return None
    unit = {'h': 60, 'm': 1, 's': 1 / 60, 'ms': 1 / 60000}
    return sum(float(a) * unit[b] for a, b in parts)


def logical_lines(text):
    """(lineno, command) with backslash continuations joined; comment-only lines dropped."""
    out, buf, start, heredoc = [], '', 0, None
    for i, raw in enumerate(text.splitlines(), 1):
        if heredoc:  # a here-document body is data (fixture output, messages), not commands
            if raw.strip() == heredoc:
                heredoc = None
            continue
        if not buf:
            start = i
        line = raw.rstrip()
        if line.endswith('\\'):
            buf += line[:-1] + ' '
            continue
        buf += line
        if not buf.lstrip().startswith('#'):
            out.append((start, buf))
        hd = re.search(r"(?<!<)<<(?!<)-?\s*[\"']?([A-Za-z_][A-Za-z0-9_]*)[\"']?", buf)
        if hd:
            heredoc = hd.group(1)
        buf = ''
    if buf and not buf.lstrip().startswith('#'):
        out.append((start, buf))
    return out


def invocations(text):
    """Every test-running `go test` in a script body: (lineno, timeout_minutes|None, ok_reason|None)."""
    found = []
    for no, line in logical_lines(text):
        code = re.sub(r'\s#\s.*$', '', line) if not OK_MARK.search(line) else OK_MARK.sub('', line)
        m = GO_TEST.search(code)
        if not m:
            continue
        rest = code[m.end():]
        # A `go test` only inside quotes is a message, not a command.
        if code[:m.end()].count('"') % 2 or code[:m.end()].count("'") % 2:
            continue
        if NO_RUN.search(rest):
            continue
        ok = OK_MARK.search(line)
        t = TIMEOUT.search(rest)
        found.append((no, minutes(t.group(2)) if t else None, ok.group(1) if ok else None, bool(t)))
    return found


def py_invocations(text):
    """Python callers spell the command as a list: ["go", "test", ..., "-timeout=15m", ...]."""
    found = []
    for i, line in enumerate(text.splitlines(), 1):
        if re.search(r'["\']go["\']\s*,\s*["\']test["\']', line) and not NO_RUN.search(line.replace('"', ' ').replace("'", ' ').replace(',', ' ')):
            t = re.search(r'["\']-?-timeout[= ]?([^"\',]*)["\']?', line)
            found.append((i, minutes(t.group(1)) if t and t.group(1) else None, None, bool(t)))
    return found


def job_limit(job):
    v = job.get('timeout-minutes')
    if v is None:
        return None
    if isinstance(v, (int, float)):
        return float(v)
    nums = [float(n) for n in re.findall(r'\b\d+\b', str(v))]
    return max(nums) if nums else None


def caller_re(basename):
    """A COMMAND that runs hack/<basename>: at a command position (after ; && | ( then do or the
    start of a line), optionally behind VAR=x, an interpreter and its flags. A mention in a
    message, a jq program or a comment is not a call."""
    lead = r'(?:^|[;&|(]|then|do|else)\s*(?:[A-Za-z_][A-Za-z0-9_]*=\S*\s+)*(?:(?:bash|sh|python3?|exec|env|time|timeout\s+\S+)\s+(?:-\S+\s+)*)*'
    return re.compile(lead + r'"?(?:\S*/)?' + re.escape(basename.split('/')[-1]) + r'"?(?=\s|$|[;&|)])', re.M)


def calls(rx, lines):
    """True if any command line runs the script rx names. A call marked `# timeout-ok:` is not
    counted (it is a mode that runs no go test, such as --self-test or --matrix), and a line
    that is only a quoted path is an array element or a message, not a command."""
    for line in lines:
        if OK_MARK.search(line) or re.fullmatch(r'\s*"[^"]*"\s*', line):
            continue
        if rx.search(line):
            return True
    return False


def scan(root):
    findings = []
    # --- hack scripts: own invocations
    scripts = {}  # basename -> dict(path, max, calls=set(basenames))
    for path in sorted(glob.glob(os.path.join(root, 'hack', '**', '*'), recursive=True)):
        if not os.path.isfile(path) or not path.endswith(('.sh', '.py')):
            continue
        text = open(path, encoding='utf8', errors='replace').read()
        base = os.path.relpath(path, os.path.join(root, 'hack')).replace('\\', '/')
        inv = py_invocations(text) if path.endswith('.py') else invocations(text)
        worst = 0.0
        for no, tmo, ok, explicit in inv:
            rel = f'hack/{base}:{no}'
            if ok:
                continue
            if not explicit:
                findings.append(f'{rel}: go test without an explicit -timeout')
                continue
            if tmo is None:
                findings.append(f'{rel}: -timeout is not a go duration literal (use e.g. 20m, or ${{VAR:-20m}})')
                continue
            worst = max(worst, tmo)
        scripts[base] = {'path': path, 'lines': [l for _, l in logical_lines(text)], 'max': worst, 'has_tests': bool(inv)}
    names = {b: caller_re(b) for b in scripts}
    # transitive: a script that runs another inherits its tests and its worst timeout
    eff = {b: s['max'] for b, s in scripts.items()}
    runs_tests = {b: s['has_tests'] for b, s in scripts.items()}
    for _ in range(len(scripts)):
        changed = False
        for b, s in scripts.items():
            if not b.endswith('.sh'):
                continue  # python callers hold script names as data, not commands
            for c, rx in names.items():
                if c != b and (runs_tests[c] or eff[c]) and calls(rx, s['lines']):
                    if eff[c] > eff[b]:
                        eff[b], changed = eff[c], True
                    if runs_tests[c] and not runs_tests[b]:
                        runs_tests[b], changed = True, True
        if not changed:
            break
    # --- workflows
    for path in sorted(glob.glob(os.path.join(root, '.github', 'workflows', '*.y*ml'))):
        rel = os.path.relpath(path, root).replace('\\', '/')
        text = open(path, encoding='utf8').read()
        doc = yaml.safe_load(text)
        for jname, job in (doc.get('jobs') or {}).items():
            steps = job.get('steps') or []
            body = '\n'.join(s.get('run', '') or '' for s in steps)
            inv = invocations(body)
            body = [l for _, l in logical_lines(body)]
            lim = job_limit(job)
            hit = [b for b in scripts if runs_tests[b] and calls(names[b], body)]
            if not inv and not hit:
                continue
            line = next((i for i, l in enumerate(text.splitlines(), 1) if re.match(r'^  ' + re.escape(jname) + r':\s*$', l)), 1)
            where = f'{rel}:{line} (job {jname})'
            worst, src = 0.0, ''
            for no, tmo, ok, explicit in inv:
                if ok:
                    continue
                if not explicit:
                    findings.append(f'{where}: a `go test` step has no explicit -timeout')
                elif tmo is None:
                    findings.append(f'{where}: -timeout is not a go duration literal')
                elif tmo > worst:
                    worst, src = tmo, 'its own go test'
            for b in hit:
                if eff[b] > worst:
                    worst, src = eff[b], f'hack/{b}'
            if lim is None:
                findings.append(f'{where}: runs tests but has no timeout-minutes (GitHub defaults to 360)')
                continue
            if worst and worst + RESERVE_MIN > lim:
                findings.append(f'{where}: -timeout {worst:g}m ({src}) is not at least {RESERVE_MIN}m below timeout-minutes {lim:g}')
    return findings


# ------------------------------------------------------------------ self-test
def selftest():
    import shutil
    import tempfile
    base = tempfile.mkdtemp(prefix='gtt-')
    try:
        def tree(name, wf, scripts):
            d = os.path.join(base, name)
            os.makedirs(os.path.join(d, '.github', 'workflows'))
            os.makedirs(os.path.join(d, 'hack'))
            open(os.path.join(d, '.github', 'workflows', 'ci.yml'), 'w', encoding='utf8').write(wf)
            for n, t in scripts.items():
                open(os.path.join(d, 'hack', n), 'w', encoding='utf8').write(t)
            return d

        good_wf = 'jobs:\n  t:\n    timeout-minutes: 30\n    steps:\n      - run: go test -count=1 -timeout 20m ./...\n      - run: hack/run.sh\n'
        good = {'run.sh': '#!/bin/bash\ngo test -count=1 \\\n  -timeout=15m ./...\ngo test -c -o x ./a\ngo test -list . ./b\necho "do not run go test here"\n'}
        # (name, workflow, scripts, substring the findings must contain; None = must be clean)
        cases = [
            ('clean', good_wf, good, None),
            ('wf-no-timeout', good_wf.replace(' -timeout 20m', ''), good, 'no explicit -timeout'),
            ('script-no-timeout', good_wf, {'run.sh': '#!/bin/bash\ngo test -count=1 ./...\n'}, 'hack/run.sh:2: go test without an explicit -timeout'),
            ('script-var-wrapped', good_wf, {'run.sh': '#!/bin/bash\n( cd x && FOO=1 go test -count=1 ./... )\n'}, 'hack/run.sh:2'),
            ('script-array', good_wf, {'run.sh': 'T=(go test -race -count=1)\n'}, 'hack/run.sh:1'),
            ('job-no-limit', good_wf.replace('    timeout-minutes: 30\n', ''), good, 'no timeout-minutes'),
            ('timeout-not-below-limit', good_wf.replace('timeout-minutes: 30', 'timeout-minutes: 22'), good, 'is not at least'),
            ('script-timeout-not-below-limit', good_wf.replace('timeout-minutes: 30', 'timeout-minutes: 18'), good.__class__({'run.sh': '#!/bin/bash\ngo test -timeout 20m ./...\n'}), 'is not at least'),
            ('zero-timeout', good_wf, {'run.sh': 'go test -timeout 0 ./...\n'}, 'is not at least'),
            ('script-only-job-no-limit', 'jobs:\n  t:\n    steps:\n      - run: hack/run.sh\n', good, 'no timeout-minutes'),
            ('transitive', 'jobs:\n  t:\n    timeout-minutes: 12\n    steps:\n      - run: hack/outer.sh\n', {'outer.sh': 'bash hack/inner.sh\n', 'inner.sh': 'go test -timeout 10m ./...\n'}, 'is not at least'),
            ('heredoc-body-is-data', good_wf, {'run.sh': 'cat <<EOF' + NL + '    go test -run=X ./a' + NL + 'EOF' + NL}, None),
            ('here-string-is-not-heredoc', good_wf, {'run.sh': 'read x <<< foo' + NL + 'go test ./a' + NL}, 'hack/run.sh:2'),
            ('exempt-with-reason', good_wf, {'run.sh': 'go test -timeout 0 ./... # timeout-ok: benchmark with no useful bound\n'}, None),
        ]
        bad = 0
        for name, wf, scripts, want in cases:
            f = scan(tree(name, wf, scripts))
            ok = (not f) if want is None else any(want in x for x in f)
            print(('ok   ' if ok else 'FAIL ') + name + ('' if ok else '  findings=%r' % f))
            bad += not ok
        # the 'clean' tree must stay clean AND every planted tree must have been red
        return 1 if bad else 0
    finally:
        shutil.rmtree(base, ignore_errors=True)


def main(argv):
    if argv[1:2] == ['--self-test']:
        return selftest()
    root = argv[1] if len(argv) > 1 and argv[1] != '--inventory' else '.'
    if argv[1:2] == ['--inventory']:
        for r in inventory(argv[2] if len(argv) > 2 else '.'):
            print('\t'.join(r))
        return 0
    f = scan(root)
    for x in f:
        print('FAIL: ' + x, file=sys.stderr)
    if f:
        print(f'{len(f)} go test timeout finding(s). A hung test must fail fast with a goroutine dump: give every '
              f'`go test` an explicit -timeout at least {RESERVE_MIN}m below its job\'s timeout-minutes, and every '
              'test-running job a timeout-minutes.', file=sys.stderr)
        return 1
    print('go test timeouts: every invocation has an explicit -timeout below its job limit')
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv))
