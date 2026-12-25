// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// These tests count the SQL statements a presented credential costs when it is read from
// the database: every MQTT connect, and every credential-bearing event the credential
// cache cannot answer. The fixture here has NO credential cache, so its statement count
// IS that cost; the cache itself is tested in credential_cache_test.go.
//
// The refusal table is the other half, and it is the half that matters more: the lookup
// fetches the owning device on a JOIN, which the tenant-scope callback does NOT qualify
// (it adds its predicate to the statement's own table only). Every refusal the lookup made
// before must still be made, with the cross-tenant row as the one the join could have
// silently turned into a grant.

// stmtCounter records the SQL text of every query statement run on one database.
type stmtCounter struct {
	mu  sync.Mutex
	sql []string
}

var stmtCounterSeq atomic.Int64

// countQueries registers a statement recorder on the Api's database: Find and First run the
// query callbacks, Scan and Row the row callbacks, and both are statements a lookup pays for.
func countQueries(t *testing.T, api *Api) *stmtCounter {
	t.Helper()
	c := &stmtCounter{}
	record := func(tx *gorm.DB) {
		if tx.DryRun {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.sql = append(c.sql, tx.Statement.SQL.String())
	}
	name := fmt.Sprintf("test:count-queries-%d", stmtCounterSeq.Add(1))
	if err := api.RDB.Database.Callback().Query().After("gorm:query").Register(name, record); err != nil {
		t.Fatalf("register statement counter: %v", err)
	}
	if err := api.RDB.Database.Callback().Row().After("gorm:row").Register(name, record); err != nil {
		t.Fatalf("register row statement counter: %v", err)
	}
	return c
}

func (c *stmtCounter) reset() {
	c.mu.Lock()
	c.sql = nil
	c.mu.Unlock()
}

func (c *stmtCounter) taken() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sql...)
}

// credFixture is one device "dev" in tenant acme with an MQTT_BASIC credential "cred-1"
// storing "s3cret-0123456789" and an ACCESS_TOKEN credential "tok-1-0123456789abcdefghij", behind the cached decorator the
// resolver actually holds.
type credFixture struct {
	api      *Api
	capi     *CachedApi
	ctx      context.Context
	stmts    *stmtCounter
	devId    uint
	devToken string
}

// seedCredentialFixture seeds the rows of a credFixture into an Api whose tables are empty.
func seedCredentialFixture(t *testing.T, api *Api, stmts *stmtCounter) credFixture {
	t.Helper()
	return seedCredentialFixtureWithDeviceToken(t, api, stmts, "dev")
}

func seedCredentialFixtureWithDeviceToken(t *testing.T, api *Api, stmts *stmtCounter, token string) credFixture {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "acme")
	if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "dt"}); err != nil {
		t.Fatalf("seed device type: %v", err)
	}
	dev, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "dt"})
	if err != nil {
		t.Fatalf("seed device: %v", err)
	}
	secret := "s3cret-0123456789"
	if _, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{
		Token: "c-1", DeviceToken: token, CredentialType: string(CredentialMqttBasic),
		CredentialId: "cred-1", CredentialValue: &secret, Enabled: true,
	}); err != nil {
		t.Fatalf("seed basic credential: %v", err)
	}
	if _, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{
		Token: "c-2", DeviceToken: token, CredentialType: string(CredentialAccessToken),
		CredentialId: "tok-1-0123456789abcdefghij", Enabled: true,
	}); err != nil {
		t.Fatalf("seed access-token credential: %v", err)
	}
	stmts.reset()
	return credFixture{api: api, capi: NewCachedApi(api, &Caches{}), ctx: ctx, stmts: stmts, devId: dev.ID, devToken: token}
}

func newSQLiteCredentialFixture(t *testing.T) credFixture {
	t.Helper()
	api := newPartialUpdateApi(t, append(append([]any{}, deviceProfileTables...), &DeviceCredential{}, &DeviceReplacement{})...)
	return seedCredentialFixture(t, api, countQueries(t, api))
}

func accessToken(id string) *PresentedCredential {
	return &PresentedCredential{CredentialType: string(CredentialAccessToken), CredentialId: id}
}

