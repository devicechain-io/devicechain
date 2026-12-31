// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

const pumpBody = `{"key":"p1","label":"Feed","kind":"pump","floorKey":"g","roomKey":"a","base":[1,2,1],"yawDegrees":90,"size":[0.1,10,2],` +
	`"binding":{"device":{"id":"42","token":"motor"},"metricKey":"rpm.avg","thresholds":[{"value":0,"level":"warning"},{"value":2,"level":"normal"}],"staleAfterSeconds":60}}`

func equipmentDoc(raw string, bodies ...string) string {
	head := strings.Replace(raw, `"schemaVersion":1`, `"schemaVersion":3`, 1)
	return strings.TrimSuffix(head, "}") + `,"equipment":[` + strings.Join(bodies, ",") + `]}`
}

func TestEquipmentRoundTrip(t *testing.T) {
	tank := strings.NewReplacer(`"p1"`, `"t1"`, `"pump"`, `"tank"`, `"g"`, `"upper"`, `"a"`, `"b"`,
		`"thresholds"`, `"min":-2,"max":0,"onAt":0,"thresholds"`, `"staleAfterSeconds":60`, `"staleAfterSeconds":86400`).Replace(pumpBody)
	raw := equipmentDoc(string(planBytes(t, twoFloors(t, planWith(squareRoom)))), pumpBody, tank)
	raw = strings.Replace(raw, `"schemaVersion":2`, `"schemaVersion":3`, 1)
	raw = strings.Replace(raw, "[1,2,1]", "[4.0004,2.0005,1.0004]", 1)
	plan, doc, err := readBuildingDocument([]byte(raw), true)
	require.NoError(t, err)
	require.Contains(t, string(doc), `"base":[4,2.001,1]`)
	require.Contains(t, string(doc), `"onAt":1`)
	require.Contains(t, string(doc), `"onAt":0`)
	require.Contains(t, string(doc), `"metricKey":"rpm.avg"`)
	require.Equal(t, doc, planBytes(t, *plan))
	_, again, err := readBuildingDocument(doc, false)
	require.NoError(t, err)
	require.Equal(t, doc, again)
}

func TestEquipmentShape(t *testing.T) {
	for _, kind := range []string{"pump", "fan", "valve"} {
		_, _, err := readBuildingDocument([]byte(equipmentDoc(planWith(squareRoom), strings.Replace(pumpBody, "pump", kind, 1))), true)
		require.NoError(t, err)
	}
	raw := equipmentDoc(planWith(squareRoom), pumpBody)
	for _, pair := range [][2]string{
		{"pump", "pipe"}, {"p1", "bad/"}, {"Feed", " "}, {"Feed", strings.Repeat("界", 129)},
		{`"g"`, `"missing"`}, {`"roomKey":"a"`, `"roomKey":"b"`}, {"[1,2,1]", "[1,2]"},
		{"[1,2,1]", "[1,2,-0.001]"}, {"[0.1,10,2]", "[0.099,10,2]"}, {"[0.1,10,2]", "[1,10.001,2]"},
		{"[0.1,10,2]", "[1,1,0]"}, {"[0.1,10,2]", "[1,1,1,1]"}, {":90,", ":360,"}, {":90,", ":-1,"},
		{`"42"`, `"042"`}, {"motor", "bad/"}, {"rpm.avg", " "}, {"rpm.avg", `a\u0000b`},
		{`"staleAfterSeconds":60`, `"staleAfterSeconds":59`}, {`"staleAfterSeconds":60`, `"staleAfterSeconds":86401`},
		{"warning", "unknown"}, {`"value":2`, `"value":1e500`}, {`"value":2`, `"value":2,"value":3`},
		{`"thresholds"`, `"onAt":null,"thresholds"`}, {`"thresholds"`, `"onAt":1e500,"thresholds"`},
		{`"thresholds"`, `"min":2,"max":2,"thresholds"`},
		{`"thresholds"`, `"min":2,"max":3,"thresholds"`},
		{`"kind":"pump"`, `"kind":"tank"`},
		{`"equipment"`, `"equipment":[],"equipment"`}, {`"equipment"`, `"Equipment"`},
	} {
		_, _, err := readBuildingDocument([]byte(strings.Replace(raw, pair[0], pair[1], 1)), false)
		require.Error(t, err, "%s → %s", pair[0], pair[1])
	}
	body := strings.NewReplacer("pump", "tank", `"thresholds"`, `"min":1,"max":1,"thresholds"`).Replace(pumpBody)
	_, _, err := readBuildingDocument([]byte(equipmentDoc(planWith(squareRoom), body)), true)
	require.Error(t, err)
}

