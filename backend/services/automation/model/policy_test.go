// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
)

func decl(vt string, n int64) Declaration {
	if vt == "" {
		return Declaration{Count: n}
	}
	return Declaration{DeclaredValueType: ptr(vt), Count: n}
}

func answerWith(decls ...Declaration) DigestAnswer {
	a := accepted(0)
	a.Declarations = decls
	for _, d := range decls {
		a.MemberCount += d.Count
	}
	return a
}

// TestDeclarationPolicy is the declaration table: what a target's declaration counts publish, and
// what they refuse with.
func TestDeclarationPolicy(t *testing.T) {
	long, str, unset := spec{}, spec{valueType: intent.ValueTypeString, value: "on"}, spec{unset: true}
	cases := []struct {
		name  string
		spec  spec
		decls []Declaration
		want  string // "" publishes
	}{
		{"empty target publishes", long, nil, ""},
		{"every member fits", long, []Declaration{decl("LONG", 5)}, ""},
		{"some members fit", long, []Declaration{decl("", 3), decl("STRING", 2), decl("LONG", 1)}, ""},
		{"undeclared only is KEY_UNDECLARED, not empty", long, []Declaration{decl("", 4)}, CodeKeyUndeclared},
		{"mismatch everywhere", long, []Declaration{decl("STRING", 4)}, CodeDeclaredTypeMismatch},
		{"mismatch on two types", long, []Declaration{decl("STRING", 4), decl("DOUBLE", 1)}, CodeDeclaredTypeMismatch},
		{"undeclared and mismatched is a mismatch", long, []Declaration{decl("", 4), decl("STRING", 1)}, CodeDeclaredTypeMismatch},
		{"mismatched listed before undeclared", long, []Declaration{decl("STRING", 1), decl("", 4)}, CodeDeclaredTypeMismatch},
		{"a STRING intent fits STRING", str, []Declaration{decl("LONG", 4), decl("STRING", 1)}, ""},
		{"an unset value fits any declaration", unset, []Declaration{decl("JSON", 1)}, ""},
		{"an unset value fits nobody undeclared", unset, []Declaration{decl("", 2)}, CodeKeyUndeclared},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := judgeDigest(parsed(t, c.spec), answerWith(c.decls...), DefaultRulings(), intent.MaxDevicesPerIntent)
			if c.want == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			wantCode(t, err, c.want)
		})
	}
}

