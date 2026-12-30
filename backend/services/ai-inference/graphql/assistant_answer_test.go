// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread/callerreadtest"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

// askEverything selects every field of an answer.
const askEverything = `mutation($q: String!) { askAssistant(question: $q, locale: "es") { outcome parts {
  read device nameContains deviceType rule profile known absent
  status { device { ...d } stateKnown state { active presenceSource lastConnectTime lastDisconnectTime lastActivityTime }
    readings { rows { name { ...t } unit { ...t } value textValue { ...t } occurredTime } total } alarms { ...a } }
  devices { rows { ...d } total } alarms { ...a }
  rules { rows { token profile name { ...t } description { ...t } definition { ...t } enabledInDraft publication activeVersion updatedAt group groupVersion } total }
} } }
fragment t on AssistantText { value source }
fragment d on AssistantDevice { token deviceType name { ...t } description { ...t } externalId { ...t } }
fragment a on AssistantAlarms { rows { token device state severity acknowledged raisedTime key { ...t } metric { ...t } lastValue holdKnown heldUntil } total }`

// ask runs askEverything on the schema as the service serves it, with its cost and depth limits.
func (rig turnRig) ask(t *testing.T, name, reply string) *gql.Response {
	t.Helper()
	rig.reply = reply
	return gqlcore.MustParseSchema(SchemaContent, rig.root).Exec(rig.as(t, name), askEverything, "", map[string]any{"q": "how is pump-1?"})
}

func TestAskAssistantOverTheWire(t *testing.T) {
	rig := newTurnRig(t)
	resp := rig.ask(t, "a-all", `{"steps":[{"read":"DEVICE_STATUS","device":"pump-1"},{"read":"DEVICES","nameContains":"south","deviceType":"pump"},{"read":"DRAFT_RULES","profile":"pump"}]}`)
	require.Empty(t, resp.Errors)
	script, _ := json.Marshal(callerreadtest.HostileTexts)
	var hostile []json.RawMessage
	require.NoError(t, json.Unmarshal(script, &hostile))
	text := func(value, source string) string { return `{"value":` + value + `,"source":"` + source + `"}` }
	device := func(token, name string) string {
		return `{"token":"` + token + `","deviceType":"pump","name":` + text(`"`+name+`"`, "DEVICE") + `,"description":null,"externalId":` + text(`"tenant-a/`+token+`"`, "DEVICE") + `}`
	}
	none := `"device":null,"nameContains":null,"deviceType":null,"rule":null,"profile":null,`
	require.JSONEq(t, `{"askAssistant":{"outcome":"ANSWERED","parts":[
	 {`+strings.Replace(none, `"device":null`, `"device":"pump-1"`, 1)+`"read":"DEVICE_STATUS","known":true,"absent":false,"devices":null,"alarms":null,"rules":null,"status":{
	  "device":`+device("pump-1", "A north pump")+`,"stateKnown":true,
	  "state":{"active":true,"presenceSource":"ASSERTED","lastConnectTime":"2026-11-01T00:00:00Z","lastDisconnectTime":null,"lastActivityTime":null},
	  "readings":{"total":2,"rows":[
	   {"name":`+text(string(hostile[0]), "DEVICE")+`,"unit":`+text(`"l/s"`, "OPERATOR")+`,"value":4.5,"textValue":null,"occurredTime":"2026-11-01T00:00:00Z"},
	   {"name":`+text(`"note of A north pump"`, "DEVICE")+`,"unit":`+text(`"l/s"`, "OPERATOR")+`,"value":null,"textValue":`+text(string(hostile[1]), "DEVICE")+`,"occurredTime":"2026-11-01T00:00:00Z"}]},
	  "alarms":{"total":1,"rows":[{"token":"alarm-pump-1","device":"pump-1","state":"ACTIVE","severity":"MAJOR","acknowledged":true,"raisedTime":"2026-11-01T00:00:00Z",
	   "key":`+text(string(hostile[2]), "OPERATOR")+`,"metric":`+text(`"A north pump"`, "OPERATOR")+`,"lastValue":9.5,"holdKnown":true,"heldUntil":"`+callerreadtest.HeldUntil+`"}]}}},
	 {"device":null,"nameContains":"south","deviceType":"pump","rule":null,"profile":null,"read":"DEVICES","known":true,"absent":false,"status":null,"alarms":null,"rules":null,
	  "devices":{"total":2,"rows":[`+device("pump-1", "A north pump")+`,`+device("pump-2", "A south pump")+`]}},
	 {`+strings.Replace(none, `"profile":null`, `"profile":"pump"`, 1)+`"read":"DRAFT_RULES","known":true,"absent":false,"status":null,"devices":null,"alarms":null,
	  "rules":{"total":1,"rows":[{"token":"hot","profile":"pump","name":`+text(`"A hot pump"`, "OPERATOR")+`,"description":null,
	   "definition":`+text(`"{\"type\":\"threshold\",\"when\":\"temp > 80\"}"`, "OPERATOR")+`,"enabledInDraft":true,"publication":"PUBLISHED_VERSION_MAY_DIFFER","activeVersion":3,
	   "updatedAt":"2026-11-01T00:00:00Z","group":null,"groupVersion":null}]}}
	]}}`, string(resp.Data))
	require.Equal(t, []any{map[string]any{"role": "user", "content": `{"locale":"es","question":"how is pump-1?"}`}}, rig.sent["messages"])
}

