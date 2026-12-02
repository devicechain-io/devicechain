// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The authority catalog gate reconciles the authority vocabulary (core/auth) with the
// production code that CHECKS an authority, across every go.work module. The vocabulary is
// handwritten, so without this a declared authority nothing checks grants nothing while a
// role editor offers it, and a misspelt literal passed to a check refuses everyone without
// ever failing a build (an untyped string constant converts to auth.Authority silently).
//
// What counts as a CHECK is a call to one of the auth package's enforcement functions
// (authorityCheckSeeds), or to a function that passes one of its own parameters on to one
// (a wrapper, found by a fixpoint over the whole workspace), at the argument positions that
// reach the check. What a check's argument stands for is read by a small, name-based data
// flow: constants (through any import alias of the auth package, or bare inside it), string
// literals, locals assigned or ranged within the function, package-level variables and
// constants, map and slice literals (their VALUES; a map key is never the authority), and
// the return values of a called function. A call through an interface or a struct field is
// not followed, which can only make an authority look UNCHECKED, and that fails loudly.
//
// Like the other repo guards next door, functions and methods are matched by name: a
// wrapper method is known by its method name across the workspace.

// authPackagePath is the auth package's import path; the reserved-authority scan uses it too.
const authPackagePath = "github.com/devicechain-io/dc-microservice/auth"

// authorityCheckSeed is an enforcement function of the auth package: the argument positions
// that are authorities, and whether every argument from the last of them on is one
// (variadic).
type authorityCheckSeed struct {
	args     []int
	variadic bool
}

// authorityCheckSeeds are the auth package's enforcement entry points. A function key is
// "<package dir>#<name>"; a method is "#method#<name>". The repo test asserts each still
// exists, so a rename cannot quietly leave the gate with no check to find.
var authorityCheckSeeds = map[string]authorityCheckSeed{
	"Authorize":          {args: []int{1}},
	"AuthorizeService":   {args: []int{1}},
	"AuthorizeAny":       {args: []int{1}, variadic: true},
	"AuthorizeScoped":    {args: []int{1}},
	"AuthorizeCatalogue": {args: []int{1}},
}

// authorityCheckMethods are enforcement METHODS, keyed by name: (*Claims).HasAuthority.
var authorityCheckMethods = map[string]authorityCheckSeed{
	"HasAuthority": {args: []int{0}},
}

// authorityCheck is one value an enforcement call was found to check, and where.
type authorityCheck struct {
	Value string
	Pos   string
}

// authorityCatalogScan is what the scan found.
type authorityCatalogScan struct {
	// Constants are the auth package's Authority constants, name -> spelling.
	Constants map[string]string
	// Checks are every value a check site resolves to.
	Checks []authorityCheck
	// Reached counts the production Go files read in each module.
	Reached map[string]int
	// Wrappers are the functions found to pass a parameter on to a check.
	Wrappers []string
}

type acFile struct {
	file    *ast.File
	rel     string
	imports map[string]string // alias -> package dir
}

type acDecl struct {
	file *acFile
	expr ast.Expr      // a var or const initializer
	fn   *ast.FuncDecl // a function or method
	auth bool          // an Authority-typed constant of the auth package
}

type acPkg struct {
	dir   string
	decls map[string][]acDecl
}

type authorityScanner struct {
	root     string
	fset     *token.FileSet
	authDir  string
	pkgs     map[string]*acPkg
	methods  map[string][]acDecl
	funcs    []acDecl // every function and method, for the check-site passes
	checks   map[string]authorityCheckSeed
	resolved map[string][]string
	busy     map[string]bool
}

