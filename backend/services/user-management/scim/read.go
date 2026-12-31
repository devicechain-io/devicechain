// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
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
	if len(body) > 64<<10 {
		return nil
	}
	return decode(body)
}

func decode(body []byte) object {
	if !utf8.Valid(body) {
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
		list := []any{}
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
			if item == (null{}) && key != "members" {
				if !(key == "$ref" || depth == 0 && slices.Contains(optionalFields, key) ||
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

func stringFields(v any, fields ...string) object {
	n := attributes(v, fields...)
	for key := range n {
		if !n.optionalString(key) {
			return nil
		}
	}
	return n
}

// Enterprise attributes are accepted only as profile echoes, never provisioned.
func enterpriseFields(v any) bool {
	m := attributes(v, "employeenumber", "costcenter", "organization", "division", "department", "manager")
	if m == nil {
		return false
	}
	if manager := m["manager"]; !m.optionalString("manager") {
		if stringFields(manager, "value", "$ref", "displayname") == nil {
			return false
		}
		delete(m, "manager")
	}
	for key := range m {
		if !m.optionalString(key) {
			return false
		}
	}
	return true
}

func ReadUser(body []byte) (User, error) {
	return readUser(attributes(read(body), userFields...), false)
}

// ReadUserWrite validates server-owned echoes. PUT may omit the immutable subject.
func ReadUserWrite(body []byte, id string) (User, error) {
	m := read(body)
	if m == nil || m["schemas"] == nil {
		return User{}, ErrSyntax
	}
	if err := checkID(m, id); err != nil {
		return User{}, err
	}
	if groups, present := m["groups"]; present {
		if list, ok := groups.([]any); !ok || len(list) != 0 {
			return User{}, ErrValue
		}
		delete(m, "groups")
	}
	m = attributes(m, userFields...)
	u, err := readUser(m, id != "")
	if err == nil && id != "" && u.Active == nil {
		return User{}, ErrValue
	}
	return u, err
}

func readUser(m object, replace bool) (User, error) {
	u := User{ExternalID: m.text("externalid"), UserName: m.text("username"), DisplayName: m.text("displayname")}
	if !m.optionalString("displayname") || strings.TrimSpace(u.UserName) == "" || !schemas(m["schemas"], core) {
		return User{}, ErrValue
	}
	if (!replace || m["externalid"] != nil) && strings.TrimSpace(u.ExternalID) == "" {
		return User{}, ErrValue
	}
	if ext := m[strings.ToLower(enterprise)]; ext != nil && !enterpriseFields(ext) {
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
		n := stringFields(v, nameParts...)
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
			// Some providers write the parts of a name as "name.givenName" here, too.
			values = attributes(o["value"], "name", "active", "displayname", "username", "externalid", "id",
				"name.formatted", "name.givenname", "name.familyname")
			if len(values) == 0 || op == "remove" {
				return nil, ErrValue
			}
		}
		if v := values["name"]; v != nil && o["path"] == nil {
			n := stringFields(v, nameParts...)
			if len(n) == 0 {
				return nil, ErrValue
			}
			delete(values, "name")
			for field, item := range n {
				values["name."+field] = item
			}
		}
		for key, value := range values {
			if op == "remove" && (key == "externalid" || key == "username" || key == "id") {
				return nil, ErrMutability
			}
			if !slices.Contains([]string{"id", "username", "externalid", "active", "displayname", "name.formatted", "name.givenname", "name.familyname"}, key) {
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

const quoted = `"(?:[^"\\]|\\.)*"`

var (
	filter = regexp.MustCompile(`(?i)^ *([a-z]+) +eq +(` + quoted + `)(.*)$`)
	tag    = regexp.MustCompile(`^[ \t]*(?:W/)?"([!#-~]+)"[ \t]*$`)
)

type Predicate struct{ Field, Value string }

// ReadFilter preserves opaque values and repeated fields for intersection before paging.
func ReadFilter(resource, s string) ([]Predicate, error) {
	if len(s) > 4096 || !utf8.ValidString(s) {
		return nil, ErrFilter
	}
	var predicates []Predicate
	for {
		match := filter.FindStringSubmatch(s)
		if match == nil {
			return nil, ErrFilter
		}
		field := strings.ToLower(match[1])
		var value string
		if !(field == "id" || field == "externalid" || resource == "User" && field == "username" ||
			resource == "Group" && field == "displayname") || json.Unmarshal([]byte(match[2]), &value) != nil || !valid(value) {
			return nil, ErrFilter
		}
		predicates = append(predicates, Predicate{field, value})
		rest := strings.Trim(match[3], " ")
		if rest == "" {
			return predicates, nil
		}
		if len(predicates) == 2 || match[3][0] != ' ' || !strings.HasPrefix(strings.ToLower(rest), "and ") {
			return nil, ErrFilter
		}
		s = rest[4:]
	}
}

type Projection map[string]bool

func ReadProjection(resource string, q url.Values) (Projection, error) {
	fields := []string{"externalid", "displayname", "meta"}
	switch resource {
	case "Group":
		fields = append(fields, "members")
	case "User":
		fields = append(fields, "username", "active", "emails")
	default:
		return nil, ErrValue
	}
	p := Projection{"id": true, "schemas": true}
	include, exclude := q.Has("attributes"), q.Has("excludedAttributes")
	for _, key := range fields {
		p[key] = !include
	}
	for _, key := range []string{"attributes", "excludedAttributes"} {
		if !q.Has(key) {
			continue
		}
		if include && exclude || len(q[key]) != 1 || len(q.Get(key)) > 1024 {
			return nil, ErrValue
		}
		for part := range strings.SplitSeq(q.Get(key), ",") {
			name := strings.ToLower(strings.TrimSpace(part))
			if _, ok := p[name]; !ok {
				return nil, ErrValue
			}
			p[name] = include || name == "schemas" || name == "id"
		}
	}
	return p, nil
}

// Includes lets the caller skip reading members before building a Group.
func (p Projection) Includes(name string) bool { return p[strings.ToLower(name)] }

// Apply projects a single resource in place, before list wrapping.
func (p Projection) Apply(doc object) object {
	for key := range doc {
		if !p.Includes(key) {
			delete(doc, key)
		}
	}
	return doc
}

// ApplyList projects each resource while retaining the page metadata.
func (p Projection) ApplyList(list object) object {
	for _, doc := range list["Resources"].([]object) {
		p.Apply(doc)
	}
	return list
}

func Page(start, count int) (int, int) {
	return max(1, start), min(maxResults, max(0, count))
}

// ReadIfMatch returns the opaque tag without quotes or weakness prefix.
// Empty means absent. Reserve * for the unquoted wildcard.
func ReadIfMatch(s string) (string, error) {
	if s == "" || strings.Trim(s, " \t") == "*" {
		return strings.Trim(s, " \t"), nil
	}
	if m := tag.FindStringSubmatch(s); m != nil && m[1] != "*" && valid(m[1]) {
		return m[1], nil
	}
	return "", ErrSyntax
}