func TestEquipmentDuplicateKey(t *testing.T) {
	raw := equipmentDoc(planWith(squareRoom), pumpBody, pumpBody)
	_, _, err := readBuildingDocument([]byte(raw), false)
	require.ErrorContains(t, err, "duplicate equipment")
}

func TestEquipmentCeiling(t *testing.T) {
	body := strings.Replace(pumpBody, "[1,2,1]", "[1,2,1.0005]", 1)
	_, _, err := readBuildingDocument([]byte(equipmentDoc(planWith(squareRoom), body)), true)
	require.ErrorContains(t, err, "height")
	require.ErrorAs(t, err, new(*InvalidArgumentError), "the editor shows this reason")
}

func TestEquipmentAnchor(t *testing.T) {
	body := strings.Replace(pumpBody, "[1,2,1]", "[4.0005,2,1]", 1)
	_, _, err := readBuildingDocument([]byte(equipmentDoc(planWith(squareRoom), body)), true)
	require.ErrorContains(t, err, "room")
}

func TestEquipmentThresholdOrder(t *testing.T) {
	for _, value := range []string{"0", "-1"} {
		body := strings.Replace(pumpBody, `"value":2`, `"value":`+value, 1)
		_, _, err := readBuildingDocument([]byte(equipmentDoc(planWith(squareRoom), body)), false)
		require.ErrorContains(t, err, "threshold")
	}
}

func TestEquipmentBudgets(t *testing.T) {
	var bodies []string
	for i := range 201 {
		bodies = append(bodies, strings.Replace(pumpBody, "p1", fmt.Sprint("p", i), 1))
	}
	_, _, err := readBuildingDocument([]byte(equipmentDoc(planWith(squareRoom), bodies[:200]...)), true)
	require.NoError(t, err)
	_, _, err = readBuildingDocument([]byte(equipmentDoc(planWith(squareRoom), bodies...)), false)
	require.Error(t, err)
	var bands []string
	for i := range 9 {
		bands = append(bands, fmt.Sprintf(`{"value":%d,"level":"major"}`, i+3))
	}
	for _, n := range []int{8, 9} {
		body := strings.Replace(pumpBody, `[{"value":0,"level":"warning"},{"value":2,"level":"normal"}]`, "["+strings.Join(bands[:n], ",")+"]", 1)
		_, _, err = readBuildingDocument([]byte(equipmentDoc(planWith(squareRoom), body)), true)
		require.Equal(t, n > 8, err != nil)
	}
}

func TestEquipmentCanonicalBudget(t *testing.T) {
	draft := strings.ReplaceAll(string(largeBuildingDraft(t, planDraft)), "界", "&")
	raw := equipmentDoc(draft, strings.NewReplacer(`"a"`, `"r0"`, "[1,2,1]", "[0.2,0.2,1]").Replace(pumpBody))
	require.Less(t, len(raw), 1<<20)
	_, _, err := readBuildingDocument([]byte(raw), false)
	require.ErrorContains(t, err, "1 MiB")
}

