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

// CheckAreaDocument walks raw and returns every path in it that is outside area's accept list
// for purpose, sorted, with no duplicates. It returns PATHS ONLY: never a value.
//
// Keys are compared exactly, case included. encoding/json matches a struct field
// case-insensitively and InstanceConfiguration carries no json tags, so "Infrastructure" or
// "serviceauth" would otherwise decode, and a path walk that folded case could be passed by a
// spelling the reducer never writes. Under an accepted path, a leaf that holds an object is
// walked as if nothing under it were accepted, so every key inside it is reported. An array of
// objects is walked element by element under the array's own path, without an index.
//
// It refuses outright (an error, not a list): an area that is not area-bound, an unknown
// purpose, and a document that is empty, whitespace, not JSON, not one object, an object
// with no keys, or one that repeats a key within an object (naming the key's path only). LoadConfiguration reads an empty document as "no overrides"; for an area-bound
// area that would mean starting on defaults from a mount that was supposed to carry the
// configuration, so it is refused here rather than left to Validate.
func CheckAreaDocument(raw []byte, area string, purpose Purpose) ([]string, error) {
	tree, err := areaDocumentTree(area, purpose, true)
	if err != nil {
		return nil, err
	}
	doc, err := decodeAreaDocumentInput(raw)
	if err != nil {
		return nil, fmt.Errorf("area document for %s (%s): %w", area, purpose, err)
	}
	var refused []string
	walkObject(doc, tree, "", &refused)
	slices.Sort(refused)
	return slices.Compact(refused), nil
}

func walkObject(doc map[string]any, n pathNode, path string, refused *[]string) {
	for _, key := range slices.Sorted(maps.Keys(doc)) {
		walkValue(doc[key], n[key], n != nil && n[key] != nil, joinPath(path, key), refused)
	}
}

// walkValue reports what under v is refused. known says the path is in the tree; a nil node
// means nothing below this point is accepted.
func walkValue(v any, n pathNode, known bool, path string, refused *[]string) {
	if !known {
		reportAll(v, path, refused)
		return
	}
	// An accepted leaf has no children, so anything nested inside it is not known one level
	// down and is refused by its own paths. A scalar where an object is expected is a type
	// error, not a refused path; the strict decode reports it.
	switch v := v.(type) {
	case map[string]any:
		walkObject(v, n, path, refused)
	case []any:
		for _, elem := range v {
			switch e := elem.(type) {
			case map[string]any:
				walkObject(e, n, path, refused)
			case []any:
				// An element must be a scalar, null or an object; a nested array is refused
				// at any depth, by the array's own path.
				*refused = append(*refused, path)
			}
		}
	}
}

// reportAll reports every leaf path under v, or path itself when v has none (a scalar, an
// empty object, an array of scalars).
func reportAll(v any, path string, refused *[]string) {
	before := len(*refused)
	switch v := v.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			reportAll(v[key], joinPath(path, key), refused)
		}
	case []any:
		for _, elem := range v {
			switch e := elem.(type) {
			case map[string]any:
				reportAll(e, path, refused)
			case []any:
				*refused = append(*refused, path)
			}
		}
	}
	if len(*refused) == before {
		*refused = append(*refused, path)
	}
}

// AreaBoundInstanceConfiguration loads raw as area's reduced document for purpose: the load
// target of an area-bound area, in place of the instance document. PurposeRuntime is a serving
// pod's; PurposeMigrate is the area's migration Job's, which alone carries the database owner's
// credential. It refuses a document carrying any path outside that purpose's accept list, naming
// every such path (CheckAreaDocument), so neither document loads for the other's purpose, then
// decodes it strictly into InstanceConfiguration and runs the same ApplyDefaults every other area
// runs, so there is one defaulting path. A runtime document then passes Validate; a migrate
// document carries no endpoint, so it passes validateMigrate, which is Validate without the
// required endpoints and with the relational store required instead.
//
// No error it returns carries a value from the document: the refusal names paths, and a decode
// type error is reported by field and type only (encoding/json's own message quotes a number
// as written). Validate's messages can quote a value, but by then every key present is on the
// accept list, which holds no credential.
func AreaBoundInstanceConfiguration(raw []byte, area string, purpose Purpose) (*InstanceConfiguration, error) {
	refused, err := CheckAreaDocument(raw, area, purpose)
	if err != nil {
		return nil, err
	}
	if len(refused) > 0 {
		return nil, fmt.Errorf("area document for %s (%s): the document carries keys an area-bound area must not be given: %s. "+
			"Mount the area's own reduced document for this purpose, not the instance configuration; keys are matched exactly, including case",
			area, purpose, strings.Join(refused, ", "))
	}
	cfg := &InstanceConfiguration{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("area document for %s: %w", area, describeDecodeError(err))
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("area document for %s: the document has trailing data after its first JSON value", area)
	}
	cfg.ApplyDefaults()
	validate := cfg.Validate
	if purpose == PurposeMigrate {
		validate = cfg.validateMigrate
	}
	if err := validate(); err != nil {
		return nil, fmt.Errorf("area document for %s: validation failed: %w", area, err)
	}
	return cfg, nil
}

// describeDecodeError restates a strict-decode error without the document's text.
func describeDecodeError(err error) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		field := typeErr.Field
		if field == "" {
			field = "the document"
		}
		return fmt.Errorf("%s has the wrong type; want %s", field, typeErr.Type)
	}
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return fmt.Errorf("the document is not valid JSON (at byte offset %d)", syntax.Offset)
	}
	if strings.HasPrefix(err.Error(), "json: unknown field ") {
		// Unreachable after CheckAreaDocument passes: every accepted path is a field. Kept so a
		// drift between the lists and the struct fails closed, and named so it can be found.
		return errors.New("the document carries a key InstanceConfiguration does not define")
	}
	return errors.New("the document could not be decoded")
}
