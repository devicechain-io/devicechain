// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"encoding/json"
	"errors"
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
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	removed, err := checkFailedReplayDocumentMap(doc, strip)
	if err != nil {
		return nil, err
	}
	if removed {
		return json.Marshal(doc)
	}
	return raw, nil
}
