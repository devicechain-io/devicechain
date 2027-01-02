// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package sbom validates offline advisory snapshots.
package sbom

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	MaxFeedBytes = 20 << 20
	maxFeedPairs = 50_000
)

// Feed contains one source's complete snapshot in first occurrence order.
type Feed struct {
	Source string
	Pairs  []Pair
}

type Pair struct {
	Advisory *Advisory
	Package  string
}

type Advisory struct {
	ID        string
	Aliases   []string
	Revision  string
	Published time.Time
	Severity  string
	Fix       string
}

type feedParser struct {
	*jsontext.Decoder
	canonical func(string) (string, error)
	pairs     int
	owners    map[string]string
	byID      map[string]*Advisory
	seen      map[Pair]bool
}

// ParseFeed reads the projection in testdata/feed.json. Count includes every
// affected URL before deduplication. The caller supplies the exact-version
// package URL parser. Never propagate errors containing untrusted input.
func ParseFeed(r io.Reader, canonical func(string) (string, error)) (*Feed, error) {
	if canonical == nil {
		return nil, errors.New("byte 0: missing package URL parser")
	}
	input := &io.LimitedReader{R: r, N: MaxFeedBytes + 1}
	p := feedParser{
		Decoder:   jsontext.NewDecoder(input),
		canonical: canonical,
		owners:    make(map[string]string),
		byID:      make(map[string]*Advisory),
		seen:      make(map[Pair]bool),
	}
	feed, err := p.snapshot()
	if input.N == 0 {
		return nil, fmt.Errorf("byte %d: feed exceeds 20 MiB", MaxFeedBytes+1)
	}
	if err != nil {
		return nil, fmt.Errorf("byte %d: %w", p.InputOffset(), err)
	}
	return feed, nil
}

func (p *feedParser) snapshot() (*Feed, error) {
	feed := new(Feed)
	var complete, listed bool
	count := -1
	err := p.object(func(name string) error {
		switch name {
		case "complete":
			if !p.take('t') {
				return errors.New("incomplete snapshot")
			}
			complete = true
		case "source":
			return p.text(&feed.Source)
		case "count":
			raw, err := p.ReadToken()
			if err != nil || raw.Kind() != '0' {
				return errors.New("invalid count")
			}
			count, err = strconv.Atoi(raw.String())
			if err != nil || count < 0 || count > maxFeedPairs {
				return errors.New("invalid pair count")
			}
		case "advisories":
			if !p.take('[') {
				return errors.New("expected advisory list")
			}
			for p.PeekKind() != ']' {
				if err := p.advisory(feed); err != nil {
					return err
				}
			}
			listed = p.take(']')
		default:
			return errors.New("unknown snapshot field")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, err := p.ReadToken(); err != io.EOF {
		return nil, errors.New("trailing data or read failure")
	}
	if !complete || !listed || feed.Source == "" {
		return nil, errors.New("incomplete snapshot")
	}
	if count != p.pairs {
		return nil, errors.New("pair count mismatch")
	}
	return feed, nil
}

func (p *feedParser) advisory(feed *Feed) error {
	a := new(Advisory)
	var affected []string
	err := p.object(func(name string) error {
		switch name {
		case "id":
			return p.text(&a.ID)
		case "aliases":
			return p.list(&a.Aliases, false)
		case "revision":
			return p.text(&a.Revision)
		case "published":
			var stamp string
			if err := p.text(&stamp); err != nil {
				return err
			}
			published, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil || published.IsZero() {
				return errors.New("invalid publication time")
			}
			a.Published = published.UTC()
		case "severity":
			return p.text(&a.Severity)
		case "affected":
			return p.list(&affected, true)
		case "fix":
			return p.text(&a.Fix)
		default:
			return errors.New("unknown advisory field")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if a.ID == "" || a.Revision == "" || a.Published.IsZero() || a.Severity == "" || len(affected) == 0 {
		return errors.New("missing advisory field")
	}

	// One primary owns each name, even across disjoint sets of packages.
	slices.Sort(a.Aliases)
	a.Aliases = slices.Compact(a.Aliases)
	for _, name := range append(a.Aliases, a.ID) {
		if owner := p.owners[name]; owner != "" && owner != a.ID {
			return errors.New("advisory alias collision")
		}
		p.owners[name] = a.ID
	}
	if old := p.byID[a.ID]; old != nil {
		if old.Revision != a.Revision || old.Severity != a.Severity || old.Fix != a.Fix ||
			old.Published != a.Published || !slices.Equal(old.Aliases, a.Aliases) {
			return errors.New("contradictory advisory")
		}
		a = old
	}
	p.byID[a.ID] = a
	for _, key := range affected {
		pair := Pair{Advisory: a, Package: key}
		if !p.seen[pair] {
			p.seen[pair] = true
			feed.Pairs = append(feed.Pairs, pair)
		}
	}
	return nil
}

// jsontext checks decoded member uniqueness and UTF-8. Read only the tokens
// allowed at each level so malformed nested values cannot build a generic tree.
func (p *feedParser) object(field func(string) error) error {
	if !p.take('{') {
		return errors.New("expected object")
	}
	for p.PeekKind() != '}' {
		name, err := p.ReadToken()
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return errors.New("truncated object")
		}
		if err != nil || name.Kind() != '"' {
			return errors.New("invalid or duplicate field")
		}
		if err := field(name.String()); err != nil {
			return err
		}
	}
	if !p.take('}') {
		return errors.New("truncated object")
	}
	return nil
}

func (p *feedParser) take(kind jsontext.Kind) bool {
	t, err := p.ReadToken()
	return err == nil && t.Kind() == kind
}

func (p *feedParser) text(dst *string) error {
	t, err := p.ReadToken()
	if err != nil || t.Kind() != '"' {
		return errors.New("expected string")
	}
	if strings.TrimSpace(t.String()) == "" {
		return errors.New("expected nonempty string")
	}
	*dst = t.String()
	return nil
}

func (p *feedParser) list(dst *[]string, packages bool) error {
	if !p.take('[') {
		return errors.New("expected list")
	}
	for p.PeekKind() != ']' {
		var value string
		if err := p.text(&value); err != nil {
			return err
		}
		if packages {
			if p.pairs >= maxFeedPairs {
				return errors.New("too many affected pairs")
			}
			p.pairs++
			key, err := p.canonical(value)
			if err != nil || key == "" {
				return errors.New("invalid affected package")
			}
			value = key
		}
		*dst = append(*dst, value)
	}
	if !p.take(']') {
		return errors.New("truncated list")
	}
	return nil
}
