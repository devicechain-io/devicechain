// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	fixtureID = "00000000-0000-4000-8000-000000000001"
	device    = "device/" + fixtureID + ".json"
	rule      = "notification_rule/" + fixtureID + ".json"
)

func document(kind, fields string) string {
	return fmt.Sprintf(`{"entityType":%q,"entity":{"id":{"entityType":%q,"id":%q},%s}}`, kind, kind, fixtureID, fields)
}

func put(t *testing.T, dir, path, body string) {
	t.Helper()
	name := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func refused(t *testing.T, dir, reason string) {
	t.Helper()
	items, err := Read(dir)
	problems, ok := err.(Problems)
	if items != nil || !ok || problems[reason] == 0 {
		t.Fatalf("got %d items, %v; want refusal %s", len(items), err, reason)
	}
}

func TestDeviceRepeat(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, document("DEVICE", `"deviceData":{"configuration":{"type":"demo","type":"demo"}},
		"count":9007199254740993`))
	items, err := Read(dir)
	if err != nil || len(items) != 1 {
		t.Fatalf("device with equal repeated type refused: %v", err)
	}
	item := items[0]
	entity := item.Doc["entity"].(map[string]any)
	if item.Kind != "DEVICE" || item.ID != fixtureID || entity["count"] != json.Number("9007199254740993") {
		t.Fatal("lost device identity or exact number")
	}
}

func TestRuleRepeat(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, rule, document("NOTIFICATION_RULE",
		`"triggerConfig":{"triggerType":"demo","other":true,"trigger\u0054ype":"d\u0065mo"}`))
	if items, err := Read(dir); err != nil || len(items) != 1 {
		t.Fatalf("rule with equal decoded strings refused: %v", err)
	}
}

func TestConflictingRepeat(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, document("DEVICE", `"deviceData":{"configuration":{"type":"a","type":"b"}}`))
	refused(t, dir, invalid)
}

func TestOtherRepeats(t *testing.T) {
	for _, fields := range []string{
		`"deviceData":{"configuration":{"type":"a","type":"a","type":"a"}}`,
		`"deviceData":{"configuration":{"type":1,"type":1}}`,
		`"deviceData":{"configuration":{"type":null,"type":null}}`,
		`"deviceData":{"configuration":{"type":"","type":false}}`,
		`"deviceData":{"configuration":[{"type":"a","type":"a"}]}`,
		`"deviceData/configuration":{"type":"a","type":"a"}`,
		`"deviceData":{"configuration":{"type":"a","type":"a","x":1,"x":1}}`,
		`"nested":[{"x":1,"\u0078":1}]`,
		`"triggerConfig":{"triggerType":"a","triggerType":"a"}`,
		`"id":{}`,
	} {
		if _, why := decode([]byte(document("DEVICE", fields)), "DEVICE", fixtureID, 64); why != invalid {
			t.Errorf("unexpected duplicate accepted in %s", fields)
		}
	}
	dir := t.TempDir()
	put(t, dir, rule, document("NOTIFICATION_RULE", `"triggerConfig":{"triggerType":"a","triggerType":"b"}`))
	refused(t, dir, invalid)
}

func TestDocuments(t *testing.T) {
	good := document("DEVICE", `"name":"canary"`)
	for _, body := range []string{
		"", "null", "[]", "{", good + "{}", good + " null", good + " !",
		strings.Replace(good, "canary", string([]byte{0xff}), 1),
		strings.Replace(good, "canary", "bad\ntext", 1),
		strings.Replace(good, "DEVICE", "ASSET", 1),
		strings.Replace(good, "DEVICE", "ASSET", 2),
		strings.Replace(good, `"entityType":"DEVICE","id"`, `"entityType":"ASSET","id"`, 1),
		strings.Replace(good, fixtureID, "canary", 1),
		strings.Replace(good, "entityType", "EntityType", 1),
		strings.Replace(good, "id", "ID", 1),
	} {
		if _, reason := decode([]byte(body), "DEVICE", fixtureID, 64); reason == "" {
			t.Errorf("accepted malformed document or identity: %q", body)
		}
	}
	dir := t.TempDir()
	put(t, dir, "asset/"+fixtureID+".json", good)
	refused(t, dir, mismatch)
}

