#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Fail when a Go test file WITHOUT the `perf` build tag asserts wall-clock elapsed time or a rate.

WHY. Wall-clock speed and throughput measurement belongs to the nightly and pre-tag perf lane
(`go test -tags perf`, .github/workflows/perf.yml), not to per-PR CI: a speed assertion is red or
green by the runner's mood, a PR minute is the scarcest resource, and the deterministic cost
guard (statement counts, row visits, bounded memory, a controlled clock) fails on every run
whatever the runner's speed. This check keeps the lane from filling back up.

WHAT COUNTS. In a *_test.go file whose `//go:build` line does not name `perf`, a line that
  * asserts (require/assert Less/Greater...) or `if`-compares an ELAPSED duration (time.Since,
    .Sub(...), took/elapsed/el/dur/slowest...) against a bound, or
  * compares a RATE (perSecond, throughput) against a floor.
Hang guards (`select { case <-time.After(...): t.Fatal }`, context deadlines) are out of scope and
do not match. Logging a measurement does not match.

THE ALLOWLIST (hack/wallclock-allowlist.txt) names `path:Test` pairs that already existed when
the check landed: bounded-wait and deadline behaviour tests, and the Split/Hold rows of the perf
inventory (marked `inventory`). It is a ratchet: a NEW pair fails; a STALE pair (the test no
longer asserts wall-clock, or the file went perf-tagged or was deleted) also fails, so the list
only ever shrinks. Add a pair only with a reason a reviewer can read.

Usage:  hack/check-no-untagged-wallclock.py [--root DIR] [--allowlist FILE]
        hack/check-no-untagged-wallclock.py --regenerate     # rewrite the allowlist (maintainers)
        hack/check-no-untagged-wallclock.py --self-test
