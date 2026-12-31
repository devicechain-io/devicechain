// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	entra = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User","urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"],
		"userName":"lee@example.org","externalId":"42","active":true,"displayName":"Lee",
		"name":{"givenName":"Lee","familyName":"Wu","formatted":"Lee Wu"},
		"emails":[{"type":"work","value":"lee@example.org","primary":true},{"value":"other@example.org"}],
		"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":{}}`
	okta       = `{"externalId":"7","userName":"jo","emails":[{"value":"jo@example.org"}],"id":"ignored","meta":{"version":"old"}}`
	prefix     = `{"externalId":"7","userName":"jo",`
	deactivate = `{"op":"Replace","path":"active","value":"FaLsE"}`
)

func patch(ops string) string {
	return `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[` + ops + `]}`
}

func TestUser(t *testing.T) {
	for _, tc := range []struct{ body, id, email string }{
		{entra, "42", "lee@example.org"},
		{strings.Replace(entra, "{}", `{"department":"Lab","manager":{"value":"u7","displayName":"Bo"}}`, 1), "42", "lee@example.org"},
		{strings.Replace(entra, "{}", `{"department":"Lab","manager":"Bo"}`, 1), "42", "lee@example.org"},
		{okta, "7", "jo@example.org"},
		{okta + strings.Repeat(" ", 65536-len(okta)), "7", "jo@example.org"},
	} {
		u, err := ReadUser([]byte(tc.body))
		if err != nil || u.ExternalID != tc.id || u.Email != tc.email || (tc.id == "42" && (u.Active == nil || !*u.Active || u.Name.GivenName != "Lee")) {
			t.Fatalf("%+v %v", u, err)
		}
	}
}

func TestOptionalNull(t *testing.T) {
	for _, fields := range []string{
		`"displayName":null,"name":null,"emails":null,"active":null,"` + enterprise + `":null`,
		`"name":{"formatted":null,"givenName":null,"familyName":null}`,
	} {
		u, err := ReadUser([]byte(prefix + fields + "}"))
		if err != nil || u != (User{ExternalID: "7", UserName: "jo"}) {
			t.Errorf("%s: %+v %v", fields, u, err)
		}
	}
}

func TestRejectUser(t *testing.T) {
	for name, body := range map[string]string{
		"DuplicateCase": prefix + `"USERNAME":"other"}`,
		"Unknown":       prefix + `"department":"secret"}`,
		"TooLarge":      okta + strings.Repeat(" ", 65537-len(okta)),
		"Missing":       `{"userName":"jo"}`,
		"Nested":        prefix + `"name":{"middleName":"J"}}`,
		"Duplicate":     prefix + `"meta":{"a":1,"\u0061":2}}`,
		"Enterprise":    strings.Replace(entra, "{}", `{"manager":{"roles":[]}}`, 1),
		"ExtensionRole": strings.Replace(entra, "{}", `{"roles":[]}`, 1),
		"Ambiguous":     strings.Replace(entra, "true}", "false}", 1),
		"TwoPrimary":    strings.Replace(entra, `{"value":"other`, `{"primary":true,"value":"other`, 1),
		"Trailing":      okta + "{}",
		"Long":          strings.Replace(okta, "jo", strings.Repeat("\u00fc", 257), 1),
		"Control":       prefix + `"displayName":"a\nb"}`,
		"Deep":          prefix + `"meta":[[[[[[[[]]]]]]]]}`,
		"NullExternal":  `{"userName":"jo","externalId":null}`,
		"NullUserName":  `{"userName":null,"externalId":"7"}`,
		"NullItem":      prefix + `"emails":[{"value":"jo"},null]}`,
		"NullAddress":   prefix + `"emails":[{"value":null}]}`,
		"NullUnknown":   prefix + `"name":{"middleName":null}}`,
		"NullDuplicate": prefix + `"active":null,"ACTIVE":true}`,
		"NullTwice":     prefix + `"name":{"givenName":null,"GivenName":null}}`,
		"Password":      prefix + `"password":"secret"}`,
		"Roles":         prefix + `"roles":[]}`,
		"Entitlements":  prefix + `"entitlements":[]}`,
		"Certificates":  prefix + `"x509Certificates":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if u, err := ReadUser([]byte(body)); !errors.Is(err, ErrValue) || u.ExternalID != "" {
				t.Fatalf("got %+v %v", u, err)
			}
		})
	}
}

