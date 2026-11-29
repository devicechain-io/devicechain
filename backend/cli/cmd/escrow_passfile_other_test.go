// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `secrets escrow verify --open` reads the same kind of passphrase file bootstrap and
// upgrade do, and warns about one other users can read in the same way, while still
// using it. The owner-only file is the negative control.
func TestEscrowVerifyWarnsAboutAPassphraseFileOthersCanRead(t *testing.T) {
	for _, tc := range []struct {
		mode os.FileMode
		warn bool
	}{{0o600, false}, {0o644, true}} {
		path := filepath.Join(t.TempDir(), "pass")
		if err := os.WriteFile(path, []byte("verify-pass\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, tc.mode); err != nil {
			t.Fatal(err)
		}
		var warnings bytes.Buffer
		pass, err := escrowVerificationPassphrase(path, &warnings)
		if err != nil || pass != "verify-pass" {
			t.Fatalf("mode %04o: passphrase = %q, %v; want the file's", tc.mode, pass, err)
		}
		said := warnings.String()
		if warned := strings.Contains(said, "can be read by users other than its owner"); warned != tc.warn {
			t.Fatalf("mode %04o: warned = %v, want %v:\n%s", tc.mode, warned, tc.warn, said)
		}
		if strings.Contains(said, "verify-pass") {
			t.Error("the warning carries the passphrase")
		}
	}
}
