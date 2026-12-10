// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// Coexistence: every hash dcctl itself writes (the per-area logins, and the
// hashes of the minted passwords) must pass the nats module's login_password_bcrypts
// validation, or an install or upgrade would be refused for a value dcctl made. The
// pattern is read from the shipped main.tf, so a tightening there is judged against
// real bcrypt output at the production cost. (The file is outside this module; run
// with -count=1.)
func TestMintedLoginHashesPassTheModuleValidation(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "opentofu", "modules", "nats", "main.tf"))
	require.NoError(t, err)
	m := regexp.MustCompile(`can\(regex\(("[^"]*"), h\)\)`).FindSubmatch(src)
	require.NotNil(t, m, "the login_password_bcrypts hash pattern was not found in main.tf")
	expr, err := strconv.Unquote(string(m[1]))
	require.NoError(t, err)
	hashRe := regexp.MustCompile(expr)

	c, err := GenerateCredentials()
	require.NoError(t, err)
	c, err = c.WithLogins(nil, nil)
	require.NoError(t, err)
	for p, l := range c.Logins {
		require.Regexp(t, hashRe, l.PasswordBcrypt, "minted login hash for %s", p)
	}
	// A reused hash is one a prior dcctl wrote at the same cost and prefix.
	old, err := bcrypt.GenerateFromPassword([]byte("pw"), servicePasswordBcryptCost)
	require.NoError(t, err)
	require.Regexp(t, hashRe, string(old))
	require.Regexp(t, hashRe, c.ServicePasswordBcrypt)
}
