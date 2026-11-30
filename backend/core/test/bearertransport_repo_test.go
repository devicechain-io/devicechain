// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Every platform package that puts a credential in an outbound Authorization header must
// build its HTTP clients on a stated transport that is not the process default, and with a
// redirect policy of its own.
//
// A nil Transport, or http.DefaultTransport itself, resolves HTTP_PROXY/HTTPS_PROXY from the
// environment and shares the process-wide connection pool, so a caller's bearer or a service
// token sent over it goes wherever the environment says. A nil CheckRedirect is net/http's
// default policy, which follows up to ten hops anywhere and re-sends a POST body on a 307 or
// 308. Both are what an author gets by writing nothing, so a client that omits them looks
// finished — which is why this is a scan rather than a review note.
//
// The unit is the PACKAGE, not the file: a client is commonly built in one file and the
// header set in another.
//
// To satisfy it: Transport: httptransport.New() (once per package, shared) for an in-cluster
// peer, or egress.Guard.Transport() for an address a tenant supplied; and a CheckRedirect
// that returns http.ErrUseLastResponse, or one that pins the original host.
func TestBearerForwardingClientsStateTransportAndRedirectPolicy(t *testing.T) {
	backend := filepath.Join(workspaceRoot(t), "backend")
	pkgs, err := scanBearerTree(backend)
	if err != nil {
		t.Fatal(err)
	}
	// A walk that reached nothing reports nothing, which reads exactly like a clean tree. The
	// floors are well under today's counts and exist only to tell those two apart.
	forwarding := 0
	for _, p := range pkgs {
		if p.forwards {
			forwarding++
		}
	}
	if len(pkgs) < 150 || forwarding < 8 {
		t.Fatalf("scanned %d packages, %d forwarding a credential; the walk is not reaching the tree",
			len(pkgs), forwarding)
	}
	for _, f := range bearerTransportViolations(pkgs, bearerTransportExemptions, t.Logf) {
		t.Error(f)
	}
}

// bearerScanSkips are the trees under backend/ that are outside this rule, with why. They
// are workstation and device tools: they run beside an operator who may sit behind a proxy
// and expects HTTPS_PROXY to apply, which is the opposite of the in-cluster rule enforced
// here. Their redirect policies are their own (dcctl's diagnostics and bulk-change clients
// refuse redirects; the simulators talk to a test instance).
var bearerScanSkips = map[string]string{
	"cli":   "dcctl, a workstation tool",
	"sims":  "simulators and the scenario verifier, run against a test instance",
	"tools": "maintainer-only tools, not shipped",
}

// bearerExemption is a package this guard would refuse, with the reason it is allowed to.
type bearerExemption struct {
	reason string
	// pending marks an exemption an open change is about to make unnecessary. When the
	// package stops offending, a pending exemption is only logged, so whichever of the two
	// changes lands second is not failed for the order they landed in. Every other
	// exemption that stops offending FAILS: an exemption nobody needs is a hole waiting for
	// the next client to walk through it.
	pending bool
}

// bearerTransportExemptions is keyed by package directory relative to backend/, with forward
// slashes. Keep it short, and say for each why the credential is not a caller's bearer or a
// service token reaching a platform peer.
var bearerTransportExemptions = map[string]bearerExemption{
	// The AI provider clients send an operator's provider API key to the endpoint the
	// operator registered, usually a public API outside the cluster, where an egress proxy
	// from the environment may be exactly what the operator relies on. Redirects are already
	// refused there (noFollowRedirect, forced onto a caller-supplied client too).
	"services/ai-inference/inference": {
		reason: "an operator's provider key, sent to an operator-registered external endpoint",
	},
	// The MCP GraphQL client forwards the agent's own bearer to the platform's GraphQL
	// planes. Its transport and redirect fix is a change of its own; delete this entry once
	// that has landed (until then it is only logged when it stops matching).
	"services/mcp/server": {
		reason:  "transport and redirect policy fixed by the MCP GraphQL client change",
		pending: true,
	},
}

// bearerPackage is what the scanner learned about one package directory.
type bearerPackage struct {
	forwards bool
	offences []string
}

// bearerFile is one parsed source file and its path relative to the scan root.
type bearerFile struct {
	rel  string
	file *ast.File
}