func TestPatch(t *testing.T) {
	for ops, active := range map[string]bool{
		deactivate + `,{"op":"add","path":"name.givenName","value":"Jo"},{"op":"remove","path":"displayName"}`: false,
		`{"op":"replace","value":{"active":"True","name":{"formatted":"Jo"},"displayName":"Jo"}}`:              true,
	} {
		got, err := ReadPatch([]byte(patch(ops)))
		if err != nil || len(got) != 3 {
			t.Fatalf("%v %v", got, err)
		}
		fields := map[string]any{}
		for _, change := range got {
			fields[change.Path] = change.Value
		}
		if fields["active"] != active || active && (fields["name.formatted"] != "Jo" || fields["displayname"] != "Jo") ||
			!active && (got[1].Path != "name.givenname" || got[2] != (Change{"remove", "displayname", nil})) {
			t.Fatal(got)
		}
	}
}

func TestRejectPatch(t *testing.T) {
	for name, ops := range map[string]string{
		"Atomic":    deactivate + `,{"op":"remove","path":"userName"}`,
		"Yes":       `{"op":"replace","path":"active","value":"yes"}`,
		"Object":    `{"op":"add","value":{"roles":[]}}`,
		"Count":     strings.Repeat(deactivate+",", 20) + deactivate,
		"Empty":     "",
		"Op":        `{"op":"delete","path":"active"}`,
		"Path":      `{"op":"remove","path":"name.middleName"}`,
		"Duplicate": `{"op":"remove","path":"active","PATH":"displayName"}`,
		"Size":      deactivate + strings.Repeat(" ", 65536),
		"NullAdd":   `{"op":"add","path":"active","value":null}`,
		"NullValue": `{"op":"replace","path":"displayName","value":null}`,
		"NullPart":  `{"op":"replace","value":{"name":{"formatted":null}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := ReadPatch([]byte(patch(ops))); err == nil || got != nil {
				t.Fatalf("got %v %v", got, err)
			}
		})
	}
}

func TestQuery(t *testing.T) {
	for filter, want := range map[string]string{`USERname EQ "Jo\"y"`: `Jo"y`, `externalId eq "7"`: "7", `id eq "7"`: "7", `username eq "a" or "b"`: "", `userName ne "jo"`: ""} {
		got, err := ReadFilter("User", filter)
		if want == "" && !errors.Is(err, ErrFilter) || want != "" && (err != nil || len(got) != 1 || got[0].Value != want) {
			t.Error(filter, got, err)
		}
	}
	if start, count := Page(-2, -1); start != 1 || count != 0 {
		t.Fatal(start, count)
	}
	if start, count := Page(3, 101); start != 3 || count != 100 {
		t.Fatal(start, count)
	}
	for tag, want := range map[string]string{`W/"42"`: "42", `"42"`: "42", "*": "*", "": "", `"*"`: "", `"a","b"`: "", "42": ""} {
		if got, err := ReadIfMatch(tag); got != want || (err == nil) != (want != "" || tag == "") {
			t.Error(tag, got, err)
		}
	}
}

func FuzzReaders(f *testing.F) {
	for _, seed := range []string{entra, okta, patch(deactivate), `userName eq "jo"`, `W/"1"`, "["} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		u, ue := ReadUser([]byte(s))
		ops, pe := ReadPatch([]byte(s))
		predicates, _ := ReadFilter("User", s)
		for _, p := range predicates {
			if utf8.RuneCountInString(p.Value) > 256 {
				t.Fatal("filter length")
			}
		}
		tag, _ := ReadIfMatch(s)
		if len(s) > 65536 && (ue == nil || pe == nil) || len(ops) > 20 || ue == nil && u.ExternalID == "" {
			t.Fatal("request limits")
		}
		for _, op := range ops {
			if str, ok := op.Value.(string); ok && utf8.RuneCountInString(str) > 256 {
				t.Fatal("patch length")
			}
		}
		for _, str := range []string{u.ExternalID, u.UserName, u.DisplayName, u.Email, u.Name.Formatted, u.Name.GivenName, u.Name.FamilyName, tag} {
			if utf8.RuneCountInString(str) > 256 {
				t.Fatal("value length")
			}
		}
	})
}