func TestLimits(t *testing.T) {
	dir := t.TempDir()
	body := document("DEVICE", `"value":[[1]]`)
	put(t, dir, device, body)
	put(t, dir, rule, document("NOTIFICATION_RULE", `"value":true`))
	second, err := os.Stat(filepath.Join(dir, rule))
	if err != nil {
		t.Fatal(err)
	}
	size := int(second.Size())
	exact := limits{2, size, len(body) + size, 4}
	if items, err := read(dir, exact); err != nil || len(items) != 2 {
		t.Fatalf("exact limits: %v", err)
	}
	for _, b := range []limits{
		{1, size, exact.total, 4},
		{2, size - 1, exact.total, 4},
		{2, size, exact.total - 1, 4},
		{2, size, exact.total, 3},
	} {
		if items, err := read(dir, b); items != nil || err == nil {
			t.Errorf("accepted over budget: %+v", b)
		}
	}
}

func TestSafeProblems(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "canary/place.json", "canary")
	put(t, dir, "device/canary.json", "canary")
	put(t, dir, device, document("DEVICE", `"canary":"canary","canary":1`))
	put(t, dir, rule, document("NOTIFICATION_RULE", `"name":"canary"`))
	refused(t, dir, invalid)
	items, err := Read(dir)
	problems := err.(Problems)
	if len(problems) != 2 || problems[unknown] != 2 || problems[invalid] != 1 {
		t.Fatal("lost refusal counts")
	}
	if strings.Contains(fmt.Sprintf("%v %#v %v", err, err, items), "canary") {
		t.Fatal("checkout data leaked")
	}
	refused(t, filepath.Join(dir, "canary", "absent"), unreadable)
	valid := t.TempDir()
	put(t, valid, device, document("DEVICE", `"name":"canary"`))
	docs, err := Read(valid)
	raw, encodeErr := json.Marshal(docs)
	if err != nil || encodeErr != nil || strings.Contains(fmt.Sprintf("%v %#v %s", docs, docs, raw), "canary") {
		t.Fatal("item formatting disclosed a field")
	}
}

func TestLayout(t *testing.T) {
	dir := t.TempDir()
	refused(t, dir, "empty")
	put(t, dir, device, document("DEVICE", `"value":null`))
	refused(t, dir+"/device/..", unsafePath)
	put(t, dir, "device/deeper/"+fixtureID+".json", "{}")
	refused(t, dir, unsafePath)
}

func TestCheckoutRejectsDriveRelativePaths(t *testing.T) {
	// Exercise drive semantics even on hosts where VolumeName returns "".
	for _, dir := range []string{"C:../outside", "C:export", "C:", "C:/export/../outside"} {
		if !unsafeCheckoutPath(dir, "C:") {
			t.Errorf("accepted %q", dir)
		}
	}
	if unsafeCheckoutPath("C:/export", "C:") {
		t.Error("refused absolute path")
	}
	if runtime.GOOS == "windows" {
		for _, dir := range []string{"C:../outside", `C:..\outside`, "C:export", "C:"} {
			refused(t, dir, unsafePath)
		}
	}
}

func TestLinks(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, document("DEVICE", `"value":false`))
	link := filepath.Join(t.TempDir(), "checkout")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip("test requires symbolic link support")
	}
	refused(t, link, unsafePath)
	refused(t, filepath.Join(link, "device"), unsafePath)
	parent := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "device"), filepath.Join(parent, "device")); err != nil {
		t.Fatal(err)
	}
	refused(t, parent, unsafePath)
	files := t.TempDir()
	if err := os.Mkdir(filepath.Join(files, "device"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, device), filepath.Join(files, device)); err != nil {
		t.Fatal(err)
	}
	refused(t, files, unsafePath)
}