// requireOneJoinedStatement asserts the call just measured ran exactly one statement, and
// that the statement read both the credential and its device — a count of one satisfied
// by a statement that never read the credential would be a pass for the wrong reason.
func requireOneJoinedStatement(t *testing.T, f credFixture, what string) {
	t.Helper()
	taken := f.stmts.taken()
	if len(taken) != 1 {
		t.Fatalf("%s ran %d statements, want 1: %v", what, len(taken), taken)
	}
	if !strings.Contains(taken[0], "device_credentials") || !strings.Contains(taken[0], "devices") {
		t.Fatalf("%s's one statement does not read both the credential and its device: %s", what, taken[0])
	}
	t.Logf("%s: %s", what, taken[0])
}

// Authenticating an access token is one statement, and stays one on a repeat: with no
// credential cache, the second call pays exactly what the first did.
func TestAuthenticatingACredentialIsOneStatement(t *testing.T) {
	f := newSQLiteCredentialFixture(t)
	now := time.Now()
	for i := 1; i <= 2; i++ {
		f.stmts.reset()
		d, err := f.capi.AuthenticateDevice(f.ctx, accessToken("tok-1-0123456789abcdefghij"), now)
		if err != nil || d == nil || d.Token != "dev" {
			t.Fatalf("call %d: got (%v, %v), want device dev", i, d, err)
		}
		requireOneJoinedStatement(t, f, fmt.Sprintf("access-token authentication (call %d)", i))
	}
}

// An MQTT_BASIC credential is one statement whether the secret is right or wrong, and a
// wrong one is still refused: the compare runs on the row the join returned.
func TestAuthenticatingAnMqttBasicCredentialIsOneStatement(t *testing.T) {
	f := newSQLiteCredentialFixture(t)
	now := time.Now()

	d, err := f.capi.AuthenticateDevice(f.ctx, basic("cred-1", "s3cret-0123456789"), now)
	if err != nil || d == nil || d.Token != "dev" {
		t.Fatalf("right secret: got (%v, %v), want device dev", d, err)
	}
	requireOneJoinedStatement(t, f, "basic authentication, right secret")

	f.stmts.reset()
	if _, err := f.capi.AuthenticateDevice(f.ctx, basic("cred-1", "wrong"), now); !errors.Is(err, ErrCredentialSecretMismatch) {
		t.Fatalf("wrong secret: got %v, want ErrCredentialSecretMismatch", err)
	}
	requireOneJoinedStatement(t, f, "basic authentication, wrong secret")
}

// The callout's resolve (no compare) is one statement too.
func TestResolvingACredentialForTheCalloutIsOneStatement(t *testing.T) {
	f := newSQLiteCredentialFixture(t)
	d, stored, err := f.capi.ResolveDeviceCredential(f.ctx, basic("cred-1", "wrong"), time.Now())
	if err != nil || d == nil || d.Token != "dev" || !verifies(stored, "s3cret-0123456789") {
		t.Fatalf("resolve: got (%v, %q, %v), want dev with its stored digest", d, stored, err)
	}
	requireOneJoinedStatement(t, f, "callout resolve")
}

// No connect lookup reads the hardware-replacement journal: the callout reads it once a connect is
// authenticated (ConnectReplacement), so a wrong password, an unknown username and every event
// check cost the one lookup statement and nothing more.
func TestConnectLookupsDoNotReadTheReplacementJournal(t *testing.T) {
	f := newSQLiteCredentialFixture(t)
	now := time.Now()
	if _, _, err := f.api.ResolveDeviceCredential(f.ctx, basic("cred-1", "wrong"), now); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	requireOneJoinedStatement(t, f, "password connect resolve")
	f.stmts.reset()
	d, err := f.api.AuthenticateDeviceConnect(f.ctx, accessToken("tok-1-0123456789abcdefghij"), now)
	if err != nil || d.ConnectCredentialID == 0 {
		t.Fatalf("access-token connect: %v, credential id %d", err, d.ConnectCredentialID)
	}
	requireOneJoinedStatement(t, f, "access-token connect")
	f.stmts.reset()
	if got := f.api.ConnectReplacement(f.ctx, d); got != 0 {
		t.Fatalf("a device never replaced has replacement %d", got)
	}
	taken := f.stmts.taken()
	if len(taken) != 1 || !strings.Contains(taken[0], "device_replacements") {
		t.Fatalf("control: the grant's read is one statement over the journal, got %v", taken)
	}
}

