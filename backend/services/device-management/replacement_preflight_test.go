// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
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
		{"55P03", "could not lock a table"},
		{"53300", "no free connection slot"},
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
	named := preflightFailure(&pgconn.PgError{Code: "55P03", SchemaName: "device-management", TableName: "device_replacements"})
	if !strings.Contains(named.Error(), `relation "device-management".device_replacements`) {
		t.Errorf("the relation the error carries is not named: %v", named)
	}
	other := errors.New("something else")
	if got := preflightFailure(other); got != other {
		t.Errorf("an unrelated error was rewritten: %v", got)
	}
}

// The mounted document must be the one the release states: a stale document that still parses
// could point the chain at another database, so it is refused before any connection.
func TestThePreflightRefusesADocumentTheReleaseDidNotState(t *testing.T) {
	doc := []byte(`{"persistence":{"rdb":{"type":"postgres"}}}`)
	sum := fmt.Sprintf("%x", sha256.Sum256(doc))
	if err := checkPreflightDocument(doc, sum, "acme"); err != nil {
		t.Fatalf("the stated document was refused: %v", err)
	}
	stale := []byte(`{"persistence":{"rdb":{"type":"postgres","configuration":{"hostname":"other"}}}}`)
	if err := checkPreflightDocument(stale, sum, "acme"); err == nil || !strings.Contains(err.Error(), "dci-acme-config-device-management-migrate") {
		t.Errorf("a stale document was accepted or not named: %v", err)
	}
	if err := checkPreflightDocument(doc, "", "acme"); err == nil {
		t.Error("a document with no stated digest was accepted")
	}
}
