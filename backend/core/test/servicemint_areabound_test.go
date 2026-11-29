// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeAreaBoundListFixture writes the stand-in for auth's closed area-bound list, naming the one
// area-bound area the repository has.
func writeAreaBoundListFixture(t *testing.T, root string) {
	t.Helper()
	writeMintFixture(t, root, "backend/core/auth/area_service_token.go", `package auth
var areaBoundCallers = map[string]struct{}{
	"automation": {},
}`)
}

// The two ways an area-bound service builds its mint: through Peers (and a forwarder that carries
// them), and through a direct svcclient.New. SUBJECT is replaced by each planted spelling.
var areaBoundMintForms = map[string]string{
	"peers": `package automation
import s "github.com/devicechain-io/dc-microservice/svcclient"
import a "github.com/devicechain-io/dc-microservice/auth"
import g "github.com/devicechain-io/dc-microservice/governance"
func wire() {
 peers := s.NewPeers(infra, SUBJECT)
 peers.Client(a.TenantRead)
 g.NewTenantLifecycleGateFor(peers, nil)
}
`,
	"direct": `package automation
import s "github.com/devicechain-io/dc-microservice/svcclient"
import a "github.com/devicechain-io/dc-microservice/auth"
func wire() { s.New(nil, "", SUBJECT, []string{string(a.TenantRead)}) }
`,
}

var areaBoundCeiling = map[string][]string{"fixture": {"tenant:read"}, "automation": {"tenant:read"}}

func areaBoundMintProblems(t *testing.T, form, subject string) []string {
	t.Helper()
	root := newAreaMintFixture(t)
	writeMintFixture(t, root, "backend/services/automation/main.go", strings.Replace(areaBoundMintForms[form], "SUBJECT", subject, 1))
	sites, err := serviceMintSitesUnder(root, fixtureMintForwarders())
	if err != nil {
		t.Fatal(err)
	}
	return checkMintSites(sites, areaBoundCeiling)
}

// Five planted spellings of an area-bound subject, in both mint forms. Each is red with the
// area-bound problem, which names what it got, so the five problem strings are distinct from each
// other and from the generic ones ("absent from ceiling", "must end in .FunctionalArea") a
// misspelled subject would otherwise fall into. The exact literal is the positive control.
func TestServiceMintAreaBoundSubjectMustBeTheLiteral(t *testing.T) {
	planted := []string{`"Automation"`, `"AUTOMATION"`, `" automation"`, `"device-management"`, `Microservice.FunctionalArea`}
	for form := range areaBoundMintForms {
		t.Run(form, func(t *testing.T) {
			if problems := areaBoundMintProblems(t, form, `"automation"`); len(problems) != 0 {
				t.Fatalf("the exact literal is refused:\n%s", strings.Join(problems, "\n"))
			}
			seen := map[string]string{}
			for _, subject := range planted {
				problems := areaBoundMintProblems(t, form, subject)
				want := `backend/services/automation/main.go:wire: area-bound subject must be the literal "automation" (got ` + subject + `)`
				var found string
				for _, p := range problems {
					if strings.HasPrefix(p, want) {
						found = p
					}
					if strings.Contains(p, "absent from ceiling") || strings.HasSuffix(p, "must end in .FunctionalArea") {
						t.Errorf("%s: a generic problem stands in for the area-bound one: %s", subject, p)
					}
				}
				if found == "" {
					t.Fatalf("planted %s was not reported as an area-bound subject:\n%s", subject, strings.Join(problems, "\n"))
				}
				if other, dup := seen[found]; dup {
					t.Fatalf("planted %s and %s report the same problem: %s", subject, other, found)
				}
				seen[found] = subject
			}
		})
	}
}

// The rule follows the area-bound LIST, not the directory name "automation": a directory that is
// not on the list keeps the .FunctionalArea rule, and a literal there is still refused with it.
func TestServiceMintAreaBoundRuleFollowsTheList(t *testing.T) {
	root := newAreaMintFixture(t)
	writeMintFixture(t, root, "backend/core/auth/area_service_token.go", `package auth
var areaBoundCallers = map[string]struct{}{"other": {}}`)
	writeMintFixture(t, root, "backend/services/automation/main.go", strings.Replace(areaBoundMintForms["peers"], "SUBJECT", `"automation"`, 1))
	sites, err := serviceMintSitesUnder(root, fixtureMintForwarders())
	if err != nil {
		t.Fatal(err)
	}
	problems := strings.Join(checkMintSites(sites, areaBoundCeiling), "\n")
	if !strings.Contains(problems, "automation/main.go:wire: NewPeers subject must end in .FunctionalArea") {
		t.Fatalf("an area off the list escaped the .FunctionalArea rule:\n%s", problems)
	}
	if strings.Contains(problems, "area-bound subject") {
		t.Fatalf("an area off the list was judged area-bound:\n%s", problems)
	}
}

// The list is read from source and must be there: an absent, renamed, empty or unreadable list
// is an error, never an empty set that silently turns the literal rule off.
func TestServiceMintAreaBoundListFailsClosed(t *testing.T) {
	for name, source := range map[string]string{
		"absent":      "",
		"renamed":     "package auth\nvar areaBoundCallerSet = map[string]struct{}{\"automation\": {}}",
		"empty":       "package auth\nvar areaBoundCallers = map[string]struct{}{}",
		"non-literal": "package auth\nconst name = \"automation\"\nvar areaBoundCallers = map[string]struct{}{name: {}}",
		"not a map":   "package auth\nvar areaBoundCallers = build()",
	} {
		t.Run(name, func(t *testing.T) {
			root := newAreaMintFixture(t)
			path := filepath.Join(root, "backend/core/auth/area_service_token.go")
			if source == "" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else {
				writeMintFixture(t, root, "backend/core/auth/area_service_token.go", source)
			}
			if _, err := serviceMintSitesUnder(root, fixtureMintForwarders()); err == nil {
				t.Fatal("the scan ran without an area-bound list")
			}
			if _, err := areaBoundCallersUnder(token.NewFileSet(), root); err == nil {
				t.Fatal("a damaged list parsed")
			}
		})
	}
}
