// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// Every reader of a mounted document dcctl validates on its way in or out. The raw
// checks below have to hold at each of them, so each case is put through all of them.
var replayDocumentReaders = map[string]func(raw []byte) error{
	"checked":         func(raw []byte) error { _, err := checkedFailedReplayDocument(raw, false); return err },
	"checked+strip":   func(raw []byte) error { _, err := checkedFailedReplayDocument(raw, true); return err },
	"runtime derive":  func(raw []byte) error { _, err := instanceRuntimeDocument(raw); return err },
	"runtime check":   validateInstanceRuntimeDocument,
	"deployed config": func(raw []byte) error { _, err := parseDeployedConfig(raw, "dctest", "dci-dctest-config"); return err },
}

func TestInstanceRuntimeDocumentRefusesTrailingData(t *testing.T) {
	const doc = `{"infrastructure":{"messaging":{"failedEventReplay":false}}}`
	_, err := instanceRuntimeDocument([]byte(doc + " \n\t"))
	require.NoError(t, err, "one object followed by whitespace is valid")
	runtime, err := instanceRuntimeDocument([]byte(doc + "\n{}"))
	require.ErrorContains(t, err, "trailing data after its JSON object")
	require.Nil(t, runtime)
}

// A JSON object decoded into a Go map keeps only the LAST of two identical keys, so a
// check that decodes first cannot see the first one. A document that sets the switch
// true and then false read as false to dcctl, and as true to any reader that keeps the
// first. Refused before decoding, in both orders and when the duplicate is a parent.
func TestReplayDocumentRefusesDuplicateKeys(t *testing.T) {
	for _, tc := range []struct{ name, doc, want string }{
		{"leaf false then true", `{"infrastructure":{"messaging":{"failedEventReplay":false,"failedEventReplay":true}}}`, config.FailedEventReplayUnavailableMessage},
		{"leaf true then false", `{"infrastructure":{"messaging":{"failedEventReplay":true,"failedEventReplay":false}}}`, config.FailedEventReplayUnavailableMessage},
		{"duplicate parent hides true", `{"infrastructure":{"messaging":{"failedEventReplay":true}},"infrastructure":{"secrets":{}}}`, config.FailedEventReplayUnavailableMessage},
		{"duplicate messaging hides true", `{"infrastructure":{"messaging":{"failedEventReplay":true},"messaging":{}}}`, config.FailedEventReplayUnavailableMessage},
		{"leaf false twice", `{"infrastructure":{"messaging":{"failedEventReplay":false,"failedEventReplay":false}}}`, `"failedEventReplay" twice`},
		{"unrelated duplicate", `{"persistence":{"rdb":{}},"persistence":{"rdb":{}}}`, `"persistence" twice`},
		{"duplicate inside an array element", `{"infrastructure":{"egress":{"allowedDestinations":[{"cidr":"a","cidr":"b"}]}}}`, `"cidr" twice`},
	} {
		for reader, read := range replayDocumentReaders {
			t.Run(tc.name+"/"+reader, func(t *testing.T) {
				err := read([]byte(tc.doc))
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.want)
			})
		}
	}
}

