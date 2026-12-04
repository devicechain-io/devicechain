// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadRootKeyFile(t *testing.T) {
	const legacy = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	const projected = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq="
	for _, tc := range []struct {
		name string
		file bool
		data string
		want string
	}{
		{name: "legacy fallback", want: legacy},
		{name: "projected key takes precedence", file: true, data: projected + "\n", want: projected},
		{name: "malformed projection fails closed", file: true, data: "invalid"},
		{name: "empty projection fails closed", file: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rootKey")
			if tc.file {
				if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := SecretsConfiguration{RootKey: legacy}
			err := cfg.LoadRootKeyFile(path)
			if tc.want == "" {
				if err == nil {
					t.Fatal("accepted an invalid mounted root key")
				}
				return
			}
			if err != nil || cfg.RootKey != tc.want {
				t.Fatalf("did not load the expected root key: %v", err)
			}
		})
	}
}