func TestBuildingV2Bytes(t *testing.T) {
	p := twoFloors(t, planDraft)
	want := strings.NewReplacer(`"schemaVersion":1`, `"schemaVersion":2`, `"token":"site","id":"91"`, `"id":"91","token":"site"`,
		" Ground ", "Ground", " G ", "G").Replace(planDraft)
	want = strings.TrimSuffix(want, "]}")
	ground := want[strings.Index(want, `{"key":"g"`):]
	upper := strings.NewReplacer(`"g"`, `"upper"`, `"order":0,"z":0`, `"order":1,"z":3`).Replace(ground)
	_, doc, err := readBuildingDocument(planBytes(t, p), false)
	require.NoError(t, err)
	require.Equal(t, want+","+upper+"]}", string(doc))
}

func TestEquipmentVersionShape(t *testing.T) {
	for _, raw := range []string{planDraft, string(planBytes(t, twoFloors(t, planDraft)))} {
		_, _, err := readBuildingDocument([]byte(strings.TrimSuffix(raw, "}")+`,"equipment":[]}`), false)
		require.Error(t, err)
	}
	_, _, err := readBuildingDocument([]byte(strings.Replace(planDraft, `"schemaVersion":1`, `"schemaVersion":3`, 1)), false)
	require.Error(t, err)
	_, doc, err := readBuildingDocument([]byte(equipmentDoc(planDraft)), false)
	require.NoError(t, err)
	require.Contains(t, string(doc), `"equipment":[]`)
	_, _, err = readBuildingDocument([]byte(strings.TrimSuffix(string(doc), "}")+`,"pipes":[]}`), false)
	require.NoError(t, err)
}

func TestBuildingGroundKeyV1ToV3(t *testing.T) {
	enableBuildingV3(t)
	for _, published := range []bool{false, true} {
		api, ctx, b := readyBuilding(t)
		if published {
			_, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
			require.NoError(t, err)
			b, err = api.BuildingByToken(ctx, "hq")
			require.NoError(t, err)
		}
		doc := equipmentDoc(string(b.Draft))
		_, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), strings.Replace(doc, `"key":"g"`, `"key":"replacement"`, 1))
		require.ErrorContains(t, err, "ground floor key")
		_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), doc)
		require.NoError(t, err)
	}
}

func TestBuildingV3DisabledDowngrade(t *testing.T) {
	enableBuildingV3(t)
	api, ctx, doc := buildingFixture(t)
	b := seedReadyBuilding(t, api, ctx, bindingDoc(doc, bindingDevice(t, api, ctx, "motor"), bindingDevice(t, api, ctx, "meter")))
	t.Setenv("DC_BUILDINGS_V3_WRITES", "false")
	for _, lower := range []string{doc, string(planBytes(t, twoFloors(t, doc)))} {
		_, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), lower)
		require.ErrorIs(t, err, ErrBuildingConflict)
	}
}

func TestBuildingV3WriteRefused(t *testing.T) {
	enableBuildingV2(t)
	t.Setenv("DC_BUILDINGS_V3_WRITES", "")
	api, ctx, b := readyBuilding(t)
	raw := pipeDoc(string(b.Draft), flowPipe)
	p, _, err := readBuildingDocument([]byte(raw), true)
	require.NoError(t, err)
	const refusal = "writing building plan v3 is disabled"
	_, err = api.CreateBuilding(ctx, "annex", "Annex", raw)
	require.EqualError(t, err, refusal)
	_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), raw)
	require.EqualError(t, err, refusal)
	db := api.RDB.DB(ctx)
	_, err = buildingDraft(db, p)
	require.EqualError(t, err, refusal)
	require.NoError(t, db.Model(b).Update("draft", datatypes.JSON(raw)).Error)
	saved, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(saved), 0, "author")
	require.EqualError(t, err, refusal)
	v := BuildingVersion{BuildingId: b.ID, Version: 1, Document: datatypes.JSON(raw), PublishedBy: "author"}
	require.NoError(t, db.Create(&v).Error)
	_, err = api.RollbackBuilding(ctx, "hq", 1, buildingStamp(saved))
	require.EqualError(t, err, refusal)
}
