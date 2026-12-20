// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/bootstrap"
)

func doctorReport(overrides map[string]bootstrap.DoctorStatus) bootstrap.DoctorReport {
	base := map[string]bootstrap.DoctorStatus{
		bootstrap.CheckDBSecret:        bootstrap.DoctorPass,
		bootstrap.CheckMigration:       bootstrap.DoctorNotRetained,
		bootstrap.CheckPrivileges:      bootstrap.DoctorUnknown,
		bootstrap.CheckServingPods:     bootstrap.DoctorPass,
		bootstrap.CheckConfigWiring:    bootstrap.DoctorPass,
		bootstrap.CheckConfigDocument:  bootstrap.DoctorPass,
		bootstrap.CheckRuntimeLoad:     bootstrap.DoctorUnknown,
		bootstrap.CheckBrokerAnonymous: bootstrap.DoctorPass,
	}
	for k, v := range overrides {
		base[k] = v
	}
	rep := bootstrap.DoctorReport{Instance: "default", Group: bootstrap.DoctorGroup, Applicable: true}
	exit := 0
	for _, id := range bootstrap.DoctorCheckIDs {
		rep.Checks = append(rep.Checks, bootstrap.DoctorCheck{ID: id, Status: base[id], Detail: "d"})
		switch base[id] {
		case bootstrap.DoctorFail:
			exit = 1
		case bootstrap.DoctorUnknown:
			if exit == 0 {
				exit = 2
			}
		}
	}
	rep.Exit = exit
	return rep
}

func conclude(rep bootstrap.DoctorReport, asJSON bool, expect string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = concludeDoctor(&o, &e, rep, asJSON, expect)
	return code, o.String(), e.String()
}

func TestDoctorExitStatusIsTheReports(t *testing.T) {
	for name, tc := range map[string]struct {
		over map[string]bootstrap.DoctorStatus
		want int
	}{
		"healthy install, unknowns listed": {nil, 2},
		"a failure":                        {map[string]bootstrap.DoctorStatus{bootstrap.CheckBrokerAnonymous: bootstrap.DoctorFail}, 1},
	} {
		if code, _, _ := conclude(doctorReport(tc.over), false, ""); code != tc.want {
			t.Errorf("%s: exit = %d, want %d", name, code, tc.want)
		}
	}
}

func TestDoctorJSONIsTheOnlyStdout(t *testing.T) {
	rep := doctorReport(map[string]bootstrap.DoctorStatus{bootstrap.CheckBrokerAnonymous: bootstrap.DoctorFail})
	code, out, errOut := conclude(rep, true, bootstrap.CheckBrokerAnonymous)
	if code != 0 {
		t.Fatalf("exit = %d (%s)", code, errOut)
	}
	var back bootstrap.DoctorReport
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	if back.Exit != 1 || len(back.Checks) != len(bootstrap.DoctorCheckIDs) || back.Checks[7].Status != bootstrap.DoctorFail {
		t.Errorf("round trip = %+v", back)
	}
	if !strings.Contains(errOut, "negative control held") {
		t.Errorf("the control's sentence belongs on stderr: %q", errOut)
	}
	if strings.Contains(out, "negative control") {
		t.Errorf("stdout carries the control's sentence: %q", out)
	}
}

func TestDoctorExpectFailExitCodes(t *testing.T) {
	broker := bootstrap.CheckBrokerAnonymous
	cases := []struct {
		name string
		rep  bootstrap.DoctorReport
		id   string
		want int
	}{
		{"only the broker failed", doctorReport(map[string]bootstrap.DoctorStatus{broker: bootstrap.DoctorFail}), broker, 0},
		{"exit 2 never satisfies it", doctorReport(nil), broker, 1},
		{"an unrelated failure with the broker refused", doctorReport(map[string]bootstrap.DoctorStatus{bootstrap.CheckDBSecret: bootstrap.DoctorFail}), broker, 1},
		{"the broker and another failed", doctorReport(map[string]bootstrap.DoctorStatus{broker: bootstrap.DoctorFail, bootstrap.CheckDBSecret: bootstrap.DoctorFail}), broker, 1},
		{"the wrong check failed", doctorReport(map[string]bootstrap.DoctorStatus{broker: bootstrap.DoctorFail}), bootstrap.CheckDBSecret, 1},
	}
	for _, tc := range cases {
		code, out, _ := conclude(tc.rep, false, tc.id)
		if code != tc.want {
			t.Errorf("%s: exit = %d, want %d (%s)", tc.name, code, tc.want, out)
		}
		if tc.want == 1 && !strings.Contains(out, "NEGATIVE CONTROL FAILED") {
			t.Errorf("%s: no failure sentence: %q", tc.name, out)
		}
	}
}

func TestDoctorCommandRefusesAnUnknownCheckID(t *testing.T) {
	old := doctorExpectFail
	defer func() { doctorExpectFail = old }()
	doctorExpectFail = "broker"
	if err := doctorCmd.RunE(doctorCmd, nil); err == nil || !strings.Contains(err.Error(), "not a check") {
		t.Fatalf("err = %v", err)
	}
}