// scanAuthorityChecks parses every production Go file of the given go.work modules and
// returns every authority value an enforcement call checks. It fails if any module held no
// production Go file the scan reached, or if the auth package cannot be found.
func scanAuthorityChecks(root string, modules []string) (*authorityCatalogScan, error) {
	s := &authorityScanner{
		root: root, fset: token.NewFileSet(), pkgs: map[string]*acPkg{}, methods: map[string][]acDecl{},
		checks: map[string]authorityCheckSeed{}, resolved: map[string][]string{}, busy: map[string]bool{},
	}
	paths := map[string]string{} // module path -> dir
	for _, m := range modules {
		p, err := modulePath(m)
		if err != nil {
			return nil, err
		}
		paths[p] = m
	}
	importDir := func(path string) (string, bool) {
		best := ""
		for p := range paths {
			if (path == p || strings.HasPrefix(path, p+"/")) && len(p) > len(best) {
				best = p
			}
		}
		if best == "" {
			return "", false
		}
		return filepath.Join(paths[best], filepath.FromSlash(strings.TrimPrefix(path[len(best):], "/"))), true
	}
	if d, ok := importDir(authPackagePath); ok {
		s.authDir = d
	} else {
		return nil, fmt.Errorf("no go.work module provides %s", authPackagePath)
	}

	reached := map[string]int{}
	for _, module := range modules {
		err := filepath.WalkDir(module, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path == module {
					return nil
				}
				n := d.Name()
				if n == "testdata" || n == "vendor" || n == "node_modules" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") {
					return fs.SkipDir
				}
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return fs.SkipDir // a nested module is scanned under its own go.work entry
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(s.fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			reached[module]++
			rel, _ := filepath.Rel(root, path)
			af := &acFile{file: f, rel: filepath.ToSlash(rel), imports: map[string]string{}}
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				dir, ok := importDir(p)
				if !ok {
					continue
				}
				alias := p[strings.LastIndex(p, "/")+1:]
				if imp.Name != nil {
					alias = imp.Name.Name
				}
				af.imports[alias] = dir
			}
			s.index(filepath.Dir(path), af)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("scanning %s: %w", module, err)
		}
	}
	for _, module := range modules {
		if reached[module] == 0 {
			return nil, fmt.Errorf("the scan reached no production Go file in %s", module)
		}
	}

	out := &authorityCatalogScan{Constants: map[string]string{}, Reached: reached}
	if p := s.pkgs[s.authDir]; p != nil {
		for name, ds := range p.decls {
			for _, d := range ds {
				if lit, ok := d.expr.(*ast.BasicLit); ok && d.auth && lit.Kind == token.STRING {
					v, _ := strconv.Unquote(lit.Value)
					out.Constants[name] = v
				}
			}
		}
	}
	if len(out.Constants) == 0 {
		return nil, fmt.Errorf("found no Authority constants in %s", s.authDir)
	}
	for name, seed := range authorityCheckSeeds {
		if len(s.pkgs[s.authDir].decls[name]) == 0 {
			return nil, fmt.Errorf("the auth package no longer declares the enforcement function %s", name)
		}
		s.checks[s.authDir+"#"+name] = seed
	}
	for name, seed := range authorityCheckMethods {
		if len(s.methods[name]) == 0 {
			return nil, fmt.Errorf("no package declares the enforcement method %s", name)
		}
		s.checks["#method#"+name] = seed
	}

	// Wrappers: a function that passes a parameter on to a check is a check itself, at the
	// positions of the parameters that reach it. Repeat until nothing new is found.
	for changed := true; changed; {
		changed = false
		for _, d := range s.funcs {
			key := s.funcKey(d)
			if _, ok := s.checks[key]; ok {
				continue
			}
			params, variadic := funcParams(d.fn)
			reachedParams := map[int]bool{}
			s.eachCheckSite(d, func(arg ast.Expr, fc *acFuncCtx) {
				_, ps := s.resolve(fc, arg, map[string]bool{})
				for p := range ps {
					reachedParams[p] = true
				}
			})
			if len(reachedParams) == 0 {
				continue
			}
			seed := authorityCheckSeed{}
			for p := range reachedParams {
				seed.args = append(seed.args, p)
				if variadic && p == len(params)-1 {
					seed.variadic = true
				}
			}
			sort.Ints(seed.args)
			s.checks[key] = seed
			out.Wrappers = append(out.Wrappers, key)
			changed = true
		}
	}
	sort.Strings(out.Wrappers)

	for _, d := range s.funcs {
		s.eachCheckSite(d, func(arg ast.Expr, fc *acFuncCtx) {
			vals, _ := s.resolve(fc, arg, map[string]bool{})
			pos := fmt.Sprintf("%s:%d", d.file.rel, s.fset.Position(arg.Pos()).Line)
			for _, v := range vals {
				out.Checks = append(out.Checks, authorityCheck{Value: v, Pos: pos})
			}
		})
	}
	return out, nil
}

func modulePath(dir string) (string, error) {
	f, err := os.Open(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); strings.HasPrefix(line, "module ") {
			return strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "module ")), `"`), nil
		}
	}
	return "", fmt.Errorf("%s/go.mod names no module", dir)
}

