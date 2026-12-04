// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const mintModule = "github.com/devicechain-io/dc-microservice/"

// The scanner attributes the shared dead-letter constructor to each area that wires it.
const deadletterMintKind = "area"

type serviceMintSite struct {
	File, Func, Caller string
	Authorities        []string
	Unresolved         string
	Kind               string // direct, forwarder, area, or directory
	Ledgered           bool   // implementation mint, attributed at its callers
	AreaBound          bool   // uses the area-bound endpoint in the scanned tree
}

type mintForwarder struct {
	subjectArg  int
	Authorities []string
}

// Lifecycle constructors carry the calling subject in Peers.
var serviceMintForwarders = map[string]mintForwarder{
	"governance.NewTenantLifecycleGateFor":  {-1, []string{"tenant:read"}},
	"governance.NewTenantLifecycleGatesFor": {-1, []string{"tenant:read"}},
}

var noServiceToken = map[string]string{
	"mcp": "Forwards the user's token; must never hold a service credential.",
}

type mintSourceFile struct {
	path, pkg string
	syntax    *ast.File
}

type mintSourceTypes struct {
	fset     *token.FileSet
	files    map[string][]*ast.File
	imported map[string]*types.Package
	checked  map[string]*types.Info
}

func readMintSources(root string, fset *token.FileSet) ([]mintSourceFile, *mintSourceTypes, error) {
	backend := filepath.Join(root, "backend")
	source := &mintSourceTypes{
		fset: fset, files: map[string][]*ast.File{}, imported: map[string]*types.Package{},
		checked: map[string]*types.Info{},
	}
	var files []mintSourceFile
	paths := map[string]string{backend: "devicechain.local/backend"}
	err := filepath.WalkDir(backend, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "vendor" || strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			module, err := os.ReadFile(filepath.Join(path, "go.mod"))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			for line := range strings.SplitSeq(string(module), "\n") {
				if name, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
					paths[path] = strings.Trim(name, `"`)
					return nil
				}
			}
			if path == filepath.Join(backend, "core") {
				paths[path] = strings.TrimSuffix(mintModule, "/") // minimal scanner fixtures
			} else if path != backend {
				paths[path] = paths[filepath.Dir(path)] + "/" + d.Name()
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		syntax, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		pkg := paths[filepath.Dir(path)]
		files = append(files, mintSourceFile{path, pkg, syntax})
		source.files[pkg] = append(source.files[pkg], syntax)
		return nil
	})
	return files, source, err
}

// The skew check scans source archives without a module cache. Resolve local
// package declarations from each tree and let go/types recover from unavailable
// third-party declarations. Peers and all of its mint methods are local.
func (source *mintSourceTypes) Import(path string) (*types.Package, error) {
	if pkg := source.imported[path]; pkg != nil {
		return pkg, nil
	}
	files := source.files[path]
	name := filepath.Base(path)
	if len(files) > 0 {
		name = files[0].Name.Name
	}
	pkg := types.NewPackage(path, name)
	source.imported[path] = pkg
	if len(files) == 0 {
		pkg.MarkComplete()
	} else {
		config := types.Config{Importer: source, IgnoreFuncBodies: true, Error: func(error) {}}
		_ = types.NewChecker(&config, source.fset, pkg, nil).Files(files)
	}
	return pkg, nil
}

func (source *mintSourceTypes) info(path string) *types.Info {
	if info := source.checked[path]; info != nil {
		return info
	}
	files := source.files[path]
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	config := types.Config{Importer: source, Error: func(error) {}}
	pkg := types.NewPackage(path, files[0].Name.Name)
	_ = types.NewChecker(&config, source.fset, pkg, info).Files(files)
	source.checked[path] = info
	return info
}

func mintPeers(t types.Type) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	if pointer, ok := t.(*types.Pointer); ok {
		t = types.Unalias(pointer.Elem())
	}
	named, ok := t.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == mintModule+"svcclient" && named.Obj().Name() == "Peers"
}