// TestJudgeDigest is the digest-answer table: the six seam codes, every inconsistency, the
// ceiling, and the precedence between them.
func TestJudgeDigest(t *testing.T) {
	s := parsed(t, spec{maxDevices: 10})
	with := func(f func(*DigestAnswer)) DigestAnswer {
		a := accepted(5)
		f(&a)
		return a
	}
	cases := []struct {
		name       string
		answer     DigestAnswer
		want       string
		targetCode string
	}{
		{"accepted", accepted(5), "", ""},
		{"exactly at the ceiling", accepted(10), "", ""},
		{"over the ceiling", accepted(11), CodeCeilingExceeded, ""},
		{"over the ceiling and undeclared is the ceiling", answerWith(decl("", 11)), CodeCeilingExceeded, ""},
		{"GROUP_NOT_FOUND", rejected(TargetGroupNotFound), CodeTargetRejected, TargetGroupNotFound},
		{"GROUP_NOT_A_DEVICE_GROUP", rejected(TargetGroupNotADeviceGroup), CodeTargetRejected, TargetGroupNotADeviceGroup},
		{"GROUP_NOT_VERSIONED (static)", rejected(TargetGroupNotVersioned), CodeTargetRejected, TargetGroupNotVersioned},
		{"GROUP_VERSION_NOT_FOUND", rejected(TargetGroupVersionNotFound), CodeTargetRejected, TargetGroupVersionNotFound},
		{"PROFILE_VERSION_MISSING", rejected(TargetProfileVersionMissing), CodeTargetRejected, TargetProfileVersionMissing},
		{"TARGET_TOO_LARGE wins over CEILING_EXCEEDED", rejected(TargetTooLarge), CodeTargetRejected, TargetTooLarge},
		{"rejected with no code", DigestAnswer{Rejected: true, ResolvedVersion: 3}, CodeDependencyUnavailable, ""},
		{"rejected with an unknown code", rejected("GROUP_ON_FIRE"), CodeDependencyUnavailable, ""},
		{"another group version", with(func(a *DigestAnswer) { a.ResolvedVersion = 4 }), CodeDependencyUnavailable, ""},
		{"declarations under the count", with(func(a *DigestAnswer) { a.MemberCount = 6 }), CodeDependencyUnavailable, ""},
		{"declarations over the count", with(func(a *DigestAnswer) { a.MemberCount = 4 }), CodeDependencyUnavailable, ""},
		{"a type counted twice", answerWith(decl("LONG", 2), decl("LONG", 3)), CodeDependencyUnavailable, ""},
		{"undeclared counted twice", answerWith(decl("", 2), decl("", 3)), CodeDependencyUnavailable, ""},
		{"a zero count", answerWith(decl("LONG", 5), decl("STRING", 0)), CodeDependencyUnavailable, ""},
		{"an unknown declared type", answerWith(decl("FLOAT", 5)), CodeDependencyUnavailable, ""},
		{"no digest", with(func(a *DigestAnswer) { a.Digest = nil }), CodeDependencyUnavailable, ""},
		{"a code on an accepted answer", with(func(a *DigestAnswer) { a.Code = ptr(TargetTooLarge) }), CodeDependencyUnavailable, ""},
		{"a reason on an accepted answer", with(func(a *DigestAnswer) { a.Reason = ptr("x") }), CodeDependencyUnavailable, ""},
		{"a negative member count", with(func(a *DigestAnswer) { a.MemberCount, a.Declarations = -1, nil }), CodeDependencyUnavailable, ""},
		{"more present than members", with(func(a *DigestAnswer) { a.PresentCount = 6 }), CodeDependencyUnavailable, ""},
		{"more oversize than present", with(func(a *DigestAnswer) { a.PresentCount, a.OversizeCount = 1, 2 }), CodeDependencyUnavailable, ""},
		{"more members than the seam may observe", answerWith(decl("LONG", intent.MaxDevicesPerIntent+1)), CodeDependencyUnavailable, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := judgeDigest(s, c.answer, DefaultRulings(), intent.MaxDevicesPerIntent)
			if c.want == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			e := wantCode(t, err, c.want)
			if e.TargetCode != c.targetCode {
				t.Errorf("targetCode %q, want %q", e.TargetCode, c.targetCode)
			}
		})
	}
}

// TestCeilingRefusalCarriesItsNumbers: the counts are in the extensions, not only the message.
func TestCeilingRefusalCarriesItsNumbers(t *testing.T) {
	e := wantCode(t, judgeDigest(parsed(t, spec{maxDevices: 10}), accepted(11), DefaultRulings(), intent.MaxDevicesPerIntent), CodeCeilingExceeded)
	ext := e.Extensions()
	if ext["memberCount"] != int64(11) || ext["maxDevices"] != int64(10) {
		t.Fatalf("extensions %v", ext)
	}
}

// TestRulingTargetTooLarge flips D5-b: with TargetTooLargeIsRejected false, the seam's
// TARGET_TOO_LARGE is CEILING_EXCEEDED, and it reports no member count, because none was made.
func TestRulingTargetTooLarge(t *testing.T) {
	r := DefaultRulings()
	r.TargetTooLargeIsRejected = false
	e := wantCode(t, judgeDigest(parsed(t, spec{maxDevices: 10}), rejected(TargetTooLarge), r, intent.MaxDevicesPerIntent), CodeCeilingExceeded)
	ext := e.Extensions()
	if _, ok := ext["memberCount"]; ok {
		t.Errorf("a refusal with no count reports memberCount %v", ext["memberCount"])
	}
	if ext["maxDevices"] != int64(10) {
		t.Errorf("extensions %v", ext)
	}
	// The flip touches TARGET_TOO_LARGE only.
	wantCode(t, judgeDigest(parsed(t, spec{}), rejected(TargetGroupNotFound), r, intent.MaxDevicesPerIntent), CodeTargetRejected)
}

func TestKnownTargetCodesAreTheSix(t *testing.T) {
	six := []string{TargetGroupNotFound, TargetGroupNotADeviceGroup, TargetGroupNotVersioned,
		TargetGroupVersionNotFound, TargetProfileVersionMissing, TargetTooLarge}
	seen := map[string]bool{}
	for _, c := range six {
		if !KnownTargetCode(c) || seen[c] {
			t.Errorf("%s", c)
		}
		seen[c] = true
	}
	for _, c := range []string{"", SeamBusy, SeamTimeout, "group_not_found", "UNKNOWN"} {
		if KnownTargetCode(c) {
			t.Errorf("%q is known", c)
		}
	}
}
