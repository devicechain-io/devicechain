// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Block is one parsed `Pattern:` paragraph from a package doc comment.
type Block struct {
	Need     string
	Use      []string
	Replaces string
	Example  string
	NotFor   string
	Tags     string
	Dir      string // repo-relative, slash-separated
	Pkg      string // package name
}

// Package is what the scan learned about one directory of Go source.
type Package struct {
	Dir         string
	Name        string
	Blocks      []Block
	Exempt      []string // reasons given by `Pattern-exempt:` paragraphs
	ExportsFunc bool     // an exported top-level function in a hand-written, non-test file
	Decls       map[string]bool
	Problems    []string
}

// scanRoots are the trees the catalog is built from. Only backend/core is held to the
// coverage rule (see coveredRoot), but a block anywhere under backend/ is collected.
const scanRoot = "backend"

var skipDirs = map[string]bool{"node_modules": true, "testdata": true, ".git": true, "vendor": true, "_legacy": true}

// Scan walks root/backend and returns one Package per directory that holds non-test Go source.
func Scan(root string) ([]*Package, error) {
	var out []*Package
	base := filepath.Join(root, scanRoot)
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if skipDirs[d.Name()] {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(root, path)
		pkg, err := scanDir(path, filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		if pkg != nil {
			out = append(out, pkg)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out, err
}

func scanDir(path, rel string) (*Package, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		files = append(files, filepath.Join(path, n))
	}
	if len(files) == 0 {
		return nil, nil
	}
	fset := token.NewFileSet()
	pkg := &Package{Dir: rel, Decls: map[string]bool{}}
	var docs []string
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		af, err := parser.ParseFile(fset, f, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if pkg.Name == "" {
			pkg.Name = af.Name.Name
		}
		if af.Doc != nil {
			docs = append(docs, af.Doc.Text())
		}
		if isGenerated(src) {
			continue
		}
		collectDecls(af, pkg)
	}
	for _, d := range docs {
		blocks, exempt, problems := parseDoc(d)
		for i := range blocks {
			blocks[i].Dir, blocks[i].Pkg = rel, pkg.Name
		}
		pkg.Blocks = append(pkg.Blocks, blocks...)
		pkg.Exempt = append(pkg.Exempt, exempt...)
		pkg.Problems = append(pkg.Problems, problems...)
	}
	return pkg, nil
}

func isGenerated(src []byte) bool {
	head := src
	if len(head) > 2048 {
		head = head[:2048]
	}
	s := string(head)
	return strings.Contains(s, "Code generated") && strings.Contains(s, "DO NOT EDIT")
}

func collectDecls(af *ast.File, pkg *Package) {
	for _, decl := range af.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				pkg.Decls[d.Name.Name] = true
				if d.Name.IsExported() && pkg.Name != "main" {
					pkg.ExportsFunc = true
				}
				continue
			}
			pkg.Decls[recvName(d.Recv)+"."+d.Name.Name] = true
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					pkg.Decls[s.Name.Name] = true
				case *ast.ValueSpec:
					for _, n := range s.Names {
						pkg.Decls[n.Name] = true
					}
				}
			}
		}
	}
}

func recvName(fl *ast.FieldList) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	t := fl.List[0].Type
	for {
		switch x := t.(type) {
		case *ast.StarExpr:
			t = x.X
		case *ast.IndexExpr:
			t = x.X
		case *ast.IndexListExpr:
			t = x.X
		case *ast.Ident:
			return x.Name
		default:
			return ""
		}
	}
}