// bigMetadata is a 64 KiB JSON document: the kind of metadata the connect lookup must not
// read, and large enough that reading it would be the row's dominant cost.
func bigMetadata() string {
	return `{"blob":"` + strings.Repeat("a", 64<<10) + `"}`
}

// storeVariableWidthColumns gives the fixture's device and its MQTT_BASIC credential
// everything whose size the device's owner controls: a name, a description and an
// external id on the device, and a 64 KiB metadata document on both rows. It reads the
// rows back and fails unless they were stored, so a lookup that returns none of them
// cannot pass because the fixture never held them.
func storeVariableWidthColumns(t *testing.T, f credFixture) {
	t.Helper()
	blob := bigMetadata()
	mustExec(t, f.api.RDB.DB(f.ctx).Model(&Device{}).Where("id = ?", f.devId).Updates(map[string]any{
		"name": "a named device", "description": "a described device", "external_id": "ext-1", "metadata": blob,
	}))
	mustExec(t, f.api.RDB.DB(f.ctx).Model(&DeviceCredential{}).Where("credential_id = ?", "cred-1").
		Update("metadata", blob))

	var dev Device
	mustExec(t, f.api.RDB.DB(f.ctx).First(&dev, f.devId))
	if dev.Metadata == nil || len(*dev.Metadata) <= 64<<10 || !dev.Name.Valid || !dev.Description.Valid || !dev.ExternalId.Valid {
		t.Fatalf("control: the device's variable-width columns were not stored: %+v", dev)
	}
	var cred DeviceCredential
	mustExec(t, f.api.RDB.DB(f.ctx).Where("credential_id = ?", "cred-1").First(&cred))
	if cred.Metadata == nil || len(*cred.Metadata) <= 64<<10 {
		t.Fatal("control: the credential's metadata was not stored")
	}
	f.stmts.reset()
}

// requireReadsNoVariableWidthColumn asserts the recorded statement names none of the
// columns whose size the device's owner controls, and does name the ones the connect
// check needs. Column names are matched with their quotes on, so a table name cannot
// match "name".
func requireReadsNoVariableWidthColumn(t *testing.T, stmt string) {
	t.Helper()
	for _, banned := range []string{"metadata", "description", "external_id", "`name`", `"name"`} {
		if strings.Contains(stmt, banned) {
			t.Errorf("the connect lookup reads %s: %s", banned, stmt)
		}
	}
	for _, needed := range []string{"token", "secret_digest", "expires_at", "device_id"} {
		if !strings.Contains(stmt, needed) {
			t.Errorf("the connect lookup does not read %s: %s", needed, stmt)
		}
	}
}

// An MQTT password connect reads a fixed set of columns: the device it resolves carries
// its id, tenant and token and nothing else, however much the device stores. If it read
// the whole row, the time an EXISTING username costs would grow with the device's
// metadata, which is a timing signal an unknown username cannot give.
func TestTheConnectResolveReadsNoVariableWidthColumn(t *testing.T) {
	f := newSQLiteCredentialFixture(t)
	storeVariableWidthColumns(t, f)

	d, stored, err := f.capi.ResolveDeviceCredential(f.ctx, basic("cred-1", "wrong"), time.Now())
	if err != nil || d == nil {
		t.Fatalf("resolve: got (%v, %q, %v), want device dev", d, stored, err)
	}
	if d.Token != "dev" || d.ID != f.devId || d.TenantId != "acme" || !verifies(stored, "s3cret-0123456789") {
		t.Errorf("resolve: got device (id %d, tenant %q, token %q) with digest %q, want (%d, acme, dev) with a digest of s3cret",
			d.ID, d.TenantId, d.Token, stored, f.devId)
	}
	if d.Metadata != nil {
		t.Errorf("the resolved device carries %d bytes of metadata; the connect lookup must not read it", len(*d.Metadata))
	}
	if d.Name.Valid || d.Description.Valid || d.ExternalId.Valid {
		t.Errorf("the resolved device carries name %q, description %q, external id %q; the connect lookup must read none",
			d.Name.String, d.Description.String, d.ExternalId.String)
	}
	requireOneJoinedStatement(t, f, "callout resolve")
	requireReadsNoVariableWidthColumn(t, f.stmts.taken()[0])

	// Control: the per-event path still reads what the event resolver relies on (the
	// device type and external id), but not the variable-width columns. Without this, a
	// lookup that read nothing for anyone would pass above.
	f.stmts.reset()
	full, err := f.capi.AuthenticateDevice(f.ctx, basic("cred-1", "s3cret-0123456789"), time.Now())
	if err != nil || full == nil || full.DeviceTypeId == 0 || !full.ExternalId.Valid ||
		full.Metadata != nil || full.Name.Valid {
		t.Fatalf("control: AuthenticateDevice must read the resolver's columns and no variable-width one, got (%+v, %v)", full, err)
	}
}

