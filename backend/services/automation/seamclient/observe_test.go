// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

// Every test here drives the production client over real HTTP, through a real svcclient client
// and its mint, against the fake device-management: what is decoded is what arrived on the wire.

func always(r seamtest.Reply) seamtest.Responder {
	return func(seamtest.Request) seamtest.Reply { return r }
}

func row(id int64) intent.Row {
	return intent.Row{DeviceID: id, Token: fmt.Sprintf("lamp-%d", id), DeclaredValueType: ptr("LONG"), Present: true,
		ValueType: "LONG", ValueDigest: fmt.Sprintf("sha256:%064d", id)}
}

func setValue(v string) intent.Value { return intent.Value{ValueType: "LONG", Value: &v} }

// observerCalls is each of the four evaluation calls, by the operation it is counted under.
var observerCalls = []struct {
	op, field string
	call      func(context.Context, *seamclient.Client) (any, error)
}{
	{seamclient.OpPage, "configurationKeyState", func(ctx context.Context, c *seamclient.Client) (any, error) {
		return c.Page(ctx, self, "dim", 0, 100)
	}},
	{seamclient.OpPreview, "previewIntentBulkChange", func(ctx context.Context, c *seamclient.Client) (any, error) {
		return c.Preview(ctx, "dim", setValue("40"), []string{"lamp-1", "lamp-2"})
	}},
	{seamclient.OpStanding, "bulkChangeGranteeStanding", func(ctx context.Context, c *seamclient.Client) (any, error) {
		return c.Standing(ctx, "user:ada")
	}},
	{seamclient.OpReadiness, "intentBulkChangeReadiness", func(ctx context.Context, c *seamclient.Client) (any, error) {
		return c.Readiness(ctx)
	}},
}

// ---- the page walk ----

func TestAPageIsSentAndReadInFull(t *testing.T) {
	absent := `{"deviceId":"12","token":"lamp-12","declaredValueType":null,"present":false,"valueType":null,"valueDigest":null}`
	oversize := `{"deviceId":"13","token":"lamp-13","declaredValueType":"STRING","present":true,"valueType":"STRING","valueDigest":"OVERSIZE:2048"}`
	dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
		if r.Variables["afterId"] == nil {
			return seamtest.Page(3, "13", seamtest.Row(11), absent, oversize)
		}
		return seamtest.Page(3, "", seamtest.Row(20))
	})
	c := newClient(t, dm)
	before := counter(seamclient.OpPage, seamclient.ResultOK)

	first, err := c.Page(tenantCtx(t), self, "dim", 0, 3)
	require.NoError(t, err)
	require.Equal(t, model.PageAnswer{ResolvedVersion: 3, Next: 13, Limit: 3, Rows: []intent.Row{
		row(11),
		{DeviceID: 12, Token: "lamp-12"},
		{DeviceID: 13, Token: "lamp-13", DeclaredValueType: ptr("STRING"), Present: true, ValueType: "STRING", ValueDigest: "OVERSIZE:2048"},
	}}, first)

	last, err := c.Page(tenantCtx(t), self, "dim", first.Next, first.Limit)
	require.NoError(t, err)
	require.Equal(t, model.PageAnswer{ResolvedVersion: 3, Limit: 3, Rows: []intent.Row{row(20)}}, last)
	require.Zero(t, last.Next, "a short page with no cursor ends the walk")

	reqs := dm.Requests()
	require.Len(t, reqs, 2)
	for _, r := range reqs {
		require.Equal(t, "configurationKeyState", r.Field())
		require.Equal(t, tenant, r.Tenant)
		require.Equal(t, "Bearer seamtest-seamclient-test", r.Header.Get("Authorization"))
	}
	target := map[string]any{"groupToken": "quay-lamps", "version": float64(3)}
	require.Equal(t, map[string]any{"target": target, "key": "dim", "limit": float64(3)}, reqs[0].Variables,
		"the first page sends no cursor")
	require.Equal(t, map[string]any{"target": target, "key": "dim", "limit": float64(3), "afterId": "13"}, reqs[1].Variables)
	require.Equal(t, before+2, counter(seamclient.OpPage, seamclient.ResultOK))
}

func TestAnEmptyTargetIsAnEmptyPage(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, always(seamtest.Page(3, "")))
	a, err := newClient(t, dm).Page(tenantCtx(t), self, "dim", 0, 100)
	require.NoError(t, err)
	require.Equal(t, model.PageAnswer{ResolvedVersion: 3, Rows: []intent.Row{}, Limit: 100}, a)
}

// reasonSentinel stands in for the words device-management gives for a rejection.
const reasonSentinel = "a-reason-in-words-that-must-never-be-kept"

