// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/graph-gophers/graphql-go"
)

func TestLocalFrameWireSurface(t *testing.T) {
	ctx := newPartialUpdateWireCtx(t)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	if err := (&SchemaResolver{}).GetApi(ctx).RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&model.LocalFrame{}, &model.LocalFrameRevision{}, &model.Building{}); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) string {
		t.Helper()
		res := schema.Exec(ctx, query, "", nil)
		if len(res.Errors) > 0 {
			t.Fatalf("%s: %v", query, res.Errors)
		}
		out, err := json.Marshal(res.Data)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	for _, step := range [][2]string{
		{`{ localFrameRevisions(token: "hall") { revision } localFramesByToken(tokens: ["hall"]) { token } }`,
			`{"localFrameRevisions":[],"localFramesByToken":[]}`},
		{`mutation { createLocalFrame(request: {token: "hall", latitude: 47, longitude: 8.5, elevationMeters: 400}) { revision yawDegrees } }`,
			`{"createLocalFrame":{"revision":1,"yawDegrees":0}}`},
		{`mutation { updateLocalFrame(token: "hall", request: {yawDegrees: 12.5}) { revision latitude yawDegrees } }`,
			`{"updateLocalFrame":{"revision":2,"latitude":47,"yawDegrees":12.5}}`},
		{`{ localFrameRevisions(token: "hall") { revision yawDegrees } }`,
			`{"localFrameRevisions":[{"revision":2,"yawDegrees":12.5},{"revision":1,"yawDegrees":0}]}`},
		{`{ localFrames(criteria: {pageNumber: 1, pageSize: 5}) { results { token longitude } pagination { totalRecords } } }`,
			`{"localFrames":{"results":[{"token":"hall","longitude":8.5}],"pagination":{"totalRecords":1}}}`},
		{`mutation { deleteLocalFrame(token: "hall") }`, `{"deleteLocalFrame":true}`},
	} {
		if got := exec(step[0]); got != step[1] {
			t.Errorf("%s\n got %s\nwant %s", step[0], got, step[1])
		}
	}
}