func (source *mintSourceTypes) peerMethod(path string, expr ast.Expr) (string, int) {
	sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
	if !ok || path == mintModule+"svcclient" {
		return "", 0
	}
	switch sel.Sel.Name {
	case "Client", "Seam", "UserManagement":
	default:
		return "", 0
	}
	selection := source.info(path).Selections[sel]
	if selection == nil {
		return "", 0
	}
	method, ok := selection.Obj().(*types.Func)
	if !ok {
		return "", 0
	}
	if recv := method.Signature().Recv(); recv == nil || !mintPeers(recv.Type()) {
		return "", 0
	}
	if selection.Kind() == types.MethodExpr {
		return sel.Sel.Name, 1
	}
	return sel.Sel.Name, 0
}

func mintAuthorityVocabulary(fset *token.FileSet, root string) (map[string]string, error) {
	vocabulary, err := parser.ParseFile(fset, filepath.Join(root, "backend/core/auth/authority.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	authorities := map[string]string{}
	for _, decl := range vocabulary.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			v := spec.(*ast.ValueSpec)
			typ, ok := v.Type.(*ast.Ident)
			if !ok || typ.Name != "Authority" {
				continue
			}
			for i, name := range v.Names {
				if i < len(v.Values) {
					if value, ok := mintLiteral(v.Values[i]); ok {
						authorities[name.Name] = value
					}
				}
			}
		}
	}
	if len(authorities) == 0 {
		return nil, fmt.Errorf("no Authority constants found")
	}
	return authorities, nil
}

