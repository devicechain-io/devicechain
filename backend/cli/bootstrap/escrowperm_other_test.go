// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writePassphraseFile writes pass to a file with exactly mode, whatever the umask.
func writePassphraseFile(t *testing.T, pass string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pass.txt")
	if err := os.WriteFile(p, []byte(pass+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// A passphrase file another user can read is WARNED about and still used: bootstrap
// goes on with the passphrase it holds, and says what to fix. The owner-only modes are
// the negative control — a warning on every file would be noise nobody reads.
func TestAPassphraseFileOthersCanReadIsWarnedAboutNotRefused(t *testing.T) {
	clearEscrowEnv(t)
	for _, tc := range []struct {
		mode os.FileMode
		warn bool
	}{
		{0o600, false},
		{0o400, false},
		{0o620, false}, // group may write it but not read it
		{0o640, true},
		{0o604, true},
		{0o644, true},
	} {
		t.Run(tc.mode.String(), func(t *testing.T) {
			p := writePassphraseFile(t, "file-pass", tc.mode)
			var out bytes.Buffer
			got, err := resolveEscrowPassphrase(EscrowFlags{PassphraseFile: p, con: console{out: &out}},
				escrowQuestion{purpose: "test", confirm: true})
			if err != nil {
				t.Fatalf("a passphrase file with mode %04o was refused: %v", tc.mode, err)
			}
			if got != "file-pass" {
				t.Fatalf("passphrase = %q, want the file's", got)
			}
			said := out.String()
			if warned := strings.Contains(said, "can be read by users other than its owner"); warned != tc.warn {
				t.Fatalf("mode %04o: warned = %v, want %v; output:\n%s", tc.mode, warned, tc.warn, said)
			}
			if tc.warn && (!strings.Contains(said, p) || !strings.Contains(said, "chmod 600")) {
				t.Errorf("the warning does not name the file and the fix:\n%s", said)
			}
			if strings.Contains(said, "file-pass") {
				t.Error("the warning carries the passphrase")
			}
		})
	}
}

// The upgrade path reads the same file, and says the same thing about it.
func TestUpgradeWarnsAboutAPassphraseFileOthersCanRead(t *testing.T) {
	clearEscrowEnv(t)
	loose := writePassphraseFile(t, "file-pass", 0o644)
	var got string
	said := captureStdout(t, func() { got = escrowPassphraseWithoutAsking(loose) })
	if got != "file-pass" {
		t.Fatalf("passphrase = %q, want the file's", got)
	}
	if !strings.Contains(said, "can be read by users other than its owner") || !strings.Contains(said, loose) {
		t.Errorf("the upgrade did not warn about %s:\n%s", loose, said)
	}

	tight := writePassphraseFile(t, "file-pass", 0o600)
	said = captureStdout(t, func() { got = escrowPassphraseWithoutAsking(tight) })
	if got != "file-pass" || strings.Contains(said, "warning") {
		t.Errorf("an owner-only file was warned about or misread (%q):\n%s", got, said)
	}
}
