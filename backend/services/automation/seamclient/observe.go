// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// This file is the four seam queries an evaluation reads: the page walk, the preview, the
// owner's standing and the tenant's readiness. Each answer is checked here, in full, before it
// is returned, so nothing downstream handles a half-read one.
//
// 🔴 NULL IS AN ANSWER ONLY WHERE THE SCHEMA SAYS IT IS. qualifies and ready are nullable, and
// their null means "device-management could not tell": it is returned as nil, never as false and
// never as true. Everywhere else a null, a missing field or an unreadable value is an error.
// And an error is never an answer: a standing call that failed returns no StandingAnswer, so a
// caller cannot mistake "could not ask" for "asked, and the answer was unknown".

var _ model.Observer = (*Client)(nil)

// previewKind is the one bulk change kind an intent previews.
const previewKind = "config.set"

type rowWire struct {
	DeviceID          *string `json:"deviceId"`
	Token             *string `json:"token"`
	DeclaredValueType *string `json:"declaredValueType"`
	Present           *bool   `json:"present"`
	ValueType         *string `json:"valueType"`
	ValueDigest       *string `json:"valueDigest"`
}

type pageWire struct {
	Rejected        *bool      `json:"rejected"`
	Code            *string    `json:"code"`
	ResolvedVersion *int64     `json:"resolvedVersion"`
	Rows            *[]rowWire `json:"rows"`
	NextCursor      *string    `json:"nextCursor"`
}

type refusalCountWire struct {
	Code  *string `json:"code"`
	Count *int64  `json:"count"`
}

type previewWire struct {
	AdmittedCount  *int64              `json:"admittedCount"`
	RefusedCount   *int64              `json:"refusedCount"`
	RefusalCounts  *[]refusalCountWire `json:"refusalCounts"`
	RequestDigest  *string             `json:"requestDigest"`
	PlanDigest     *string             `json:"planDigest"`
	ContractDigest *string             `json:"contractDigest"`
}

// parseID reads a device id or a cursor: a decimal int64 in its one canonical spelling.
// device-management writes both that way, so "007", "+7", " 7" and "7.0" are each something
// else answering, not a number to be lenient about. It does not judge the sign: checkPage
// requires every id to be above the cursor that was sent, which is never negative, and the
// cursor to be the last of those ids, so a zero or negative one is refused there.
func parseID(s string) (int64, bool) {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || strconv.FormatInt(v, 10) != s {
		return 0, false
	}
	return v, true
}

