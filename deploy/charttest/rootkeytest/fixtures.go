// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package rootkeytest holds the root-key placement contract shared by dcctl and Helm tests.
package rootkeytest

import (
	"encoding/base64"
	"strings"
)

type Case struct {
	Name, Legacy, Runtime string
	Inline                bool
	RefuseEntry           string
}

func FakeKey() string {
	return base64.StdEncoding.EncodeToString(make([]byte, 32))
}

// Cases returns raw documents so JSON escaping, field order and duplicate members survive
// the trip to each validator. Inline cases use Legacy as the authoring input.
func Cases() []Case {
	const legacy = `{"infrastructure":{"secrets":{"rootKey":"@KEY@"}}}`
	const runtime = `{"infrastructure":{"secrets":{}}}`
	cases := []Case{
		{Name: "clean"},
		{Name: "legacy_mixed_case", Legacy: `{"INFRASTRUCTURE":{"Secrets":{"ROOTKEY":"@KEY@"}}}`},
		{Name: "legacy_unicode_escaped", Legacy: `{"Infra\u017ftructure":{"\u017fecrets":{"root\u212aey":"@KEY@"}}}`},
		{Name: "runtime_key", Runtime: legacy, RefuseEntry: "instance-runtime"},
		{Name: "runtime_mixed_case", Runtime: `{"INFRASTRUCTURE":{"Secrets":{"ROOTKEY":"@KEY@"}}}`, RefuseEntry: "instance-runtime"},
		{Name: "runtime_unicode_escaped", Runtime: `{"Infra\u017ftructure":{"\u017fecrets":{"root\u212aey":"@KEY@"}}}`, RefuseEntry: "instance-runtime"},
		{Name: "runtime_duplicate_parent", Runtime: `{"infrastructure":{"secrets":{"rootKey":"@KEY@"},"\u0073ecrets":{}}}`, RefuseEntry: "instance-runtime"},
		{Name: "runtime_separate_case_alias", Runtime: `{"infrastructure":{"Secrets":{"rootKey":"@KEY@"},"secrets":{}}}`, RefuseEntry: "instance-runtime"},
		{Name: "runtime_null_key", Runtime: `{"infrastructure":{"secrets":{"rootKey":null}}}`, RefuseEntry: "instance-runtime"},
		{Name: "runtime_wrong_type", Runtime: `{"infrastructure":{"secrets":{"rootKey":true}}}`, RefuseEntry: "instance-runtime"},
		{Name: "legacy_duplicate_key", Legacy: `{"infrastructure":{"secrets":{"rootKey":"@KEY@","root\u004bey":"@KEY@"}}}`, RefuseEntry: "instance"},
		{Name: "legacy_case_alias", Legacy: `{"infrastructure":{"secrets":{"rootKey":"@KEY@","ROOTKEY":"@KEY@"}}}`, RefuseEntry: "instance"},
		{Name: "legacy_wrong_type", Legacy: `{"infrastructure":{"secrets":{"rootKey":true}}}`, RefuseEntry: "instance"},
		{Name: "inline_clean", Legacy: legacy, Inline: true},
		{Name: "inline_escaped_canonical", Legacy: `{"infrastructure":{"secrets":{"root\u004bey":"@KEY@"}}}`, Inline: true},
		{Name: "inline_wrong_case", Legacy: `{"infrastructure":{"secrets":{"ROOTKEY":"@KEY@"}}}`, Inline: true, RefuseEntry: "instance"},
		{Name: "inline_case_alias", Legacy: `{"infrastructure":{"secrets":{"rootKey":"@KEY@","root\u212aey":"@KEY@"}}}`, Inline: true, RefuseEntry: "instance"},
	}
	key := FakeKey()
	for i := range cases {
		c := &cases[i]
		if c.Inline {
			c.Legacy = strings.ReplaceAll(c.Legacy, "@KEY@", key)
			continue
		}
		if c.Legacy == "" {
			c.Legacy = legacy
		}
		if c.Runtime == "" {
			c.Runtime = runtime
		}
		c.Legacy = externalDocument(c.Legacy, key)
		c.Runtime = externalDocument(c.Runtime, key)
	}
	return cases
}

func externalDocument(doc, key string) string {
	// Keep the raw fixture members intact and supply the endpoints dcctl's service loader requires.
	const endpoints = `{"Infrastructure":{"nats":{"hostname":"nats","port":4222},"userManagement":{"hostname":"users","port":8080}},`
	return endpoints + strings.ReplaceAll(doc[1:], "@KEY@", key)
}
