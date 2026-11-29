// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
)

func access(username string) *auth.Claims {
	return &auth.Claims{Tenant: "t1", Username: username, TokenType: auth.TokenTypeAccess,
		RegisteredClaims: jwt.RegisteredClaims{Subject: username}}
}

func service(subject string) *auth.Claims {
	return &auth.Claims{Username: subject, TokenType: auth.TokenTypeService,
		RegisteredClaims: jwt.RegisteredClaims{Subject: subject}}
}

func TestFromClaims(t *testing.T) {
	person := access("ada@example.com")

	superuser := access("root@example.com")
	superuser.ActingAsSuperuser = true

	byClientID := access("ada@example.com")
	byClientID.ClientId = "mcp-client"
	byScope := access("ada@example.com")
	byScope.Scope = "devices:read"
	byAudience := access("ada@example.com")
	byAudience.Audience = jwt.ClaimStrings{"https://mcp.example.com"}
	byProposal := access("ada@example.com")
	byProposal.Authorities = []string{"device:read", "command" + auth.ProposalAuthoritySuffix}

	// A tenant service account, exactly as IssueServiceAccountAccess mints it: an access token
	// with a client_id and a service-account subject.
	account := access(auth.ServiceAccountSubject("acct-1"))
	account.ClientId = "acct-client"
	// The same subject without the client_id: only the service-account arm can catch it.
	accountNoClient := access(auth.ServiceAccountSubject("acct-1"))
	accountSubjectOnly := access("ada@example.com")
	accountSubjectOnly.Subject = auth.ServiceAccountSubject("acct-1")
	// The mirror image: a service-account username over an ordinary subject, with no OAuth
	// marker. Only the username half of the service-account arm can catch it; without that half
	// it would fall through to MANUAL.
	accountUsernameOnly := access(auth.ServiceAccountSubject("acct-1"))
	accountUsernameOnly.Subject = "ada@example.com"
	// A service-account subject on a service token is still never SCHEDULE.
	accountService := service(auth.ServiceAccountSubject("acct-1"))

	refresh := access("ada@example.com")
	refresh.TokenType = auth.TokenTypeRefresh
	identity := access("ada@example.com")
	identity.TokenType = auth.TokenTypeIdentity
	identity.Tenant = ""
	untyped := access("ada@example.com")
	untyped.TokenType = ""
	unknown := access("ada@example.com")
	unknown.TokenType = "ACCESS"

	// An agent service token: a service subject but an OAuth audience. Agent wins.
	agentService := service("event-processing")
	agentService.Audience = jwt.ClaimStrings{"https://mcp.example.com"}

	for _, tc := range []struct {
		name   string
		claims *auth.Claims
		cause  bool
		want   Class
	}{
		{"nil claims", nil, false, ClassOptimization},
		{"nil claims with a cause", nil, true, ClassOptimization},
		{"agent by client_id", byClientID, false, ClassOptimization},
		{"agent by scope", byScope, false, ClassOptimization},
		{"agent by audience", byAudience, false, ClassOptimization},
		{"agent by a propose authority", byProposal, false, ClassOptimization},
		{"agent with a cause", byClientID, true, ClassOptimization},
		{"agent service token with a cause", agentService, true, ClassOptimization},
		{"service account", account, false, ClassOptimization},
		{"service account, no client_id", accountNoClient, false, ClassOptimization},
		{"service account, username prefix only", accountUsernameOnly, false, ClassOptimization},
		{"service account, subject prefix only", accountSubjectOnly, false, ClassOptimization},
		{"service account on a service token with a cause", accountService, true, ClassOptimization},
		{"service with a cause", service("event-processing"), true, ClassSchedule},
		{"service without a cause", service("event-processing"), false, ClassOptimization},
		{"person", person, false, ClassManual},
		{"person with a cause", person, true, ClassManual},
		{"superuser in a tenant", superuser, false, ClassManual},
		{"refresh token", refresh, false, ClassOptimization},
		{"refresh token with a cause", refresh, true, ClassOptimization},
		{"identity token", identity, false, ClassOptimization},
		{"empty token type", untyped, false, ClassOptimization},
		{"unknown token type", unknown, true, ClassOptimization},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := FromClaims(tc.claims, tc.cause); got != tc.want {
				t.Fatalf("FromClaims = %s, want %s", got, tc.want)
			}
		})
	}
}

// TestFromClaimsNeverAnswersAboveManual is the property behind the table: EMERGENCY and SAFETY
// have no producing path, and nothing but an access token reaches MANUAL.
func TestFromClaimsNeverAnswersAboveManual(t *testing.T) {
	types := []string{auth.TokenTypeAccess, auth.TokenTypeRefresh, auth.TokenTypeIdentity, auth.TokenTypeService, "", "x"}
	for _, typ := range types {
		for _, cause := range []bool{false, true} {
			for _, sudo := range []bool{false, true} {
				c := access("ada@example.com")
				c.TokenType, c.ActingAsSuperuser = typ, sudo
				got := FromClaims(c, cause)
				if got.Rank() > ClassManual.Rank() {
					t.Errorf("type %q cause %v: %s ranks above MANUAL", typ, cause, got)
				}
				if got == ClassManual && typ != auth.TokenTypeAccess {
					t.Errorf("type %q answered MANUAL", typ)
				}
				if got == ClassSchedule && (typ != auth.TokenTypeService || !cause) {
					t.Errorf("type %q cause %v answered SCHEDULE", typ, cause)
				}
			}
		}
	}
}