// A rejected page is a decided answer, read by its code. The reason is never kept: the document
// does not select it, and an answer that carries one anyway has nowhere to put it.
func TestARejectedPageIsItsCodeAndNeverItsReason(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, always(seamtest.Data("configurationKeyState",
		`{"rejected":true,"code":"GROUP_VERSION_NOT_FOUND","reason":"`+reasonSentinel+`","resolvedVersion":0,"rows":[],"nextCursor":null}`)))
	c := newClient(t, dm)
	before := counter(seamclient.OpPage, seamclient.ResultRejected)
	a, err := c.Page(tenantCtx(t), self, "dim", 0, 100)
	require.NoError(t, err)
	require.Equal(t, model.PageAnswer{Rejected: true, Code: model.TargetGroupVersionNotFound, Rows: []intent.Row{}, Limit: 100}, a)
	require.Equal(t, before+1, counter(seamclient.OpPage, seamclient.ResultRejected))

	require.NotContains(t, fmt.Sprintf("%+v", a), reasonSentinel)
	stored, err := json.Marshal(a)
	require.NoError(t, err)
	require.NotContains(t, string(stored), reasonSentinel)
	require.NotContains(t, dm.Requests()[0].Query, "reason", "the reason is not asked for")
}

// No answer an evaluation reads has anywhere to keep a reason or a message.
func TestNoEvaluationAnswerCanCarryAReason(t *testing.T) {
	var walk func(t *testing.T, typ reflect.Type, path string)
	walk = func(t *testing.T, typ reflect.Type, path string) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct {
			return
		}
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			name := strings.ToLower(f.Name)
			for _, banned := range []string{"reason", "message", "detail", "text", "why"} {
				require.NotContains(t, name, banned, "%s.%s", path, f.Name)
			}
			walk(t, f.Type, path+"."+f.Name)
		}
	}
	for _, v := range []any{model.PageAnswer{}, model.PreviewAnswer{}, model.StandingAnswer{}, model.ReadinessAnswer{}} {
		walk(t, reflect.TypeOf(v), reflect.TypeOf(v).Name())
	}
	t.Run("control: the publish answer, which does carry one, is caught", func(t *testing.T) {
		_, has := reflect.TypeOf(model.DigestAnswer{}).FieldByName("Reason")
		require.True(t, has)
	})
}

