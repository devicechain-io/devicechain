// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

const (
	groupSchema = schemasCore + "Group"
	// MaxGroupBody allows 100 members with echoed display names and references.
	MaxGroupBody = 1 << 20
	maxMembers   = 100
	maxGroupOps  = 100
)

type Group struct {
	DisplayName, ExternalID string
	ExternalIDSet           bool
	Members                 []string
}

func groupBody(body []byte) (object, error) {
	if len(body) > MaxGroupBody {
		return nil, ErrTooLarge
	}
	m := decode(body)
	if m == nil {
		return nil, ErrSyntax
	}
	return m, nil
}

func checkID(m object, id string) error {
	if echo, ok := m["id"]; ok && (id == "" || echo != id) {
		return ErrMutability
	}
	return nil
}

// ReadGroup takes an empty id for POST. PUT requires the complete membership;
// only an explicit [] represents an empty replacement.
func ReadGroup(body []byte, id string) (Group, error) {
	m, err := groupBody(body)
	if err != nil {
		return Group{}, err
	}
	m = attributes(m, "schemas", "id", "meta", "externalid", "displayname", "members")
	if m["schemas"] == nil || !schemas(m["schemas"], groupSchema) {
		return Group{}, ErrSyntax
	}
	if err := checkID(m, id); err != nil {
		return Group{}, err
	}
	g := Group{DisplayName: m.text("displayname"), ExternalID: m.text("externalid")}
	_, g.ExternalIDSet = m["externalid"]
	if strings.TrimSpace(g.DisplayName) == "" || !m.optionalString("externalid") {
		return Group{}, ErrValue
	}
	if m["members"] != nil || id != "" {
		budget := maxMembers
		g.Members, err = memberIDs(m["members"], &budget)
		if err != nil {
			return Group{}, err
		}
	}
	return g, nil
}

// memberIDs reads members by their value alone. A client echoes back the address we gave in $ref,
// so a string there is accepted and not looked at: the value is resolved to a user of this
// directory whatever the address says. A member that says it is a group is refused.
func memberIDs(value any, remaining *int) ([]string, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, ErrValue
	}
	if len(list) > *remaining {
		return nil, ErrTooLarge
	}
	*remaining -= len(list)
	ids := make([]string, 0, len(list))
	for _, item := range list {
		m := attributes(item, "value", "type", "display", "$ref")
		id := m.text("value")
		if strings.TrimSpace(id) == "" || !m.optionalString("display") || !m.optionalString("$ref") ||
			m["type"] != nil && !strings.EqualFold(m.text("type"), "User") {
			return nil, ErrValue
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// GroupChange is one ordered rename, add, remove, replace or clear.
// Filtered removes require an existing edge in the write transaction.
type GroupChange struct {
	Op, DisplayName string
	Members         []string
	Filtered        bool
}

var memberPath = regexp.MustCompile(`(?i)^members\[ *value +eq +(` + quoted + `) *\]$`)

func ReadGroupPatch(body []byte, id string) ([]GroupChange, error) {
	m, err := groupBody(body)
	if err != nil {
		return nil, err
	}
	m = attributes(m, "schemas", "operations")
	ops, _ := m["operations"].([]any)
	if m["schemas"] == nil || !schemas(m["schemas"], patchOp) || len(ops) == 0 {
		return nil, ErrSyntax
	}
	if len(ops) > maxGroupOps {
		return nil, ErrTooLarge
	}
	remaining := maxMembers
	var changes []GroupChange
	for _, raw := range ops {
		o := attributes(raw, "op", "path", "value")
		op := strings.ToLower(o.text("op"))
		path := o.text("path")
		value := o["value"]
		if op != "add" && op != "replace" && op != "remove" {
			return nil, ErrSyntax
		}
		if strings.EqualFold(path, "externalId") {
			return nil, ErrMutability
		}
		if op == "remove" && value == nil {
			if strings.EqualFold(path, "members") {
				changes = append(changes, GroupChange{Op: "clear"})
				continue
			}
			match := memberPath.FindStringSubmatch(path)
			var target string
			if match == nil || json.Unmarshal([]byte(match[1]), &target) != nil || !valid(target) || strings.TrimSpace(target) == "" {
				return nil, ErrPath
			}
			remaining--
			if remaining < 0 {
				return nil, ErrTooLarge
			}
			changes = append(changes, GroupChange{Op: "remove", Members: []string{target}, Filtered: true})
			continue
		}
		fields := object{strings.ToLower(path): value}
		if o["path"] == nil && op == "replace" {
			if obj, ok := value.(object); ok && obj["externalid"] != nil {
				return nil, ErrMutability
			}
			fields = attributes(value, "id", "displayname", "members")
			if err := checkID(fields, id); err != nil {
				return nil, err
			}
			delete(fields, "id")
		}
		if len(fields) == 0 || len(attributes(fields, "displayname", "members")) == 0 {
			return nil, ErrPath
		}
		if _, rename := fields["displayname"]; rename {
			name := fields.text("displayname")
			if op != "replace" || strings.TrimSpace(name) == "" {
				return nil, ErrValue
			}
			changes = append(changes, GroupChange{Op: "rename", DisplayName: name})
		}
		if v, ok := fields["members"]; ok {
			ids, err := memberIDs(v, &remaining)
			if err != nil {
				return nil, err
			}
			if len(ids) == 0 && op != "replace" {
				return nil, ErrValue
			}
			changes = append(changes, GroupChange{Op: op, Members: ids})
		}
	}
	return changes, nil
}