func (s *authorityScanner) index(dir string, af *acFile) {
	p := s.pkgs[dir]
	if p == nil {
		p = &acPkg{dir: dir, decls: map[string][]acDecl{}}
		s.pkgs[dir] = p
	}
	for _, decl := range af.file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			ad := acDecl{file: af, fn: d}
			s.funcs = append(s.funcs, ad)
			if d.Recv != nil {
				s.methods[d.Name.Name] = append(s.methods[d.Name.Name], ad)
			} else {
				p.decls[d.Name.Name] = append(p.decls[d.Name.Name], ad)
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR && d.Tok != token.CONST {
				continue
			}
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				typed := false
				if id, ok := vs.Type.(*ast.Ident); ok && id.Name == "Authority" && dir == s.authDir {
					typed = d.Tok == token.CONST
				}
				for i, n := range vs.Names {
					var e ast.Expr
					if len(vs.Values) == len(vs.Names) {
						e = vs.Values[i]
					} else if len(vs.Values) == 1 {
						e = vs.Values[0]
					}
					if e != nil {
						p.decls[n.Name] = append(p.decls[n.Name], acDecl{file: af, expr: e, auth: typed})
					}
				}
			}
		}
	}
}

func (s *authorityScanner) funcKey(d acDecl) string {
	if d.fn.Recv != nil {
		return "#method#" + d.fn.Name.Name
	}
	return filepath.Dir(filepath.Join(s.root, filepath.FromSlash(d.file.rel))) + "#" + d.fn.Name.Name
}

// funcParams returns a function's parameter names by position, and whether it is variadic.
func funcParams(fn *ast.FuncDecl) ([]string, bool) {
	var names []string
	variadic := false
	for _, f := range fn.Type.Params.List {
		if _, ok := f.Type.(*ast.Ellipsis); ok {
			variadic = true
		}
		if len(f.Names) == 0 {
			names = append(names, "_")
		}
		for _, n := range f.Names {
			names = append(names, n.Name)
		}
	}
	return names, variadic
}

// acFuncCtx is what resolution inside one function knows: its file, its package, its
// parameters by name, and every expression assigned to each local name.
type acFuncCtx struct {
	file   *acFile
	pkg    string
	params map[string]int
	locals map[string][]ast.Expr
	key    string
}

func (s *authorityScanner) funcCtx(d acDecl) *acFuncCtx {
	fc := &acFuncCtx{
		file: d.file, pkg: filepath.Dir(filepath.Join(s.root, filepath.FromSlash(d.file.rel))),
		params: map[string]int{}, locals: map[string][]ast.Expr{},
	}
	fc.key = s.funcKey(d)
	if d.fn == nil {
		return fc
	}
	names, _ := funcParams(d.fn)
	for i, n := range names {
		if n != "_" {
			fc.params[n] = i
		}
	}
	if d.fn.Body == nil {
		return fc
	}
	bind := func(lhs, rhs []ast.Expr) {
		for i, l := range lhs {
			id, ok := l.(*ast.Ident)
			if !ok || id.Name == "_" {
				continue
			}
			switch {
			case len(rhs) == len(lhs):
				fc.locals[id.Name] = append(fc.locals[id.Name], rhs[i])
			case len(rhs) == 1:
				fc.locals[id.Name] = append(fc.locals[id.Name], rhs[0])
			}
		}
	}
	ast.Inspect(d.fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			bind(n.Lhs, n.Rhs)
		case *ast.ValueSpec:
			lhs := make([]ast.Expr, len(n.Names))
			for i, id := range n.Names {
				lhs[i] = id
			}
			bind(lhs, n.Values)
		case *ast.RangeStmt:
			for _, l := range []ast.Expr{n.Key, n.Value} {
				if l != nil {
					bind([]ast.Expr{l}, []ast.Expr{n.X})
				}
			}
		}
		return true
	})
	return fc
}

// eachCheckSite calls visit with every argument of every check call in a function's body,
// including inside its closures.
func (s *authorityScanner) eachCheckSite(d acDecl, visit func(ast.Expr, *acFuncCtx)) {
	if d.fn.Body == nil {
		return
	}
	var fc *acFuncCtx
	ast.Inspect(d.fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		seed, ok := s.checks[s.calleeKey(d.file, call.Fun)]
		if !ok {
			return true
		}
		if fc == nil {
			fc = s.funcCtx(d)
		}
		for i, arg := range call.Args {
			if seedCovers(seed, i) {
				visit(arg, fc)
			}
		}
		return true
	})
}

