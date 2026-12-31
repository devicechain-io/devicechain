// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrValue  Error = "invalidValue"
	ErrFilter Error = "invalidFilter"

	core       = "urn:ietf:params:scim:schemas:core:2.0:User"
	enterprise = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	patchOp    = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	maxResults = 100
)

type object map[string]any

var (
	optionalFields = []string{"displayname", "active", "name", "emails", strings.ToLower(enterprise)}
	userFields     = append([]string{"schemas", "externalid", "username", "id", "meta"}, optionalFields...)
	nameParts      = []string{"formatted", "givenname", "familyname"}
	emailFields    = []string{"value", "primary", "type", "display"}
)

func valid(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= 256 && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Decode before binding fields so even ignored metadata obeys the structural limits.
func read(body []byte) object {
	if len(body) > 64<<10 || !utf8.Valid(body) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	root, _ := token(d, 0, "").(object)
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	return root
}

// Keep an explicit null distinct from a failed decode until its key is known.
type null struct{}

func token(d *json.Decoder, depth int, parent string) any {
	v, err := d.Token()
	if err != nil {
		return nil
	}
	switch v {
	case nil:
		return null{}
	case json.Delim('{'), json.Delim('['):
		if depth >= 8 {
			return nil
		}
		isObject := v == json.Delim('{')
		fields := object{}
		var list []any
		for d.More() {
			var key string
			if isObject {
				name, err := d.Token()
				s, ok := name.(string)
				key = strings.ToLower(s)
				if _, duplicate := fields[key]; err != nil || !ok || !valid(s) || duplicate {
					return nil
				}
			}
			item := token(d, depth+1, key)
			if item == nil {
				return nil
			}
			if item == (null{}) {
				if !(depth == 0 && slices.Contains(optionalFields, key) ||
					depth == 1 && parent == "name" && slices.Contains(nameParts, key)) {
					return nil
				}
				item = nil
			}
			if isObject {
				fields[key] = item
			} else {
				list = append(list, item)
			}
		}
		if _, err := d.Token(); err != nil {
			return nil
		}
		if isObject {
			return fields
		}
		return list
	}
	if s, ok := v.(string); ok && !valid(s) {
		return nil
	}
	return v
}

func attributes(v any, allowed ...string) object {
	m, _ := v.(object)
	for key := range m {
		if !slices.Contains(allowed, key) {
			return nil
		}
	}
	return m
}

func schemas(v any, required string) bool {
	if v == nil {
		return true
	}
	a, _ := v.([]any)
	return len(a) == 1 && a[0] == required || required == core && len(a) == 2 &&
		((a[0] == core && a[1] == enterprise) || (a[1] == core && a[0] == enterprise))
}

type Name struct{ Formatted, GivenName, FamilyName string }
type User struct {
	ExternalID, UserName, DisplayName, Email string
	Name                                     Name
	Active                                   *bool
}

func (m object) text(key string) string {
	s, _ := m[key].(string)
	return s
}

func (m object) optionalString(k string) bool {
	_, ok := m[k].(string)
	return ok || m[k] == nil
}

func nameFields(v any) object {
	n := attributes(v, nameParts...)
	for key := range n {
		if !n.optionalString(key) {
			return nil
		}
	}
	return n
}

func ReadUser(body []byte) (User, error) {
	m := attributes(read(body), userFields...)
	u := User{ExternalID: m.text("externalid"), UserName: m.text("username"), DisplayName: m.text("displayname")}
	if !m.optionalString("displayname") || strings.TrimSpace(u.ExternalID) == "" || strings.TrimSpace(u.UserName) == "" || !schemas(m["schemas"], core) {
		return User{}, ErrValue
	}
	if ext := m[strings.ToLower(enterprise)]; ext != nil && attributes(ext) == nil {
		return User{}, ErrValue
	}
	if v := m["active"]; v != nil {
		b, ok := v.(bool)
		if !ok {
			return User{}, ErrValue
		}
		u.Active = &b
	}
	if v := m["name"]; v != nil {
		n := nameFields(v)
		if n == nil {
			return User{}, ErrValue
		}
		u.Name = Name{n.text("formatted"), n.text("givenname"), n.text("familyname")}
	}
	if v := m["emails"]; v != nil {
		list, _ := v.([]any)
		for _, item := range list {
			e := attributes(item, emailFields...)
			address := e.text("value")
			primary, ok := e["primary"].(bool)
			if !e.optionalString("type") || !e.optionalString("display") || strings.TrimSpace(address) == "" || !ok && e["primary"] != nil {
				return User{}, ErrValue
			}
			if primary || len(list) == 1 {
				if u.Email != "" {
					return User{}, ErrValue
				}
				u.Email = address
			}
		}
		if u.Email == "" {
			return User{}, ErrValue
		}
	}
	return u, nil
}

// Change uses lower-case paths and operations. A remove carries a nil value.
type Change struct {
	Op, Path string
	Value    any
}

func patchValue(key string, value any) any {
	if key == "active" {
		switch v := value.(type) {
		case bool:
			return v
		case string:
			switch strings.ToLower(v) {
			case "true":
				return true
			case "false":
				return false
			}
		}
		return nil
	}
	if s, ok := value.(string); ok {
		return s
	}
	return nil
}

func ReadPatch(body []byte) ([]Change, error) {
	m := attributes(read(body), "schemas", "operations")
	ops, _ := m["operations"].([]any)
	if !schemas(m["schemas"], patchOp) || len(ops) == 0 || len(ops) > 20 {
		return nil, ErrValue
	}
	var changes []Change
	for _, raw := range ops {
		o := attributes(raw, "op", "path", "value")
		op := strings.ToLower(o.text("op"))
		path := strings.ToLower(o.text("path"))
		values := object{path: o["value"]}
		if op != "add" && op != "replace" && op != "remove" {
			return nil, ErrValue
		}
		if o["path"] == nil {
			values = attributes(o["value"], "name", "active", "displayname")
			if len(values) == 0 || op == "remove" {
				return nil, ErrValue
			}
		}
		if v := values["name"]; v != nil && o["path"] == nil {
			n := nameFields(v)
			if len(n) == 0 {
				return nil, ErrValue
			}
			delete(values, "name")
			for field, item := range n {
				values["name."+field] = item
			}
		}
		for key, value := range values {
			if !slices.Contains([]string{"active", "displayname", "name.formatted", "name.givenname", "name.familyname"}, key) {
				return nil, ErrValue
			}
			if op != "remove" {
				value = patchValue(key, value)
			}
			if (op == "remove") != (value == nil) {
				return nil, ErrValue
			}
			changes = append(changes, Change{op, key, value})
		}
	}
	return changes, nil
}

var (
	filter = regexp.MustCompile(`(?i)^ *(username|externalid) +eq +(".*") *$`)
	tag    = regexp.MustCompile(`^[ \t]*(?:W/)?"([!#-~]+)"[ \t]*$`)
)

func ReadFilter(s string) (string, string, error) {
	var value string
	match := filter.FindStringSubmatch(s)
	if match == nil || !utf8.ValidString(s) || json.Unmarshal([]byte(match[2]), &value) != nil || !valid(value) {
		return "", "", ErrFilter
	}
	return strings.ToLower(match[1]), value, nil
}

func Page(start, count int) (int, int) {
	return max(1, start), min(maxResults, max(0, count))
}

// ReadIfMatch returns the opaque tag without quotes or weakness prefix.
func ReadIfMatch(s string) (string, error) {
	if m := tag.FindStringSubmatch(s); m != nil && valid(m[1]) {
		return m[1], nil
	}
	return "", ErrValue
}
