// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type areaSource struct {
	name, path string
}

var areaName = regexp.MustCompile("^[a-z][a-z0-9-]*$")

// Read only the data declarations of the migrationdiff inventory. Its main,
// listing and helper code are never compiled. The probe imports the real area's
// Migrations slice, including pre-registry slices with arbitrary constructor order.
func inventory(path string, registered bool) ([]areaSource, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	imports := map[string]string{}
	for _, spec := range f.Imports {
		if spec.Name != nil {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, err
			}
			imports[spec.Name.Name] = importPath
		}
	}
	var areas []areaSource
	seen := map[string]bool{}
	lists := map[string]bool{"areas": false, "fleetAreas": false}
	for _, decl := range f.Decls {
		decl, ok := decl.(*ast.GenDecl)
		if !ok || decl.Tok != token.VAR {
			continue
		}
		for _, spec := range decl.Specs {
			spec := spec.(*ast.ValueSpec)
			for i, name := range spec.Names {
				if _, ok := lists[name.Name]; !ok {
					continue
				}
				if lists[name.Name] || i >= len(spec.Values) {
					return nil, fmt.Errorf("expected one literal for %s", name.Name)
				}
				lists[name.Name] = true
				list, ok := spec.Values[i].(*ast.CompositeLit)
				if !ok {
					return nil, fmt.Errorf("expected a literal %s inventory", name.Name)
				}
				for _, item := range list.Elts {
					a, err := inventoryEntry(item, imports, registered)
					if err != nil {
						return nil, err
					}
					if seen[a.name] {
						return nil, fmt.Errorf("duplicate area %s", a.name)
					}
					seen[a.name] = true
					areas = append(areas, a)
				}
			}
		}
	}
	if len(areas) == 0 || !lists["areas"] || !lists["fleetAreas"] {
		return nil, errors.New("missing or empty migration area inventory")
	}
	return areas, nil
}

func inventoryEntry(expr ast.Expr, imports map[string]string, registered bool) (areaSource, error) {
	entry, ok := expr.(*ast.CompositeLit)
	if !ok {
		return areaSource{}, errors.New("expected a literal migration area")
	}
	var name, pkg, chain string
	for _, field := range entry.Elts {
		kv, ok := field.(*ast.KeyValueExpr)
		if !ok {
			return areaSource{}, errors.New("expected keyed migration area fields")
		}
		switch field, _ := kv.Key.(*ast.Ident); {
		case field == nil:
			return areaSource{}, errors.New("expected migration area field name")
		case field.Name == "name":
			if value, ok := kv.Value.(*ast.BasicLit); ok && value.Kind == token.STRING {
				name, _ = strconv.Unquote(value.Value)
			}
		case field.Name == "migrations":
			pkg = qualifier(kv.Value, "Migrations")
		case field.Name == "chain":
			chain = qualifier(kv.Value, "MigrationChain")
		}
	}
	if !areaName.MatchString(name) || imports[pkg] == "" || (registered && chain != pkg) {
		return areaSource{}, fmt.Errorf("area %q must name an imported package's Migrations and, after cutover, its MigrationChain", name)
	}
	return areaSource{name: name, path: imports[pkg]}, nil
}

