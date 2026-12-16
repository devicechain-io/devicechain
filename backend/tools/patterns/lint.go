// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The mechanical checks. Each finds a hand-rolled shape that a shared helper replaces and names
// that helper in its message. They gate NEW code: the sites that exist when a check lands are
// listed in hack/reuse-lint-allowlist.txt, per function and with an exact count, so the list can
// only shrink (a count that no longer matches fails, whichever way it moved).
const (
	checkDurMul    = "duration-arithmetic"
	checkTestSleep = "test-sleep"
	checkInList    = "unbounded-in-list"

	allowlistPath = "hack/reuse-lint-allowlist.txt"
	sleepOK       = "sleep-ok"
)

var lintChecks = []string{checkDurMul, checkTestSleep, checkInList}

// Finding is one site a check reports.
type Finding struct {
	Check string
	Path  string // repo-relative, slash-separated
	Line  int
	Func  string // enclosing declaration: Name, Recv.Name, or <init>
	Msg   string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d: [%s] in %s: %s", f.Path, f.Line, f.Check, f.Func, f.Msg)
}

const msgDur = "time.Duration(<field>) * time.<Unit> overflows int64 for a large configured value (9223372037 seconds wraps negative, 106752 days wraps the other way), " +
	"and the result is a zero or negative timeout nothing rejects. Bound the field against a ceiling before converting (the product must fit in int64 nanoseconds), " +
	"or convert through the checked duration helper catalogued in backend/core/PATTERNS.md once it lists one"

const msgSleep = "time.Sleep used to wait for another goroutine or the code under test. Wait on the event itself: require.Eventually(t, cond, timeout, tick), " +
	"a channel receive under a timeout, or an injected fake clock; a fixed sleep flakes on a loaded runner and wastes time on a fast one. " +
	"A deliberate negative wait (nothing may happen in this window) takes a `// sleep-ok: <reason>` comment on the line or the line above"

const msgIn = "an IN list built from a generated slice (a Pluck, an append in a loop, a collected map) is sent in one statement, " +
	"which fails as a whole once it passes 65,535 bound parameters. Read it in sorted chunks of rdb.MaxLookupKeys: " +
	"for chunk := range slices.Chunk(sorted, rdb.MaxLookupKeys) { ... }; the precedent is backend/core/rdb/insert_chunk.go and lookup_keys.go " +
	"and backend/services/device-management/model/api_x509_revocation_kicks.go (see 'read an internally generated set' in backend/core/PATTERNS.md). " +
	"A list the caller supplies goes through rdb.FindByKeys, which refuses oversize input"

// LintTree runs every check over root/backend.
func LintTree(root string) ([]Finding, error) {
	var out []Finding
	base := filepath.Join(root, scanRoot)
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fs, err := lintFile(filepath.ToSlash(rel), src)
		out = append(out, fs...)
		return err
	})
	return out, err
}

var (
	inListSQL = regexp.MustCompile(`(?i)\bin\s*\(?\s*\?`)
	// the tool's own fixtures plant violations in strings; nothing else under tools/patterns is production code.
	selfDir = "backend/tools/patterns/"
)

func lintFile(rel string, src []byte) ([]Finding, error) {
	if strings.HasPrefix(rel, selfDir) {
		return nil, nil
	}
	isTest := strings.HasSuffix(rel, "_test.go")
	want := (!isTest && (bytes.Contains(src, []byte("time.Duration(")) || bytes.Contains(src, []byte("?")))) ||
		(isTest && bytes.Contains(src, []byte("time.Sleep(")))
	if !want {
		return nil, nil
	}
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, rel, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	var out []Finding
	if isTest {
		out = append(out, lintTestSleep(rel, fset, af)...)
	} else {
		out = append(out, lintDurMul(rel, fset, af)...)
		out = append(out, lintInList(rel, fset, af)...)
	}
	return out, nil
}

// forEachFunc visits every declaration with its display name, so a finding inside a closure is
// attributed to the function that holds it (a stable key, unlike a line number).
func forEachFunc(af *ast.File, fn func(name string, body ast.Node)) {
	for _, d := range af.Decls {
		switch x := d.(type) {
		case *ast.FuncDecl:
			name := x.Name.Name
			if r := recvName(x.Recv); r != "" {
				name = r + "." + name
			}
			if x.Body != nil {
				fn(name, x.Body)
			}
		case *ast.GenDecl:
			fn("<init>", x)
		}
	}
}

// ---- a: time.Duration(<field>) * time.<Unit> ----

