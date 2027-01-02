// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package importer reads offline version-control exports from the source platform.
package importer

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Item contains sensitive data. Only Kind and ID are safe to report.
type Item struct {
	Kind     string
	ID       string
	Doc      map[string]any `json:"-"`
	snapshot [32]byte
}

func (i Item) String() string   { return i.Kind + " " + i.ID }
func (i Item) GoString() string { return i.String() }

// Problems counts refusals by fixed reason. Never wrap filesystem or parser errors.
type Problems map[string]int

func (Problems) Error() string { return "checkout refused" }

const (
	unreadable = "unreadable"
	unknown    = "unknown"
	unsafePath = "unsafe_path"
	tooLarge   = "limit_exceeded"
	invalid    = "invalid_json"
	mismatch   = "identity_mismatch"
)

type limits struct {
	files, perFile, total, depth int
}

const documentDepth = 64

// Read requires a protected, stationary checkout. Warn the operator before
// calling it: files and Git history may contain credentials. Keep both private
// and delete them after review. A refusal returns counts and no partial input.
func Read(dir string) ([]Item, error) {
	return read(dir, limits{files: 10000, perFile: 4 << 20, total: 64 << 20, depth: documentDepth})
}

var kinds = []string{"ASSET", "ASSET_PROFILE", "CUSTOMER", "DASHBOARD", "DEVICE", "DEVICE_PROFILE",
	"NOTIFICATION_RULE", "NOTIFICATION_TARGET", "NOTIFICATION_TEMPLATE", "RULE_CHAIN"}

func read(dir string, budget limits) ([]Item, error) {
	problems := Problems{}
	root, reason := openCheckout(dir)
	if reason != "" {
		return nil, Problems{reason: 1}
	}
	defer root.Close()

	dirs, reason := entries(root, budget.files+len(kinds))
	if reason != "" {
		return nil, Problems{reason: 1}
	}
	var items []Item
	for _, d := range dirs {
		if d.Type().IsRegular() {
			problems[unknown]++
			continue
		}
		if d.Type() != os.ModeDir {
			problems[unsafePath]++
			continue
		}
		kind := strings.ToUpper(d.Name())
		if strings.ToLower(kind) != d.Name() || !slices.Contains(kinds, kind) {
			problems[unknown]++
			continue
		}
		sub, err := root.OpenRoot(d.Name())
		if err != nil {
			problems[unreadable]++
			continue
		}
		files, reason := entries(sub, budget.files)
		budget.files -= len(files)
		if reason != "" {
			sub.Close()
			problems[reason]++
			return nil, problems
		}
		for _, file := range files {
			item, reason := budget.readItem(sub, kind, file)
			if reason != "" {
				problems[reason]++
				continue
			}
			items = append(items, item)
		}
		sub.Close()
	}
	if len(problems) > 0 {
		return nil, problems
	}
	if len(items) == 0 {
		return nil, Problems{"empty": 1}
	}
	return items, nil
}

// A drive-relative path depends on the drive's current directory, and
// the volume prefix can hide a leading ".." component.
func unsafeCheckoutPath(dir, volume string) bool {
	path := filepath.ToSlash(strings.TrimPrefix(dir, volume))
	return volume != "" && !strings.HasPrefix(path, "/") || slices.Contains(strings.Split(path, "/"), "..")
}

// Check the original components before cleaning can erase a traversal or link.
// os.Root confines subsequent opens to one level of the checkout at a time.
func openCheckout(dir string) (*os.Root, string) {
	if dir == "" || strings.HasPrefix(filepath.ToSlash(dir), "//") {
		return nil, unsafePath
	}
	if unsafeCheckoutPath(dir, filepath.VolumeName(dir)) {
		return nil, unsafePath
	}
	for path := filepath.Clean(dir); ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, unreadable
		}
		if info.Mode().Type() != os.ModeDir {
			return nil, unsafePath
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, unreadable
	}
	return root, ""
}

func entries(root *os.Root, limit int) ([]os.DirEntry, string) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, unreadable
	}
	defer dir.Close()
	list, err := dir.ReadDir(limit + 1)
	if err != nil && err != io.EOF {
		return nil, unreadable
	}
	if len(list) > limit {
		return nil, tooLarge
	}
	return list, ""
}

func (b *limits) readItem(root *os.Root, kind string, file os.DirEntry) (Item, string) {
	if !file.Type().IsRegular() {
		return Item{}, unsafePath
	}
	name := file.Name()
	id := strings.TrimSuffix(name, ".json")
	if len(id) != 36 || name == id || uuid.Validate(id) != nil || strings.ToLower(id) != id {
		return Item{}, unknown
	}
	info, err := root.Lstat(name)
	if err != nil {
		return Item{}, unreadable
	}
	if !info.Mode().IsRegular() {
		return Item{}, unsafePath
	}
	maxBytes := min(b.perFile, b.total)
	if info.Size() > int64(maxBytes) {
		return Item{}, tooLarge
	}
	f, err := root.Open(name)
	if err != nil {
		return Item{}, unreadable
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) {
		return Item{}, unreadable
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	b.total -= len(raw)
	if err != nil {
		return Item{}, unreadable
	}
	if len(raw) > maxBytes {
		return Item{}, tooLarge
	}
	return decode(raw, kind, id, b.depth)
}

func decode(raw []byte, kind, id string, depth int) (Item, string) {
	if !utf8.Valid(raw) {
		return Item{}, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !scan(dec, repeatPath(kind), depth) {
		return Item{}, invalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return Item{}, invalid
	}

	// Only now is it safe to collapse object members into maps.
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return Item{}, invalid
	}
	entity, _ := doc["entity"].(map[string]any)
	ref, _ := entity["id"].(map[string]any)
	if doc["entityType"] != kind || ref["entityType"] != kind || ref["id"] != id {
		return Item{}, mismatch
	}
	return Item{Kind: kind, ID: id, Doc: doc, snapshot: sha256.Sum256(raw)}, ""
}

// Only these two discriminators repeat in the source platform's checkout.
func repeatPath(kind string) []string {
	switch kind {
	case "DEVICE":
		return []string{"entity", "deviceData", "configuration", "type"}
	case "NOTIFICATION_RULE":
		return []string{"entity", "triggerConfig", "triggerType"}
	}
	return nil
}

// scan checks decoded names per object. Only a matching object member
// advances the exception path. An array or an unrelated key ends it.
func scan(dec *json.Decoder, path []string, depth int) bool {
	token, err := dec.Token()
	if err != nil {
		return false
	}
	delim, container := token.(json.Delim)
	if !container {
		return true
	}
	if depth == 0 {
		return false
	}
	switch delim {
	case '[':
		for dec.More() {
			if !scan(dec, nil, depth-1) {
				return false
			}
		}
	case '{':
		seen := make(map[string]bool)
		var first string
		for dec.More() {
			name, err := dec.Token()
			key, ok := name.(string)
			if err != nil || !ok {
				return false
			}
			var next []string
			if len(path) > 1 && key == path[0] {
				next = path[1:]
			}
			if len(path) == 1 && key == path[0] {
				value, err := dec.Token()
				s, ok := value.(string)
				if err != nil || !ok || (seen[key] && s != first) {
					return false
				}
				first = s
				if seen[key] {
					path = nil // a third occurrence is an ordinary duplicate
				}
			} else if seen[key] || !scan(dec, next, depth-1) {
				return false
			}
			seen[key] = true
		}
	default:
		return false
	}
	_, err = dec.Token()
	return err == nil
}