// serviceMintSitesUnder parses production backend source. Import paths, rather than
// local package aliases, identify mints. The judgement is separate from discovery.
func serviceMintSitesUnder(root string, forwarders map[string]mintForwarder) ([]serviceMintSite, error) {
	fset := token.NewFileSet()
	authorities, err := mintAuthorityVocabulary(fset, root)
	if err != nil {
		return nil, err
	}
	areaBound, err := areaBoundCallersUnder(fset, root)
	if err != nil {
		return nil, err
	}
	var sites []serviceMintSite
	areas := map[string]serviceMintSite{}
	deadletterAliases, deadletterCalls := 0, 0
	deadletterValid := true
	files, source, err := readMintSources(root, fset)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		path, f := file.path, file.syntax
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil, err
		}
		rel = filepath.ToSlash(rel)
		deadletter := strings.HasPrefix(rel, "backend/core/deadletter/")
		// An area-bound service names itself with the exact literal of its directory, never with
		// .FunctionalArea: its token subject is fixed at compile time, so no configuration can
		// spell it another way. Every other service keeps the .FunctionalArea rule.
		boundArea := ""
		if parts := strings.Split(rel, "/"); len(parts) > 3 && parts[1] == "services" && areaBound[parts[2]] {
			boundArea = parts[2]
		}
		boundSubject := func(expr ast.Expr) (string, bool) {
			if value, ok := mintLiteral(expr); ok && value == boundArea {
				return value, true
			}
			got := "nothing"
			if expr != nil {
				got = types.ExprString(expr)
			}
			return fmt.Sprintf("area-bound subject must be the literal %q (got %s)", boundArea, got), false
		}
		peersSubject := func(call *ast.CallExpr) (string, bool) {
			if boundArea != "" {
				var arg ast.Expr
				if len(call.Args) == 2 {
					arg = call.Args[1]
				}
				return boundSubject(arg)
			}
			if len(call.Args) == 2 {
				if area, ok := call.Args[1].(*ast.SelectorExpr); ok && area.Sel.Name == "FunctionalArea" {
					return "", true
				}
			}
			return "NewPeers subject must end in .FunctionalArea", false
		}
		imports := map[string]string{}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !strings.HasPrefix(p, mintModule) {
				continue
			}
			pkg := strings.TrimPrefix(p, mintModule)
			name := filepath.Base(p)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			imports[name] = pkg
			if name == "." && (pkg == "svcclient" || pkg == "governance") {
				sites = append(sites, serviceMintSite{File: rel, Func: packageLevelSite, Unresolved: "dot-import of " + pkg})
			}
		}
		qualified := func(expr ast.Expr) string {
			if sel, ok := expr.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && imports[id.Name] != "" {
					return imports[id.Name] + "." + sel.Sel.Name
				}
			}
			if id, ok := expr.(*ast.Ident); ok && strings.HasPrefix(rel, "backend/core/governance/") {
				return "governance." + id.Name
			}
			return ""
		}
		for _, decl := range f.Decls {
			fn := packageLevelSite
			if fun, ok := decl.(*ast.FuncDecl); ok {
				fn = funcSiteName(fun)
			}
			// Match AST identity: a constructor used as an argument or assigned to
			// a variable must not disappear merely because another call contains it.
			callFunctions := map[ast.Node]bool{}
			nonReferences := map[ast.Node]bool{}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.CallExpr:
					callFunctions[ast.Unparen(node.Fun)] = true
				case *ast.FuncDecl:
					nonReferences[node.Name] = true
				case *ast.SelectorExpr:
					nonReferences[node.Sel] = true
				case *ast.ValueSpec:
					for _, name := range node.Names {
						nonReferences[name] = true
					}
				case *ast.Field:
					for _, name := range node.Names {
						nonReferences[name] = true
					}
				case *ast.TypeSpec:
					nonReferences[node.Name] = true
				}
				return true
			})
			var sanctionedAlias ast.Expr
			if gen, ok := decl.(*ast.GenDecl); ok && deadletter && gen.Tok == token.VAR {
				for _, spec := range gen.Specs {
					v := spec.(*ast.ValueSpec)
					for _, name := range v.Names {
						if name.Name != "tenantLifecycleGate" {
							continue
						}
						deadletterAliases++
						if len(v.Names) == 1 && len(v.Values) == 1 && qualified(v.Values[0]) == "governance.NewTenantLifecycleGateFor" {
							sanctionedAlias = v.Values[0]
						} else {
							deadletterValid = false
							sites = append(sites, serviceMintSite{File: rel, Func: fn, Unresolved: "tenantLifecycleGate must be initialized to governance.NewTenantLifecycleGateFor"})
						}
					}
				}
			}
			// Only these exact implementations may forward a dynamic subject. The
			// dead-letter alias is attributed through each service's producer below.
			ledgered := false
			if strings.HasPrefix(rel, "backend/core/governance/") {
				_, ledgered = forwarders["governance."+fn]
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if expr, ok := n.(ast.Expr); ok && ast.Unparen(expr) == expr && !nonReferences[n] && !callFunctions[n] && expr != sanctionedAlias {
					q := qualified(expr)
					_, forwarded := forwarders[q]
					method, _ := source.peerMethod(file.pkg, expr)
					if q == "svcclient.New" || q == "svcclient.NewPeers" || forwarded || method != "" {
						if method != "" {
							q = "svcclient.Peers." + method
						}
						sites = append(sites, serviceMintSite{File: rel, Func: fn, Unresolved: "constructor reference is not a direct call: " + q})
					}
				}
				if sel, ok := n.(*ast.SelectorExpr); ok {
					q := qualified(sel)
					if q == "service.NatsSpec" || q == "deadletter.NewProducer" {
						parts := strings.Split(rel, "/")
						if len(parts) > 3 && parts[1] == "services" {
							area := parts[2]
							areas[area] = serviceMintSite{File: rel, Func: fn, Caller: area, Authorities: []string{"tenant:read"}, Kind: deadletterMintKind}
						}
					}
				}
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if id, ok := call.Fun.(*ast.Ident); ok && deadletter && id.Name == "tenantLifecycleGate" {
					deadletterCalls++
					if len(call.Args) == 2 {
						if !mintPeers(source.info(file.pkg).TypeOf(call.Args[0])) {
							deadletterValid = false
							sites = append(sites, serviceMintSite{File: rel, Func: fn, Unresolved: "tenantLifecycleGate missing FunctionalArea subject"})
						}
					} else if len(call.Args) <= 2 {
						deadletterValid = false
						sites = append(sites, serviceMintSite{File: rel, Func: fn, Unresolved: "tenantLifecycleGate missing FunctionalArea subject"})
					} else if subject, ok := call.Args[2].(*ast.SelectorExpr); !ok || subject.Sel.Name != "FunctionalArea" {
						deadletterValid = false
						sites = append(sites, serviceMintSite{File: rel, Func: fn, Unresolved: "tenantLifecycleGate subject must end in .FunctionalArea"})
					}
				}
				q := qualified(ast.Unparen(call.Fun))
				if q == "svcclient.NewPeers" {
					if problem, valid := peersSubject(call); !valid {
						sites = append(sites, serviceMintSite{File: rel, Func: fn, Unresolved: problem})
					}
				}
				forward, forwarded := forwarders[q]
				method, receiverArgs := source.peerMethod(file.pkg, call.Fun)
				if q != "svcclient.New" && !forwarded && method == "" {
					return true
				}
				site := serviceMintSite{File: rel, Func: fn, Kind: "direct"}
				subject := 2
				if forwarded {
					subject = forward.subjectArg
					site.Kind = "forwarder"
					site.Authorities = append([]string(nil), forward.Authorities...)
				}
				if method != "" || (forwarded && subject == -1) {
					parts := strings.Split(rel, "/")
					valid := method != ""
					if forwarded && len(call.Args) > 0 {
						valid = mintPeers(source.info(file.pkg).TypeOf(call.Args[0]))
					}
					if len(parts) > 3 && parts[1] == "services" && valid {
						site.Caller = parts[2]
					} else {
						site.Unresolved = "non-literal subject"
					}
				} else if boundArea != "" {
					var arg ast.Expr
					if subject < len(call.Args) {
						arg = call.Args[subject]
					}
					if caller, ok := boundSubject(arg); ok {
						site.Caller = caller
					} else {
						site.Unresolved = caller
					}
				} else if subject >= len(call.Args) {
					site.Unresolved = "missing subject"
				} else if caller, ok := mintLiteral(call.Args[subject]); ok {
					site.Caller = caller
				} else {
					site.Unresolved = "non-literal subject"
				}
				if method != "" {
					start := receiverArgs
					if method == "Seam" {
						start++
					}
					if start > len(call.Args) {
						site.Unresolved += " missing mint arguments"
						start = len(call.Args)
					}
					for _, arg := range call.Args[start:] {
						value, ok := authorities[strings.TrimPrefix(qualified(arg), "auth.")]
						if !ok {
							site.Unresolved += " unreadable authorities"
						} else {
							site.Authorities = append(site.Authorities, value)
						}
					}
				} else if !forwarded {
					if len(call.Args) <= 3 {
						site.Unresolved += " unreadable authorities"
					} else {
						values, ok := mintAuthorities(call.Args[3], qualified, authorities)
						if !ok {
							site.Unresolved += " unreadable authorities"
						} else {
							site.Authorities = values
						}
					}
				}
				if ledgered && site.Caller == "" && site.Unresolved == "non-literal subject" {
					// Verify the implementation still mints exactly its ledger grant.
					want := forwarders["governance."+fn].Authorities
					if strings.Join(site.Authorities, ",") == strings.Join(want, ",") {
						if !forwarded || method != "" {
							site.Ledgered = true
							sites = append(sites, site)
						}
						return true
					}
				}
				sites = append(sites, site)
				return true
			})
		}
	}
	if deadletterAliases != 1 || deadletterCalls == 0 {
		deadletterValid = false
		sites = append(sites, serviceMintSite{File: "backend/core/deadletter", Func: packageLevelSite, Unresolved: "tenantLifecycleGate requires exactly one constructor alias and at least one FunctionalArea call"})
	}
	areaNames := make([]string, 0, len(areas))
	for area := range areas {
		areaNames = append(areaNames, area)
	}
	sort.Strings(areaNames)
	for _, area := range areaNames {
		if deadletterValid {
			sites = append(sites, areas[area])
		}
	}
	dirs, err := os.ReadDir(filepath.Join(root, "backend/services"))
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		if dir.IsDir() && noServiceToken[dir.Name()] == "" {
			sites = append(sites, serviceMintSite{File: "backend/services/" + dir.Name(), Caller: dir.Name(), Kind: "directory"})
		}
	}
	for i := range sites {
		sites[i].AreaBound = areaBound[sites[i].Caller]
	}
	return sites, nil
}