// A known and an unknown username cost the connect the SAME statement: one, byte-equal
// (the recorded text holds placeholders, not values), so an existing username runs no
// query an unknown one does not.
func TestTheConnectResolveRunsTheSameStatementForAnUnknownUsername(t *testing.T) {
	f := newSQLiteCredentialFixture(t)
	now := time.Now()

	if _, _, err := f.capi.ResolveDeviceCredential(f.ctx, basic("cred-1", "wrong"), now); err != nil {
		t.Fatalf("known username: %v", err)
	}
	known := f.stmts.taken()

	f.stmts.reset()
	if _, _, err := f.capi.ResolveDeviceCredential(f.ctx, basic("nobody", "wrong"), now); !errors.Is(err, ErrCredentialNotResolved) {
		t.Fatalf("unknown username: got %v, want ErrCredentialNotResolved", err)
	}
	unknown := f.stmts.taken()

	if len(known) != 1 || len(unknown) != 1 {
		t.Fatalf("known ran %d statements, unknown %d; want 1 each:\nknown:   %v\nunknown: %v",
			len(known), len(unknown), known, unknown)
	}
	if known[0] != unknown[0] {
		t.Errorf("a known and an unknown username ran different statements:\nknown:   %s\nunknown: %s", known[0], unknown[0])
	}
}

// Every refusal the lookup made before, it still makes — each in one statement.
func TestCredentialLookupRefusesExactlyWhatItRefusedBefore(t *testing.T) {
	runCredentialLookupControls(t, newSQLiteCredentialFixture)
}