// Unknown is null with known false, absent is known, and neither looks like an empty list.
func TestAskAssistantTellsUnknownFromEmpty(t *testing.T) {
	rig := newTurnRig(t)
	const facts = `{"steps":[{"read":"DEVICE_STATUS","device":"pump-1"},{"read":"DEVICE_STATUS","device":"pump-3"},{"read":"ACTIVE_ALARMS"}]}`
	type part struct {
		Known, Absent bool
		Status        *struct {
			StateKnown              bool
			State, Readings, Alarms *json.RawMessage
		}
		Alarms *json.RawMessage
	}
	ask := func(name string) []part {
		resp := rig.ask(t, name, facts)
		require.Empty(t, resp.Errors)
		var data struct{ AskAssistant struct{ Parts []part } }
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		return data.AskAssistant.Parts
	}
	got := ask("a-no-state")
	require.True(t, got[0].Known)
	require.False(t, got[0].Status.StateKnown)
	require.Nil(t, got[0].Status.State)
	require.Nil(t, got[0].Status.Readings)
	require.NotNil(t, got[0].Status.Alarms)
	require.Equal(t, part{Known: true, Absent: true}, got[1])
	got = ask("a-no-alarms")
	require.Equal(t, part{}, got[2])
	require.Nil(t, got[0].Status.Alarms)
	require.Equal(t, part{}, ask("a-no-devices")[0])
}

// The operation is behind the gates: a refused question makes no provider call and no read.
func TestAskAssistantIsGated(t *testing.T) {
	const plan = `{"steps":[{"read":"DEVICES"}]}`
	for name, tc := range map[string]struct {
		close func(turnRig)
		want  error
	}{
		"switch off":            {func(r turnRig) { r.root.Assistant = nil }, errAssistantOff},
		"tenant off":            {func(r turnRig) { r.setEnabled(t, false) }, errAssistantNotEnabled},
		"no authority":          {func(r turnRig) { r.claims.Authorities = []string{"device:read"} }, auth.ErrForbidden},
		"limited to a customer": {func(r turnRig) { r.claims.ScopeAnchors = []string{"customer:north"} }, auth.ErrScopeUnsupported},
		"no consent":            {func(r turnRig) { r.facts.consent = false }, inference.ErrConsentRequired},
	} {
		rig := newTurnRig(t)
		tc.close(rig)
		resp := rig.ask(t, "a-all", plan)
		require.Len(t, resp.Errors, 1, name)
		require.ErrorContains(t, resp.Errors[0], tc.want.Error(), name)
		require.Zero(t, rig.calls, name)
		require.Empty(t, rig.world.Bearers(), name)
	}
	rig := newTurnRig(t)
	require.Empty(t, rig.ask(t, "a-all", plan).Errors)
	require.Len(t, rig.world.Bearers(), 1)
}
