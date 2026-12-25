// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// v118rig judges evidence emitted by hack/lib/upgrade-v118.sh.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
)

type pod struct {
	UID, ImageID string
}

func distinct(a, b pod) bool {
	return a.UID != "" && b.UID != "" && a.UID != b.UID &&
		a.ImageID != "" && b.ImageID != "" && a.ImageID != b.ImageID
}

func count(got *int, want int) bool { return got != nil && *got == want }

type ownership struct {
	Fact, Report           pod
	Before, First, Settled state
	Incarnation            int64
	NewOwner               string
	OldVisible, NewVisible *bool
	Isolated               *bool
}

type state struct {
	Live, Hidden, Pending *int
	Incarnation           int64
	Owners                []string
	Reading               string
}

func checkOwnership(order string, e ownership) string {
	if !distinct(e.Fact, e.Report) || e.Incarnation <= 0 || e.NewOwner == "" {
		return "OWNERSHIP_FIXTURE"
	}
	pending := 0
	if order == "rc-first" {
		pending = 1
	}
	if !count(e.Before.Live, 0) || !count(e.Before.Hidden, 0) || !count(e.Before.Pending, pending) {
		return "OWNERSHIP_BEFORE_REPORT"
	}
	if !count(e.First.Live, 1) || !count(e.First.Hidden, 0) ||
		e.First.Incarnation != e.Incarnation || e.First.Reading != "731.25" {
		return "OWNERSHIP_FIRST_REPORT"
	}
	if !count(e.Settled.Live, 1) || !count(e.Settled.Hidden, 0) ||
		e.Settled.Incarnation != e.Incarnation || e.Settled.Reading != e.First.Reading ||
		!count(e.Settled.Pending, 0) || !slices.Equal(e.Settled.Owners, []string{e.NewOwner}) {
		return "OWNERSHIP_SWEEP"
	}
	if e.OldVisible == nil || *e.OldVisible || e.NewVisible == nil || !*e.NewVisible || e.Isolated == nil || !*e.Isolated {
		return "OWNERSHIP_VISIBILITY"
	}
	return ""
}

type accounting struct {
	Digest, Dispatch, Evidence string
	Formats                    *int
	Targets                    int
	Lines, Counters            map[string][]int
	StripeIDs                  map[string][]int
}

func checkAccounting(mode string, e accounting) string {
	if e.Digest == "" || e.Targets <= 0 || e.Dispatch != "DISPATCHED" || e.Evidence != "CLOSED" ||
		len(e.Lines) < 2 || len(e.Counters) != len(e.Lines) {
		return "FLEET_CLOSURE"
	}
	striped := mode == "striped"
	format := 0
	if striped {
		format = 1
	}
	if !count(e.Formats, format) || (striped && len(e.StripeIDs) != len(e.Lines)) ||
		(!striped && len(e.StripeIDs) != 0) {
		return "FLEET_FORMAT"
	}
	for wave, want := range e.Lines {
		if striped && !slices.Equal(e.StripeIDs[wave], []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}) {
			return "FLEET_STRIPE_MISSING"
		}
		if len(want) != 11 || !slices.Equal(e.Counters[wave], want) {
			return "FLEET_COUNTERS"
		}
	}
	total := e.Lines["-1"]
	if len(total) != 11 || total[1] != e.Targets || total[8] != 0 {
		return "FLEET_CLOSURE"
	}
	return ""
}

type refusal struct {
	Old, Candidate pod
	Active         *bool
	Code           string
	Reservations   *int
}

func checkRefusal(e refusal) string {
	if !distinct(e.Old, e.Candidate) || e.Active == nil || *e.Active {
		return "FLEET_CENSUS"
	}
	if e.Code != "BULK_CHANGES_NOT_ACTIVATED" || !count(e.Reservations, 0) {
		return "FLEET_PREMATURE_RESERVATION"
	}
	return ""
}

type mint struct {
	Status int
	Error  string
	Issued bool
}

type oauth struct {
	Old, Candidate            pod
	Mode                      string
	Unscoped, Scoped, Unbound mint
	ObserveDelta, RejectDelta *int
	CandidateOnly             *bool
}