func lintDurMul(rel string, fset *token.FileSet, af *ast.File) []Finding {
	var out []Finding
	forEachFunc(af, func(name string, body ast.Node) {
		ast.Inspect(body, func(n ast.Node) bool {
			be, ok := n.(*ast.BinaryExpr)
			if !ok || be.Op != token.MUL {
				return true
			}
			var conv, unit bool
			var factors func(e ast.Expr)
			factors = func(e ast.Expr) {
				e = unparen(e)
				if b, ok := e.(*ast.BinaryExpr); ok && b.Op == token.MUL {
					factors(b.X)
					factors(b.Y)
					return
				}
				if isDurationOfField(e) {
					conv = true
				}
				if isTimeUnit(e) {
					unit = true
				}
			}
			factors(be)
			if conv && unit {
				out = append(out, Finding{checkDurMul, rel, fset.Position(be.Pos()).Line, name, msgDur})
				return false // one finding per product, not one per nested multiplication
			}
			return true
		})
	})
	return out
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// isDurationOfField matches time.Duration(a.b) and time.Duration(*a.b): a conversion of a
// struct field, which is what a configuration or request value is.
func isDurationOfField(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !isSel(call.Fun, "time", "Duration") {
		return false
	}
	arg := unparen(call.Args[0])
	if star, ok := arg.(*ast.StarExpr); ok {
		arg = unparen(star.X)
	}
	_, field := arg.(*ast.SelectorExpr)
	return field
}

func isTimeUnit(e ast.Expr) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := s.X.(*ast.Ident)
	if !ok || id.Name != "time" {
		return false
	}
	switch s.Sel.Name {
	case "Microsecond", "Millisecond", "Second", "Minute", "Hour":
		return true
	}
	return false
}

func isSel(e ast.Expr, pkg, name string) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok || s.Sel.Name != name {
		return false
	}
	id, ok := s.X.(*ast.Ident)
	return ok && id.Name == pkg
}

// ---- b: time.Sleep as synchronisation in a test ----

func lintTestSleep(rel string, fset *token.FileSet, af *ast.File) []Finding {
	okLines := map[int]bool{}
	for _, cg := range af.Comments {
		for _, c := range cg.List {
			if strings.Contains(c.Text, sleepOK) {
				l := fset.Position(c.Pos()).Line
				okLines[l], okLines[l+1] = true, true
			}
		}
	}
	var out []Finding
	forEachFunc(af, func(name string, body ast.Node) {
		var walk func(n ast.Node, inLoop, inBody bool)
		walk = func(n ast.Node, inLoop, inBody bool) {
			ast.Inspect(n, func(c ast.Node) bool {
				if c == n {
					return true
				}
				switch x := c.(type) {
				case *ast.ForStmt:
					walk(x.Body, true, inBody)
					return false
				case *ast.RangeStmt:
					walk(x.Body, true, inBody)
					return false
				case *ast.CallExpr:
					// A function literal that is a t.Run body is still the test; any other literal
					// (a goroutine, a stub, a callback) simulates work and is not what waits.
					for _, a := range x.Args {
						if fl, ok := a.(*ast.FuncLit); ok {
							walk(fl.Body, false, isSelName(x.Fun, "Run"))
						}
					}
					if isSel(x.Fun, "time", "Sleep") && inBody && !inLoop {
						if line := fset.Position(x.Pos()).Line; !okLines[line] {
							out = append(out, Finding{checkTestSleep, rel, line, name, msgSleep})
						}
					}
					for _, a := range x.Args {
						if _, ok := a.(*ast.FuncLit); ok {
							continue
						}
						walk(a, inLoop, inBody)
					}
					return false
				case *ast.FuncLit:
					walk(x.Body, false, false)
					return false
				}
				return true
			})
		}
		walk(body, false, true)
	})
	return out
}

func isSelName(e ast.Expr, name string) bool {
	s, ok := e.(*ast.SelectorExpr)
	return ok && s.Sel.Name == name
}

// ---- c: an IN list built from a generated slice, sent whole ----

func lintInList(rel string, fset *token.FileSet, af *ast.File) []Finding {
	var out []Finding
	forEachFunc(af, func(name string, body ast.Node) {
		gen := generatedSlices(body)
		if len(gen) == 0 {
			return
		}
		var walk func(n ast.Node, chunked bool)
		walk = func(n ast.Node, chunked bool) {
			ast.Inspect(n, func(c ast.Node) bool {
				if c == n {
					return true
				}
				switch x := c.(type) {
				case *ast.RangeStmt:
					if isChunkRange(x.X) {
						walk(x.Body, true)
						return false
					}
				case *ast.CallExpr:
					if !chunked && callHasInList(x, gen) {
						out = append(out, Finding{checkInList, rel, fset.Position(x.Pos()).Line, name, msgIn})
					}
				}
				return true
			})
		}
		walk(body, false)
	})
	return out
}

func isChunkRange(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	return ok && isSel(call.Fun, "slices", "Chunk")
}

// callHasInList: a call with a string literal naming an IN placeholder and a later argument
// that is a generated slice variable.
func callHasInList(call *ast.CallExpr, gen map[string]bool) bool {
	sql := -1
	for i, a := range call.Args {
		if lit, ok := a.(*ast.BasicLit); ok && lit.Kind == token.STRING && inListSQL.MatchString(lit.Value) {
			sql = i
			break
		}
	}
	if sql < 0 {
		return false
	}
	for _, a := range call.Args[sql+1:] {
		if id, ok := unparen(a).(*ast.Ident); ok && gen[id.Name] {
			return true
		}
	}
	return false
}

