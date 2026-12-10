// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestNATSAreaLoginBcryptValidation(t *testing.T) {
	src, err := fs.ReadFile(OpenTofu(), "modules/nats/main.tf")
	if err != nil {
		t.Fatal(err)
	}

	// Exercise the regex from the shipped variable validation without provider binaries.
	// Match the enclosing alltrue expression so the check must apply to every login.
	variable := regexp.MustCompile(`(?ms)^variable "login_password_bcrypts" \{(.*?)^\}`).FindSubmatch(src)
	if variable == nil {
		t.Fatal("missing login_password_bcrypts variable")
	}
	condition := regexp.MustCompile(`validation \{ condition = alltrue\(\[\s*for u, h in var\.login_password_bcrypts : can\(regex\("[^"]+", u\)\) && can\(regex\(("(?:\\.|[^"\\])*"), h\)\)\s*\]\) error_message =`)
	pattern := condition.FindStringSubmatch(strings.Join(strings.Fields(string(variable[1])), " "))
	if pattern == nil {
		t.Fatal("login_password_bcrypts must validate the username and hash for every login")
	}
	testLoginHashPattern(t, pattern[1])
}

func TestMQTT5PreviewLoginBcryptValidation(t *testing.T) {
	src, err := fs.ReadFile(OpenTofu(), "modules/nats/main.tf")
	if err != nil {
		t.Fatal(err)
	}

	condition := regexp.MustCompile(`alltrue\(\[for hash in values\(var\.mqtt5_preview\.passwords\) : can\(regex\(("(?:\\.|[^"\\])*"), hash\)\)\]\)`)
	pattern := condition.FindSubmatch(src)
	if pattern == nil {
		t.Fatal("mqtt5_preview must validate the hash for every login")
	}
	testLoginHashPattern(t, string(pattern[1]))
}

func testLoginHashPattern(t *testing.T, quoted string) {
	t.Helper()
	expression, err := strconv.Unquote(quoted)
	if err != nil {
		t.Fatal(err)
	}
	hashPattern, err := regexp.Compile(expression)
	if err != nil {
		t.Fatal(err)
	}

	const body = "abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ012./"
	const valid = "$2a$10$" + body
	for _, tc := range []struct {
		name string
		hash string
		want bool
	}{
		{"2a", valid, true},
		{"2b", "$2b$10$" + body, true},
		{"2y", "$2y$10$" + body, true},
		{"2x", "$2x$10$" + body, false},
		{"wrong major version", "$3a$10$" + body, false},
		{"plaintext with bcrypt prefix", "$2a$malformed", false},
		{"one-digit cost", "$2a$1$" + body, false},
		{"cost below 04", "$2a$03$" + body, false},
		{"cost above 31", "$2a$32$" + body, false},
		{"cost 04", "$2a$04$" + body, true},
		{"cost 31", "$2a$31$" + body, true},
		{"three-digit cost", "$2a$100$" + body, false},
		{"nondigit cost", "$2a$1x$" + body, false},
		{"short body", valid[:len(valid)-1], false},
		{"long body", valid + "a", false},
		{"invalid alphabet", valid[:len(valid)-1] + "+", false},
		{"leading text", " " + valid, false},
		{"trailing text", valid + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hashPattern.MatchString(tc.hash); got != tc.want {
				t.Errorf("login validation accepted = %t, want %t", got, tc.want)
			}
		})
	}
}