type mintPair struct {
	Caller string `json:"caller"`
	Grant  string `json:"grant"`
}

type mintSiteRecord struct {
	mintPair
	File string `json:"file"`
	Func string `json:"func"`
	Kind string `json:"kind"`
}

// Keep each site's provenance, including whether a pair is also used outside dead-letter handling.
func mintSiteRecords(sites []serviceMintSite) []mintSiteRecord {
	records := make([]mintSiteRecord, 0, len(sites))
	for _, site := range sites {
		if site.Ledgered || site.Unresolved != "" || site.Kind == "directory" || site.AreaBound {
			continue
		}
		grant := strings.Join(slices.Sorted(slices.Values(site.Authorities)), ",")
		records = append(records, mintSiteRecord{
			mintPair: mintPair{Caller: site.Caller, Grant: grant},
			File:     site.File,
			Func:     site.Func,
			Kind:     site.Kind,
		})
	}
	return records
}

// areaBoundCallersUnder reads auth's closed area-bound list from source, as the Authority vocabulary
// is read, because core/test cannot import auth (auth's own tests import core/test). The repository
// test holds the parse to auth.AreaBoundCallerNames. A missing, renamed or unreadable list is an
// error rather than an empty set, which would turn the literal rule off without a word.
func areaBoundCallersUnder(fset *token.FileSet, root string) (map[string]bool, error) {
	f, err := parser.ParseFile(fset, filepath.Join(root, "backend/core/auth/area_service_token.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	for _, decl := range f.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			v := spec.(*ast.ValueSpec)
			if len(v.Names) != 1 || v.Names[0].Name != "areaBoundCallers" {
				continue
			}
			if len(v.Values) != 1 {
				return nil, fmt.Errorf("areaBoundCallers is not initialized by a single map literal")
			}
			lit, ok := v.Values[0].(*ast.CompositeLit)
			if !ok {
				return nil, fmt.Errorf("areaBoundCallers is not initialized by a map literal")
			}
			if _, ok := lit.Type.(*ast.MapType); !ok {
				return nil, fmt.Errorf("areaBoundCallers is not initialized by a map literal")
			}
			names := map[string]bool{}
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					return nil, fmt.Errorf("areaBoundCallers has an entry that is not key: value")
				}
				name, ok := mintLiteral(kv.Key)
				if !ok {
					return nil, fmt.Errorf("areaBoundCallers has a key that is not a string literal: %s", types.ExprString(kv.Key))
				}
				names[name] = true
			}
			if len(names) == 0 {
				return nil, fmt.Errorf("areaBoundCallers is empty")
			}
			return names, nil
		}
	}
	return nil, fmt.Errorf("no areaBoundCallers list found")
}