// httpClientAliases is every package-level type name that is a type ALIAS (`type C = ...`)
// of http.Client, directly or through another alias, across the files of one package.
// A defined type (`type C http.Client`, no `=`) is a different type and is not included.
func httpClientAliases(files []*ast.File) map[string]bool {
	aliases := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for _, file := range files {
			httpNames := netHTTPNames(file)
			for _, decl := range file.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.TYPE {
					continue
				}
				for _, spec := range gd.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok || !ts.Assign.IsValid() || aliases[ts.Name.Name] {
						continue
					}
					if isHTTPSelector(ts.Type, httpNames, "Client") {
						aliases[ts.Name.Name], changed = true, true
					} else if id, ok := ts.Type.(*ast.Ident); ok && aliases[id.Name] {
						aliases[ts.Name.Name], changed = true, true
					}
				}
			}
		}
	}
	return aliases
}

// scanBearerTree parses every non-test .go file under root, outside bearerScanSkips, and
// groups the findings by directory (relative to root, forward slashes).
func scanBearerTree(root string) (map[string]*bearerPackage, error) {
	fset := token.NewFileSet()
	pkgs := map[string]*bearerPackage{}
	parsed := map[string][]bearerFile{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if _, skip := bearerScanSkips[rel]; skip {
				return filepath.SkipDir
			}
			switch name := d.Name(); {
			case name == "vendor", name == "testdata", name == "node_modules",
				strings.HasPrefix(name, ".") && rel != ".":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		parsed[dir] = append(parsed[dir], bearerFile{rel: rel, file: file})
		return nil
	})
	if err != nil {
		return pkgs, err
	}
	// A package is judged as a whole: `type Client = http.Client` in one file makes every
	// `Client` in the package's other files the same zero-value client.
	for dir, files := range parsed {
		asts := make([]*ast.File, len(files))
		for i, f := range files {
			asts[i] = f.file
		}
		aliases := httpClientAliases(asts)
		p := &bearerPackage{}
		pkgs[dir] = p
		for _, f := range files {
			forwards, offences := scanBearerFile(fset, f.file, f.rel, aliases)
			p.forwards = p.forwards || forwards
			p.offences = append(p.offences, offences...)
		}
	}
	return pkgs, nil
}

// bearerTransportViolations turns the scan into failures: every offence in a forwarding
// package that is not exempt, and every non-pending exemption that no longer matches.
func bearerTransportViolations(pkgs map[string]*bearerPackage, exempt map[string]bearerExemption, logf func(string, ...any)) []string {
	var failures []string
	used := map[string]bool{}
	for dir, p := range pkgs {
		if !p.forwards || len(p.offences) == 0 {
			continue
		}
		if ex, ok := exempt[dir]; ok {
			used[dir] = true
			logf("exempt: %s (%s)", dir, ex.reason)
			continue
		}
		for _, o := range p.offences {
			failures = append(failures, o+" (this package sends an Authorization header: state a transport "+
				"that is not http.DefaultTransport, and a CheckRedirect that does not follow with the credential)")
		}
	}
	for dir, ex := range exempt {
		if used[dir] {
			continue
		}
		if ex.pending {
			logf("the pending exemption for %s no longer matches an offending package; delete it", dir)
			continue
		}
		failures = append(failures, "the exemption for "+dir+" no longer matches an offending package; delete it")
	}
	sort.Strings(failures)
	return failures
}