func seedCovers(seed authorityCheckSeed, i int) bool {
	for _, a := range seed.args {
		if a == i {
			return true
		}
	}
	return seed.variadic && len(seed.args) > 0 && i >= seed.args[len(seed.args)-1]
}

// calleeKey names the function a call reaches, or "" when it cannot be named.
func (s *authorityScanner) calleeKey(f *acFile, fun ast.Expr) string {
	switch fn := fun.(type) {
	case *ast.Ident:
		return filepath.Dir(filepath.Join(s.root, filepath.FromSlash(f.rel))) + "#" + fn.Name
	case *ast.SelectorExpr:
		if x, ok := fn.X.(*ast.Ident); ok {
			if dir, ok := f.imports[x.Name]; ok {
				return dir + "#" + fn.Sel.Name
			}
		}
		return "#method#" + fn.Sel.Name
	case *ast.IndexExpr:
		return s.calleeKey(f, fn.X)
	case *ast.IndexListExpr:
		return s.calleeKey(f, fn.X)
	case *ast.ParenExpr:
		return s.calleeKey(f, fn.X)
	}
	return ""
}

// resolve returns the string values an expression can stand for, and the parameters of the
// enclosing function it reaches.
func (s *authorityScanner) resolve(fc *acFuncCtx, e ast.Expr, seen map[string]bool) ([]string, map[int]bool) {
	var vals []string
	params := map[int]bool{}
	add := func(v []string, p map[int]bool) {
		vals = append(vals, v...)
		for k := range p {
			params[k] = true
		}
	}
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			if v, err := strconv.Unquote(e.Value); err == nil {
				vals = append(vals, v)
			}
		}
	case *ast.Ident:
		if i, ok := fc.params[e.Name]; ok {
			params[i] = true
			break
		}
		if exprs, ok := fc.locals[e.Name]; ok {
			k := fc.key + "#local#" + e.Name
			if seen[k] {
				break
			}
			seen[k] = true
			for _, x := range exprs {
				add(s.resolve(fc, x, seen))
			}
			break
		}
		vals = append(vals, s.resolveDecl(fc.pkg, e.Name)...)
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok {
			if dir, ok := fc.file.imports[x.Name]; ok {
				vals = append(vals, s.resolveDecl(dir, e.Sel.Name)...)
			}
		}
	case *ast.CallExpr:
		if ds := s.calleeDecls(fc.file, e.Fun); len(ds) > 0 {
			for _, d := range ds {
				vals = append(vals, s.resolveReturns(d)...)
			}
			break
		}
		// A conversion or a builtin (append): what it yields is made of its arguments.
		for _, a := range e.Args {
			add(s.resolve(fc, a, seen))
		}
	case *ast.CompositeLit:
		for _, el := range e.Elts {
			add(s.resolve(fc, el, seen))
		}
	case *ast.KeyValueExpr:
		add(s.resolve(fc, e.Value, seen))
	case *ast.IndexExpr:
		add(s.resolve(fc, e.X, seen))
	case *ast.SliceExpr:
		add(s.resolve(fc, e.X, seen))
	case *ast.ParenExpr:
		add(s.resolve(fc, e.X, seen))
	case *ast.StarExpr:
		add(s.resolve(fc, e.X, seen))
	case *ast.UnaryExpr:
		add(s.resolve(fc, e.X, seen))
	case *ast.TypeAssertExpr:
		add(s.resolve(fc, e.X, seen))
	}
	return vals, params
}

// calleeDecls returns the function declarations a call reaches; none for a conversion, a
// builtin or anything it cannot name.
func (s *authorityScanner) calleeDecls(f *acFile, fun ast.Expr) []acDecl {
	key := s.calleeKey(f, fun)
	if key == "" {
		return nil
	}
	var ds []acDecl
	if name, ok := strings.CutPrefix(key, "#method#"); ok {
		ds = s.methods[name]
	} else if i := strings.LastIndex(key, "#"); i >= 0 {
		if p := s.pkgs[key[:i]]; p != nil {
			ds = p.decls[key[i+1:]]
		}
	}
	var fns []acDecl
	for _, d := range ds {
		if d.fn != nil {
			fns = append(fns, d)
		}
	}
	return fns
}