// An answer that is not exactly a page of what was asked is no answer. Each of these would
// otherwise be a plausible observation: a smaller fleet, a member walked twice, a member skipped.
func TestAMalformedPageIsNoAnswer(t *testing.T) {
	page := func(body string) seamtest.Reply { return seamtest.Data("configurationKeyState", body) }
	rowWith := func(field, value string) string {
		m := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(seamtest.Row(11)), &m))
		if value == "" {
			delete(m, field)
		} else {
			m[field] = json.RawMessage(value)
		}
		b, err := json.Marshal(m)
		require.NoError(t, err)
		return string(b)
	}
	// Every case is asked for a page of 2 rows after cursor 10.
	cases := map[string]seamtest.Reply{
		"field null":           page("null"),
		"data null":            {Body: `{"data":null}`},
		"rejected missing":     page(`{"code":null,"resolvedVersion":3,"rows":[],"nextCursor":null}`),
		"rejected a word":      page(`{"rejected":"no","code":null,"resolvedVersion":3,"rows":[],"nextCursor":null}`),
		"version missing":      page(`{"rejected":false,"code":null,"rows":[],"nextCursor":null}`),
		"another version":      seamtest.Page(4, "", seamtest.Row(11)),
		"rows missing":         page(`{"rejected":false,"code":null,"resolvedVersion":3,"nextCursor":null}`),
		"rows null":            page(`{"rejected":false,"code":null,"resolvedVersion":3,"rows":null,"nextCursor":null}`),
		"a null row":           seamtest.Page(3, "", "null"),
		"accepted with a code": page(`{"rejected":false,"code":"GROUP_NOT_FOUND","resolvedVersion":3,"rows":[],"nextCursor":null}`),

		"device id missing":        seamtest.Page(3, "", rowWith("deviceId", "")),
		"device id a number":       seamtest.Page(3, "", rowWith("deviceId", "11")),
		"device id not decimal":    seamtest.Page(3, "", rowWith("deviceId", `"0x0b"`)),
		"device id leading zero":   seamtest.Page(3, "", rowWith("deviceId", `"011"`)),
		"device id signed":         seamtest.Page(3, "", rowWith("deviceId", `"+11"`)),
		"device id padded":         seamtest.Page(3, "", rowWith("deviceId", `" 11"`)),
		"device id zero":           seamtest.Page(3, "", rowWith("deviceId", `"0"`)),
		"device id negative":       seamtest.Page(3, "", rowWith("deviceId", `"-11"`)),
		"device id out of range":   seamtest.Page(3, "", rowWith("deviceId", `"9223372036854775808"`)),
		"device id empty":          seamtest.Page(3, "", rowWith("deviceId", `""`)),
		"token missing":            seamtest.Page(3, "", rowWith("token", "")),
		"token empty":              seamtest.Page(3, "", rowWith("token", `""`)),
		"present missing":          seamtest.Page(3, "", rowWith("present", "")),
		"present null":             seamtest.Page(3, "", rowWith("present", "null")),
		"present without a value":  seamtest.Page(3, "", rowWith("valueDigest", "null")),
		"a malformed value digest": seamtest.Page(3, "", rowWith("valueDigest", `"sha256:short"`)),
		"an unknown declared type": seamtest.Page(3, "", rowWith("declaredValueType", `"COLOUR"`)),
		"absent with a digest":     seamtest.Page(3, "", rowWith("present", "false")),

		"rows not ascending":         seamtest.Page(3, "11", seamtest.Row(12), seamtest.Row(11)),
		"a row twice":                seamtest.Page(3, "11", seamtest.Row(11), seamtest.Row(11)),
		"a row at the cursor":        seamtest.Page(3, "", seamtest.Row(10)),
		"a row behind the cursor":    seamtest.Page(3, "", seamtest.Row(9)),
		"more rows than asked":       seamtest.Page(3, "13", seamtest.Row(11), seamtest.Row(12), seamtest.Row(13)),
		"a full page with no cursor": seamtest.Page(3, "", seamtest.Row(11), seamtest.Row(12)),

		"cursor not a number":          seamtest.Page(3, "eleven", seamtest.Row(11)),
		"cursor leading zero":          seamtest.Page(3, "011", seamtest.Row(11)),
		"cursor negative":              seamtest.Page(3, "-11", seamtest.Row(11)),
		"cursor empty":                 page(`{"rejected":false,"code":null,"resolvedVersion":3,"rows":[` + seamtest.Row(11) + `],"nextCursor":""}`),
		"cursor a number":              page(`{"rejected":false,"code":null,"resolvedVersion":3,"rows":[` + seamtest.Row(11) + `],"nextCursor":11}`),
		"cursor that does not move":    seamtest.Page(3, "10", seamtest.Row(11)),
		"cursor behind the last row":   seamtest.Page(3, "11", seamtest.Row(11), seamtest.Row(12)),
		"cursor ahead of the last row": seamtest.Page(3, "40", seamtest.Row(11), seamtest.Row(12)),
		"cursor with no rows":          seamtest.Page(3, "10"),
		"cursor ahead with no rows":    seamtest.Page(3, "40"),

		"rejection with no code":           page(`{"rejected":true,"code":null,"resolvedVersion":0,"rows":[],"nextCursor":null}`),
		"rejection with an unknown code":   page(`{"rejected":true,"code":"SOMETHING_NEW","resolvedVersion":0,"rows":[],"nextCursor":null}`),
		"rejection with words for a code":  page(`{"rejected":true,"code":"the group is gone","resolvedVersion":0,"rows":[],"nextCursor":null}`),
		"rejection with an over-long code": page(`{"rejected":true,"code":"` + strings.Repeat("A", 49) + `","resolvedVersion":0,"rows":[],"nextCursor":null}`),
		"rejection with rows":              page(`{"rejected":true,"code":"GROUP_NOT_FOUND","resolvedVersion":0,"rows":[` + seamtest.Row(11) + `],"nextCursor":null}`),
		"rejection with a cursor":          page(`{"rejected":true,"code":"GROUP_NOT_FOUND","resolvedVersion":0,"rows":[],"nextCursor":"11"}`),
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, always(reply))
			before := counter(seamclient.OpPage, seamclient.ResultMalformed)
			a, err := newClient(t, dm).Page(tenantCtx(t), self, "dim", 10, 2)
			require.Error(t, err)
			require.Equal(t, model.PageAnswer{}, a, "a refused answer returns nothing to read")
			require.Len(t, dm.Requests(), 1, "an unreadable answer is not asked for again")
			require.Equal(t, before+1, counter(seamclient.OpPage, seamclient.ResultMalformed))
		})
	}
	t.Run("control: the well-formed page of the same request is read", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, always(seamtest.Page(3, "12", seamtest.Row(11), seamtest.Row(12))))
		a, err := newClient(t, dm).Page(tenantCtx(t), self, "dim", 10, 2)
		require.NoError(t, err)
		require.Equal(t, int64(12), a.Next)
		require.Len(t, a.Rows, 2)
	})
}