func mintLiteral(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

func mintAuthorities(expr ast.Expr, qualified func(ast.Expr) string, vocabulary map[string]string) ([]string, bool) {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	array, ok := lit.Type.(*ast.ArrayType)
	if !ok || array.Len != nil {
		return nil, false
	}
	typ, ok := array.Elt.(*ast.Ident)
	if !ok || typ.Name != "string" {
		return nil, false
	}
	var values []string
	for _, elt := range lit.Elts {
		if call, ok := elt.(*ast.CallExpr); ok {
			id, ok := call.Fun.(*ast.Ident)
			if !ok || id.Name != "string" || len(call.Args) != 1 {
				return nil, false
			}
			elt = call.Args[0]
		}
		q := qualified(elt)
		if !strings.HasPrefix(q, "auth.") {
			return nil, false
		}
		value, ok := vocabulary[strings.TrimPrefix(q, "auth.")]
		if !ok {
			return nil, false
		}
		values = append(values, value)
	}
	return values, true
}

// checkMintSites requires each request to fit the caller's ceiling. Unused
// grants can be staged before a release starts requesting them.
func checkMintSites(sites []serviceMintSite, ceiling map[string][]string) (problems []string) {
	for _, site := range sites {
		if site.Ledgered {
			continue
		}
		where := site.File + ":" + site.Func
		if site.Unresolved != "" {
			problems = append(problems, where+": "+site.Unresolved)
			continue
		}
		allowed, ok := ceiling[site.Caller]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: caller %s absent from ceiling", where, site.Caller))
		}
		if site.Kind == "directory" {
			continue
		}
		for _, a := range site.Authorities {
			if !slices.Contains(allowed, a) {
				problems = append(problems, fmt.Sprintf("%s: caller %s requests %s outside ceiling", where, site.Caller, a))
			}
		}
	}
	sort.Strings(problems)
	return problems
}
