// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"go/token"
	"strings"
	"testing"
)

func TestClaimsExceptionRequiresExactCallCount(t *testing.T) {
	const file = "backend/" + claimsCD + "model/agent_execution.go"
	positions := []token.Position{
		{Filename: file, Line: 10},
		{Filename: file, Line: 20},
		{Filename: file, Line: 30},
	}
	for _, tc := range []struct {
		name      string
		positions []token.Position
		wantError string
	}{
		{"exact", positions[:2], ""},
		{"extra", positions, "matched 3 calls, want 2"},
		{"fewer", positions[:1], "matched 1 calls, want 2"},
		{"none", nil, "matched 0 calls, want 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := claimsExceptionCountError(2, tc.positions)
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("got %v, want error containing %q", err, tc.wantError)
			}
			for _, position := range tc.positions {
				if !strings.Contains(err.Error(), position.String()) {
					t.Errorf("error %q is missing call location %s", err, position)
				}
			}
		})
	}
}