func TestAPageRequestOutsideItsBoundsIsNotSent(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, always(seamtest.Page(3, "")))
	c := newClient(t, dm)
	for _, limit := range []int{0, -1, model.MaxSeamPageRows + 1} {
		_, err := c.Page(tenantCtx(t), self, "dim", 0, limit)
		require.Error(t, err, limit)
	}
	_, err := c.Page(tenantCtx(t), self, "dim", -1, 10)
	require.Error(t, err)
	require.Empty(t, dm.Requests())
	_, err = c.Page(tenantCtx(t), self, "dim", 0, model.MaxSeamPageRows)
	require.NoError(t, err, "control: the largest page is sent")
}

// tooLarge is a 200 one byte over the transport's response cap.
func tooLarge() seamtest.Reply {
	return seamtest.Reply{Body: strings.Repeat(" ", svcclient.MaxResponseBytes+1)}
}

// limitsAsked is the limit of every request received, in order.
func limitsAsked(dm *seamtest.DeviceManagement) []int {
	var out []int
	for _, r := range dm.Requests() {
		out = append(out, int(r.Variables["limit"].(float64)))
	}
	return out
}

// halvingFake answers a page too large while its limit is above fits, and with one row
// otherwise. After 40 requests it answers whatever is asked, so a client that never stops
// asking ends the test with a wrong count, not a hang.
func halvingFake(t *testing.T, fits int) *seamtest.DeviceManagement {
	var n atomic.Int32
	return seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
		limit := int(r.Variables["limit"].(float64))
		if limit > fits && n.Add(1) <= 40 {
			return tooLarge()
		}
		if limit == 1 {
			return seamtest.Page(3, "11", seamtest.Row(11)) // a full page always carries its cursor
		}
		return seamtest.Page(3, "", seamtest.Row(11))
	})
}

// A page over the response cap is asked again at half the size until one fits, from the same
// cursor, and the size that fitted is what the walk continues with.
func TestAnOversizedPageIsHalvedUntilItFits(t *testing.T) {
	dm := halvingFake(t, 150)
	c := newClient(t, dm)
	beforeOversize := counter(seamclient.OpPage, seamclient.ResultOversize)
	beforeOK := counter(seamclient.OpPage, seamclient.ResultOK)
	a, err := c.Page(tenantCtx(t), self, "dim", 10, 1000)
	require.NoError(t, err)
	require.Equal(t, []int{1000, 500, 250, 125}, limitsAsked(dm))
	require.Equal(t, 125, a.Limit)
	require.Equal(t, []intent.Row{row(11)}, a.Rows)
	for _, r := range dm.Requests() {
		require.Equal(t, "10", r.Variables["afterId"], "every size asks from the same cursor")
	}
	require.Equal(t, beforeOversize+3, counter(seamclient.OpPage, seamclient.ResultOversize), "each attempt is a call")
	require.Equal(t, beforeOK+1, counter(seamclient.OpPage, seamclient.ResultOK))
}

// The floor is one row: an odd size halves down to it, and it is asked.
func TestHalvingReachesOneRow(t *testing.T) {
	dm := halvingFake(t, 1)
	a, err := newClient(t, dm).Page(tenantCtx(t), self, "dim", 0, 5)
	require.NoError(t, err)
	require.Equal(t, []int{5, 2, 1}, limitsAsked(dm))
	require.Equal(t, 1, a.Limit)
}

// One row that does not fit ends the walk: it is not skipped, not asked for at size zero, and
// not asked for again.
func TestHalvingStopsAtOneRowAndFails(t *testing.T) {
	dm := halvingFake(t, 0)
	c := newClient(t, dm)
	before := counter(seamclient.OpPage, seamclient.ResultOversize)
	a, err := c.Page(tenantCtx(t), self, "dim", 0, 8)
	require.ErrorIs(t, err, model.ErrSeamPageTooLarge)
	require.ErrorIs(t, err, svcclient.ErrResponseTooLarge)
	require.Equal(t, model.PageAnswer{}, a)
	require.Equal(t, []int{8, 4, 2, 1}, limitsAsked(dm))
	require.Equal(t, before+4, counter(seamclient.OpPage, seamclient.ResultOversize))

	t.Run("from one row", func(t *testing.T) {
		dm := halvingFake(t, 0)
		_, err := newClient(t, dm).Page(tenantCtx(t), self, "dim", 0, 1)
		require.ErrorIs(t, err, model.ErrSeamPageTooLarge)
		require.Equal(t, []int{1}, limitsAsked(dm))
	})
}

