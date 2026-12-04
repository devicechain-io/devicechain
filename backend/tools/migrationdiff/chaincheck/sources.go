// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const chainName = "MigrationChain"

func checkServiceWiring(tree string, areas []areaSource) error {
	for _, a := range areas {
		entrypoint := filepath.Join(tree, "backend", "services", a.name, "main.go")
		if err := checkWiring(entrypoint, a.path); err != nil {
			// The Fleet schema belongs to a separate instance type. It has
			// no service executable today and is still checked by the probe.
			if os.IsNotExist(err) && a.name == "fleet" && a.path == "github.com/devicechain-io/dc-fleet/schema" {
				continue
			}
			return err
		}
	}
	return nil
}

func checkSources(tree, dir string, areas []areaSource, registered bool) error {
	if err := checkServiceWiring(tree, areas); err != nil {
		return err
	}
	owners, err := packageLocations(tree, dir, areas)
	if err != nil {
		return err
	}
	if !registered {
		return nil
	}
	// -z returns raw Git pathnames, including names Git would otherwise quote.
	paths, err := gitAt(tree)("ls-files", "-z", "--", "*.go")
	if err != nil {
		return err
	}
	for _, path := range strings.Split(strings.TrimSuffix(paths, "\x00"), "\x00") {
		data, err := os.ReadFile(filepath.Join(tree, path))
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(chainName)) {
			if err := checkRegistration(path, data, owners[filepath.ToSlash(filepath.Dir(path))]); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkWiring(path, owner string) error {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	if f.Name.Name != "main" || !unconditional(path, f) {
		return fmt.Errorf("%s: production migration wiring requires an unconditional main package", path)
	}
	var alias string
	for _, spec := range f.Imports {
		if p, _ := strconv.Unquote(spec.Path.Value); p == owner {
			alias = filepath.Base(p)
			if spec.Name != nil {
				alias = spec.Name.Name
			}
		}
	}
	sites, matches := 0, 0
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.KeyValueExpr:
			if key, ok := x.Key.(*ast.Ident); ok && key.Name == "Migrations" {
				sites++
				if alias != "" && qualifier(x.Value, "Migrations") == alias {
					matches++
				}
			}
		case *ast.CallExpr:
			if qualifier(x.Fun, "NewRdbManager") == "rdb" {
				sites++
				if len(x.Args) > 2 && alias != "" && qualifier(x.Args[2], "Migrations") == alias {
					matches++
				}
			}
		}
		return true
	})
	if sites == 0 || sites != matches {
		return fmt.Errorf("%s: production migration wiring must use %s.Migrations", path, owner)
	}
	return nil
}

func checkRegistration(path string, data []byte, owner string) error {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, path, data, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	ownPackage := owner != "" && f.Name.Name == owner
	production := ownPackage && unconditional(path, f)
	allowed := map[*ast.Ident]bool{}
	for _, decl := range f.Decls {
		v, ok := decl.(*ast.GenDecl)
		if !ok || v.Tok != token.VAR {
			continue
		}
		for _, spec := range v.Specs {
			s := spec.(*ast.ValueSpec)
			for _, name := range s.Names {
				if production && name.Name == chainName {
					allowed[name] = true
				}
				if filepath.ToSlash(path) == toolDir+"/registry.go" && (name.Name == "areas" || name.Name == "fleetAreas") {
					allowInventoryReads(s, allowed)
				}
			}
			for _, value := range s.Values {
				if call, ok := value.(*ast.CallExpr); ok && production {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Register" {
						if receiver, ok := sel.X.(*ast.Ident); ok && receiver.Name == chainName {
							allowed[receiver] = true
						}
					}
				}
			}
		}
	}
	var invalid *ast.Ident
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if receiver, ok := sel.X.(*ast.Ident); ok && receiver.Name == chainName {
				if (production && sel.Sel.Name == "MustAssemble") ||
					(ownPackage && strings.HasSuffix(path, "_test.go") && sel.Sel.Name == "CheckFrozen") {
					allowed[receiver] = true
				}
			}
		}
		if id, ok := n.(*ast.Ident); invalid == nil && ok && id.Name == chainName && !allowed[id] {
			invalid = id
		}
		return invalid == nil
	})
	if invalid != nil {
		return fmt.Errorf("%s: use MigrationChain.Register only in a package-level variable initializer in an unconditional production file of the owning package", fs.Position(invalid.Pos()))
	}
	return nil
}

func allowInventoryReads(s *ast.ValueSpec, allowed map[*ast.Ident]bool) {
	for _, value := range s.Values {
		list, ok := value.(*ast.CompositeLit)
		if !ok {
			continue
		}
		for _, expr := range list.Elts {
			entry, ok := expr.(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, expr := range entry.Elts {
				if field, ok := expr.(*ast.KeyValueExpr); ok {
					if key, ok := field.Key.(*ast.Ident); ok && key.Name == "chain" && qualifier(field.Value, chainName) != "" {
						allowed[field.Value.(*ast.SelectorExpr).Sel] = true
					}
				}
			}
		}
	}
}

// Go applies these filename constraints even when the file has no build directive.
var platformSuffixes = strings.Fields("aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos " +
	"386 amd64 amd64p32 arm armbe arm64 arm64be loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm")

func unconditional(path string, f *ast.File) bool {
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, ".go")
	sep := strings.LastIndexByte(stem, '_')
	if strings.HasPrefix(base, "_") || strings.HasPrefix(base, ".") ||
		strings.HasSuffix(base, "_test.go") || (sep >= 0 && slices.Contains(platformSuffixes, stem[sep+1:])) {
		return false
	}
	for _, spec := range f.Imports {
		if path, _ := strconv.Unquote(spec.Path.Value); path == "C" {
			return false
		}
	}
	for _, group := range f.Comments {
		if group.Pos() > f.Package {
			break
		}
		for _, comment := range group.List {
			if constraint.IsGoBuild(comment.Text) || constraint.IsPlusBuild(comment.Text) {
				return false
			}
		}
	}
	return true
}