// runCredentialLookupControls is the refusal table, shared by the SQLite test above and
// the PostgreSQL one behind the integration tag. fresh must return a newly seeded fixture.
func runCredentialLookupControls(t *testing.T, fresh func(t *testing.T) credFixture) {
	now := time.Now()
	cases := []struct {
		name string
		// arrange changes the fixture; it returns the presented credential to look up.
		arrange func(t *testing.T, f credFixture) *PresentedCredential
		want    error
		// alsoResolve runs the callout's ResolveDeviceCredential too.
		alsoResolve bool
	}{
		{
			name:        "unknown credential",
			arrange:     func(t *testing.T, f credFixture) *PresentedCredential { return basic("nobody", "x") },
			want:        ErrCredentialNotResolved,
			alsoResolve: true,
		},
		{
			name: "disabled credential",
			arrange: func(t *testing.T, f credFixture) *PresentedCredential {
				mustExec(t, f.api.RDB.DB(f.ctx).Model(&DeviceCredential{}).
					Where("credential_id = ?", "cred-1").Update("enabled", false))
				return basic("cred-1", "s3cret-0123456789")
			},
			want:        ErrCredentialNotResolved,
			alsoResolve: true,
		},
		{
			name: "soft-deleted device",
			arrange: func(t *testing.T, f credFixture) *PresentedCredential {
				// A gorm SOFT delete of the device row alone. DeleteDevice would hard-delete
				// the credentials with it, and then there would be no row to join from.
				mustExec(t, f.api.RDB.DB(f.ctx).Delete(&Device{}, f.devId))
				return basic("cred-1", "s3cret-0123456789")
			},
			want:        ErrCredentialNotResolved,
			alsoResolve: true,
		},
		{
			name: "credential of another tenant",
			arrange: func(t *testing.T, f credFixture) *PresentedCredential {
				beta := core.WithTenant(context.Background(), "beta")
				if _, err := f.api.CreateDeviceType(beta, &DeviceTypeCreateRequest{Token: "dt"}); err != nil {
					t.Fatalf("seed beta type: %v", err)
				}
				if _, err := f.api.CreateDevice(beta, &DeviceCreateRequest{Token: "bdev", DeviceTypeToken: "dt"}); err != nil {
					t.Fatalf("seed beta device: %v", err)
				}
				secret := "s3cret-0123456789"
				if _, err := f.api.CreateDeviceCredential(beta, &DeviceCredentialCreateRequest{
					Token: "bc-1", DeviceToken: "bdev", CredentialType: string(CredentialMqttBasic),
					CredentialId: "beta-only", CredentialValue: &secret, Enabled: true,
				}); err != nil {
					t.Fatalf("seed beta credential: %v", err)
				}
				return basic("beta-only", "s3cret-0123456789")
			},
			want:        ErrCredentialNotResolved,
			alsoResolve: true,
		},
		{
			name: "expired credential",
			arrange: func(t *testing.T, f credFixture) *PresentedCredential {
				mustExec(t, f.api.RDB.DB(f.ctx).Model(&DeviceCredential{}).Where("credential_id = ?", "cred-1").
					Update("expires_at", sql.NullTime{Time: now.Add(-time.Hour), Valid: true}))
				return basic("cred-1", "s3cret-0123456789")
			},
			want:        ErrCredentialExpired,
			alsoResolve: true,
		},
		{
			// Corrupt data: an acme credential whose device_id names a device in beta.
			// CreateDeviceCredential cannot produce this (it resolves the device inside the
			// tenant), so the row is inserted directly. The join carries no tenant predicate
			// for the device, so this is the refusal the in-memory check exists for.
			name: "device_id pointing into another tenant",
			arrange: func(t *testing.T, f credFixture) *PresentedCredential {
				beta := core.WithTenant(context.Background(), "beta")
				if _, err := f.api.CreateDeviceType(beta, &DeviceTypeCreateRequest{Token: "dt"}); err != nil {
					t.Fatalf("seed beta type: %v", err)
				}
				foreign, err := f.api.CreateDevice(beta, &DeviceCreateRequest{Token: "foreign", DeviceTypeToken: "dt"})
				if err != nil {
					t.Fatalf("seed foreign device: %v", err)
				}
				row := &DeviceCredential{
					DeviceCredential: identity.DeviceCredential{
						DeviceId:       foreign.ID,
						CredentialType: string(CredentialMqttBasic),
						CredentialId:   "crossed",
						SecretDigest:   testDigest("s3cret-0123456789"),
						Enabled:        true,
					},
				}
				row.Token = "c-crossed"
				mustExec(t, f.api.RDB.DB(f.ctx).Create(row))
				return basic("crossed", "s3cret-0123456789")
			},
			want:        ErrCredentialNotResolved,
			alsoResolve: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := fresh(t)
			presented := tc.arrange(t, f)

			f.stmts.reset()
			d, err := f.capi.AuthenticateDevice(f.ctx, presented, now)
			if !errors.Is(err, tc.want) {
				t.Fatalf("AuthenticateDevice: got (%v, %v), want %v", d, err, tc.want)
			}
			if taken := f.stmts.taken(); len(taken) != 1 {
				t.Errorf("AuthenticateDevice ran %d statements, want 1: %v", len(taken), taken)
			}

			if tc.alsoResolve {
				f.stmts.reset()
				d, _, err := f.capi.ResolveDeviceCredential(f.ctx, presented, now)
				if !errors.Is(err, tc.want) {
					t.Fatalf("ResolveDeviceCredential: got (%v, %v), want %v", d, err, tc.want)
				}
				if taken := f.stmts.taken(); len(taken) != 1 {
					t.Errorf("ResolveDeviceCredential ran %d statements, want 1: %v", len(taken), taken)
				}
			}
		})
	}
}

func mustExec(t *testing.T, result *gorm.DB) {
	t.Helper()
	if result.Error != nil {
		t.Fatalf("arrange: %v", result.Error)
	}
}
