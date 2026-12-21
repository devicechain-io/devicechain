// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// An area-bound area (auth.IsAreaBoundCaller) never sees the instance document. It gets a
// document REDUCED from it by an allow-list of leaf paths, so a secret added to the instance
// document later cannot reach the area unless someone adds its path here. The same lists drive
// the reducer (AreaDocument), the refusal of a rich document (CheckAreaDocument) and, later, the
// chart's inline reducer, which a test holds byte for byte to AreaDocument.
//
// Paths are dotted, from the document root, spelled exactly as the chart writes them (the
// lowerCamel key, which is not always the lowerCamel of the Go field: "graphql", "http"). A path
// names a LEAF: a scalar, null, or an array of scalars. An array of objects is walked element by
// element under the array's own path, so paths carry no index, as RetiredConfigKeys' do.
// Keeping whole subtrees is deliberately not expressible: a secret added under a kept subtree
// would pass.

// Purpose selects which reduced document is meant.
type Purpose string

const (
	// PurposeRuntime is the document the area's serving pods mount: endpoints, the broker CA,
	// the database host (never its credential) and operational settings. It carries no shared
	// credential at all.
	PurposeRuntime Purpose = "runtime"
	// PurposeMigrate is the document the area's migration Job mounts: the database
	// configuration in full, which carries the instance role's credential by design. Nothing
	// that serves traffic mounts it.
	PurposeMigrate Purpose = "migrate"
)

// areaDocumentAreas are the areas that load a reduced document. It must equal
// auth.AreaBoundCallerNames(); this package cannot import auth (auth imports it), so a test in
// the external config_test package holds the two together.
var areaDocumentAreas = []string{"automation"}

// migrateDocumentAreas are the areas that are NOT area-bound and still load a reduced document
// for PurposeMigrate alone: a pre-upgrade Job that applies the area's schema and needs the
// relational store and nothing else. device-management's replacement preflight is the one: it
// runs before any pod rolls, so it must not be handed the instance document's other shared
// credentials. Its serving pods still mount the instance runtime document.
var migrateDocumentAreas = []string{"device-management"}

// areaDocumentPaths holds two lists per purpose. emit is what AreaDocument writes. accept is
// what the loader tolerates, and is emit plus acceptOnly. A key enters accept in release N and
// emit in N+1, so a pod of release N (still running while N+1 rolls out) accepts every document
// N+1 writes. testdata/area_document_paths_v1.11.0.json freezes the accept lists of the release
// an upgrade starts from, and a test holds emit to it.
var areaDocumentPaths = map[Purpose]struct{ emit, acceptOnly []string }{
	PurposeRuntime: {emit: []string{
		"infrastructure.deviceManagement.hostname",
		"infrastructure.deviceManagement.port",
		"infrastructure.graphql.maxSubscriptionMessageBytes",
		"infrastructure.http.trustedProxies",
		"infrastructure.logging.level",
		"infrastructure.metrics.enabled",
		"infrastructure.nats.hostname",
		"infrastructure.nats.port",
		"infrastructure.nats.tls.ca",
		"infrastructure.nats.tls.enabled",
		"infrastructure.shutdown.drainSeconds",
		"infrastructure.shutdown.terminationGracePeriodSeconds",
		"infrastructure.tokenAudience.areaBaseUrl",
		"infrastructure.tokenAudience.enforcement",
		"infrastructure.tokenAudience.externalResources",
		"infrastructure.tokenAudience.mcpResources",
		"infrastructure.tokenAudience.unscopedClientCredentials",
		"infrastructure.tracing.enabled",
		"infrastructure.tracing.endpoint",
		"infrastructure.tracing.insecure",
		"infrastructure.tracing.protocol",
		"infrastructure.tracing.samplingRatio",
		"infrastructure.userManagement.hostname",
		"infrastructure.userManagement.internalPort",
		"infrastructure.userManagement.port",
		"persistence.rdb.configuration.hostname",
		"persistence.rdb.configuration.maxConnections",
		"persistence.rdb.configuration.port",
		"persistence.rdb.configuration.sslMode",
		"persistence.rdb.type",
	}},
	PurposeMigrate: {emit: []string{
		"persistence.rdb.configuration.hostname",
		"persistence.rdb.configuration.maxConnections",
		"persistence.rdb.configuration.password",
		"persistence.rdb.configuration.port",
		"persistence.rdb.configuration.shards.group",
		"persistence.rdb.configuration.shards.hostname",
		"persistence.rdb.configuration.shards.password",
		"persistence.rdb.configuration.shards.port",
		"persistence.rdb.configuration.shards.sslMode",
		"persistence.rdb.configuration.shards.username",
		"persistence.rdb.configuration.sslMode",
		"persistence.rdb.configuration.username",
		"persistence.rdb.type",
	}},
}