// Only the response cap halves a page. A busy seam, an outage or an unreadable answer at one
// size is the same at half of it.
func TestOnlyTheResponseCapHalvesAPage(t *testing.T) {
	for name, reply := range map[string]seamtest.Reply{
		"busy":      seamtest.Errors(model.SeamBusy, "busy"),
		"timeout":   seamtest.Errors(model.SeamTimeout, "over budget"),
		"5xx":       {Status: http.StatusServiceUnavailable, Body: "down"},
		"old pod":   seamtest.OldPod("configurationKeyState"),
		"malformed": seamtest.Page(4, ""),
		// A failing peer's long error page is a failing peer, not a page to halve.
		"a large 5xx": {Status: http.StatusBadGateway, Body: strings.Repeat("x", svcclient.MaxResponseBytes+1)},
	} {
		t.Run(name, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, always(reply))
			_, err := newClient(t, dm).Page(tenantCtx(t), self, "dim", 0, 1000)
			require.Error(t, err)
			require.NotErrorIs(t, err, model.ErrSeamPageTooLarge)
			require.Equal(t, []int{1000}, limitsAsked(dm))
		})
	}
}

// ---- standing and readiness: true, false, an answered null, and no answer ----

func TestStandingIsThreeValued(t *testing.T) {
	for value, want := range map[string]*bool{"true": ptr(true), "false": ptr(false), "null": nil} {
		t.Run(value, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, always(seamtest.Standing(value)))
			c := newClient(t, dm)
			before := counter(seamclient.OpStanding, seamclient.ResultOK)
			a, err := c.Standing(tenantCtx(t), "user:ada")
			require.NoError(t, err, "an answered null is an answer")
			require.Equal(t, model.StandingAnswer{Qualifies: want}, a)
			require.Equal(t, before+1, counter(seamclient.OpStanding, seamclient.ResultOK))
			reqs := dm.Requests()
			require.Len(t, reqs, 1)
			require.Equal(t, "bulkChangeGranteeStanding", reqs[0].Field())
			require.Equal(t, map[string]any{"principal": "user:ada"}, reqs[0].Variables)
			require.Equal(t, tenant, reqs[0].Tenant)
		})
	}
	t.Run("no principal is not sent", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, always(seamtest.Standing("true")))
		_, err := newClient(t, dm).Standing(tenantCtx(t), "")
		require.Error(t, err)
		require.Empty(t, dm.Requests())
	})
}

func TestReadinessIsThreeValued(t *testing.T) {
	for value, want := range map[string]*bool{"true": ptr(true), "false": ptr(false), "null": nil} {
		t.Run(value, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, always(seamtest.Readiness(value)))
			c := newClient(t, dm)
			before := counter(seamclient.OpReadiness, seamclient.ResultOK)
			a, err := c.Readiness(tenantCtx(t))
			require.NoError(t, err, "an answered null is an answer")
			require.Equal(t, model.ReadinessAnswer{Ready: want}, a)
			require.Equal(t, before+1, counter(seamclient.OpReadiness, seamclient.ResultOK))
			reqs := dm.Requests()
			require.Len(t, reqs, 1)
			require.Equal(t, "intentBulkChangeReadiness", reqs[0].Field())
			require.Empty(t, reqs[0].Variables)
			require.Equal(t, tenant, reqs[0].Tenant)
		})
	}
}