// Case folding gives one setting several spellings; two of them at once is a document
// whose meaning depends on which a reader keeps, so it is refused even when every
// spelling says false. One spelling, in any case, is the ordinary stale setting.
func TestReplayDocumentRefusesAmbiguousSpellings(t *testing.T) {
	for _, doc := range []string{
		`{"infrastructure":{"messaging":{"FailedEventReplay":false,"failedEventReplay":false}}}`,
		`{"infrastructure":{"messaging":{"failedEventReplay":false}},"INFRASTRUCTURE":{"MESSAGING":{"failedEventReplay":false}}}`,
		`{"Infrastructure":{"messaging":{"failedEventReplay":false},"Messaging":{"FAILEDEVENTREPLAY":false}}}`,
	} {
		for reader, read := range replayDocumentReaders {
			t.Run(reader, func(t *testing.T) {
				err := read([]byte(doc))
				require.Error(t, err, doc)
				require.Contains(t, err.Error(), "spellings")
			})
		}
	}
	// Mixed-case parents and leaf: a check that walks only the canonical spelling misses it.
	for reader, read := range replayDocumentReaders {
		err := read([]byte(`{"INFRASTRUCTURE":{"Messaging":{"FAILEDEVENTREPLAY":true}}}`))
		require.EqualError(t, err, config.FailedEventReplayUnavailableMessage, reader)
	}
	// The counterweight: one explicit false, however spelled, is accepted and stripped.
	single := []byte(`{"INFRASTRUCTURE":{"Messaging":{"FAILEDEVENTREPLAY":false}},"infrastructure":{"secrets":{}}}`)
	for reader, read := range replayDocumentReaders {
		require.NoError(t, read(single), reader)
	}
	stripped, err := checkedFailedReplayDocument(single, true)
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(stripped)), "failedeventreplay")
	// The runtime entry is derived by its own decode; it strips on its own too, so it is
	// safe whatever document it is handed.
	runtime, err := instanceRuntimeDocument(single)
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(runtime)), "failedeventreplay")
}

// The previous release decodes the switch into a bool and refuses to start on anything
// else, so a string or null in a mounted document is a document its pods cannot read.
func TestReplayDocumentRefusesNonBooleanValues(t *testing.T) {
	for _, value := range []string{`"true"`, `"false"`, `null`, `1`, `{}`, `[]`} {
		doc := `{"infrastructure":{"messaging":{"failedEventReplay":` + value + `}}}`
		for reader, read := range replayDocumentReaders {
			err := read([]byte(doc))
			require.Error(t, err, "%s via %s", value, reader)
			require.Contains(t, err.Error(), "true or false", "%s via %s", value, reader)
		}
	}
}

// The bytes dcctl writes into BOTH entries of the instance Secret, from a document that
// carried a stale explicit false under mixed-case parents, are read by the strict
// service loader, carry no key the frozen previous-release key tree lacks, and carry no
// replay setting at any spelling.
func TestWrittenInstanceEntriesLoadOnTheStrictLoader(t *testing.T) {
	st := composeStateForTest()
	doc, err := composeInstanceConfig(t.Context(), chartForTest(t), authoringValues(st))
	require.NoError(t, err)
	var older map[string]any
	require.NoError(t, json.Unmarshal(doc, &older))
	older["INFRASTRUCTURE"] = map[string]any{"Messaging": map[string]any{"FAILEDeventREPLAY": false}}
	raw, err := json.Marshal(older)
	require.NoError(t, err)

	set, err := prepareInstanceConfigSecrets(st, raw)
	require.NoError(t, err)
	snapshot := loadV130ConfigSnapshot(t)
	for _, key := range []string{instanceConfigSecretKey, instanceRuntimeConfigKey} {
		written := []byte(set.Secrets[0].Data[key])
		require.NotEmpty(t, written, key)
		require.NoError(t, core.LoadConfiguration(written, &config.InstanceConfiguration{}), key)
		var tree map[string]any
		require.NoError(t, json.Unmarshal(written, &tree))
		require.Empty(t, unknownV130ConfigPaths(tree, snapshot.Tree, snapshot.Retired, ""), key)
		scan, err := scanFailedReplayDocument(written)
		require.NoError(t, err, key)
		require.Zero(t, scan.occurrences, "%s still carries a replay setting", key)

		// Negative control: the strict loader actually runs on these bytes. The same
		// document with one unknown sibling of the stripped key is refused.
		tree["infrastructure"].(map[string]any)["messaging"] = map[string]any{"noSuchKeyPlanted": false}
		planted, err := json.Marshal(tree)
		require.NoError(t, err)
		require.Error(t, core.LoadConfiguration(planted, &config.InstanceConfiguration{}), key)
	}
}

