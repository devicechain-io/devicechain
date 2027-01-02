// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package sbom validates offline advisory snapshots and firmware parts lists.
package sbom

import (
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"time"
)

const (
	MaxFeedBytes = 20 << 20
	maxFeedPairs = 50_000

	// Both bound one advisory; storage keeps them on each of its pairs.
	maxAliasBytes    = 2 << 10
	maxSeverityBytes = 64 // the stored column

	// Storage repeats an advisory's own text on each of its pairs, so a small
	// document can ask for a large one. This bounds the sum.
	maxStoredBytes = 64 << 20
)

// Feed contains one source's complete snapshot in first occurrence order.
type Feed struct {
	Source   string
	Revision uint64 // Increasing snapshot number. Legacy snapshots start at zero.
	Pairs    []Pair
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
	*reader
	pairs int
	// aliasBytes counts the aliases of the advisory being read.
	aliasBytes int
	// storedBytes counts what the pairs will repeat.
	storedBytes int
	owners      map[string]string
	byID        map[string]*Advisory
	seen        map[Pair]bool
}

// ParseFeed reads the projection in testdata/feed.json. Count includes every
// affected URL before deduplication.
func ParseFeed(r io.Reader) (*Feed, error) {
	return document(r, MaxFeedBytes, snapshot)
}

func snapshot(d *reader) (*Feed, error) {
	p := feedParser{
		reader: d,
		owners: make(map[string]string),
		byID:   make(map[string]*Advisory),
		seen:   make(map[Pair]bool),
	}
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
		case "revision":
			var revision string
			if err := p.text(&revision); err != nil {
				return err
			}
			n, err := strconv.ParseUint(revision, 10, 64)
			if err != nil {
				return errors.New("invalid snapshot revision")
			}
			feed.Revision = n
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
			listed = true
			return p.array(func() error { return p.advisory(feed) })
		default:
			return errors.New("unknown snapshot field")
		}
		return nil
	})
	if err != nil {
		return nil, err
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
	p.aliasBytes = 0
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
	if len(a.Severity) > maxSeverityBytes {
		return errors.New("invalid severity")
	}

	aliases, err := json.Marshal(a.Aliases)
	if err != nil {
		return err
	}
	p.storedBytes += len(affected) * (len(a.ID) + len(a.Revision) + len(a.Fix) + len(aliases))
	if p.storedBytes > maxStoredBytes {
		return errors.New("snapshot too large to store")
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

func (p *feedParser) list(dst *[]string, packages bool) error {
	return p.array(func() error {
		var value string
		if err := p.text(&value); err != nil {
			return err
		}
		if packages {
			if p.pairs >= maxFeedPairs {
				return errors.New("too many affected pairs")
			}
			p.pairs++
			key, err := CanonicalPackage(value)
			if err != nil || key == "" {
				return errors.New("invalid affected package")
			}
			value = key
		} else if p.aliasBytes += len(value); p.aliasBytes > maxAliasBytes {
			// Storage repeats an advisory's aliases on each of its pairs.
			return errors.New("too many aliases")
		}
		*dst = append(*dst, value)
		return nil
	})
}