func checkOAuth(e oauth) string {
	if !distinct(e.Old, e.Candidate) || e.CandidateOnly == nil || !*e.CandidateOnly {
		return "OAUTH_PLACEMENT"
	}
	ok := mint{Status: 200, Issued: true}
	if e.Scoped != ok || e.Unbound != ok {
		return "OAUTH_COMPATIBLE_GRANTS"
	}
	switch e.Mode {
	case "observe":
		if e.Unscoped != ok || !count(e.ObserveDelta, 1) || !count(e.RejectDelta, 0) {
			return "OAUTH_OBSERVE"
		}
	case "enforce":
		if e.Unscoped != (mint{Status: 400, Error: "invalid_scope"}) ||
			!count(e.ObserveDelta, 0) || !count(e.RejectDelta, 1) {
			return "OAUTH_ENFORCE"
		}
	default:
		return "OAUTH_MODE"
	}
	return ""
}

type restart struct {
	Ready *bool
}

func checkRestart(e restart) string {
	if e.Ready == nil || !*e.Ready {
		return "OAUTH_SHARED_RESTART"
	}
	return ""
}

type command struct {
	OldCaller, NewCaller, OldReader, NewReader pod
	Caller, Reader                             string
	Enqueued                                   bool
	Enqueue, Refresh                           []string
	ReaderWaitDelta                            *int
}

func checkCommand(e command) string {
	if !distinct(e.OldCaller, e.NewCaller) || !distinct(e.OldReader, e.NewReader) ||
		(e.Caller != "old" && e.Caller != "new") || (e.Reader != "old" && e.Reader != "new") ||
		!e.Enqueued || len(e.Enqueue) == 0 || len(e.Refresh) == 0 || e.ReaderWaitDelta == nil {
		return "EVIDENCE_PAIR"
	}
	header := ""
	if e.Caller == "new" {
		header = "enqueue"
	}
	for _, h := range e.Enqueue {
		if h != header {
			return "EVIDENCE_ENQUEUE_HEADER"
		}
	}
	for _, h := range e.Refresh {
		if h != "" {
			return "EVIDENCE_REFRESH_HEADER"
		}
	}
	if *e.ReaderWaitDelta < 0 || (e.Caller == "new" && e.Reader == "new") != (*e.ReaderWaitDelta > 0) {
		return "EVIDENCE_READER_WAIT"
	}
	return ""
}

type secret struct {
	UID, Digest string
}

type handoff struct {
	Before, After map[string]secret
}

func checkKeep(e handoff) string {
	for _, name := range []string{"runtime", "migrate"} {
		b := e.Before[name]
		if b.UID == "" || b.Digest == "" || b != e.After[name] {
			return "AUTOMATION_SECRET_KEEP"
		}
	}
	return ""
}

func verdict[T any](input io.Reader, judge func(T) string) (string, error) {
	var evidence T
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	if err := d.Decode(&evidence); err != nil {
		return "", err
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return "", errors.New("expected exactly one evidence object")
	}
	return judge(evidence), nil
}

func judge(mode string, input io.Reader) (string, error) {
	switch mode {
	case "rc-first", "old-first":
		return verdict(input, func(e ownership) string { return checkOwnership(mode, e) })
	case "legacy", "striped":
		return verdict(input, func(e accounting) string { return checkAccounting(mode, e) })
	case "fleet-refusal":
		return verdict(input, checkRefusal)
	case "oauth":
		return verdict(input, checkOAuth)
	case "oauth-restart":
		return verdict(input, checkRestart)
	case "command":
		return verdict(input, checkCommand)
	case "keep":
		return verdict(input, checkKeep)
	case "interrupted-upgrade":
		return verdict(input, checkInterruptedUpgrade)
	case "held-replay":
		return verdict(input, checkHeldReplay)
	case "signed-carry":
		return verdict(input, checkSignedCarry)
	case "automation-carry":
		return verdict(input, checkAutomationCarry)
	default:
		return "", fmt.Errorf("unknown phase %q", mode)
	}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "report" {
		if err := publishReport(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: v118rig PHASE < evidence.json")
		os.Exit(2)
	}
	reason, err := judge(os.Args[1], os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if reason != "" {
		fmt.Println(reason)
		os.Exit(1)
	}
}