// generatedSlices names the variables in body that the function fills itself: the destination
// of a Pluck, a slice appended to inside a loop, and a slice collected from a map or iterator.
func generatedSlices(body ast.Node) map[string]bool {
	gen := map[string]bool{}
	var scan func(n ast.Node, inLoop bool)
	scan = func(n ast.Node, inLoop bool) {
		ast.Inspect(n, func(c ast.Node) bool {
			if c == n {
				return true
			}
			switch x := c.(type) {
			case *ast.ForStmt:
				scan(x.Body, true)
				return false
			case *ast.RangeStmt:
				scan(x.Body, true)
				return false
			case *ast.CallExpr:
				if isSelName(x.Fun, "Pluck") && len(x.Args) == 2 {
					if u, ok := x.Args[1].(*ast.UnaryExpr); ok && u.Op == token.AND {
						if id, ok := u.X.(*ast.Ident); ok {
							gen[id.Name] = true
						}
					}
				}
			case *ast.AssignStmt:
				if len(x.Lhs) != 1 || len(x.Rhs) != 1 {
					return true
				}
				id, ok := x.Lhs[0].(*ast.Ident)
				call, isCall := x.Rhs[0].(*ast.CallExpr)
				if !ok || !isCall {
					return true
				}
				if isBuiltin(call.Fun, "append") && inLoop {
					gen[id.Name] = true
				}
				if isSel(call.Fun, "slices", "Collect") || isSel(call.Fun, "slices", "Sorted") || isSel(call.Fun, "slices", "AppendSeq") {
					gen[id.Name] = true
				}
			}
			return true
		})
	}
	scan(body, false)
	return gen
}

func isBuiltin(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// ---- allowlist ----

type allowKey struct{ check, path, fn string }

func readAllowlist(root string) (map[allowKey]int, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(allowlistPath)))
	if os.IsNotExist(err) {
		return map[allowKey]int{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[allowKey]int{}
	for i, l := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		var n int
		if len(f) != 4 {
			return nil, fmt.Errorf("%s:%d: want `<check> <path> <func> <count>`", allowlistPath, i+1)
		}
		if _, err := fmt.Sscanf(f[3], "%d", &n); err != nil || n < 1 {
			return nil, fmt.Errorf("%s:%d: bad count %q", allowlistPath, i+1, f[3])
		}
		k := allowKey{f[0], f[1], f[2]}
		if _, dup := m[k]; dup {
			return nil, fmt.Errorf("%s:%d: duplicate entry for %v", allowlistPath, i+1, k)
		}
		m[k] = n
	}
	return m, nil
}

// LintVerdict applies the allowlist. fail holds the sites the list does not cover: new code.
// notes holds allowlist lines that name more sites than the tree has (a migration landed);
// they never fail a run, so a lane that migrates a site is not blocked on a list another lane
// last edited, but they are printed so the list gets trimmed.
func LintVerdict(root string, found []Finding) (fail, notes []string, err error) {
	allow, err := readAllowlist(root)
	if err != nil {
		return nil, nil, err
	}
	groups := map[allowKey][]Finding{}
	for _, f := range found {
		k := allowKey{f.Check, f.Path, f.Func}
		groups[k] = append(groups[k], f)
	}
	out := &fail
	for k, fs := range groups {
		n := allow[k]
		if len(fs) <= n {
			continue
		}
		sort.Slice(fs, func(i, j int) bool { return fs[i].Line < fs[j].Line })
		if n > 0 {
			*out = append(*out, fmt.Sprintf("%s: %s lists %d site(s) in %s, found %d: the extra one is new code", allowlistPath, k.check, n, k.fn, len(fs)))
		}
		for _, f := range fs[n:] {
			*out = append(*out, f.String())
		}
	}
	for k, n := range allow {
		if got := len(groups[k]); got < n {
			notes = append(notes, fmt.Sprintf("%s: %s %s %s lists %d site(s), found %d; lower the count or delete the line", allowlistPath, k.check, k.path, k.fn, n, got))
		}
	}
	sort.Strings(fail)
	sort.Strings(notes)
	return fail, notes, nil
}

// SeedAllowlist writes every current finding as an allowlist entry. One-off, when a check lands.
func SeedAllowlist(root string, found []Finding) error {
	counts := map[allowKey]int{}
	for _, f := range found {
		counts[allowKey{f.Check, f.Path, f.Func}]++
	}
	keys := make([]allowKey, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.check != b.check {
			return a.check < b.check
		}
		if a.path != b.path {
			return a.path < b.path
		}
		return a.fn < b.fn
	})
	var sb strings.Builder
	sb.WriteString("# Sites the reuse checks (hack/check-reuse-helpers.sh) found when they landed, per function with an\n" +
		"# exact count, listed for later migration to the shared helper each one names. This list only shrinks:\n" +
		"# new code is held to the check, and a count above the listed one fails; one below it is printed as a note to trim.\n" +
		"# Format: <check> <path> <function> <count>\n")
	for _, k := range keys {
		fmt.Fprintf(&sb, "%s %s %s %d\n", k.check, k.path, k.fn, counts[k])
	}
	return os.WriteFile(filepath.Join(root, filepath.FromSlash(allowlistPath)), []byte(sb.String()), 0o644)
}
