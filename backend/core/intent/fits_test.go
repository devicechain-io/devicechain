// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"strings"
	"testing"
	"time"
)

// TestFitsIsClassifysDeclarationHalf holds Fits, which publish asks of declaration counts, to the
// answer Classify (and so Diff) gives every row: a member fits exactly when its code is neither
// KEY_UNDECLARED nor DECLARED_TYPE_MISMATCH, whatever it stores. Every declared type, every
// intended value type and unset, against a present and an absent row.
func TestFitsIsClassifysDeclarationHalf(t *testing.T) {
	types := []string{ValueTypeString, ValueTypeLong, ValueTypeDouble, ValueTypeBoolean, ValueTypeJSON}
	texts := map[string]string{
		ValueTypeString: "a", ValueTypeLong: "40", ValueTypeDouble: "1.5", ValueTypeBoolean: "true", ValueTypeJSON: "{}",
	}
	var values []string
	for _, vt := range types {
		values = append(values, `"value":{"valueType":"`+vt+`","value":"`+strings.ReplaceAll(texts[vt], `"`, `\"`)+`"}`)
	}
	values = append(values, `"value":{"unset":true}`)
	declared := []*string{nil}
	for _, vt := range types {
		declared = append(declared, &vt)
	}
	digest, err := ValueDigest(ValueTypeLong, "7")
	if err != nil {
		t.Fatal(err)
	}
	rows := []Row{
		{DeviceID: 1, Token: "d1"},
		{DeviceID: 1, Token: "d1", Present: true, ValueType: ValueTypeLong, ValueDigest: digest},
	}
	checked := 0
	for _, v := range values {
		s := mustParse(t, strings.Replace(validDoc, `"value":{"valueType":"LONG","value":"40"}`, v, 1))
		for _, d := range declared {
			got, err := Fits(s, d)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				row.DeclaredValueType = d
				code, err := Classify(s, row, time.Time{})
				if err != nil {
					t.Fatal(err)
				}
				want := code != CodeKeyUndeclared && code != CodeDeclaredTypeMismatch
				if got != want {
					t.Errorf("value %s, declared %v, present %v: Fits = %v, Classify = %s", v, deref(d), row.Present, got, code)
				}
				checked++
			}
		}
	}
	if checked != len(values)*len(declared)*len(rows) {
		t.Fatalf("checked %d combinations", checked)
	}
	// Both answers occur, so the agreement is not two constants agreeing.
	s := mustParse(t, validDoc)
	long, str := ValueTypeLong, ValueTypeString
	if ok, _ := Fits(s, &long); !ok {
		t.Error("a LONG intent does not fit a member declaring LONG")
	}
	if ok, _ := Fits(s, &str); ok {
		t.Error("a LONG intent fits a member declaring STRING")
	}
	if _, err := Fits(Spec{}, &long); err == nil {
		t.Error("Fits accepted a spec that does not validate")
	}
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}