// validCode accepts the shape of a device-management code: A-Z, 0-9 and underscore, at most 48
// bytes, which is what core/intent's status accepts.
func validCode(code string) bool {
	if code == "" || len(code) > 48 {
		return false
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if !('A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func validDigest(d string) bool {
	hexPart, ok := strings.CutPrefix(d, "sha256:")
	if !ok || len(hexPart) != 64 {
		return false
	}
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// Page asks configurationKeyState for the rows after the cursor, at most limit of them.
//
// 🔴 A PAGE THAT OUTGROWS THE RESPONSE CAP IS ASKED AGAIN AT HALF THE SIZE, down to one row. Rows
// are fixed-size and device-management ends a page early on its own byte budget, so this is the
// second line, for a row that grew. One row that still does not fit is model.ErrSeamPageTooLarge:
// the walk cannot pass it, and it is never skipped. The answered size is PageAnswer.Limit, which
// the walk keeps for its next page rather than failing the larger size again on every page.
func (c *Client) Page(ctx context.Context, target model.Target, key string, after int64, limit int) (model.PageAnswer, error) {
	if limit < 1 || limit > model.MaxSeamPageRows {
		return model.PageAnswer{}, fmt.Errorf("a seam page holds 1 to %d rows, got %d", model.MaxSeamPageRows, limit)
	}
	if after < 0 {
		return model.PageAnswer{}, fmt.Errorf("a seam page cursor cannot be negative, got %d", after)
	}
	for {
		a, err := c.page(ctx, target, key, after, limit)
		if err == nil {
			a.Limit = limit
			return a, nil
		}
		if !errors.Is(err, svcclient.ErrResponseTooLarge) {
			return model.PageAnswer{}, err
		}
		if limit == 1 {
			return model.PageAnswer{}, fmt.Errorf("%w: %w", model.ErrSeamPageTooLarge, err)
		}
		limit /= 2
	}
}

// page sends one page request and checks its answer against what was asked.
func (c *Client) page(ctx context.Context, target model.Target, key string, after int64, limit int) (model.PageAnswer, error) {
	vars := map[string]any{"target": targetVar(target), "key": key, "limit": limit}
	if after > 0 {
		vars["afterId"] = strconv.FormatInt(after, 10)
	}
	var w pageWire
	var a model.PageAnswer
	err := c.query(ctx, pageDocument, vars, &w, func(present bool) (bool, error) {
		if !present {
			return false, malformed(pageDocument, "the field is null or absent")
		}
		var err error
		a, err = checkPage(w, target, after, limit)
		return a.Rejected, err
	})
	if err != nil {
		return model.PageAnswer{}, err
	}
	return a, nil
}

func checkPage(w pageWire, target model.Target, after int64, limit int) (model.PageAnswer, error) {
	bad := func(format string, args ...any) (model.PageAnswer, error) {
		return model.PageAnswer{}, malformed(pageDocument, fmt.Sprintf(format, args...))
	}
	switch {
	case w.Rejected == nil:
		return bad("rejected is missing")
	case w.ResolvedVersion == nil:
		return bad("resolvedVersion is missing")
	case w.Rows == nil:
		return bad("rows is missing")
	}
	if *w.Rejected {
		// A rejection is its code, and one of the six this build knows (each of which a status
		// can carry). Any other is not a decided answer about the target: it is an answer this
		// build cannot read, and it is never kept as text.
		switch {
		case w.Code == nil || !model.KnownTargetCode(*w.Code):
			return bad("a rejection carries no known code")
		case len(*w.Rows) != 0 || w.NextCursor != nil:
			return bad("a rejection carries rows or a cursor")
		}
		return model.PageAnswer{Rejected: true, Code: *w.Code, ResolvedVersion: *w.ResolvedVersion, Rows: []intent.Row{}}, nil
	}
	switch {
	case w.Code != nil:
		return bad("an accepted page carries a rejection code")
	case *w.ResolvedVersion != target.Version:
		return bad("it observed another group version")
	case len(*w.Rows) > limit:
		return bad("%d rows answer a page of %d", len(*w.Rows), limit)
	}
	a := model.PageAnswer{ResolvedVersion: *w.ResolvedVersion, Rows: make([]intent.Row, 0, len(*w.Rows))}
	// The hasher is core/intent's own row check, so a row this accepts is one the observation
	// digest accepts; its sum is not used.
	rows := intent.NewObservationHasher()
	last := after
	for i, r := range *w.Rows {
		if r.DeviceID == nil || r.Token == nil || r.Present == nil {
			return bad("row %d is missing a field", i)
		}
		id, ok := parseID(*r.DeviceID)
		if !ok {
			return bad("row %d has a malformed device id", i)
		}
		if id <= last {
			return bad("row %d does not ascend from the cursor", i)
		}
		last = id
		row := intent.Row{DeviceID: id, Token: *r.Token, DeclaredValueType: r.DeclaredValueType, Present: *r.Present}
		if r.ValueType != nil {
			row.ValueType = *r.ValueType
		}
		if r.ValueDigest != nil {
			row.ValueDigest = *r.ValueDigest
		}
		if err := rows.Add(row); err != nil {
			return bad("row %d: %v", i, err)
		}
		a.Rows = append(a.Rows, row)
	}
	// 🔴 THE CURSOR MUST BE THE LAST ROW'S ID, which is what device-management serves. Anything
	// else is refused: a cursor behind the rows would walk them twice, one ahead would skip
	// members, and one that does not move would walk for ever. A full page with no cursor would
	// end the walk early, which reads as a smaller fleet.
	if w.NextCursor == nil {
		if len(a.Rows) == limit {
			return bad("a full page carries no cursor")
		}
		return a, nil
	}
	next, ok := parseID(*w.NextCursor)
	switch {
	case !ok:
		return bad("the cursor is malformed")
	case len(a.Rows) == 0:
		return bad("a page with no rows carries a cursor")
	case next != last:
		return bad("the cursor is not the last row's id")
	}
	a.Next = next
	return a, nil
}

// Preview asks previewIntentBulkChange what a config.set of value on key would plan for the
// devices. Its refusals are the planner's, and arrive as errors.
func (c *Client) Preview(ctx context.Context, key string, value intent.Value, deviceTokens []string) (model.PreviewAnswer, error) {
	if len(deviceTokens) < 1 || len(deviceTokens) > model.MaxSeamPreviewTokens {
		return model.PreviewAnswer{}, fmt.Errorf("a seam preview takes 1 to %d device tokens, got %d", model.MaxSeamPreviewTokens, len(deviceTokens))
	}
	configSet := map[string]any{"key": key}
	switch {
	case value.Unset:
		if value.Value != nil || value.ValueType != "" {
			return model.PreviewAnswer{}, errors.New("a seam preview of an unset carries no value")
		}
		configSet["unset"] = true
	case value.Value == nil || value.ValueType == "":
		return model.PreviewAnswer{}, errors.New("a seam preview of a set needs a typed value")
	default:
		configSet["value"], configSet["valueType"] = *value.Value, value.ValueType
	}
	var w previewWire
	var a model.PreviewAnswer
	err := c.query(ctx, previewDocument, map[string]any{"kind": previewKind, "configSet": configSet, "deviceTokens": deviceTokens}, &w,
		func(present bool) (bool, error) {
			if !present {
				return false, malformed(previewDocument, "the field is null or absent")
			}
			var err error
			a, err = checkPreview(w, int64(len(deviceTokens)))
			return false, err
		})
	if err != nil {
		return model.PreviewAnswer{}, err
	}
	return a, nil
}

func checkPreview(w previewWire, asked int64) (model.PreviewAnswer, error) {
	bad := func(format string, args ...any) (model.PreviewAnswer, error) {
		return model.PreviewAnswer{}, malformed(previewDocument, fmt.Sprintf(format, args...))
	}
	switch {
	case w.AdmittedCount == nil, w.RefusedCount == nil:
		return bad("a count is missing")
	case w.RefusalCounts == nil:
		return bad("refusalCounts is missing")
	case w.RequestDigest == nil, w.PlanDigest == nil, w.ContractDigest == nil:
		return bad("a digest is missing")
	case !validDigest(*w.RequestDigest), !validDigest(*w.PlanDigest), !validDigest(*w.ContractDigest):
		return bad("a digest is malformed")
	case *w.AdmittedCount < 0 || *w.RefusedCount < 0:
		return bad("a count is negative")
	case *w.AdmittedCount+*w.RefusedCount != asked:
		// Every device asked about is either admitted or refused; a plan about another number of
		// devices is a plan of something else.
		return bad("it planned %d lines for %d devices", *w.AdmittedCount+*w.RefusedCount, asked)
	}
	a := model.PreviewAnswer{AdmittedCount: *w.AdmittedCount, RefusedCount: *w.RefusedCount,
		RequestDigest: *w.RequestDigest, PlanDigest: *w.PlanDigest, ContractDigest: *w.ContractDigest}
	seen := map[string]bool{}
	var sum int64
	for _, rc := range *w.RefusalCounts {
		switch {
		case rc.Code == nil || rc.Count == nil:
			return bad("a refusal count is missing a field")
		case !validCode(*rc.Code):
			return bad("a refusal code is malformed")
		case seen[*rc.Code]:
			return bad("a refusal code is counted twice")
		case *rc.Count < 1 || *rc.Count > asked:
			return bad("a refusal count is out of range")
		}
		seen[*rc.Code] = true
		sum += *rc.Count
		a.RefusalCounts = append(a.RefusalCounts, model.RefusalCount{Code: *rc.Code, Count: *rc.Count})
	}
	if sum != a.RefusedCount {
		return bad("the refusals by code do not add up to the refused count")
	}
	return a, nil
}

// Standing asks bulkChangeGranteeStanding whether principal could run a bulk change now. A nil
// Qualifies with a nil error is device-management's own "no answer could be had"; every failure
// to get an answer is an error.
func (c *Client) Standing(ctx context.Context, principal string) (model.StandingAnswer, error) {
	if principal == "" {
		return model.StandingAnswer{}, errors.New("a seam standing call needs a principal")
	}
	v, err := c.nullableBool(ctx, standingDocument, map[string]any{"principal": principal}, "qualifies")
	if err != nil {
		return model.StandingAnswer{}, err
	}
	return model.StandingAnswer{Qualifies: v}, nil
}

// Readiness asks intentBulkChangeReadiness whether a config.set bulk change could start in the
// caller's tenant now. A nil Ready with a nil error is device-management answering that the
// facts could not be read; SEAM_BUSY, SEAM_TIMEOUT and every other failure are errors.
func (c *Client) Readiness(ctx context.Context) (model.ReadinessAnswer, error) {
	v, err := c.nullableBool(ctx, readinessDocument, nil, "ready")
	if err != nil {
		return model.ReadinessAnswer{}, err
	}
	return model.ReadinessAnswer{Ready: v}, nil
}

// nullableBool sends doc and reads the one nullable Boolean its answer holds.
//
// 🔴 THE FIELD MUST BE THERE. A pointer cannot tell an explicit null from a field that never
// arrived, and only the first is device-management saying "I could not tell". So the object is
// read by its keys: null is nil, true and false are themselves, and a missing key or any other
// value is an unreadable answer, which is an error.
func (c *Client) nullableBool(ctx context.Context, doc Document, vars map[string]any, name string) (*bool, error) {
	var obj map[string]json.RawMessage
	var out *bool
	err := c.query(ctx, doc, vars, &obj, func(present bool) (bool, error) {
		if !present {
			return false, malformed(doc, "the field is null or absent")
		}
		raw, ok := obj[name]
		if !ok {
			return false, malformed(doc, name+" is missing")
		}
		switch string(raw) {
		case "null":
		case "true":
			v := true
			out = &v
		case "false":
			v := false
			out = &v
		default:
			return false, malformed(doc, name+" is not a Boolean or null")
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
