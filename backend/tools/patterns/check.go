// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

const (
	coveredRoot   = "backend/core"
	baselinePath  = "hack/shared-patterns-baseline.txt"
	practicesPath = "backend/PRACTICES.md"
)

// Verify returns every way the tree disagrees with the catalog contract. An empty result
// means the blocks parse and resolve, every covered package that exports a helper says
// something about it, the two generated files match, and practice references resolve.
func Verify(root string, pkgs []*Package) []string {
	var out []string
	add := func(f string, a ...any) { out = append(out, fmt.Sprintf(f, a...)) }

	for _, p := range pkgs {
		for _, pr := range p.Problems {
			add("%s: %s", p.Dir, pr)
		}
		for _, b := range p.Blocks {
			for _, u := range b.Use {
				if !p.Decls[u] {
					add("%s: block %q: Use names %q, which this package does not declare (a method is Type.Method)", p.Dir, b.Need, u)
				}
			}
			ex := strings.Fields(b.Example)
			if len(ex) == 0 {
				continue
			}
			rel := filepath.FromSlash(strings.TrimSuffix(ex[0], ":"))
			if filepath.IsAbs(rel) || strings.Contains(ex[0], "..") {
				add("%s: block %q: Example path %q must be repo-relative", p.Dir, b.Need, ex[0])
			} else if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
				add("%s: block %q: Example file %q does not exist", p.Dir, b.Need, ex[0])
			}
		}
	}

	base, err := readBaseline(root)
	if err != nil {
		add("%s: %v", baselinePath, err)
	}
	seen := map[string]*Package{}
	for _, p := range pkgs {
		seen[p.Dir] = p
		if !strings.HasPrefix(p.Dir, coveredRoot+"/") && p.Dir != coveredRoot {
			continue
		}
		if !p.ExportsFunc || len(p.Blocks) > 0 || len(p.Exempt) > 0 || base[p.Dir] {
			continue
		}
		add("%s exports helper functions but its package doc comment has no `Pattern:` block. "+
			"Describe what to reach for it for (format: backend/tools/patterns/block.go), or, if it is not a reusable helper, "+
			"add a `Pattern-exempt: <reason>` paragraph", p.Dir)
	}
	var stale []string
	for d := range base {
		p := seen[d]
		switch {
		case p == nil || !p.ExportsFunc:
			stale = append(stale, fmt.Sprintf("%s: baseline names %s, which no longer exports helpers; delete the line", baselinePath, d))
		case len(p.Blocks) > 0 || len(p.Exempt) > 0:
			stale = append(stale, fmt.Sprintf("%s: baseline names %s, which now has a block or exemption; delete the line", baselinePath, d))
		}
	}
	sort.Strings(stale)
	out = append(out, stale...)

	{
		blocks := allBlocks(pkgs)
		out = append(out, checkPracticeReferences(root, blocks)...)
		for _, g := range []struct{ path, want string }{{catalogPath, renderCatalog(blocks)}, {skillPath, renderSkill(blocks)}} {
			got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(g.path)))
			if err != nil || strings.ReplaceAll(string(got), "\r\n", "\n") != g.want {
				add("%s is stale or missing: regenerate with hack/check-shared-patterns.sh --write", g.path)
			}
		}
	}
	return out
}

// PRACTICES.md uses inline code for function names. Each name links to a catalog entry
// or to the Go file declaring it. Bare names fail so a typo cannot bypass validation.
var practiceReference = regexp.MustCompile(`\[\x60([^\x60\r\n]+)\x60\]\(([^)\s]+)\)|\x60([^\x60\r\n]+)\x60`)

func checkPracticeReferences(root string, blocks []Block) []string {
	doc, err := os.ReadFile(filepath.Join(root, practicesPath))
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", practicesPath, err)}
	}
	refs := practiceReference.FindAllStringSubmatch(string(doc), -1)
	if len(refs) == 0 {
		return []string{practicesPath + ": no function references found"}
	}
	entries := make(map[string]map[string]bool)
	for _, b := range blocks {
		anchor := strings.Map(func(r rune) rune {
			switch {
			case r == ' ':
				return '-'
			case unicode.IsLetter(r) || unicode.IsNumber(r) || r == '-' || r == '_':
				return unicode.ToLower(r)
			default:
				return -1
			}
		}, b.Need)
		target := "core/PATTERNS.md#" + anchor
		entries[target] = make(map[string]bool)
		for _, symbol := range b.Use {
			entries[target][b.Pkg+"."+symbol] = true
		}
	}
	var out []string
	for _, ref := range refs {
		name, target, bare := ref[1], ref[2], ref[3]
		switch {
		case bare != "":
			out = append(out, fmt.Sprintf("%s: link %q to its catalog entry or Go declaration", practicesPath, bare))
		case strings.HasPrefix(target, "core/PATTERNS.md#"):
			if !entries[target][name] {
				out = append(out, fmt.Sprintf("%s: %s does not list %q", practicesPath, target, name))
			}
		case filepath.IsLocal(target) && strings.HasSuffix(target, ".go"):
			if err := checkPracticeFunction(filepath.Join(root, "backend", target), name); err != nil {
				out = append(out, fmt.Sprintf("%s: %s: %v", practicesPath, target, err))
			}
		default:
			out = append(out, fmt.Sprintf("%s: invalid function link %q for %q", practicesPath, target, name))
		}
	}
	return out
}

func checkPracticeFunction(path, name string) error {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		qualifier := file.Name.Name + "."
		if fn.Recv != nil {
			qualifier += recvName(fn.Recv) + "."
		}
		if qualifier+fn.Name.Name == name {
			return nil
		}
	}
	return fmt.Errorf("does not declare function %q", name)
}

// Write regenerates both files.
func Write(root string, pkgs []*Package) error {
	blocks := allBlocks(pkgs)
	for _, g := range []struct{ path, content string }{{catalogPath, renderCatalog(blocks)}, {skillPath, renderSkill(blocks)}} {
		p := filepath.Join(root, filepath.FromSlash(g.path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(g.content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func readBaseline(root string) (map[string]bool, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(baselinePath)))
	if os.IsNotExist(err) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, l := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			m[l] = true
		}
	}
	return m, nil
}

// WriteBaseline lists every covered package that exports helpers and has neither a block
// nor an exemption. It exists to seed the file once; after that the file only shrinks.
func WriteBaseline(root string, pkgs []*Package) error {
	var lines []string
	for _, p := range pkgs {
		if (strings.HasPrefix(p.Dir, coveredRoot+"/") || p.Dir == coveredRoot) && p.ExportsFunc && len(p.Blocks) == 0 && len(p.Exempt) == 0 {
			lines = append(lines, p.Dir)
		}
	}
	head := "# Core packages that export helper functions and have not yet been given a `Pattern:` block\n" +
		"# or a `Pattern-exempt:` marker in their doc comment. This list only shrinks: a package not on it\n" +
		"# must carry one or the other (hack/check-shared-patterns.sh). Triage a package by adding the\n" +
		"# block or the marker and deleting its line; the check fails on a line that no longer applies.\n"
	return os.WriteFile(filepath.Join(root, filepath.FromSlash(baselinePath)), []byte(head+strings.Join(lines, "\n")+"\n"), 0o644)
}