// 🔴 A CALL THAT GOT NO ANSWER IS NOT AN ANSWERED NULL. Whatever stopped the answer, the call
// returns an error, and the caller keeps what it last knew. Only device-management saying null
// (the control) is recorded as unknown.
func TestAFailedStandingOrReadinessCallIsNotAnAnsweredNull(t *testing.T) {
	failures := map[string]func(field string) seamtest.Reply{
		"5xx": func(string) seamtest.Reply {
			return seamtest.Reply{Status: http.StatusServiceUnavailable, Body: "down"}
		},
		"429":              func(string) seamtest.Reply { return seamtest.Reply{Status: http.StatusTooManyRequests, Body: "slow"} },
		"404":              func(string) seamtest.Reply { return seamtest.Reply{Status: http.StatusNotFound, Body: "no"} },
		"not json":         func(string) seamtest.Reply { return seamtest.Reply{Body: "<html>"} },
		"forbidden":        func(string) seamtest.Reply { return seamtest.Errors("FORBIDDEN", "not the automation service") },
		"busy":             func(string) seamtest.Reply { return seamtest.Errors(model.SeamBusy, "busy") },
		"timeout":          func(string) seamtest.Reply { return seamtest.Errors(model.SeamTimeout, "over budget") },
		"old pod":          seamtest.OldPod,
		"field null":       func(f string) seamtest.Reply { return seamtest.Data(f, "null") },
		"data null":        func(string) seamtest.Reply { return seamtest.Reply{Body: `{"data":null}`} },
		"no data":          func(string) seamtest.Reply { return seamtest.Reply{Body: `{}`} },
		"the key missing":  func(f string) seamtest.Reply { return seamtest.Data(f, `{}`) },
		"another key":      func(f string) seamtest.Reply { return seamtest.Data(f, `{"answer":true}`) },
		"a word":           func(f string) seamtest.Reply { return seamtest.Data(f, `{"qualifies":"yes","ready":"yes"}`) },
		"a number":         func(f string) seamtest.Reply { return seamtest.Data(f, `{"qualifies":1,"ready":1}`) },
		"not an object":    func(f string) seamtest.Reply { return seamtest.Data(f, `true`) },
		"a list":           func(f string) seamtest.Reply { return seamtest.Data(f, `[true]`) },
		"too large":        func(string) seamtest.Reply { return tooLarge() },
		"connection reset": nil,
	}
	calls := map[string]func(context.Context, *seamclient.Client) (any, error){}
	for _, oc := range observerCalls {
		if oc.op == seamclient.OpStanding || oc.op == seamclient.OpReadiness {
			calls[oc.field] = oc.call
		}
	}
	require.Len(t, calls, 2)
	for field, call := range calls {
		for name, reply := range failures {
			t.Run(field+"/"+name, func(t *testing.T) {
				var dm *seamtest.DeviceManagement
				if reply == nil {
					dm = seamtest.NewDeviceManagement(t, always(seamtest.Standing("true")))
					dm.Close()
				} else {
					dm = seamtest.NewDeviceManagement(t, always(reply(field)))
				}
				a, err := call(tenantCtx(t), newClient(t, dm))
				require.Error(t, err, "no answer arrived, so none is returned")
				switch a := a.(type) {
				case model.StandingAnswer:
					require.Equal(t, model.StandingAnswer{}, a)
				case model.ReadinessAnswer:
					require.Equal(t, model.ReadinessAnswer{}, a)
				default:
					t.Fatalf("unexpected answer %T", a)
				}
			})
		}
		t.Run(field+"/control: an answered null is not an error", func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, always(seamtest.Data(field, `{"qualifies":null,"ready":null}`)))
			_, err := call(tenantCtx(t), newClient(t, dm))
			require.NoError(t, err)
		})
	}
}

// ---- the refusals, on every evaluation call ----

// SEAM_BUSY, SEAM_TIMEOUT and an earlier device-management each arrive as GraphQL errors under a
// 200, which svcclient never calls unavailable. Each is told apart by the error it returns and
// counted under its own result, and none is an answer. The client sends each call once: whether
// a busy seam is asked again is the caller's decision.
func TestTheRefusalsAreClassifiedOnEveryEvaluationCall(t *testing.T) {
	type expect struct {
		reply    func(field string) seamtest.Reply
		result   string
		seamCode string
		unserved bool
	}
	cases := map[string]expect{
		"busy":      {reply: func(string) seamtest.Reply { return seamtest.Errors(model.SeamBusy, "busy") }, result: seamclient.ResultBusy, seamCode: model.SeamBusy},
		"timeout":   {reply: func(string) seamtest.Reply { return seamtest.Errors(model.SeamTimeout, "over budget") }, result: seamclient.ResultTimeout, seamCode: model.SeamTimeout},
		"old pod":   {reply: seamtest.OldPod, result: seamclient.ResultUnserved, unserved: true},
		"forbidden": {reply: func(string) seamtest.Reply { return seamtest.Errors("FORBIDDEN", "not the automation service") }, result: seamclient.ResultRefused},
		"5xx": {reply: func(string) seamtest.Reply {
			return seamtest.Reply{Status: http.StatusServiceUnavailable, Body: "down"}
		}, result: seamclient.ResultUnavailable},
		"malformed": {reply: func(f string) seamtest.Reply { return seamtest.Data(f, "null") }, result: seamclient.ResultMalformed},
	}
	for _, oc := range observerCalls {
		for name, want := range cases {
			t.Run(oc.op+"/"+name, func(t *testing.T) {
				dm := seamtest.NewDeviceManagement(t, always(want.reply(oc.field)))
				c := newClient(t, dm)
				before := map[string]float64{}
				for _, r := range seamclient.Results {
					before[r] = counter(oc.op, r)
				}
				_, err := oc.call(tenantCtx(t), c)
				require.Error(t, err)
				require.Len(t, dm.Requests(), 1, "sent once")
				require.Equal(t, oc.field, dm.Requests()[0].Field())
				for _, r := range seamclient.Results {
					moved := 0.0
					if r == want.result {
						moved = 1
					}
					require.Equal(t, before[r]+moved, counter(oc.op, r), r)
				}
				var se *model.SeamError
				if want.seamCode != "" {
					require.ErrorAs(t, err, &se)
					require.Equal(t, want.seamCode, se.Code)
				} else {
					require.False(t, errors.As(err, &se), "only the seam's own refusals carry a seam code")
				}
				require.Equal(t, want.unserved, errors.Is(err, model.ErrSeamUnserved))
			})
		}
	}
}