func qualifier(expr ast.Expr, name string) string {
	if s, ok := expr.(*ast.SelectorExpr); ok && s.Sel.Name == name {
		if id, ok := s.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

type goPackage struct {
	Dir, Name, ImportPath string
}

func readWorkspace(tree string, registered bool) (map[string]areaIDs, error) {
	dir := filepath.Join(tree, toolDir)
	areas, err := inventory(filepath.Join(dir, "registry.go"), registered)
	if err != nil {
		return nil, err
	}
	if err := checkSources(tree, dir, areas, registered); err != nil {
		return nil, err
	}
	probe := filepath.Join(filepath.Dir(tree), "listing.go")
	if err := os.WriteFile(probe, probeSource(areas, registered), 0600); err != nil {
		return nil, err
	}
	out, err := command(dir, "go", "run", "-buildvcs=false", probe)
	if err != nil {
		return nil, err
	}
	return parseListing(out, areas, registered)
}

func probeSource(areas []areaSource, registered bool) []byte {
	var src bytes.Buffer
	src.WriteString("package main\nimport \"fmt\"\n")
	aliases := map[string]string{}
	for _, a := range areas {
		if _, seen := aliases[a.path]; !seen {
			alias := fmt.Sprintf("area%d", len(aliases))
			aliases[a.path] = alias
			fmt.Fprintf(&src, "import %s %q\n", alias, a.path)
		}
	}
	src.WriteString("func main() {\n")
	for _, a := range areas {
		pkg := aliases[a.path]
		fmt.Fprintf(&src, "for _, m := range %s.Migrations { fmt.Printf(\"chain\\t%%s\\t%%s\\n\", %q, m.ID) }\n", pkg, a.name)
		if registered {
			fmt.Fprintf(&src, "{ if %s.MigrationChain.Area() != %q { panic(\"migration area name mismatch\") }\n", pkg, a.name)
			fmt.Fprintf(&src, "assembled, err := %s.MigrationChain.Assemble(); if err != nil { panic(err) }\n", pkg)
			fmt.Fprintf(&src, "if len(assembled) != len(%s.Migrations) { panic(\"Migrations differs from assembly\") }\n", pkg)
			fmt.Fprintf(&src, "for i, m := range assembled { if m != %s.Migrations[i] { panic(\"Migrations differs from assembly\") } }\n", pkg)
			fmt.Fprintf(&src, "legacy := %s.MigrationChain.Legacy()\n", pkg)
			fmt.Fprintf(&src, "if len(legacy) == 0 { fmt.Printf(\"legacy\\t%%s\\t\\n\", %q) }\n", a.name)
			fmt.Fprintf(&src, "for _, m := range legacy { fmt.Printf(\"legacy\\t%%s\\t%%s\\n\", %q, m.ID) } }\n", a.name)
		}
	}
	src.WriteString("}\n")
	return src.Bytes()
}

func parseListing(out string, areas []areaSource, registered bool) (map[string]areaIDs, error) {
	rows := map[string]areaIDs{}
	for _, area := range areas {
		rows[area.name] = areaIDs{}
	}
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) != 3 {
			return nil, fmt.Errorf("malformed listing row %q", line)
		}
		kind, name, id := parts[0], parts[1], parts[2]
		a, ok := rows[name]
		if !ok {
			return nil, fmt.Errorf("unexpected migration area %q in listing", name)
		}
		switch {
		case kind == "chain" && id != "" && id != "SCHEMA_INIT" && !slices.Contains(a.chain, id):
			a.chain = append(a.chain, id)
		case registered && kind == "legacy" && (a.legacy == nil || (id != "" && len(a.legacy) > 0)):
			if id == "" {
				a.legacy = []string{}
			} else {
				a.legacy = append(a.legacy, id)
			}
		default:
			return nil, fmt.Errorf("invalid listing row %q", line)
		}
		rows[name] = a
	}
	for _, source := range areas {
		a := rows[source.name]
		if len(a.chain) == 0 || (registered && a.legacy == nil) ||
			len(a.chain) < len(a.legacy) || !slices.Equal(a.chain[:len(a.legacy)], a.legacy) {
			return nil, fmt.Errorf("area %s has an incomplete or incoherent migration listing", source.name)
		}
		if registered {
			if err := validateTail(a, time.Now().UTC().AddDate(1, 0, 0)); err != nil {
				return nil, fmt.Errorf("area %s: %w", source.name, err)
			}
		}
	}
	return rows, nil
}

func validateTail(a areaIDs, limit time.Time) error {
	highWater := ""
	if len(a.legacy) != 0 {
		highWater = slices.Max(a.legacy)
	}
	for _, id := range a.chain[len(a.legacy):] {
		date, err := time.Parse("20060102150405", id)
		if err != nil || len(id) != 14 || date.Year() == 0 || date.After(limit) || id <= highWater {
			return fmt.Errorf("tail ID %q must be a real UTC timestamp at most one year ahead and sort after %q", id, highWater)
		}
		highWater = id
	}
	return nil
}

func packageLocations(tree, dir string, areas []areaSource) (map[string]string, error) {
	args := []string{"list", "-json"}
	for _, a := range areas {
		args = append(args, a.path)
	}
	out, err := command(dir, "go", args...)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	pkgs := map[string]string{}
	dec := json.NewDecoder(strings.NewReader(out))
	for {
		var pkg goPackage
		err := dec.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(tree, pkg.Dir)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("migration package %s resolves outside the checkout: %s", pkg.ImportPath, pkg.Dir)
		}
		pkgs[filepath.ToSlash(rel)] = pkg.Name
		seen[pkg.ImportPath] = true
	}
	for _, a := range areas {
		if !seen[a.path] {
			return nil, fmt.Errorf("no package location for %s", a.path)
		}
	}
	return pkgs, nil
}