// AreaDocumentAreas returns the areas that load a reduced document, sorted.
func AreaDocumentAreas() []string { return slices.Sorted(slices.Values(areaDocumentAreas)) }

// MigrateDocumentAreas returns the areas that are not area-bound and load a reduced document for
// PurposeMigrate only, sorted.
func MigrateDocumentAreas() []string { return slices.Sorted(slices.Values(migrateDocumentAreas)) }

// AreaDocumentPaths returns the emit and accept lists for purpose, each sorted. accept is a
// superset of emit.
func AreaDocumentPaths(purpose Purpose) (emit, accept []string, err error) {
	lists, ok := areaDocumentPaths[purpose]
	if !ok {
		return nil, nil, fmt.Errorf("area document: unknown purpose %q", purpose)
	}
	emit = slices.Sorted(slices.Values(lists.emit))
	accept = slices.Sorted(slices.Values(append(slices.Clone(lists.emit), lists.acceptOnly...)))
	return emit, slices.Compact(accept), nil
}

// pathNode is a dotted path list as a tree. A node with no children is a leaf.
type pathNode map[string]pathNode

func pathTree(paths []string) pathNode {
	root := pathNode{}
	for _, p := range paths {
		n := root
		for _, key := range strings.Split(p, ".") {
			child, ok := n[key]
			if !ok {
				child = pathNode{}
				n[key] = child
			}
			n = child
		}
	}
	return root
}

// areaDocumentTree checks area and purpose and returns the tree for which ("emit" or
// "accept"). Both refusals are errors: neither ever falls back to the instance document.
func areaDocumentTree(area string, purpose Purpose, accept bool) (pathNode, error) {
	migrateOnly := purpose == PurposeMigrate && slices.Contains(migrateDocumentAreas, area)
	if !slices.Contains(areaDocumentAreas, area) && !migrateOnly {
		return nil, fmt.Errorf("area document: %q is not an area-bound area", area)
	}
	emit, acc, err := AreaDocumentPaths(purpose)
	if err != nil {
		return nil, err
	}
	if accept {
		return pathTree(acc), nil
	}
	return pathTree(emit), nil
}

// decodeAreaDocumentInput parses raw as exactly one JSON object with at least one key. Every
// error names the problem and never any part of the document: a parse error's own text quotes
// the offending character, which may be a character of a secret.
func decodeAreaDocumentInput(raw []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("the document is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return nil, fmt.Errorf("the document is not valid JSON (at byte offset %d)", syntax.Offset)
		}
		return nil, errors.New("the document is not valid JSON")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("the document has trailing data after its first JSON value")
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return nil, errors.New("the document is not a JSON object")
	}
	if len(obj) == 0 {
		return nil, errors.New("the document is empty")
	}
	if path, dup := firstDuplicateKey(raw); dup {
		return nil, fmt.Errorf("the document repeats the key %s; each key may appear once in an object", path)
	}
	return obj, nil
}

// firstDuplicateKey reports the path of the first key that appears twice in one object of raw,
// which must already have decoded as one JSON value. A repeated key is refused, not resolved:
// decoding into a map keeps the last value, while decoding into InstanceConfiguration MERGES
// repeated objects (and reuses a map field), so a path walk over the map would not see what
// the strict decode loads. Keys are compared as decoded, so an escaped spelling of a key is
// the same key. Paths carry no array index, as every other path here.
func firstDuplicateKey(raw []byte) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	path, dup, err := scanDuplicateKeys(dec, "")
	if err != nil {
		// Unreachable for a document that has already decoded. Fail closed without its text.
		return "(the document could not be re-read)", true
	}
	return path, dup
}