// An earlier device-management is told apart on the two publish calls too, by the same error.
func TestAnOlderDeviceManagementIsNamedOnThePublishCalls(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply { return seamtest.OldPod(r.Field()) })
	c := newClient(t, dm)
	_, err := c.Digest(tenantCtx(t), self, "dim")
	require.ErrorIs(t, err, model.ErrSeamUnserved)
	_, err = c.Intersect(tenantCtx(t), self, other)
	require.ErrorIs(t, err, model.ErrSeamUnserved)
}

// ---- the preview ----

func TestAPreviewIsSentAndReadInFull(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, always(seamtest.Preview(2, 1)))
	c := newClient(t, dm)
	a, err := c.Preview(tenantCtx(t), "dim", setValue("40"), []string{"lamp-1", "lamp-2", "gone"})
	require.NoError(t, err)
	require.Equal(t, model.PreviewAnswer{AdmittedCount: 2, RefusedCount: 1,
		RefusalCounts: []model.RefusalCount{{Code: "TARGET_NOT_FOUND", Count: 1}},
		RequestDigest: fmt.Sprintf("sha256:%064d", 1), PlanDigest: fmt.Sprintf("sha256:%064d", 2),
		ContractDigest: fmt.Sprintf("sha256:%064d", 3)}, a)
	reqs := dm.Requests()
	require.Len(t, reqs, 1)
	require.Equal(t, "previewIntentBulkChange", reqs[0].Field())
	require.Equal(t, tenant, reqs[0].Tenant)
	require.Equal(t, map[string]any{
		"kind":         "config.set",
		"configSet":    map[string]any{"key": "dim", "value": "40", "valueType": "LONG"},
		"deviceTokens": []any{"lamp-1", "lamp-2", "gone"},
	}, reqs[0].Variables)

	t.Run("an unset sends no value", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, always(seamtest.Preview(1, 0)))
		a, err := newClient(t, dm).Preview(tenantCtx(t), "dim", intent.Value{Unset: true}, []string{"lamp-1"})
		require.NoError(t, err)
		require.Empty(t, a.RefusalCounts)
		require.Equal(t, map[string]any{"key": "dim", "unset": true}, dm.Requests()[0].Variables["configSet"])
	})
}

func TestAPreviewRequestOutsideItsBoundsIsNotSent(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, always(seamtest.Preview(1, 0)))
	c := newClient(t, dm)
	_, err := c.Preview(tenantCtx(t), "dim", setValue("40"), nil)
	require.Error(t, err, "an empty device list is never sent to the planner")
	_, err = c.Preview(tenantCtx(t), "dim", setValue("40"), make([]string, model.MaxSeamPreviewTokens+1))
	require.Error(t, err)
	_, err = c.Preview(tenantCtx(t), "dim", intent.Value{}, []string{"lamp-1"})
	require.Error(t, err, "neither a set nor an unset")
	_, err = c.Preview(tenantCtx(t), "dim", intent.Value{ValueType: "LONG"}, []string{"lamp-1"})
	require.Error(t, err)
	v := "40"
	_, err = c.Preview(tenantCtx(t), "dim", intent.Value{Unset: true, Value: &v, ValueType: "LONG"}, []string{"lamp-1"})
	require.Error(t, err)
	require.Empty(t, dm.Requests())
}