// scanBearerFile reports whether the file sets an outbound credential header, and every
// client construction in it that this guard refuses.
//
// A credential header is a Set or Add call whose first argument is the literal
// "Authorization" (any case), a map or http.Header literal with that key, or a SetBasicAuth
// call. A refused construction is an http.Client literal with no Transport (or nil), or no
// CheckRedirect (or nil); a zero-value client made by new(http.Client) or declared by a var
// of type http.Client with no value, or a struct field of type http.Client (each also by a
// package-level type alias of it); and any mention of http.DefaultClient, http.DefaultTransport,
// http.ProxyFromEnvironment or the package-level Get/Head/Post/PostForm, all of which run on
// the process default or the environment's proxy.
func scanBearerFile(fset *token.FileSet, file *ast.File, name string, aliases map[string]bool) (bool, []string) {
	httpNames := netHTTPNames(file)
	// isClient is http.Client by its selector, or by a type alias of it in this package.
	isClient := func(e ast.Expr) bool {
		if id, ok := e.(*ast.Ident); ok && aliases[id.Name] {
			return true
		}
		return isHTTPSelector(e, httpNames, "Client")
	}
	forwards := false
	var offences []string
	at := func(n ast.Node, what string) {
		pos := fset.Position(n.Pos())
		offences = append(offences, name+":"+strconv.Itoa(pos.Line)+": "+what)
	}
	// structFields is every field that belongs to a struct type, as opposed to a parameter,
	// result or interface method, which share the *ast.Field node.
	structFields := map[*ast.Field]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if st, ok := n.(*ast.StructType); ok && st.Fields != nil {
			for _, f := range st.Fields.List {
				structFields[f] = true
			}
		}
		return true
	})
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			// new(http.Client) is a zero-value client: no Transport and no CheckRedirect,
			// stated by nobody. Fields assigned to it afterwards are not something this scan
			// can follow, so the form is refused outright; write the literal instead.
			if fn, ok := n.Fun.(*ast.Ident); ok && fn.Name == "new" && len(n.Args) == 1 &&
				isClient(n.Args[0]) {
				at(n, "new(http.Client) is a client with no Transport and no CheckRedirect; "+
					"build it as an http.Client literal that states both")
				return true
			}
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "Set", "Add":
				if len(n.Args) > 0 && isAuthorizationLiteral(n.Args[0]) {
					forwards = true
				}
			case "SetBasicAuth":
				forwards = true
			}
		case *ast.KeyValueExpr:
			if isAuthorizationLiteral(n.Key) {
				forwards = true
			}
		case *ast.ValueSpec:
			// var c http.Client declares the same zero-value client new(http.Client) returns.
			// With a value (var c http.Client = x) it is an assignment, judged where x is built.
			if len(n.Values) == 0 && n.Type != nil && isClient(n.Type) {
				at(n, "var of type http.Client is a client with no Transport and no CheckRedirect; "+
					"build it as an http.Client literal that states both")
			}
		case *ast.Field:
			// A struct field of type http.Client (named or embedded) is the same zero-value
			// client again: whatever value holds the struct starts with no Transport and no
			// CheckRedirect, and where it is later filled in is not something this scan can
			// follow. A field of type *http.Client is judged where its client is built.
			// Function parameters and results are fields too, but a value of type http.Client
			// passed in was built, and judged, elsewhere.
			if n.Type != nil && isClient(n.Type) && structFields[n] {
				at(n, "struct field of type http.Client is a client with no Transport and no CheckRedirect; "+
					"make it a *http.Client and build it as an http.Client literal that states both")
			}
		case *ast.CompositeLit:
			if n.Type == nil || !isClient(n.Type) {
				return true
			}
			// Transport: http.DefaultTransport is reported by the selector case.
			if v, ok := compositeField(n, "Transport"); !ok || isNilIdent(v) {
				at(n, "http.Client with no Transport resolves to http.DefaultTransport")
			}
			if v, ok := compositeField(n, "CheckRedirect"); !ok || isNilIdent(v) {
				at(n, "http.Client with no CheckRedirect follows redirects with the credential")
			}
		case *ast.SelectorExpr:
			for _, what := range []string{"DefaultClient", "DefaultTransport", "ProxyFromEnvironment", "Get", "Head", "Post", "PostForm"} {
				if isHTTPSelector(n, httpNames, what) {
					at(n, "http."+what+" runs on the process default transport or the environment's proxy")
				}
			}
		}
		return true
	})
	return forwards, offences
}

// netHTTPNames is every name net/http is bound to in the file, honouring aliases.
func netHTTPNames(file *ast.File) map[string]bool {
	names := map[string]bool{}
	for _, imp := range file.Imports {
		if imp.Path == nil || imp.Path.Value != `"net/http"` {
			continue
		}
		switch {
		case imp.Name == nil:
			names["http"] = true
		case imp.Name.Name != "_" && imp.Name.Name != ".":
			names[imp.Name.Name] = true
		}
	}
	return names
}

func isHTTPSelector(e ast.Expr, httpNames map[string]bool, sel string) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok || s.Sel.Name != sel {
		return false
	}
	x, ok := s.X.(*ast.Ident)
	return ok && httpNames[x.Name]
}

func isAuthorizationLiteral(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	s, err := strconv.Unquote(lit.Value)
	return err == nil && strings.EqualFold(s, "Authorization")
}

func compositeField(lit *ast.CompositeLit, name string) (ast.Expr, bool) {
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if key, ok := kv.Key.(*ast.Ident); ok && key.Name == name {
			return kv.Value, true
		}
	}
	return nil, false
}

func isNilIdent(e ast.Expr) bool {
	ident, ok := e.(*ast.Ident)
	return ok && ident.Name == "nil"
}

