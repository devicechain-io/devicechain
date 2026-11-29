// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package publish

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
)

// spec describes one test spec document; zero fields take the defaults in doc.
type spec struct {
	group      string
	version    int64
	key        string
	valueType  string
	value      string
	unset      bool
	class      string
	maxDevices int64
}

func doc(s spec) []byte {
	if s.group == "" {
		s.group = "quay-lamps"
	}
	if s.version == 0 {
		s.version = 3
	}
	if s.key == "" {
		s.key = "dim"
	}
	if s.valueType == "" && !s.unset {
		s.valueType = intent.ValueTypeLong
		if s.value == "" {
			s.value = "40"
		}
	}
	if s.class == "" {
		s.class = string(intent.ClassSchedule)
	}
	if s.maxDevices == 0 {
		s.maxDevices = 2000
	}
	value := fmt.Sprintf(`{"valueType":%q,"value":%q}`, s.valueType, s.value)
	if s.unset {
		value = `{"unset":true}`
	}
	return fmt.Appendf(nil, `{"target":{"groupToken":%q,"groupVersion":%d},"point":{"configKey":%q},"value":%s,`+
		`"class":%q,"ceiling":{"maxDevices":%d},"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":500,`+
		`"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`,
		s.group, s.version, s.key, value, s.class, s.maxDevices)
}

func parsed(t testing.TB, s spec) intent.Spec {
	t.Helper()
	p, err := intent.Parse(doc(s))
	if err != nil {
		t.Fatalf("test spec does not parse: %v", err)
	}
	return p
}

func digestOf(t testing.TB, s spec) string {
	t.Helper()
	d, err := intent.SpecDigest(parsed(t, s))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func ptr[T any](v T) *T { return &v }

// call is one seam call the fake saw: "digest <group>" or "intersect <groupA> <groupB>".
type call string

// reply is one scripted seam reply. hook, when set, runs before it is returned (a test uses it
// to end the context mid-call).
type reply struct {
	digest    DigestAnswer
	intersect IntersectAnswer
	err       error
	hook      func()
}

// fakeSeam answers from scripts: the digest script in order, and per candidate group token an
// intersection script in order. A script that runs out repeats its last reply; a group with no
// script answers disjoint. It records every call.
type fakeSeam struct {
	digests    []reply
	intersects map[string][]reply
	calls      []call
}

func (f *fakeSeam) next(script []reply, n int) reply {
	if n < len(script) {
		return script[n]
	}
	return script[len(script)-1]
}

func (f *fakeSeam) count(prefix call) int {
	n := 0
	for _, c := range f.calls {
		if c == prefix {
			n++
		}
	}
	return n
}

func (f *fakeSeam) Digest(ctx context.Context, target Target, key string) (DigestAnswer, error) {
	n := f.count(call("digest " + target.GroupToken))
	f.calls = append(f.calls, call("digest "+target.GroupToken))
	r := f.next(f.digests, n)
	if r.hook != nil {
		r.hook()
	}
	return r.digest, r.err
}

func (f *fakeSeam) Intersect(ctx context.Context, a, b Target) (IntersectAnswer, error) {
	c := call("intersect " + a.GroupToken + " " + b.GroupToken)
	n := f.count(c)
	f.calls = append(f.calls, c)
	script, ok := f.intersects[b.GroupToken]
	if !ok {
		return IntersectAnswer{Intersects: ptr(false)}, nil
	}
	r := f.next(script, n)
	if r.hook != nil {
		r.hook()
	}
	return r.intersect, r.err
}

// accepted is a digest answer accepting the default target with n members, all declaring LONG.
func accepted(n int64) DigestAnswer {
	a := DigestAnswer{ResolvedVersion: 3, MemberCount: n, Digest: ptr("sha256:" + fmt.Sprintf("%064d", 0))}
	if n > 0 {
		a.Declarations = []Declaration{{DeclaredValueType: ptr(intent.ValueTypeLong), Count: n}}
	}
	return a
}

func rejected(code string) DigestAnswer {
	return DigestAnswer{Rejected: true, Code: ptr(code), Reason: ptr("because"), ResolvedVersion: 3}
}

func disjoint() reply    { return reply{intersect: IntersectAnswer{Intersects: ptr(false)}} }
func overlapping() reply { return reply{intersect: IntersectAnswer{Intersects: ptr(true)}} }

func deadlineCtx(t testing.TB) (context.Context, context.CancelFunc) {
	t.Helper()
	// A deadline far enough away never fires in a test; tests that need it to pass cancel.
	return context.WithTimeout(context.Background(), time.Hour)
}

// draftRequest is a request to publish the default spec as intent 10, in lifecycle l.
func draftRequest(t testing.TB, l intent.Lifecycle, candidates ...Candidate) Request {
	return Request{
		Intent:              Draft{IntentID: 10, Token: "self", Lifecycle: l, Spec: doc(spec{})},
		ExpectedDraftDigest: digestOf(t, spec{}),
		Candidates:          candidates,
	}
}

// competing is a live candidate on the default key and class with a different value, so it
// competes, targeting group.
func competing(id int64, group string, l intent.Lifecycle) Candidate {
	return Candidate{
		IntentID: id, Token: fmt.Sprintf("other-%d", id), Lifecycle: l, PublishedVersion: 1,
		PublishedSpec: doc(spec{group: group, value: "41"}),
	}
}

func wantCode(t testing.TB, err error, code string) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("got %v, want a %s refusal", err, code)
	}
	if e.Code != code {
		t.Fatalf("got code %s (%s), want %s", e.Code, e.Message, code)
	}
	return e
}