func scanDuplicateKeys(dec *json.Decoder, path string) (string, bool, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", false, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return "", false, nil
	}
	switch delim {
	case '{':
		seen := map[string]struct{}{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return "", false, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return "", false, errors.New("object key is not a string")
			}
			keyPath := joinPath(path, key)
			if _, again := seen[key]; again {
				return keyPath, true, nil
			}
			seen[key] = struct{}{}
			if p, dup, err := scanDuplicateKeys(dec, keyPath); dup || err != nil {
				return p, dup, err
			}
		}
	case '[':
		for dec.More() {
			if p, dup, err := scanDuplicateKeys(dec, path); dup || err != nil {
				return p, dup, err
			}
		}
	}
	if _, err := dec.Token(); err != nil { // the closing delimiter
		return "", false, err
	}
	return "", false, nil
}

// AreaDocument reduces the instance document doc to the document area mounts for purpose. Its
// output is plain encoding/json of the kept tree: keys sorted, HTML escaping on, no trailing
// newline. That is what Sprig's toJson writes, so the chart's reducer can be held to it byte for
// byte. Numbers are copied as written.
//
// It refuses, rather than drops, a key that matches an allow-listed key only when case is
// ignored: encoding/json would decode "NATS" into the nats settings, so dropping it would
// silently lose a setting the instance document does carry. It refuses a kept leaf that holds
// an object, which could carry anything, and a result with no keys. No error carries a value.
func AreaDocument(doc []byte, area string, purpose Purpose) ([]byte, error) {
	tree, err := areaDocumentTree(area, purpose, false)
	if err != nil {
		return nil, err
	}
	in, err := decodeAreaDocumentInput(doc)
	if err != nil {
		return nil, fmt.Errorf("area document: %w", err)
	}
	out, err := reduceObject(in, tree, "")
	if err != nil {
		return nil, fmt.Errorf("area document for %s (%s): %w", area, purpose, err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("area document for %s (%s): the instance document carries none of the keys the area needs", area, purpose)
	}
	return json.Marshal(out)
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// caseVariant returns the allow-listed key that key matches only when case is ignored.
func caseVariant(n pathNode, key string) (string, bool) {
	for name := range n {
		if strings.EqualFold(name, key) {
			return name, true
		}
	}
	return "", false
}

func reduceObject(in map[string]any, n pathNode, path string) (map[string]any, error) {
	out := map[string]any{}
	for _, key := range slices.Sorted(maps.Keys(in)) {
		child, ok := n[key]
		if !ok {
			if _, variant := caseVariant(n, key); variant {
				return nil, fmt.Errorf("key %s matches an allowed key only when case is ignored; keys are matched exactly", joinPath(path, key))
			}
			continue
		}
		kept, keep, err := reduceValue(in[key], child, joinPath(path, key))
		if err != nil {
			return nil, err
		}
		if keep {
			out[key] = kept
		}
	}
	return out, nil
}

// reduceValue returns what to keep of v under node n, and whether to keep anything.
func reduceValue(v any, n pathNode, path string) (any, bool, error) {
	if len(n) == 0 {
		if !isLeafValue(v) {
			return nil, false, fmt.Errorf("%s holds an object where a value is expected", path)
		}
		return v, true, nil
	}
	switch v := v.(type) {
	case nil:
		return nil, false, nil
	case map[string]any:
		out, err := reduceObject(v, n, path)
		if err != nil {
			return nil, false, err
		}
		return out, len(out) > 0, nil
	case []any:
		out := make([]any, 0, len(v))
		for _, elem := range v {
			obj, ok := elem.(map[string]any)
			if !ok {
				return nil, false, fmt.Errorf("%s holds an array element that is not an object", path)
			}
			kept, err := reduceObject(obj, n, path)
			if err != nil {
				return nil, false, err
			}
			out = append(out, kept)
		}
		return out, true, nil
	default:
		return nil, false, fmt.Errorf("%s holds a value where an object is expected", path)
	}
}

// isLeafValue reports whether v is a scalar, null, or an array of those.
func isLeafValue(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		return false
	case []any:
		for _, elem := range v {
			switch elem.(type) {
			case map[string]any, []any:
				return false
			}
		}
	}
	return true
}