func TestAMalformedPreviewIsNoAnswer(t *testing.T) {
	d := func(n int) string { return fmt.Sprintf(`"sha256:%064d"`, n) }
	plan := func(admitted, refused, counts, request, planDigest, contract string) seamtest.Reply {
		fields := []string{}
		for name, v := range map[string]string{"admittedCount": admitted, "refusedCount": refused, "refusalCounts": counts,
			"requestDigest": request, "planDigest": planDigest, "contractDigest": contract} {
			if v != "" {
				fields = append(fields, fmt.Sprintf("%q:%s", name, v))
			}
		}
		return seamtest.Data("previewIntentBulkChange", "{"+strings.Join(fields, ",")+"}")
	}
	nf := `[{"code":"TARGET_NOT_FOUND","count":1}]`
	// Every case is asked about three devices.
	cases := map[string]seamtest.Reply{
		"field null":               seamtest.Data("previewIntentBulkChange", "null"),
		"admitted missing":         plan("", "1", nf, d(1), d(2), d(3)),
		"refused missing":          plan("2", "", nf, d(1), d(2), d(3)),
		"refusal counts missing":   plan("3", "0", "", d(1), d(2), d(3)),
		"refusal counts null":      plan("3", "0", "null", d(1), d(2), d(3)),
		"request digest missing":   plan("2", "1", nf, "", d(2), d(3)),
		"plan digest missing":      plan("2", "1", nf, d(1), "", d(3)),
		"contract digest missing":  plan("2", "1", nf, d(1), d(2), ""),
		"contract digest null":     plan("2", "1", nf, d(1), d(2), "null"),
		"a digest that is not one": plan("2", "1", nf, d(1), `"sha256:abc"`, d(3)),
		"a digest in upper case":   plan("2", "1", nf, d(1), d(2), `"sha256:`+strings.Repeat("A", 64)+`"`),
		"an empty digest":          plan("2", "1", nf, `""`, d(2), d(3)),
		"a negative count":         plan("4", "-1", "[]", d(1), d(2), d(3)),
		"fewer lines than devices": plan("1", "1", nf, d(1), d(2), d(3)),
		"more lines than devices":  plan("3", "1", nf, d(1), d(2), d(3)),
		"refusals not counted":     plan("2", "1", "[]", d(1), d(2), d(3)),
		"refusals over-counted":    plan("3", "0", nf, d(1), d(2), d(3)),
		"a refusal code missing":   plan("2", "1", `[{"count":1}]`, d(1), d(2), d(3)),
		"a refusal count missing":  plan("2", "1", `[{"code":"TARGET_NOT_FOUND"}]`, d(1), d(2), d(3)),
		"a refusal code in words":  plan("2", "1", `[{"code":"no such device","count":1}]`, d(1), d(2), d(3)),
		"a refusal count of zero":  plan("2", "1", `[{"code":"TARGET_NOT_FOUND","count":1},{"code":"DUPLICATE_TARGET","count":0}]`, d(1), d(2), d(3)),
		"a refusal code twice":     plan("1", "2", `[{"code":"TARGET_NOT_FOUND","count":1},{"code":"TARGET_NOT_FOUND","count":1}]`, d(1), d(2), d(3)),
		"a null refusal count":     plan("2", "1", `[null]`, d(1), d(2), d(3)),
		"a count that is a string": plan(`"2"`, "1", nf, d(1), d(2), d(3)),
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, always(reply))
			before := counter(seamclient.OpPreview, seamclient.ResultMalformed)
			a, err := newClient(t, dm).Preview(tenantCtx(t), "dim", setValue("40"), []string{"lamp-1", "lamp-2", "gone"})
			require.Error(t, err)
			require.Equal(t, model.PreviewAnswer{}, a)
			require.Equal(t, before+1, counter(seamclient.OpPreview, seamclient.ResultMalformed))
		})
	}
	t.Run("control: the well-formed plan of the same request is read", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, always(plan("2", "1", nf, d(1), d(2), d(3))))
		_, err := newClient(t, dm).Preview(tenantCtx(t), "dim", setValue("40"), []string{"lamp-1", "lamp-2", "gone"})
		require.NoError(t, err)
	})
}

// The planner's own refusals (a list over its byte bound, say) arrive as GraphQL errors, and are
// errors here: a refused preview is not a plan of nothing.
func TestAPlannerRefusalIsNotAPlan(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, always(seamtest.Errors("INPUT_TOO_LARGE", "the device list is too large")))
	before := counter(seamclient.OpPreview, seamclient.ResultRefused)
	a, err := newClient(t, dm).Preview(tenantCtx(t), "dim", setValue("40"), []string{"lamp-1"})
	require.Error(t, err)
	require.Equal(t, model.PreviewAnswer{}, a)
	require.Equal(t, before+1, counter(seamclient.OpPreview, seamclient.ResultRefused))
}

// ---- the calls share the publish calls' ground rules ----

func TestAnEvaluationCallNeedsATenant(t *testing.T) {
	for _, oc := range observerCalls {
		t.Run(oc.op, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, always(seamtest.Readiness("true")))
			_, err := oc.call(context.Background(), newClient(t, dm))
			require.Error(t, err)
			require.Empty(t, dm.Requests())
		})
	}
}

func TestEveryEvaluationCallSendsItsRegisteredDocument(t *testing.T) {
	byField := map[string]string{}
	for _, d := range seamclient.Documents() {
		byField[d.Field] = d.Text
	}
	replies := map[string]seamtest.Reply{
		"configurationKeyState":     seamtest.Page(3, ""),
		"previewIntentBulkChange":   seamtest.Preview(2, 0),
		"bulkChangeGranteeStanding": seamtest.Standing("true"),
		"intentBulkChangeReadiness": seamtest.Readiness("true"),
	}
	for _, oc := range observerCalls {
		dm := seamtest.NewDeviceManagement(t, always(replies[oc.field]))
		_, err := oc.call(tenantCtx(t), newClient(t, dm))
		require.NoError(t, err, oc.op)
		require.Len(t, dm.Requests(), 1)
		require.Equal(t, byField[oc.field], dm.Requests()[0].Query, oc.op)
		require.NotEmpty(t, byField[oc.field])
	}
}
