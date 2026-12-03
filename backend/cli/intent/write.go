// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	coreintent "github.com/devicechain-io/dc-microservice/intent"
	yamlstream "go.yaml.in/yaml/v2"
	"sigs.k8s.io/yaml"
)

// The intent file's identity. A file of another apiVersion or kind is refused, never
// read as this one: a later shape is a new apiVersion, not a reinterpretation.
const (
	FileAPIVersion = "automation.devicechain.io/v1alpha1"
	FileKind       = "Intent"
	// MaxFileBytes bounds the file as written. A spec is at most MaxSpecBytes and the
	// metadata at most a few kilobytes; the rest is room for comments.
	MaxFileBytes = 256 << 10
)

// File is a decoded intent file. Spec is the spec document as JSON, exactly as it is
// sent: the server checks it in full and stores it in canonical form.
type File struct {
	Token       string
	Name        string
	Description *string
	Spec        string
}

// DecodeFile reads an intent file (YAML or JSON) strictly. It refuses, rather than
// repairs: more than one document; a duplicate key; a key the file does not define,
// including one that differs from a defined key only in case; a missing key; another
// apiVersion or kind; a null; and a spec the platform's own parser refuses. Nothing is
// sent for a file that is refused here.
func DecodeFile(raw []byte) (*File, error) {
	if len(raw) > MaxFileBytes {
		return nil, fmt.Errorf("intent file is %d bytes; at most %d are accepted", len(raw), MaxFileBytes)
	}
	if err := oneDocument(raw); err != nil {
		return nil, err
	}
	// Strict conversion refuses a duplicate key at any depth, which a plain decode
	// would resolve silently in favour of the last.
	doc, err := yaml.YAMLToJSONStrict(raw)
	if err != nil {
		return nil, fmt.Errorf("intent file is not valid: %w", err)
	}
	root, err := exactObject(doc, "the intent file", []string{"apiVersion", "kind", "metadata", "spec"})
	if err != nil {
		return nil, err
	}
	apiVersion, err := text(root, "apiVersion")
	if err != nil {
		return nil, err
	}
	if apiVersion != FileAPIVersion {
		return nil, fmt.Errorf("intent file apiVersion is %q; this dcctl reads %q", apiVersion, FileAPIVersion)
	}
	kind, err := text(root, "kind")
	if err != nil {
		return nil, err
	}
	if kind != FileKind {
		return nil, fmt.Errorf("intent file kind is %q; expected %q", kind, FileKind)
	}
	metadata, err := exactObject(root["metadata"], "metadata", []string{"token", "name"}, "description")
	if err != nil {
		return nil, err
	}
	file := &File{}
	if file.Token, err = text(metadata, "token"); err != nil {
		return nil, fmt.Errorf("metadata.%w", err)
	}
	if file.Name, err = text(metadata, "name"); err != nil {
		return nil, fmt.Errorf("metadata.%w", err)
	}
	if strings.TrimSpace(file.Token) == "" || strings.TrimSpace(file.Name) == "" {
		return nil, errors.New("metadata.token and metadata.name must not be empty")
	}
	if _, ok := metadata["description"]; ok {
		description, err := text(metadata, "description")
		if err != nil {
			return nil, fmt.Errorf("metadata.%w", err)
		}
		file.Description = &description
	}
	// Match the server's authoring ceiling as well as the stored-spec parser.
	spec, err := coreintent.Parse(root["spec"])
	if err != nil {
		return nil, fmt.Errorf("spec: %w", err)
	}
	if spec.Ceiling.MaxDevices > coreintent.MaxDevicesPerIntent {
		return nil, fmt.Errorf("spec: %w: ceiling.maxDevices must be between 1 and %d, got %d",
			coreintent.ErrInvalidSpec, coreintent.MaxDevicesPerIntent, spec.Ceiling.MaxDevices)
	}
	file.Spec = string(root["spec"])
	return file, nil
}

// oneDocument holds the file to exactly one non-empty YAML document. The strict
// conversion below reads only the first document of a stream, so a file holding two
// would have the second dropped without a word. The count is taken by the same YAML
// parser the conversion runs, never by looking for marker text: the parser decides
// where a document ends (a marker followed by a tab, a CR-only line break, a "..."
// end marker), so anything it splits is counted. An empty document is refused too,
// whether it is the only one or follows a trailing "---": a file is one intent.
func oneDocument(raw []byte) error {
	decoder := yamlstream.NewDecoder(bytes.NewReader(raw))
	documents, empty := 0, false
	for {
		var document any
		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("intent file is not valid: %w", err)
		}
		documents++
		empty = empty || document == nil
	}
	switch {
	case documents > 1:
		return fmt.Errorf("intent file holds %d documents; one intent per file", documents)
	case documents == 0 || empty:
		return errors.New("intent file holds no intent; one non-empty document per file")
	}
	return nil
}

