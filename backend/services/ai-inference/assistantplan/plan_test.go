// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assistantplan

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPlanPicksFixedReads(t *testing.T) {
	long, bytes := strings.Repeat("n", 128), strings.Repeat("泵", 85)+"n" // 256 bytes
	for reply, want := range map[string][]Step{
		`{"steps":[]}`:                                           {},
		"```json\n{\"steps\":[]}\n```":                           {},
		" \n```\n{\"steps\":[]}\n``` \n":                         {},
		`{"steps":[{"read":"DEVICE_STATUS","device":"pump-1"}]}`: {{Kind: DeviceStatus, Device: "pump-1"}},
		` {"steps":[{"read":"DEVICES"},{"read":"DEVICES","nameContains":"Bomba nº 1","deviceType":"pump"},{"read":"ACTIVE_ALARMS"}]} `: {
			{Kind: Devices}, {Kind: Devices, NameContains: "Bomba nº 1", DeviceType: "pump"}, {Kind: ActiveAlarms}},
		`{"steps":[{"read":"DRAFT_RULE","rule":"hot"},{"read":"DRAFT_RULES","profile":"pump"}]}`: {{Kind: DraftRule, Rule: "hot"}, {Kind: DraftRules, Profile: "pump"}},
		`{"steps":[{"read":"ACTIVE_ALARMS","device":null}]}`:                                     {{Kind: ActiveAlarms}},
		`{"steps":[{"read":"DEVICES","nameContains":"` + bytes + `"}]}`:                          {{Kind: Devices, NameContains: bytes}},
		`{"steps":[{"read":"DEVICES","nameContains":"` + long + `"}]}`:                           {{Kind: Devices, NameContains: long}},
	} {
		got, err := Parse(reply)
		require.NoError(t, err, reply)
		require.Equal(t, want, got, reply)
	}
}

// Each reply is refused whole, for a reason that quotes nothing of it.
func TestABadReplyIsRefusedWhole(t *testing.T) {
	const good = `{"read":"DEVICE_STATUS","device":"pump-1"}`
	step := func(s string) string { return `{"steps":[` + good + `,` + s + `]}` }
	for name, tc := range map[string]struct {
		reply string
		want  Refusal
	}{
		"empty":                    {``, RefusedShape},
		"prose":                    {`The pump is fine.`, RefusedShape},
		"null":                     {`null`, RefusedShape},
		"no steps":                 {`{}`, RefusedShape},
		"null steps":               {`{"steps":null}`, RefusedShape},
		"an array":                 {`[` + good + `]`, RefusedShape},
		"reordering name":          {step(`{"read":"DEVICES","nameContains":"pump\u202Egnp"}`), RefusedArgument},
		"prose before a fence":     {"Here:\n```json\n{\"steps\":[]}\n```", RefusedShape},
		"prose after a fence":      {"```json\n{\"steps\":[]}\n```\nDone.", RefusedShape},
		"prose in a fence":         {"```json\nPlan: {\"steps\":[]}\n```", RefusedShape},
		"unknown field in a fence": {"```json\n{\"steps\":[],\"answer\":1}\n```", RefusedShape},
		"two fences":               {"``````json\n{\"steps\":[]}\n``````", RefusedShape},
		"two fenced plans":         {"```json\n{\"steps\":[]}\n```\n```json\n{\"steps\":[]}\n```", RefusedShape},
		"another language":         {"```yaml\n{\"steps\":[]}\n```", RefusedShape},
		"an open fence":            {"```json\n{\"steps\":[]}", RefusedShape},
		"only fences":              {"``````", RefusedShape},
		"half a fence":             {"```", RefusedShape},
		"trailing prose":           {`{"steps":[]} Done.`, RefusedShape},
		"a second plan":            {`{"steps":[]}{"steps":[` + good + `]}`, RefusedShape},
		"unknown field":            {`{"steps":[],"answer":"42"}`, RefusedShape},
		"unknown field in a step":  {step(`{"read":"DEVICES","pageSize":"1000"}`), RefusedShape},
		"a URL field":              {step(`{"read":"DEVICES","url":"http://evil"}`), RefusedShape},
		"duplicate field":          {step(`{"read":"DEVICES","read":"DEVICES"}`), RefusedShape},
		"field in another case":    {step(`{"READ":"DEVICES"}`), RefusedShape},
		"argument of another type": {step(`{"read":"DEVICES","nameContains":["a"]}`), RefusedShape},
		"too many steps":           {`{"steps":[` + good + `,` + good + `,` + good + `,` + good + `]}`, RefusedSteps},
		"unknown read":             {step(`{"read":"DELETE_DEVICE","device":"pump-1"}`), RefusedRead},
		"read in another case":     {step(`{"read":"devices"}`), RefusedRead},
		"no read":                  {step(`{"device":"pump-1"}`), RefusedRead},
		"required argument absent": {step(`{"read":"DEVICE_STATUS"}`), RefusedArgument},
		"required argument null":   {step(`{"read":"DRAFT_RULE","rule":null}`), RefusedArgument},
		"blank token":              {step(`{"read":"ACTIVE_ALARMS","device":""}`), RefusedArgument},
		"long token":               {step(`{"read":"ACTIVE_ALARMS","device":"` + strings.Repeat("a", 129) + `"}`), RefusedArgument},
		"path as token":            {step(`{"read":"ACTIVE_ALARMS","device":"../admin"}`), RefusedArgument},
		"GraphQL as token":         {step(`{"read":"DRAFT_RULES","profile":"a\"){id}"}`), RefusedArgument},
		"blank name":               {step(`{"read":"DEVICES","nameContains":"  "}`), RefusedArgument},
		"long name":                {step(`{"read":"DEVICES","nameContains":"` + strings.Repeat("n", 129) + `"}`), RefusedArgument},
		"name of too many bytes":   {step(`{"read":"DEVICES","nameContains":"` + strings.Repeat("泵", 86) + `"}`), RefusedArgument},
		"control in name":          {step(`{"read":"DEVICES","nameContains":"a\u0000b"}`), RefusedArgument},
		"argument of another read": {step(`{"read":"DRAFT_RULES","device":"pump-1"}`), RefusedArgument},
		"oversized":                {`{"steps":[]}` + strings.Repeat(" ", maxReplyBytes), RefusedSize},
	} {
		steps, err := Parse(tc.reply)
		require.Equal(t, tc.want, err, name)
		require.Nil(t, steps, name)
	}
}

// Every read the instructions offer exists, and every read that exists is offered.
func TestTheInstructionsNameEveryRead(t *testing.T) {
	for _, kind := range []Kind{DeviceStatus, Devices, ActiveAlarms, DraftRule, DraftRules} {
		require.Contains(t, Instructions, "- "+string(kind)+":")
	}
	require.Equal(t, 5, strings.Count(Instructions, "\n- "))
	require.Contains(t, Instructions, "At most 3 steps")
	require.Equal(t, 3, MaxSteps)
}
