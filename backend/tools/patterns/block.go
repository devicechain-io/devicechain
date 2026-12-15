// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strings"
)

// The block format, written in a package doc comment (see backend/core/rdb/doc.go). It is
// plain paragraphs with no indentation so gofmt leaves it alone:
//
//	Pattern: <the need, as the reader would phrase it>
//	Use: <helper>, <helper>            names declared in this package; Type.Method for a method
//	Replaces: <the hand-rolled shape this retires>
//	Example: <repo-relative path> <the call, in a few words>
//	Not for: <the deliberate exceptions>
//	Tags: <optional keywords the skill and a search can match>
//
// A line that starts none of those labels continues the line above it. A blank line ends the
// block. A package that is not a reusable helper says so with one paragraph:
//
//	Pattern-exempt: <why this package is not something to reuse>
const (
	labelPattern = "Pattern:"
	labelExempt  = "Pattern-exempt:"
)

var fieldLabels = []string{"Use:", "Replaces:", "Example:", "Not for:", "Tags:"}

func parseDoc(text string) (blocks []Block, exempt []string, problems []string) {
	for _, para := range strings.Split(text, "\n\n") {
		para = strings.TrimSpace(para)
		switch {
		case strings.HasPrefix(para, labelExempt):
			reason := oneLine(strings.TrimPrefix(para, labelExempt))
			if reason == "" {
				problems = append(problems, "Pattern-exempt: names no reason")
			}
			exempt = append(exempt, reason)
		case strings.HasPrefix(para, labelPattern):
			b, errs := parseBlock(para)
			problems = append(problems, errs...)
			blocks = append(blocks, b)
		}
	}
	return
}

func parseBlock(para string) (Block, []string) {
	var b Block
	var problems []string
	fields := map[string]*strings.Builder{}
	cur := labelPattern
	fields[cur] = &strings.Builder{}
	for i, line := range strings.Split(para, "\n") {
		line = strings.TrimSpace(line)
		if i == 0 {
			line = strings.TrimSpace(strings.TrimPrefix(line, labelPattern))
		} else if l := labelOf(line); l != "" {
			cur = l
			if fields[cur] != nil {
				problems = append(problems, fmt.Sprintf("%q is given twice", l))
			}
			fields[cur] = &strings.Builder{}
			line = strings.TrimSpace(strings.TrimPrefix(line, l))
		}
		if line == "" {
			continue
		}
		if fields[cur].Len() > 0 {
			fields[cur].WriteByte(' ')
		}
		fields[cur].WriteString(line)
	}
	get := func(l string) string {
		if f := fields[l]; f != nil {
			return f.String()
		}
		return ""
	}
	b.Need, b.Replaces, b.Example, b.NotFor, b.Tags = get(labelPattern), get("Replaces:"), get("Example:"), get("Not for:"), get("Tags:")
	for _, u := range strings.Split(get("Use:"), ",") {
		if u = strings.TrimSpace(u); u != "" {
			b.Use = append(b.Use, u)
		}
	}
	name := b.Need
	if name == "" {
		name = "(no need given)"
	}
	for _, req := range []struct{ label, val string }{
		{labelPattern, b.Need}, {"Use:", strings.Join(b.Use, ",")}, {"Replaces:", b.Replaces},
		{"Example:", b.Example}, {"Not for:", b.NotFor},
	} {
		if req.val == "" {
			problems = append(problems, fmt.Sprintf("block %q has no %s line", name, req.label))
		}
	}
	return b, problems
}

func labelOf(line string) string {
	for _, l := range fieldLabels {
		if strings.HasPrefix(line, l) {
			return l
		}
	}
	return ""
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
