// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
)

// foldedConfigMaps returns every spelling of a configuration path. A document
// can carry a case alias beside the canonical spelling, so the first hit is
// insufficient even when the typed decoder would pick a false value last.
func foldedConfigMaps(doc map[string]any, path ...string) []map[string]any {
	if len(path) == 0 {
		return []map[string]any{doc}
	}
	var matches []map[string]any
	for key, value := range doc {
		if child, ok := value.(map[string]any); ok && strings.EqualFold(key, path[0]) {
			matches = append(matches, foldedConfigMaps(child, path[1:]...)...)
		}
	}
	return matches
}

func checkFailedReplayDocumentMap(doc map[string]any, strip bool) (bool, error) {
	removed := false
	for _, messaging := range foldedConfigMaps(doc, "infrastructure", "messaging") {
		for key, value := range messaging {
			if strings.EqualFold(key, "failedEventReplay") {
				if value == true {
					return false, errors.New(config.FailedEventReplayUnavailableMessage)
				}
				if strip {
					delete(messaging, key)
					removed = true
				}
			}
		}
	}
	return removed, nil
}

func refuseFailedReplayValues(values map[string]any) error {
	for key, value := range values {
		if strings.EqualFold(key, "failedEventReplayEnabled") && value == true {
			return errors.New(config.FailedEventReplayUnavailableMessage)
		}
	}
	for _, doc := range foldedConfigMaps(values, "instance", "config") {
		if _, err := checkFailedReplayDocumentMap(doc, false); err != nil {
			return err
		}
	}
	return nil
}

// checkedFailedReplayDocument preserves the original bytes unless asked to
// remove a key that an older pod's strict decoder would reject.
func checkedFailedReplayDocument(raw []byte, strip bool) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	if _, err := refuseFailedReplayDocument(raw); err != nil {
		return nil, err
	}
	if !strip {
		return raw, nil
	}
	return stripFailedReplayMember(raw)
}

// stripFailedReplayMember removes the infrastructure.messaging.failedEventReplay member from
// raw and leaves every other byte as written. It must not re-encode the document: a
// re-encoding through a map sorts keys, and the services' case-folding decoder applies case
// variants of one key in document order, so {"level":"bogus","Level":"info"} loads as info and
// its sorted re-encoding {"Level":"info","level":"bogus"} as bogus. The caller has already
// refused a document with more than one spelling of the setting, so there is at most one
// member to cut.
func stripFailedReplayMember(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var cuts [][2]int64
	if err := failedReplayMemberSpans(dec, nil, &cuts); err != nil {
		return nil, err
	}
	switch len(cuts) {
	case 0:
		return raw, nil
	case 1:
		start, end := cuts[0][0], cuts[0][1]
		if end < 0 {
			end = -end
			for end < int64(len(raw)) && raw[end] != ',' {
				end++
			}
			if end == int64(len(raw)) {
				return nil, errors.New("the instance configuration document is truncated after infrastructure.messaging.failedEventReplay")
			}
			end++ // the comma itself
		}
		out := make([]byte, 0, len(raw))
		out = append(out, raw[:start]...)
		return append(out, raw[end:]...), nil
	}
	return nil, fmt.Errorf("the instance configuration document sets infrastructure.messaging.failedEventReplay %d times", len(cuts))
}

// failedReplayMemberSpans walks a value and records, for every replay member, the byte span
// whose removal leaves valid JSON: the member and the comma that separated it from its
// neighbour.
func failedReplayMemberSpans(dec *json.Decoder, path []string, cuts *[][2]int64) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '[':
		for dec.More() {
			if err := failedReplayMemberSpans(dec, append(path[:len(path):len(path)], "[]"), cuts); err != nil {
				return err
			}
		}
	case '{':
		first := true
		for dec.More() {
			// After '{' or the previous value: a later member's span starts at the comma.
			start := dec.InputOffset()
			tok, err := dec.Token()
			if err != nil {
				return err
			}
			key := tok.(string)
			if len(path) == 2 && strings.EqualFold(path[0], "infrastructure") &&
				strings.EqualFold(path[1], "messaging") && strings.EqualFold(key, "failedEventReplay") {
				var leaf json.RawMessage
				if err := dec.Decode(&leaf); err != nil {
					return err
				}
				end := dec.InputOffset()
				if first && dec.More() {
					// The first member of several has no comma before it: take the one
					// after it instead (marked by a negative end, resolved on raw).
					end = -end
				}
				*cuts = append(*cuts, [2]int64{start, end})
				first = false
				continue
			}
			if err := failedReplayMemberSpans(dec, append(path[:len(path):len(path)], key), cuts); err != nil {
				return err
			}
			first = false
		}
	}
	_, err = dec.Token() // the closing delimiter
	return err
}

