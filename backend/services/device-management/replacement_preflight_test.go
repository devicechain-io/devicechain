// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// The two failures a retried upgrade can meet while a previous rollout is unfinished each name
// their cause and the command to run again, and keep the driver error in the chain.
func TestThePreflightNamesItsRetryFailures(t *testing.T) {
	for _, tc := range []struct {
		code, want string
	}{
		{"55P03", "replacement journal is locked"},
		{"53300", "no free connection slots"},
	} {
		cause := &pgconn.PgError{Code: tc.code}
		err := preflightFailure(fmt.Errorf("migrating: %w", cause))
		if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "dcctl upgrade") {
			t.Errorf("%s: %q does not name the cause and the retry", tc.code, err)
		}
		if !errors.Is(err, cause) {
			t.Errorf("%s: the driver error left the chain", tc.code)
		}
	}
	other := errors.New("something else")
	if got := preflightFailure(other); got != other {
		t.Errorf("an unrelated error was rewritten: %v", got)
	}
}