// resolveDecl returns what a package-level name stands for.
func (s *authorityScanner) resolveDecl(dir, name string) []string {
	key := dir + "#" + name
	if v, ok := s.resolved[key]; ok {
		return v
	}
	if s.busy[key] {
		return nil
	}
	s.busy[key] = true
	defer delete(s.busy, key)
	var vals []string
	if p := s.pkgs[dir]; p != nil {
		for _, d := range p.decls[name] {
			if d.fn != nil {
				continue // a function value is not an authority
			}
			fc := &acFuncCtx{file: d.file, pkg: dir, params: map[string]int{}, locals: map[string][]ast.Expr{}, key: key}
			v, _ := s.resolve(fc, d.expr, map[string]bool{})
			vals = append(vals, v...)
		}
	}
	s.resolved[key] = vals
	return vals
}

// resolveReturns returns what a function can return.
func (s *authorityScanner) resolveReturns(d acDecl) []string {
	key := "#returns#" + s.funcKey(d) + "@" + d.file.rel + ":" + strconv.Itoa(s.fset.Position(d.fn.Pos()).Line)
	if v, ok := s.resolved[key]; ok {
		return v
	}
	if s.busy[key] || d.fn.Body == nil {
		return nil
	}
	s.busy[key] = true
	defer delete(s.busy, key)
	fc := s.funcCtx(d)
	var vals []string
	seen := map[string]bool{}
	ast.Inspect(d.fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false // a closure's return is not this function's
		case *ast.ReturnStmt:
			for _, r := range n.Results {
				v, _ := s.resolve(fc, r, seen)
				vals = append(vals, v...)
			}
		}
		return true
	})
	s.resolved[key] = vals
	return vals
}

// authorityExemption is a declared authority no production code checks, and why that is
// right. Kind is one of the authorityExemptionKinds.
type authorityExemption struct {
	Authority string
	Kind      string
	Reason    string
}

// authorityExemptionKinds are the only reasons an authority may be declared and unchecked.
var authorityExemptionKinds = map[string]string{
	"reserved":    "in the vocabulary a minor before its consumer ships, so an older pod accepts a role naming it",
	"issued-only": "carried on tokens (a service ceiling, an OAuth ceiling, a derivation) and read by something other than an enforcement call",
	"future":      "declared ahead of a planned consumer that is not in this release",
}

// reconcileAuthorityCatalog returns every disagreement between the declared vocabulary
// (grantable and proposal authorities), what production code checks, and the exemptions.
// The super-authority "*" is never a valid thing to CHECK: a check of it would pass only
// for a holder of everything.
func reconcileAuthorityCatalog(declared []string, checks []authorityCheck, exemptions []authorityExemption) []string {
	var problems []string
	known := map[string]bool{}
	for _, d := range declared {
		known[d] = true
	}
	checked := map[string][]string{}
	for _, c := range checks {
		if !known[c.Value] {
			problems = append(problems, fmt.Sprintf("%s checks %q, which is not a declared authority", c.Pos, c.Value))
			continue
		}
		checked[c.Value] = append(checked[c.Value], c.Pos)
	}
	exempt := map[string]bool{}
	for _, e := range exemptions {
		switch {
		case exempt[e.Authority]:
			problems = append(problems, fmt.Sprintf("%s is exempted twice", e.Authority))
		case !known[e.Authority]:
			problems = append(problems, fmt.Sprintf("the exemption for %s names no declared authority", e.Authority))
		case authorityExemptionKinds[e.Kind] == "":
			problems = append(problems, fmt.Sprintf("the exemption for %s has kind %q; want one of reserved, issued-only, future", e.Authority, e.Kind))
		case strings.TrimSpace(e.Reason) == "":
			problems = append(problems, fmt.Sprintf("the exemption for %s gives no reason", e.Authority))
		case len(checked[e.Authority]) > 0:
			problems = append(problems, fmt.Sprintf("%s is exempted as %s but is checked at %s: the exemption is stale, remove it",
				e.Authority, e.Kind, strings.Join(checked[e.Authority], ", ")))
		}
		exempt[e.Authority] = true
	}
	for _, d := range declared {
		if len(checked[d]) == 0 && !exempt[d] {
			problems = append(problems, fmt.Sprintf("%s is declared but no production code checks it: check it, remove it, or exempt it with a reason", d))
		}
	}
	sort.Strings(problems)
	return problems
}