// failedReplayScan is what a raw read of a document found of the replay setting.
type failedReplayScan struct {
	// occurrences counts every infrastructure.messaging.failedEventReplay in the
	// document, at every case spelling of every component and counting a repeated key
	// each time it appears.
	occurrences int
	enabled     bool   // any occurrence is true
	nonBoolean  string // the first occurrence that is not true or false, as written
	duplicate   string // the first key repeated verbatim within one object, with its location
}

// scanFailedReplayDocument reads raw JSON as TOKENS, before anything decodes it into a
// map. A map keeps only the last of two identical keys and a case-folding struct
// decoder merges every spelling, so a check that runs on a decoded map can be shown a
// different setting from the one a pod reads: {"failedEventReplay":true,
// "failedEventReplay":false} decodes as false here and as true in a reader that keeps
// the first. Only the token stream still holds every key.
func scanFailedReplayDocument(raw []byte) (failedReplayScan, error) {
	var scan failedReplayScan
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := scan.value(dec, nil); err != nil {
		return failedReplayScan{}, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return failedReplayScan{}, errors.New("the instance configuration document has trailing data after its JSON object")
	}
	return scan, nil
}

func (s *failedReplayScan) value(dec *json.Decoder, path []string) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '[':
		for dec.More() {
			// An array element is never a step of the replay path.
			if err := s.value(dec, append(path[:len(path):len(path)], "[]")); err != nil {
				return err
			}
		}
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			tok, err := dec.Token()
			if err != nil {
				return err
			}
			key := tok.(string)
			if seen[key] && s.duplicate == "" {
				s.duplicate = fmt.Sprintf("%q twice in %s", key, describeConfigPath(path))
			}
			seen[key] = true
			if len(path) == 2 && strings.EqualFold(path[0], "infrastructure") &&
				strings.EqualFold(path[1], "messaging") && strings.EqualFold(key, "failedEventReplay") {
				var leaf json.RawMessage
				if err := dec.Decode(&leaf); err != nil {
					return err
				}
				s.occurrences++
				switch string(bytes.TrimSpace(leaf)) {
				case "true":
					s.enabled = true
				case "false":
				default:
					if s.nonBoolean == "" {
						s.nonBoolean = string(leaf)
					}
				}
				continue
			}
			if err := s.value(dec, append(path[:len(path):len(path)], key)); err != nil {
				return err
			}
		}
	}
	_, err = dec.Token() // the closing delimiter
	return err
}

func describeConfigPath(path []string) string {
	if len(path) == 0 {
		return "the top level of the document"
	}
	return strings.Join(path, ".")
}

// refuseFailedReplayDocument is the raw check every mounted document passes before it
// is decoded, stripped or written. In order: a replay setting that is on is refused
// with the locked-off sentence whatever else is wrong; then a key repeated verbatim; then
// more than one spelling of the setting; then a value the previous release's services
// cannot decode into their bool and so would not start on.
func refuseFailedReplayDocument(raw []byte) (failedReplayScan, error) {
	scan, err := scanFailedReplayDocument(raw)
	if err != nil {
		return failedReplayScan{}, fmt.Errorf("reading the instance configuration document: %w", err)
	}
	switch {
	case scan.enabled:
		return scan, errors.New(config.FailedEventReplayUnavailableMessage)
	case scan.duplicate != "":
		return scan, fmt.Errorf("the instance configuration document has the key %s. A JSON reader keeps only one of "+
			"the two, and which one differs between readers, so the document means different things to dcctl and to "+
			"the services. Remove the repeated key", scan.duplicate)
	case scan.occurrences > 1:
		return scan, fmt.Errorf("the instance configuration document sets infrastructure.messaging.failedEventReplay %d "+
			"times under different spellings. The services match these keys without regard to case, so the spellings "+
			"compete for one setting. Keep one spelling, or remove the setting", scan.occurrences)
	case scan.nonBoolean != "":
		return scan, fmt.Errorf("infrastructure.messaging.failedEventReplay must be true or false and is %s. The "+
			"previous release's services refuse to start on any other value. Remove the setting", scan.nonBoolean)
	}
	return scan, nil
}