// The negative controls: each planted package must be classified exactly as stated, or the
// scanner has been broken into always-passing (or always-failing) and its verdict on the
// tree means nothing. They run through the same walk and the same verdict the tree does.
func TestBearerTransportGuardNegativeControls(t *testing.T) {
	const header = "// Copyright The DeviceChain Authors\n// SPDX-License-Identifier: Apache-2.0\n\n"
	const refuse = `CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }`
	for _, c := range []struct {
		name     string
		src      string
		failures int
	}{
		{"no transport, no policy", `import "net/http"
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }
var c = &http.Client{CheckRedirect: nil}`, 2},
		{"default transport", `import "net/http"
func f(r *http.Request) { r.Header.Set("authorization", "Bearer x") }
var c = &http.Client{Transport: http.DefaultTransport, ` + refuse + `}`, 1},
		{"environment proxy", `import "net/http"
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }
var c = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}, ` + refuse + `}`, 1},
		{"aliased import, header map, no policy", `import nh "net/http"
var h = map[string]string{"Authorization": "Bearer x"}
var c = &nh.Client{Transport: rt}`, 1},
		{"default client", `import "net/http"
func f(r *http.Request) { r.SetBasicAuth("u", "p"); _, _ = http.DefaultClient.Do(r) }`, 1},
		{"package-level post", `import "net/http"
var h = http.Header{"Authorization": {"Bearer x"}}
func f() { _, _ = http.Post("u", "", nil) }`, 1},
		{"new(http.Client)", `import "net/http"
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x"); c := new(http.Client); _, _ = c.Do(r) }`, 1},
		{"new(http.Client), aliased import", `import nh "net/http"
func f(r *nh.Request) { r.Header.Set("Authorization", "Bearer x"); c := new(nh.Client); _, _ = c.Do(r) }`, 1},
		{"var of type http.Client", `import "net/http"
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x"); var c http.Client; _, _ = c.Do(r) }`, 1},
		{"package-level var of type http.Client", `import "net/http"
var c http.Client
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x"); _, _ = c.Do(r) }`, 1},
		{"var of type http.Client assigned a stated client", `import "net/http"
var c http.Client = http.Client{Transport: shared, ` + refuse + `}
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x"); _, _ = c.Do(r) }`, 0},
		{"struct field of type http.Client", `import "net/http"
type sender struct{ c http.Client }
func (s *sender) f(r *http.Request) { r.Header.Set("Authorization", "Bearer x"); _, _ = s.c.Do(r) }`, 1},
		{"embedded http.Client, aliased import", `import nh "net/http"
type sender struct {
	nh.Client
	name string
}
func (s *sender) f(r *nh.Request) { r.Header.Set("Authorization", "Bearer x"); _, _ = s.Do(r) }`, 1},
		{"struct field of an alias of http.Client", `import "net/http"
type Client = http.Client
type sender struct{ c Client }
func (s *sender) f(r *http.Request) { r.Header.Set("Authorization", "Bearer x"); _, _ = s.c.Do(r) }`, 1},
		{"struct field of an alias of an alias of http.Client", `import nh "net/http"
type Client = nh.Client
type Inner = Client
type sender struct{ c Inner }
func (s *sender) f(r *nh.Request) { r.Header.Set("Authorization", "Bearer x"); _, _ = s.c.Do(r) }`, 1},
		{"struct field of a defined type of http.Client, alias of another type", `import "net/http"
type Defined http.Client
type Other = http.Transport
type sender struct {
	d Defined
	o Other
}
func (s *sender) f(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }`, 0},
		{"struct field of type *http.Client, http.Client parameter", `import "net/http"
type sender struct{ c *http.Client }
func use(c http.Client) http.Client { return c }
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }`, 0},
		{"struct field of type http.Client, no credential", `import "net/http"
type sender struct{ c http.Client }`, 0},
		{"var of pointer type, new of another type", `import "net/http"
var c *http.Client
var t = new(http.Transport)
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }`, 0},
		{"new(http.Client), no credential", `import "net/http"
func f(r *http.Request) { c := new(http.Client); _, _ = c.Do(r) }`, 0},
		{"the fix", `import "net/http"
func f(r *http.Request) { r.Header.Add("Authorization", "Bearer x") }
var c = &http.Client{Transport: shared, ` + refuse + `}`, 0},
		{"no credential, default client", `import "net/http"
func f(r *http.Request) { r.Header.Set("Content-Type", "x"); _, _ = http.DefaultClient.Do(r) }`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "planted")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "planted.go"), []byte(header+"package planted\n\n"+c.src+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			pkgs, err := scanBearerTree(root)
			if err != nil {
				t.Fatal(err)
			}
			failures := bearerTransportViolations(pkgs, nil, t.Logf)
			if len(failures) != c.failures {
				t.Fatalf("got %d failure(s), want %d: %v", len(failures), c.failures, failures)
			}
			for _, f := range failures {
				if !strings.HasPrefix(f, "planted/planted.go:") {
					t.Fatalf("failure does not name the planted file and line: %q", f)
				}
			}
		})
	}

	// The package is the unit: a header set in one file makes a client in another file of
	// the same package answerable, and a sibling package with no header is not.
	t.Run("header and client in different files", func(t *testing.T) {
		root := t.TempDir()
		for path, src := range map[string]string{
			"p/header.go": `import "net/http"
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }`,
			"p/client.go": `import "net/http"
var c = &http.Client{}`,
			"q/client.go": `import "net/http"
var c = &http.Client{}`,
		} {
			full := filepath.Join(root, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			pkg := filepath.Base(filepath.Dir(full))
			if err := os.WriteFile(full, []byte(header+"package "+pkg+"\n\n"+src+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		pkgs, err := scanBearerTree(root)
		if err != nil {
			t.Fatal(err)
		}
		failures := bearerTransportViolations(pkgs, nil, t.Logf)
		if len(failures) != 2 || !strings.HasPrefix(failures[0], "p/client.go:") || !strings.HasPrefix(failures[1], "p/client.go:") {
			t.Fatalf("want both failures on p/client.go and none on q: %v", failures)
		}
	})

	// An alias is package-wide: declared in one file, the field that uses it in another,
	// the header in a third. A sibling package that has its own, different, `Client` is not
	// flagged.
	t.Run("alias declared in another file of the package", func(t *testing.T) {
		root := t.TempDir()
		for path, src := range map[string]string{
			"p/alias.go": `import "net/http"
type Client = http.Client`,
			"p/field.go": `type sender struct{ c Client }`,
			"p/header.go": `import "net/http"
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }`,
			"q/own.go": `import "net/http"
type Client struct{ n int }
type sender struct{ c Client }
func f(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }`,
		} {
			full := filepath.Join(root, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			pkg := filepath.Base(filepath.Dir(full))
			if err := os.WriteFile(full, []byte(header+"package "+pkg+"\n\n"+src+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		pkgs, err := scanBearerTree(root)
		if err != nil {
			t.Fatal(err)
		}
		failures := bearerTransportViolations(pkgs, nil, t.Logf)
		if len(failures) != 1 || !strings.HasPrefix(failures[0], "p/field.go:") {
			t.Fatalf("want exactly the field in p/field.go flagged: %v", failures)
		}
	})

	// An exemption that matches nothing fails unless it is pending; one that matches
	// silences its package.
	t.Run("exemptions", func(t *testing.T) {
		pkgs := map[string]*bearerPackage{"a": {forwards: true, offences: []string{"a/x.go:1: planted"}}}
		if f := bearerTransportViolations(pkgs, map[string]bearerExemption{"a": {reason: "r"}}, t.Logf); len(f) != 0 {
			t.Fatalf("a matching exemption still failed: %v", f)
		}
		if f := bearerTransportViolations(pkgs, map[string]bearerExemption{"a": {reason: "r"}, "gone": {reason: "r"}}, t.Logf); len(f) != 1 || !strings.Contains(f[0], "gone") {
			t.Fatalf("a stale exemption did not fail: %v", f)
		}
		if f := bearerTransportViolations(pkgs, map[string]bearerExemption{"a": {reason: "r"}, "gone": {reason: "r", pending: true}}, t.Logf); len(f) != 0 {
			t.Fatalf("a stale PENDING exemption failed: %v", f)
		}
	})

	// The scan skips the workstation trees by their path under the root, and nothing else.
	t.Run("skips", func(t *testing.T) {
		root := t.TempDir()
		for _, path := range []string{"cli/x/x.go", "services/cli/x.go"} {
			full := filepath.Join(root, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			src := header + "package x\n\nimport \"net/http\"\n\nfunc f(r *http.Request) { r.Header.Set(\"Authorization\", \"x\"); _, _ = http.DefaultClient.Do(r) }\n"
			if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		pkgs, err := scanBearerTree(root)
		if err != nil {
			t.Fatal(err)
		}
		failures := bearerTransportViolations(pkgs, nil, t.Logf)
		if len(failures) != 1 || !strings.HasPrefix(failures[0], "services/cli/x.go:") {
			t.Fatalf("want only services/cli flagged: %v", failures)
		}
	})
}