"""
import os
import re
import subprocess
import sys
import tempfile

DUR = r'(took|elapsed|el|dur|duration|since|latency|slowest|wall|rtt)'
PATS = [
    re.compile(r'\b(require|assert)\.(Less|LessOrEqual|Greater|GreaterOrEqual)\w*\(\s*\w+,\s*[^,]*'
               r'(time\.Since|\.Sub\(|\b' + DUR + r'\b|perSecond|throughput|\.Seconds\(\)|\.Milliseconds\(\))', re.I),
    re.compile(r'\bif\b[^\n]*(time\.Since\([^)]*\)|\b' + DUR + r'\b)\s*(<=|>=|<|>)\s*[^\n{]*'
               r'(time\.(Nano|Micro|Milli)?[Ss]econd|time\.Minute|\*\s*time\.|budget|floor)', re.I),
    re.compile(r'\bif\b[^\n]*time\.Since\([^)]*\)\s*(<=|>=|<|>)'),
    re.compile(r'\bif\b[^\n]*(perSecond\(\)|throughput)\s*(<|>)', re.I),
]


def go_build_names_perf(lines):
    for l in lines[:25]:
        if l.startswith('//go:build') and re.search(r'\bperf\b', l):
            return True
    return False


def scan(root, files):
    found = set()
    for f in files:
        try:
            src = open(os.path.join(root, f), encoding='utf8').read().split('\n')
        except OSError:
            continue
        if go_build_names_perf(src):
            continue
        cur = None
        for l in src:
            m = re.match(r'func (?:\([^)]*\) )?(\w+)\(', l)
            if m:
                cur = m.group(1)
                continue
            if cur is None or l.lstrip().startswith('//'):
                continue
            if any(p.search(l) for p in PATS):
                found.add(f + ':' + cur)
    return found


def list_files(root):
    out = subprocess.check_output(['git', 'ls-files', '*_test.go'], cwd=root).decode().split('\n')
    return [f for f in out if f.endswith('_test.go') and not f.startswith('_legacy/')]


def load_allow(path):
    allow = {}
    for l in open(path, encoding='utf8'):
        l = l.rstrip('\n')
        if not l.strip() or l.lstrip().startswith('#'):
            continue
        key = l.split('#', 1)[0].strip()
        allow[key] = l
    return allow


def check(root, allowlist, files=None):
    found = scan(root, files if files is not None else list_files(root))
    allow = load_allow(allowlist)
    new = sorted(found - set(allow))
    stale = sorted(set(allow) - found)
    rc = 0
    if new:
        rc = 1
        print('FAIL: test(s) without the `perf` build tag assert wall-clock time or a rate:', file=sys.stderr)
        for n in new:
            print('  ' + n, file=sys.stderr)
        print('Move the measurement to a *_perf_test.go file (//go:build perf, or `integration && perf`),\n'
              'keep a deterministic per-PR guard (counts, row visits, a controlled clock), or add the pair to\n'
              'hack/wallclock-allowlist.txt WITH a reason.', file=sys.stderr)
    if stale:
        rc = 1
        print('FAIL: stale allowlist entries (no longer asserting wall-clock in an untagged file); delete them:', file=sys.stderr)
        for n in stale:
            print('  ' + n, file=sys.stderr)
    if rc == 0:
        print('ok: %d grandfathered wall-clock assertion site(s), no new ones' % len(found))
    return rc


def regenerate(root, allowlist, inventory):
    found = sorted(scan(root, list_files(root)))
    inv = open(inventory, encoding='utf8').read() if inventory and os.path.exists(inventory) else ''
    with open(allowlist, 'w', encoding='utf8', newline='\n') as w:
        w.write('# Copyright The DeviceChain Authors\n# SPDX-License-Identifier: Apache-2.0\n#\n'
                '# path:Test pairs grandfathered by hack/check-no-untagged-wallclock.py. See its header.\n'
                '# `inventory` marks a Split/Hold row of the perf inventory (a follow-up moves or splits it);\n'
                '# the rest are bounded-wait / deadline behaviour tests that predate the check.\n')
        for k in found:
            name = k.split(':', 1)[1]
            why = 'inventory: Split/Hold, follow-up' if inv and re.search(r'\b' + re.escape(name) + r'\b', inv) \
                else 'grandfathered: bounded-wait/deadline behaviour'
            w.write('%s # %s\n' % (k, why))
    print('wrote %d entries' % len(found))


def self_test():
    rc = 0
    with tempfile.TemporaryDirectory() as d:
        def put(name, body):
            p = os.path.join(d, name)
            os.makedirs(os.path.dirname(p), exist_ok=True)
            open(p, 'w', encoding='utf8').write(body)
            return name
        rate = 'package x\n\nfunc TestRate(t *testing.T) {\n\trequire.GreaterOrEqual(t, rate.perSecond(), floor)\n}\n'
        elapsed = 'package x\n\nfunc TestFast(t *testing.T) {\n\tstart := time.Now()\n\twork()\n\tif took := time.Since(start); took > 5*time.Second {\n\t\tt.Fatal(took)\n\t}\n}\n'
        assertlt = 'package x\n\nfunc TestLess(t *testing.T) {\n\trequire.Less(t, time.Since(start), 2*time.Second)\n}\n'
        hang = 'package x\n\nfunc TestHang(t *testing.T) {\n\tselect {\n\tcase <-done:\n\tcase <-time.After(30 * time.Second):\n\t\tt.Fatal("hung")\n\t}\n\tt.Logf("took %v", time.Since(start))\n}\n'
        files = [
            put('a_test.go', rate), put('b_test.go', elapsed), put('c_test.go', assertlt), put('hang_test.go', hang),
            put('perf_a_test.go', '//go:build perf\n\n' + rate),
            put('perf_b_test.go', '//go:build integration && perf\n\n' + elapsed),
        ]
        allow = os.path.join(d, 'allow.txt')
        open(allow, 'w').write('')
        saved = sys.stderr
        sys.stderr = open(os.devnull, 'w')
        try:
            # NEGATIVE CONTROL 1: planted untagged rate, elapsed and assert sites are all refused; the
            # perf-tagged copies, the hang guard and the logged measurement are not.
            found = scan(d, files)
            if found != {'a_test.go:TestRate', 'b_test.go:TestFast', 'c_test.go:TestLess'}:
                print('SELF-TEST FAIL: scan found %s' % sorted(found), file=saved); rc = 1
            if check(d, allow, files) != 1:
                print('SELF-TEST FAIL: planted violations were accepted', file=saved); rc = 1
            # An allowlisted site passes.
            open(allow, 'w').write('a_test.go:TestRate # r\nb_test.go:TestFast # r\nc_test.go:TestLess # r\n')
            if check(d, allow, files) != 0:
                print('SELF-TEST FAIL: allowlisted sites were refused', file=saved); rc = 1
            # NEGATIVE CONTROL 2: a stale entry (the test went perf-tagged) is refused, so the list shrinks.
            open(allow, 'w').write('a_test.go:TestRate # r\nb_test.go:TestFast # r\nc_test.go:TestLess # r\nperf_a_test.go:TestRate # r\n')
            if check(d, allow, files) != 1:
                print('SELF-TEST FAIL: a stale allowlist entry was accepted', file=saved); rc = 1
            # A NEW violation next to the allowlist is refused.
            more = put('d_test.go', rate.replace('TestRate', 'TestNewRate'))
            open(allow, 'w').write('a_test.go:TestRate # r\nb_test.go:TestFast # r\nc_test.go:TestLess # r\n')
            if check(d, allow, files + [more]) != 1:
                print('SELF-TEST FAIL: a new violation was accepted', file=saved); rc = 1
        finally:
            sys.stderr.close()
            sys.stderr = saved
    if rc == 0:
        print('SELF-TEST PASS: untagged rate/elapsed assertions and stale entries are refused; perf-tagged files, hang guards and logging pass')
    return rc


def main(argv):
    here = os.path.dirname(os.path.abspath(__file__))
    root = os.path.dirname(here)
    allow = os.path.join(here, 'wallclock-allowlist.txt')
    if '--self-test' in argv:
        return self_test()
    if '--root' in argv:
        root = argv[argv.index('--root') + 1]
    if '--allowlist' in argv:
        allow = argv[argv.index('--allowlist') + 1]
    if '--regenerate' in argv:
        regenerate(root, allow, os.environ.get('PERF_INVENTORY'))
        return 0
    return check(root, allow)


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