// A Secret already in the cluster — written by an older dcctl or supplied by the
// operator under the name dcctl reads — is validated entry by entry before anything is
// written, and a bad entry in EITHER one refuses the run with no write to the cluster.
func TestDeployedInstanceSecretValidatesBothEntriesBeforeWriting(t *testing.T) {
	const instance = "replayraw"
	good := `{"infrastructure":{"secrets":{}}}`
	for _, tc := range []struct {
		name, instance, runtime string
		refuse                  string
	}{
		{"explicit false in instance only", `{"infrastructure":{"messaging":{"failedEventReplay":false}}}`, good, ""},
		{"explicit false in runtime only", good, `{"infrastructure":{"messaging":{"failedEventReplay":false}}}`, ""},
		{"true in instance only", `{"infrastructure":{"messaging":{"failedEventReplay":true}}}`, good, config.FailedEventReplayUnavailableMessage},
		{"true in runtime only", good, `{"Infrastructure":{"MESSAGING":{"failedeventreplay":true}}}`, config.FailedEventReplayUnavailableMessage},
		{"duplicate in instance only", `{"infrastructure":{"messaging":{"failedEventReplay":true,"failedEventReplay":false}}}`, good, config.FailedEventReplayUnavailableMessage},
		{"duplicate in runtime only", good, `{"infrastructure":{"messaging":{"failedEventReplay":true,"failedEventReplay":false}}}`, config.FailedEventReplayUnavailableMessage},
		{"alias in runtime only", good, `{"infrastructure":{"messaging":{"failedEventReplay":false,"FailedEventReplay":false}}}`, "spellings"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: instanceConfigSecretName(instance), Namespace: InstanceNamespace(instance)},
				Data: map[string][]byte{
					instanceConfigSecretKey:  []byte(tc.instance),
					instanceRuntimeConfigKey: []byte(tc.runtime),
				},
			}
			client := fake.NewSimpleClientset(secret)
			_, err := deployedInstanceConfigVia(t.Context(), client, instance)
			if tc.refuse == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.refuse)
			}
			for _, action := range client.Actions() {
				require.Contains(t, []string{"get", "list", "watch"}, action.GetVerb(), "a refused read wrote to the cluster: %v", action)
			}
		})
	}
}

// The values overlay is read with strict YAML, which already refuses a repeated key —
// the duplicate rule above is for the JSON documents, which are not read that way.
func TestValuesOverlayRefusesRepeatedReplayKey(t *testing.T) {
	for _, body := range []string{
		"failedEventReplayEnabled: false\nfailedEventReplayEnabled: true\n",
		"instance:\n  config:\n    infrastructure:\n      messaging:\n        failedEventReplay: true\n        failedEventReplay: false\n",
	} {
		path := writeOverlayFile(t, "values.yaml", body)
		_, err := LoadValuesOverlay([]string{path})
		require.Error(t, err, body)
	}
}

// Stripping the replay key cuts exactly that member, wherever it sits in its object, and leaves
// every other token as written (only whitespace beside the cut may stay): the rest of the
// document is not re-encoded.
func TestStripFailedReplayMemberCutsOnlyTheMember(t *testing.T) {
	for doc, want := range map[string]string{
		`{"infrastructure":{"messaging":{"failedEventReplay":false}}}`:                           `{"infrastructure":{"messaging":{}}}`,
		`{"infrastructure":{"messaging":{ "failedEventReplay" : false , "b":1, "B":2}}}`:         `{"infrastructure":{"messaging":{  "b":1, "B":2}}}`,
		`{"infrastructure":{"messaging":{"z":1,"FailedEventReplay":false,"a":[1,","]}}}`:         `{"infrastructure":{"messaging":{"z":1,"a":[1,","]}}}`,
		`{"infrastructure":{"messaging":{"z":"x","a":2 ,"failedeventreplay":false}},"q":1}`:      `{"infrastructure":{"messaging":{"z":"x","a":2 }},"q":1}`,
		`{"Infrastructure":{"Messaging":{"failedEventReplay":false}},"failedEventReplay":false}`: `{"Infrastructure":{"Messaging":{}},"failedEventReplay":false}`,
		`{"infrastructure":{"level":"bogus","Level":"info"}}`:                                    `{"infrastructure":{"level":"bogus","Level":"info"}}`,
	} {
		got, err := checkedFailedReplayDocument([]byte(doc), true)
		require.NoError(t, err, doc)
		require.Equal(t, want, string(got), doc)
		require.True(t, json.Valid(got), doc)
	}
}