// exactObject decodes one JSON object and holds it to exactly its defined keys.
// encoding/json would match a key that differs only in case and ignore an unknown one.
func exactObject(raw json.RawMessage, where string, required []string, optional ...string) (map[string]json.RawMessage, error) {
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return nil, fmt.Errorf("%s must be a mapping", where)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("%s must be a mapping: %w", where, err)
	}
	defined := map[string]bool{}
	for _, key := range required {
		defined[key] = true
		if _, ok := fields[key]; !ok {
			return nil, fmt.Errorf("%s is missing %q", where, key)
		}
	}
	for _, key := range optional {
		defined[key] = true
	}
	var unknown []string
	for key := range fields {
		if !defined[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("%s has unknown key %q", where, unknown[0])
	}
	return fields, nil
}

func text(fields map[string]json.RawMessage, key string) (string, error) {
	var value *string
	if err := json.Unmarshal(fields[key], &value); err != nil || value == nil {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return *value, nil
}

func (a *API) mutate(ctx context.Context, document, field string, vars map[string]any) (*Intent, error) {
	out := map[string]*Intent{}
	if err := a.query(ctx, document, vars, &out); err != nil {
		return nil, err
	}
	if out[field] == nil {
		return nil, errors.New("intent response is missing")
	}
	return out[field], nil
}

func requireToken(token string) error {
	if strings.TrimSpace(token) == "" {
		return errors.New("intent token is required")
	}
	return nil
}

// Create sends the file as a new DRAFT intent.
func (a *API) Create(ctx context.Context, file *File) (*Intent, error) {
	request := map[string]any{"token": file.Token, "name": file.Name, "spec": file.Spec}
	if file.Description != nil {
		request["description"] = *file.Description
	}
	return a.mutate(ctx, createMutation, "createIntent", map[string]any{"request": request})
}

// Edit replaces the draft spec of an existing intent with the file's. It reads the
// intent first and sends the draft digest the server returned, so the replacement is
// refused CONFLICT if the draft changed in between. It is sent once: a CONFLICT is the
// answer, and the caller decides what to do with the newer draft.
//
// Only the spec can be replaced. A file whose token, name or description differs from
// the intent's is refused before anything is changed, rather than having the
// difference dropped.
func (a *API) Edit(ctx context.Context, token string, file *File) (*Intent, error) {
	if err := requireToken(token); err != nil {
		return nil, err
	}
	if file.Token != token {
		return nil, fmt.Errorf("the file is for intent %q, not %q", file.Token, token)
	}
	current, err := a.Get(ctx, token)
	if err != nil {
		return nil, err
	}
	if current.Name != file.Name || deref(current.Description) != deref(file.Description) {
		return nil, errors.New("edit replaces the draft spec only: the file's name or description differs from the intent's, and neither can be changed")
	}
	if current.DraftDigest == nil || *current.DraftDigest == "" {
		return nil, fmt.Errorf("intent %q has no draft digest, so there is no draft to replace", token)
	}
	return a.mutate(ctx, replaceDraftMutation, "replaceIntentDraft", map[string]any{"token": token, "spec": file.Spec, "expectedDraftDigest": *current.DraftDigest})
}

// Publish publishes the draft whose digest is draftDigest. With no digest given it
// reads the intent and publishes the draft the server holds at that moment; an intent
// with no draft digest is refused here, since there is nothing to name.
func (a *API) Publish(ctx context.Context, token, draftDigest string) (*Intent, error) {
	if err := requireToken(token); err != nil {
		return nil, err
	}
	if draftDigest == "" {
		current, err := a.Get(ctx, token)
		if err != nil {
			return nil, err
		}
		if current.DraftDigest == nil || *current.DraftDigest == "" {
			return nil, fmt.Errorf("intent %q has no draft digest, so there is no draft to publish", token)
		}
		draftDigest = *current.DraftDigest
	}
	return a.mutate(ctx, publishMutation, "publishIntent", map[string]any{"token": token, "draftDigest": draftDigest})
}

// Rollback publishes an earlier version again, as the next version.
func (a *API) Rollback(ctx context.Context, token string, version int) (*Intent, error) {
	if err := requireToken(token); err != nil {
		return nil, err
	}
	if version < 1 {
		return nil, fmt.Errorf("--version must name a published version, counting from 1; got %d", version)
	}
	return a.mutate(ctx, rollbackMutation, "rollbackIntent", map[string]any{"token": token, "version": version})
}

// Suspend stops a SHADOW intent. A nil note sends none.
func (a *API) Suspend(ctx context.Context, token string, note *string) (*Intent, error) {
	if err := requireToken(token); err != nil {
		return nil, err
	}
	vars := map[string]any{"token": token}
	if note != nil {
		vars["note"] = *note
	}
	return a.mutate(ctx, suspendMutation, "suspendIntent", vars)
}

// Resume returns a SUSPENDED intent to SHADOW.
func (a *API) Resume(ctx context.Context, token string) (*Intent, error) {
	if err := requireToken(token); err != nil {
		return nil, err
	}
	return a.mutate(ctx, resumeMutation, "resumeIntent", map[string]any{"token": token})
}

// Retire ends an intent for good.
func (a *API) Retire(ctx context.Context, token string) (*Intent, error) {
	if err := requireToken(token); err != nil {
		return nil, err
	}
	return a.mutate(ctx, retireMutation, "retireIntent", map[string]any{"token": token})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