func TestWriterFor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims *auth.Claims
		want   string
	}{
		{"nil", nil, ""},
		{"person", access("ada@example.com"), "principal:ada@example.com"},
		{"service account", access(auth.ServiceAccountSubject("acct-1")), "principal:service-account:acct-1"},
		{"service", service("event-processing"), "service:event-processing"},
		{"service with no subject", service(""), ""},
		{"person with no username", access(""), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := WriterFor(tc.claims); got != tc.want {
				t.Fatalf("WriterFor = %q, want %q", got, tc.want)
			}
		})
	}
	// Every non-empty writer WriterFor builds is one Validate accepts.
	for _, c := range []*auth.Claims{access("ada@example.com"), service("event-processing")} {
		if err := (Stamp{Class: FromClaims(c, false), Writer: WriterFor(c)}).Validate(); err != nil {
			t.Errorf("stamp from %q: %v", c.Username, err)
		}
	}
	// An empty writer from WriterFor makes the stamp fail, never record an anonymous writer.
	if err := (Stamp{Class: ClassManual, Writer: WriterFor(nil)}).Validate(); err == nil {
		t.Error("a stamp from nil claims validated")
	}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		in       sql.NullString
		want     Class
		recorded bool
	}{
		{sql.NullString{}, ClassOptimization, false},
		{sql.NullString{String: "MANUAL"}, ClassOptimization, false}, // NULL whatever String holds
		{sql.NullString{Valid: true}, ClassOptimization, false},
		{sql.NullString{String: "manual", Valid: true}, ClassOptimization, false},
		{sql.NullString{String: "MANUAL ", Valid: true}, ClassOptimization, false},
		{sql.NullString{String: "HUMAN_DIRECT", Valid: true}, ClassOptimization, false},
		{sql.NullString{String: "EMERGENCY", Valid: true}, ClassEmergency, true},
		{sql.NullString{String: "SAFETY", Valid: true}, ClassSafety, true},
		{sql.NullString{String: "MANUAL", Valid: true}, ClassManual, true},
		{sql.NullString{String: "SCHEDULE", Valid: true}, ClassSchedule, true},
		{sql.NullString{String: "OPTIMIZATION", Valid: true}, ClassOptimization, true},
	} {
		got, recorded := Parse(tc.in)
		if got != tc.want || recorded != tc.recorded {
			t.Errorf("Parse(%+v) = (%s, %v), want (%s, %v)", tc.in, got, recorded, tc.want, tc.recorded)
		}
	}
}

func TestRankIsATotalOrder(t *testing.T) {
	cs := Classes()
	if len(cs) != 5 {
		t.Fatalf("%d classes, want 5", len(cs))
	}
	for i := range cs {
		if !cs[i].Valid() {
			t.Errorf("%s is not valid", cs[i])
		}
		if i > 0 && cs[i-1].Rank() <= cs[i].Rank() {
			t.Errorf("%s (%d) does not rank above %s (%d)", cs[i-1], cs[i-1].Rank(), cs[i], cs[i].Rank())
		}
	}
	if ClassOptimization.Rank() != 1 || ClassEmergency.Rank() != 5 {
		t.Errorf("OPTIMIZATION ranks %d and EMERGENCY %d; want 1 and 5", ClassOptimization.Rank(), ClassEmergency.Rank())
	}
	for _, bad := range []Class{"", "manual", "HUMAN_DIRECT", "OPTIMISATION"} {
		if bad.Valid() || bad.Rank() != 0 {
			t.Errorf("%q: valid %v, rank %d; want invalid, 0", bad, bad.Valid(), bad.Rank())
		}
	}
}

func TestStampValidate(t *testing.T) {
	ok := []Stamp{
		{Class: ClassManual, Writer: "principal:ada@example.com"},
		{Class: ClassSchedule, Writer: "service:event-processing"},
		{Class: ClassOptimization, Writer: "fleetop:op-1"},
		{Class: ClassManual, Writer: "fleetop:" + strings.Repeat("x", MaxWriterBytes-len("fleetop:"))},
	}
	for _, s := range ok {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	for _, tc := range []struct {
		name string
		s    Stamp
		msg  string
	}{
		{"zero", Stamp{}, "zero stamp"},
		{"no class", Stamp{Writer: "principal:ada"}, "not an origin class"},
		{"unknown class", Stamp{Class: "manual", Writer: "principal:ada"}, "not an origin class"},
		{"empty writer", Stamp{Class: ClassManual}, "empty writer"},
		{"over-long writer", Stamp{Class: ClassManual, Writer: "fleetop:" + strings.Repeat("x", MaxWriterBytes-len("fleetop:")+1)}, "over 512"},
		{"unknown prefix", Stamp{Class: ClassManual, Writer: "user:ada"}, "no known prefix"},
		{"bare name", Stamp{Class: ClassManual, Writer: "ada@example.com"}, "no known prefix"},
		{"prefix case", Stamp{Class: ClassManual, Writer: "Principal:ada"}, "no known prefix"},
		{"bare principal prefix", Stamp{Class: ClassManual, Writer: "principal:"}, "names nothing"},
		{"bare service prefix", Stamp{Class: ClassManual, Writer: "service:"}, "names nothing"},
		{"bare fleetop prefix", Stamp{Class: ClassManual, Writer: "fleetop:"}, "names nothing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.s.Validate()
			if !errors.Is(err, ErrInvalidStamp) {
				t.Fatalf("Validate = %v, want ErrInvalidStamp", err)
			}
			if !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("Validate = %v, want it to say %q", err, tc.msg)
			}
		})
	}
}
