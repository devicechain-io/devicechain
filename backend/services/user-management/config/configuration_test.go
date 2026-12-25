// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// aBcryptHash is a real bcrypt hash used wherever a seed client's SecretHash must be
// well-formed (config now rejects a non-bcrypt hash — e.g. cleartext).
func aBcryptHash(t *testing.T) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte("a-client-secret"), bcrypt.MinCost)
	assert.NoError(t, err)
	return string(h)
}

// Loading an empty document defaults the superuser's EMAIL (ADR-033), and only its
// email: the password is not configuration (see AuthConfiguration.SuperuserEmail), so
// there is no field a default could fill.
func TestLoadDefaultsSuperuser(t *testing.T) {
	cfg := &UserManagementConfiguration{}
	err := core.LoadConfiguration([]byte(``), cfg)

	assert.NoError(t, err)
	assert.Equal(t, "superuser@devicechain.local", cfg.Auth.SuperuserEmail)
	assert.Equal(t, 900, cfg.Auth.AccessTokenTtlSeconds)
	assert.Equal(t, 604800, cfg.Auth.RefreshTokenTtlSeconds)
	assert.Equal(t, 8, cfg.Auth.SigningKeyRetentionDays)
	assert.Equal(t, 0, cfg.Auth.SigningKeyMaxAgeDays)
	assert.NoError(t, cfg.Validate())
}

// 🔴 A DOCUMENT STILL CARRYING A SEED PASSWORD FAILS TO LOAD, and it must keep failing.
// The key used to exist, with a literal default; it now has no field at all, so the
// strict decoder rejects it as unknown. Declaring it RETIRED instead would strip it with
// a warning and load — seeding the superuser from the environment while the operator
// believes the password is the one they wrote here. The value is asserted not to appear
// in the error, since that error is logged.
func TestADocumentCarryingASuperuserPasswordIsRefused(t *testing.T) {
	cfg := &UserManagementConfiguration{}
	err := core.LoadConfiguration([]byte(`{"auth":{"superuserPassword":"an-operator-choice"}}`), cfg)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "superuserPassword")
	assert.NotContains(t, err.Error(), "an-operator-choice")
	if r, ok := any(cfg).(core.ConfigRetirer); ok {
		for k := range r.RetiredConfigKeys() {
			assert.NotContains(t, strings.ToLower(k), "superuserpassword",
				"the seed password must stay an unknown key, not a retired one")
		}
	}
}

// The constructor and the load path share one source of defaults.
func TestDefaultConfigurationValid(t *testing.T) {
	cfg := NewUserManagementConfiguration()
	assert.Equal(t, "superuser@devicechain.local", cfg.Auth.SuperuserEmail)
	assert.NoError(t, cfg.Validate())
}

// A non-positive refresh-token TTL fails validation closed so a key-value store
// is never created with a zero/negative TTL.
func TestValidateRejectsNonPositiveRefreshTtl(t *testing.T) {
	cfg := &UserManagementConfiguration{
		Auth: AuthConfiguration{
			AccessTokenTtlSeconds:  900,
			RefreshTokenTtlSeconds: -1,
			SuperuserEmail:         "superuser@devicechain.local",
		},
	}
	assert.Error(t, cfg.Validate())
}

// Token TTLs must be refused before their seconds-to-Duration conversion overflows.
func TestTokenTtlThatOverflowsADurationIsRefusedAtLoad(t *testing.T) {
	for _, key := range []string{"accessTokenTtlSeconds", "refreshTokenTtlSeconds"} {
		for _, seconds := range []int{MaxDurationSeconds + 1, math.MaxInt} {
			t.Run(fmt.Sprintf("%s/%d", key, seconds), func(t *testing.T) {
				cfg := &UserManagementConfiguration{}
				doc := fmt.Sprintf(`{"auth":{"%s":%d}}`, key, seconds)
				err := core.LoadConfiguration([]byte(doc), cfg)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "auth."+key)
			})
		}
	}
}

// The largest safe TTL still loads unchanged for each token type.
func TestTokenTtlAtDurationBoundStillLoads(t *testing.T) {
	for _, key := range []string{"accessTokenTtlSeconds", "refreshTokenTtlSeconds"} {
		t.Run(key, func(t *testing.T) {
			cfg := &UserManagementConfiguration{}
			doc := fmt.Sprintf(`{"auth":{"%s":%d}}`, key, MaxDurationSeconds)
			require.NoError(t, core.LoadConfiguration([]byte(doc), cfg))
			require.NoError(t, cfg.Validate())
			if key == "accessTokenTtlSeconds" {
				assert.Equal(t, MaxDurationSeconds, cfg.Auth.AccessTokenTtlSeconds)
			} else {
				assert.Equal(t, MaxDurationSeconds, cfg.Auth.RefreshTokenTtlSeconds)
			}
		})
	}
}

// A negative signing-key age, or one whose day count overflows the Duration conversion in
// main.go, reached MaybeRotateOnAge as a non-positive age, which reads as "rotation off":
// the instance then signed with one key indefinitely without a word. Each row loaded with
// no error before this check existed.
func TestSigningKeyAgesOutOfRangeAreRefusedAtLoad(t *testing.T) {
	for _, key := range []string{"signingKeyMaxAgeDays", "signingKeyRetentionDays"} {
		for _, days := range []int{-1, MaxSigningKeyDays + 1, 200000} {
			t.Run(fmt.Sprintf("%s/%d", key, days), func(t *testing.T) {
				cfg := &UserManagementConfiguration{}
				doc := fmt.Sprintf(`{"auth":{"%s":%d}}`, key, days)
				err := core.LoadConfiguration([]byte(doc), cfg)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "auth."+key)
			})
		}
	}
}

// 0 still means "rotation off" for the max age and "the default" for the retention, and
// every value up to the overflow bound still loads unchanged.
func TestSigningKeyAgesInRangeStillLoad(t *testing.T) {
	cases := []struct {
		key  string
		days int
		want int
	}{
		{"signingKeyMaxAgeDays", 0, 0},
		{"signingKeyMaxAgeDays", 90, 90},
		{"signingKeyMaxAgeDays", MaxSigningKeyDays, MaxSigningKeyDays},
		{"signingKeyRetentionDays", 0, 8},
		{"signingKeyRetentionDays", 30, 30},
		{"signingKeyRetentionDays", MaxSigningKeyDays, MaxSigningKeyDays},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s/%d", tc.key, tc.days), func(t *testing.T) {
			cfg := &UserManagementConfiguration{}
			doc := fmt.Sprintf(`{"auth":{"%s":%d}}`, tc.key, tc.days)
			require.NoError(t, core.LoadConfiguration([]byte(doc), cfg))
			if tc.key == "signingKeyMaxAgeDays" {
				assert.Equal(t, tc.want, cfg.Auth.SigningKeyMaxAgeDays)
			} else {
				assert.Equal(t, tc.want, cfg.Auth.SigningKeyRetentionDays)
			}
		})
	}
}

func TestSigningKeyRetentionShorterThanRefreshTtlIsRefused(t *testing.T) {
	cases := []struct {
		name string
		auth string
	}{
		{"default refresh TTL", `"signingKeyMaxAgeDays":90,"signingKeyRetentionDays":6`},
		{"configured refresh TTL", `"signingKeyMaxAgeDays":90,"signingKeyRetentionDays":1,"refreshTokenTtlSeconds":172800`},
		{"default retention", `"signingKeyMaxAgeDays":90,"refreshTokenTtlSeconds":864000`},
		{"one second short", `"signingKeyMaxAgeDays":90,"signingKeyRetentionDays":7,"refreshTokenTtlSeconds":604801`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &UserManagementConfiguration{}
			doc := fmt.Sprintf(`{"auth":{%s}}`, tc.auth)
			err := core.LoadConfiguration([]byte(doc), cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "signingKeyRetentionDays")
		})
	}
}

func TestSigningKeyRetentionCoveringRefreshTtlStillLoads(t *testing.T) {
	cases := []struct {
		name          string
		auth          string
		wantRetention int
	}{
		{"equal lifetime", `"signingKeyMaxAgeDays":90,"signingKeyRetentionDays":7,"refreshTokenTtlSeconds":604800`, 7},
		{"default retention and refresh TTL", `"signingKeyMaxAgeDays":90`, 8},
		{"rotation off", `"signingKeyMaxAgeDays":0,"signingKeyRetentionDays":1,"refreshTokenTtlSeconds":604800`, 1},
		{"maximum retention", `"signingKeyMaxAgeDays":90,"signingKeyRetentionDays":106751,"refreshTokenTtlSeconds":604800`, 106751},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &UserManagementConfiguration{}
			doc := fmt.Sprintf(`{"auth":{%s}}`, tc.auth)
			require.NoError(t, core.LoadConfiguration([]byte(doc), cfg))
			assert.Equal(t, tc.wantRetention, cfg.Auth.SigningKeyRetentionDays)
			assert.Equal(t, 604800, cfg.Auth.RefreshTokenTtlSeconds)
		})
	}
}

// The bound is exactly the largest day count whose Duration does not wrap.
func TestMaxSigningKeyDaysIsTheLargestDurationThatFits(t *testing.T) {
	assert.Greater(t, time.Duration(MaxSigningKeyDays)*24*time.Hour, time.Duration(0))
	assert.Greater(t, int64(MaxSigningKeyDays+1), int64(math.MaxInt64)/int64(24*time.Hour))
}

// OAuth is off by default (no issuer configured) — the AS surface stays
// fail-closed until an operator sets an issuer URL (ADR-047).
func TestOAuthDisabledByDefault(t *testing.T) {
	cfg := NewUserManagementConfiguration()
	assert.False(t, cfg.OAuthEnabled())
	assert.NoError(t, cfg.Validate())
}

func TestLoadRejectsIssuerWithoutHostnameOrWithInvalidPort(t *testing.T) {
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"https://:443", false},
		{"https://example.com:", false},
		{"https://example.com:0", false},
		{"https://example.com:65536", false},
		{"https://example.com:99999", false},
		{"https://example.com", true},
		{"https://example.com:65535", true},
		{"https://[2001:db8::1]:443", true},
		{"http://[::1]:8080", true},
	} {
		t.Run(tc.url, func(t *testing.T) {
			doc := fmt.Sprintf(`{"auth":{"issuerUrl":%q}}`, tc.url)
			cfg := &UserManagementConfiguration{}
			err := core.LoadConfiguration([]byte(doc), cfg)
			if tc.ok {
				require.NoError(t, err)
				require.Equal(t, tc.url, cfg.Auth.IssuerUrl)
			} else {
				require.ErrorContains(t, err, "auth.issuerUrl")
			}
		})
	}
}

// A configured issuer URL turns OAuth on and passes validation.
func TestOAuthEnabledWithIssuer(t *testing.T) {
	cfg := NewUserManagementConfiguration()
	cfg.Auth.IssuerUrl = "https://devicechain.example.com/user-management"
	assert.True(t, cfg.OAuthEnabled())
	assert.NoError(t, cfg.Validate())
}

// The issuer URL must be a well-formed absolute https origin (http tolerated only
// for localhost), with no query/fragment/trailing slash, so it compares
// byte-for-byte with what clients derive from RFC 8414 discovery.
func TestValidateIssuerUrl(t *testing.T) {
	cases := []struct {
		name string
		url  string
		ok   bool
	}{
		{"https ok", "https://devicechain.example.com", true},
		{"https with path ok", "https://devicechain.example.com/user-management", true},
		{"http localhost ok", "http://localhost:8080", true},
		{"http 127.0.0.1 ok", "http://127.0.0.1:8080", true},
		{"http non-localhost rejected", "http://devicechain.example.com", false},
		{"trailing slash rejected", "https://devicechain.example.com/", false},
		{"query rejected", "https://devicechain.example.com?x=1", false},
		{"fragment rejected", "https://devicechain.example.com#f", false},
		{"bare question mark rejected", "https://devicechain.example.com?", false},
		{"bare hash rejected", "https://devicechain.example.com#", false},
		{"userinfo rejected", "https://user:pass@devicechain.example.com", false},
		{"uppercase scheme rejected", "HTTPS://devicechain.example.com", false},
		{"uppercase host rejected", "https://Devicechain.Example.COM", false},
		{"relative rejected", "/user-management", false},
		{"no host rejected", "https://", false},
		{"garbage rejected", "://nope", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewUserManagementConfiguration()
			cfg.Auth.IssuerUrl = tc.url
			err := cfg.Validate()
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// A seedClients document decodes (camelCase JSON → struct fields) and validates —
// the injection point dcctl uses to provision a confidential Grafana client.
func TestSeedClientsDecodeAndValidate(t *testing.T) {
	doc := `{
	  "auth": {
	    "seedClients": [
	      {
	        "clientId": "grafana",
	        "redirectUris": ["https://dc.example.com/grafana/login/generic_oauth"],
	        "scopes": ["read-only"],
	        "secretHash": "` + aBcryptHash(t) + `"
	      }
	    ]
	  }
	}`
	cfg := &UserManagementConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(doc), cfg))
	assert.NoError(t, cfg.Validate())

	if assert.Len(t, cfg.Auth.SeedClients, 1) {
		sc := cfg.Auth.SeedClients[0]
		assert.Equal(t, "grafana", sc.ClientId)
		assert.Equal(t, []string{"https://dc.example.com/grafana/login/generic_oauth"}, sc.RedirectURIs)
		assert.Equal(t, []string{"read-only"}, sc.Scopes)
		assert.NotEmpty(t, sc.SecretHash)
	}
}

// Each seed-client entry is validated fail-closed at startup, mirroring the admin
// API's rules, so a malformed provisioned client cannot boot the service.
func TestValidateSeedClients(t *testing.T) {
	base := func(sc SeedOAuthClientConfig) *UserManagementConfiguration {
		cfg := NewUserManagementConfiguration()
		cfg.Auth.SeedClients = []SeedOAuthClientConfig{sc}
		return cfg
	}
	ok := SeedOAuthClientConfig{
		ClientId: "grafana", RedirectURIs: []string{"https://dc.example.com/grafana/login/generic_oauth"},
		Scopes: []string{"read-only"}, SecretHash: aBcryptHash(t),
	}
	assert.NoError(t, base(ok).Validate(), "a well-formed confidential seed client is valid")
	console := ok
	console.Scopes = []string{"openid"}
	assert.Error(t, base(console).Validate())

	pub := ok
	pub.SecretHash = ""
	assert.NoError(t, base(pub).Validate(), "an empty secret hash (public client) is allowed")

	bad := map[string]SeedOAuthClientConfig{
		"empty clientId":       {ClientId: "", RedirectURIs: ok.RedirectURIs, Scopes: ok.Scopes},
		"bad clientId charset": {ClientId: "bad id", RedirectURIs: ok.RedirectURIs, Scopes: ok.Scopes},
		"no redirect":          {ClientId: "grafana", RedirectURIs: nil, Scopes: ok.Scopes},
		"http non-loopback":    {ClientId: "grafana", RedirectURIs: []string{"http://dc.example.com/cb"}, Scopes: ok.Scopes},
		"no scope":             {ClientId: "grafana", RedirectURIs: ok.RedirectURIs, Scopes: nil},
		"unknown scope":        {ClientId: "grafana", RedirectURIs: ok.RedirectURIs, Scopes: []string{"write"}},
		// The secret must be a real bcrypt hash — cleartext or a malformed string is
		// rejected at boot rather than failing confusingly later.
		"cleartext secret":  {ClientId: "grafana", RedirectURIs: ok.RedirectURIs, Scopes: ok.Scopes, SecretHash: "my-plaintext-secret"},
		"malformed hash":    {ClientId: "grafana", RedirectURIs: ok.RedirectURIs, Scopes: ok.Scopes, SecretHash: "$2a$10$tooshort"},
		"non-bcrypt scheme": {ClientId: "grafana", RedirectURIs: ok.RedirectURIs, Scopes: ok.Scopes, SecretHash: "$argon2id$v=19$m=65536"},
	}
	for name, sc := range bad {
		t.Run(name, func(t *testing.T) { assert.Error(t, base(sc).Validate()) })
	}

	// Duplicate clientIds across entries are rejected.
	dup := NewUserManagementConfiguration()
	dup.Auth.SeedClients = []SeedOAuthClientConfig{ok, ok}
	assert.Error(t, dup.Validate(), "duplicate clientId rejected")
}

// The purge coordinator's defaults come from the load path, not just the constructor —
// an instance whose config document says nothing about tenant purging still gets a
// coordinator that runs (ADR-077). A deleted tenant that is never swept is the whole
// defect this exists to fix, so "unset" must not mean "off".
func TestTenantPurgeDefaultsFromAnEmptyDocument(t *testing.T) {
	cfg := &UserManagementConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(``), cfg))
	assert.Equal(t, 60, cfg.TenantPurge.IntervalSeconds)
	assert.Equal(t, 300, cfg.TenantPurge.SettleSeconds)
	assert.Equal(t, 60*time.Second, cfg.TenantPurgeInterval())
	assert.Equal(t, 300*time.Second, cfg.TenantPurgeSettle())
	assert.NoError(t, cfg.Validate())
}

// Tenant-purge seconds must be refused before their duration conversion overflows.
func TestTenantPurgeSecondsThatOverflowADurationAreRefusedAtLoad(t *testing.T) {
	for _, key := range []string{"intervalSeconds", "settleSeconds", "tokenHoldSeconds"} {
		for _, seconds := range []int{MaxDurationSeconds + 1, math.MaxInt} {
			t.Run(fmt.Sprintf("%s/%d", key, seconds), func(t *testing.T) {
				cfg := &UserManagementConfiguration{}
				doc := fmt.Sprintf(`{"tenantPurge":{"%s":%d}}`, key, seconds)
				err := core.LoadConfiguration([]byte(doc), cfg)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "tenantPurge."+key)
			})
		}
	}
}

// The largest safe value still loads unchanged, and 0 still takes the default.
func TestTenantPurgeSecondsAtDurationBoundAndZeroStillLoad(t *testing.T) {
	for _, tc := range []struct {
		key            string
		defaultSeconds int
		read           func(*UserManagementConfiguration) int
	}{
		{"intervalSeconds", 60, func(c *UserManagementConfiguration) int { return c.TenantPurge.IntervalSeconds }},
		{"settleSeconds", 300, func(c *UserManagementConfiguration) int { return c.TenantPurge.SettleSeconds }},
		{"tokenHoldSeconds", 43200, func(c *UserManagementConfiguration) int { return c.TenantPurge.TokenHoldSeconds }},
	} {
		for _, seconds := range []int{MaxDurationSeconds, 0} {
			t.Run(fmt.Sprintf("%s/%d", tc.key, seconds), func(t *testing.T) {
				cfg := &UserManagementConfiguration{}
				doc := fmt.Sprintf(`{"tenantPurge":{"%s":%d}}`, tc.key, seconds)
				require.NoError(t, core.LoadConfiguration([]byte(doc), cfg))
				require.NoError(t, cfg.Validate())
				want := seconds
				if seconds == 0 {
					want = tc.defaultSeconds
				}
				assert.Equal(t, want, tc.read(cfg))
			})
		}
	}
}

// A wrapped non-positive settle duration used to bypass the positive-only floor check.
func TestTenantPurgeSettleThatWrapsNonPositiveIsRefusedAtLoad(t *testing.T) {
	seconds := MaxDurationSeconds + 1
	require.LessOrEqual(t, time.Duration(seconds)*time.Second, time.Duration(0), "the regression value must wrap non-positive")
	cfg := &UserManagementConfiguration{}
	doc := fmt.Sprintf(`{"tenantPurge":{"settleSeconds":%d}}`, seconds)
	err := core.LoadConfiguration([]byte(doc), cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tenantPurge.settleSeconds")
}

// A negative interval disables the coordinator, following the platform's sweep
// convention. main.go reads a zero duration as "do not construct it", so this is the
// only value that turns it off — and it is safe, because the tenant row is the work
// list: nothing is lost, the purges simply wait.
func TestNegativeTenantPurgeIntervalDisablesTheCoordinator(t *testing.T) {
	cfg := &UserManagementConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(`{"tenantPurge":{"intervalSeconds":-1}}`), cfg))
	assert.Equal(t, time.Duration(0), cfg.TenantPurgeInterval())
	assert.NoError(t, cfg.Validate())
}

// A configured interval survives defaulting rather than being overwritten by it.
//
// The settle value here is 180s rather than something shorter because Validate now floors
// it at the broker's retained-message cache — see
// TestASettleWindowShorterThanTheBrokersRetainedCacheIsRefused. That floor is the reason
// this fixture changed, and the fixture is not the thing under test here.
func TestTenantPurgeIntervalIsConfigurable(t *testing.T) {
	cfg := &UserManagementConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(`{"tenantPurge":{"intervalSeconds":15,"settleSeconds":180}}`), cfg))
	assert.Equal(t, 15*time.Second, cfg.TenantPurgeInterval())
	assert.Equal(t, 180*time.Second, cfg.TenantPurgeSettle())
	assert.NoError(t, cfg.Validate())
}

// TestASettleWindowShorterThanTheBrokersRetainedCacheIsRefused pins the floor at the one
// place that protects an operator who DOES touch the knob.
//
// 🔴 The default clearing the floor protects nobody who changed it, and the value that
// looks most reasonable to change it to — "shorten the window so a test purge finishes
// sooner" — is exactly the one that breaks it. A purge completing inside the broker's
// retained-message cache writes a deletion record saying the tenant's data is gone while
// the broker is still handing its retained payloads to whoever subscribes next. The cache
// TTL is compiled into nats-server with no knob of its own, so this side is the only place
// the constraint can be enforced.
func TestASettleWindowShorterThanTheBrokersRetainedCacheIsRefused(t *testing.T) {
	// 🔑 THE FLOOR IS THE CACHE WINDOW PLUS ONE BROKER PURGE, NOT THE CACHE WINDOW ALONE, and
	// the second term is the one a reader will be tempted to drop. The settle window is
	// measured from a clean-since the coordinator stamps BEFORE calling the store, so the
	// purge that empties the retained stream can land a whole PurgeTimeout later — and the
	// last moment a retained payload can be stamped into the broker's cache is that purge.
	// A floor of the cache window alone admits settleSeconds values inside that gap.
	floor := messaging.RetainedCacheWindow + messaging.PurgeTimeout

	cfg := NewUserManagementConfiguration()
	cfg.TenantPurge.SettleSeconds = int(floor.Seconds()) - 1

	err := cfg.Validate()

	require.Error(t, err, "a settle window inside the retained-message cache lets a purge "+
		"complete while the broker is still serving the deleted tenant's payloads")
	assert.Contains(t, err.Error(), "retained-message cache")

	// The boundary is inclusive-safe on the other side: exactly the floor is not enough, one
	// second more is. Asserting both is what stops the check drifting into either a no-op or
	// a blanket refusal.
	cfg.TenantPurge.SettleSeconds = int(floor.Seconds())
	assert.Error(t, cfg.Validate(), "equal is not longer")
	cfg.TenantPurge.SettleSeconds = int(floor.Seconds()) + 1
	assert.NoError(t, cfg.Validate())

	// And the gap itself: a window that clears the cache but not the purge that fills it was
	// accepted before the PurgeTimeout term existed, and is exactly the case it was added for.
	cfg.TenantPurge.SettleSeconds = int(messaging.RetainedCacheWindow.Seconds()) + 1
	assert.Error(t, cfg.Validate(),
		"a settle window longer than the cache but shorter than cache+PurgeTimeout still lets a "+
			"purge complete while a retained payload is servable")
}

// A negative settle window is refused, and it is NOT the same knob as a negative
// interval. Disabling the coordinator leaves every purge pending; a negative settle
// would let one COMPLETE without ever having observed the stores clean — releasing the
// token and recording an erasure on the strength of a delete that returned no error.
func TestNegativeSettleWindowIsRefused(t *testing.T) {
	cfg := NewUserManagementConfiguration()
	cfg.TenantPurge.SettleSeconds = -1
	err := cfg.Validate()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "settleSeconds")
}

// The token-hold default is TIED to the broker credential's lifetime, not chosen to look
// round. Completion removes the tenant row, and every device-plane gate reads an unknown
// tenant as not deleted — so releasing the token re-opens the door to any session
// established before the delete, which survives until its credential expires. Reading the
// constant means the two cannot drift apart silently.
func TestTokenHoldDefaultTracksTheBrokerCredentialLifetime(t *testing.T) {
	cfg := &UserManagementConfiguration{}
	assert.NoError(t, core.LoadConfiguration([]byte(``), cfg))
	assert.Equal(t, natsauth.DefaultUserJWTTTL, cfg.TenantPurgeTokenHold())
	assert.Greater(t, cfg.TenantPurgeTokenHold(), cfg.TenantPurgeSettle(),
		"the hold answers a longer-lived question than settling and must not be the shorter of the two")
}

// A negative token hold is refused for the same reason a negative settle window is: it
// would release the token while a pre-deletion session can still write under it.
func TestNegativeTokenHoldIsRefused(t *testing.T) {
	cfg := NewUserManagementConfiguration()
	cfg.TenantPurge.TokenHoldSeconds = -1
	err := cfg.Validate()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "tokenHoldSeconds")
}

// TestTheSettleDefaultOutlastsTheBrokersRetainedCache pins a relationship between two
// constants in different packages that nothing else would notice breaking.
//
// 🔴 A STREAM PURGE IS NOT AN ERASURE FOR UP TO TWO MINUTES. nats-server answers a new
// subscriber for a retained message from an in-memory cache before it reads JetStream, so
// a tenant's retained payloads keep being delivered after the purge reports zero messages.
// The TTL is a compiled-in server constant with no knob. If the settle window were ever
// shortened below it, a purge would complete — writing a deletion record and releasing the
// token — while the broker was still serving the deleted tenant's data to whoever
// subscribed next.
//
// The margin today is large and this test is cheap; the point is that shortening the
// window becomes a failing test with an explanation rather than a silent regression.
func TestTheSettleDefaultOutlastsTheBrokersRetainedCache(t *testing.T) {
	settle := NewUserManagementConfiguration().TenantPurgeSettle()

	if floor := messaging.RetainedCacheWindow + messaging.PurgeTimeout; settle <= floor {
		t.Fatalf("the settle window (%s) does not outlast the broker's retained-message cache "+
			"(%s) plus the time one broker purge may take (%s), so a purge can complete while the "+
			"broker is still delivering this tenant's retained payloads to new subscribers",
			settle, messaging.RetainedCacheWindow, messaging.PurgeTimeout)
	}
}

// TestTheSettleFloorOutlastsAnIdleTransaction pins the other relationship the settle window
// depends on, and it is a guard rather than a defect test.
//
// A write transaction that read the erasure fence clear before a purge planted it can still
// commit, and the purge catches it only if it commits while the settle window is still
// running. A writer that goes quiet mid-transaction is rolled back by the database after
// rdb.IdleInTransactionTimeout (every service connection asks for it), so the shortest
// settle window an operator is allowed — anything above the broker floor, which Validate
// enforces — has to be longer than that bound, and so does the default. If either constant
// moves the wrong way this fails, rather than the erasure argument quietly losing its
// premise.
func TestTheSettleFloorOutlastsAnIdleTransaction(t *testing.T) {
	floor := messaging.RetainedCacheWindow + messaging.PurgeTimeout
	if floor <= rdb.IdleInTransactionTimeout {
		t.Errorf("the shortest settle window allowed (just over %s) does not outlast a database "+
			"transaction left idle (%s): a quiet writer could commit after a purge has completed",
			floor, rdb.IdleInTransactionTimeout)
	}
	if settle := NewUserManagementConfiguration().TenantPurgeSettle(); settle <= rdb.IdleInTransactionTimeout {
		t.Errorf("the default settle window (%s) does not outlast a database transaction left "+
			"idle (%s)", settle, rdb.IdleInTransactionTimeout)
	}
}

// 🔴 A RETENTION AT OR BELOW THE STREAM'S BUYS NOTHING, and accepting one would leave an
// operator with a table that costs disk, appears to be the durable record, and forgets
// sooner than the thing it was built to outlast — which is worse than not having it,
// because it looks like it works.
func TestADeadLetterRetentionAtOrBelowTheStreamsIsRefused(t *testing.T) {
	for _, days := range []int{1, 6, 7} {
		cfg := NewUserManagementConfiguration()
		cfg.DeadLetters.RetentionDays = days
		err := cfg.Validate()
		require.Errorf(t, err, "a %d-day retention was accepted; the stream itself keeps 7", days)
		assert.Contains(t, err.Error(), "retentionDays")
	}
}

// The counterweight: a retention that clears the stream is accepted, and the DEFAULT is
// one of them — a default that failed its own floor would refuse every unset config.
func TestTheDeadLetterDefaultClearsItsOwnFloor(t *testing.T) {
	cfg := NewUserManagementConfiguration()
	cfg.DeadLetters.RetentionDays = 0
	cfg.DeadLetters.SweepSeconds = 0
	cfg.ApplyDefaults()

	assert.Greater(t, cfg.DeadLetters.RetentionDays, deadLetterStreamDays,
		"the default retention does not outlive the stream it drains")
	require.NoError(t, cfg.Validate(), "an unset dead-letter config fails to load")
	assert.Equal(t, 30*24*time.Hour, cfg.DeadLetterRetention())
}

// A negative sweep interval disables the sweep — the table then grows, which is visible,
// rather than something being lost, which is not.
func TestANegativeSweepIntervalDisablesTheSweepRatherThanFailing(t *testing.T) {
	cfg := NewUserManagementConfiguration()
	cfg.DeadLetters.RetentionDays = 30
	cfg.DeadLetters.SweepSeconds = -1
	require.NoError(t, cfg.Validate())
	assert.Zero(t, cfg.DeadLetterSweepInterval())
}

// A wrapped negative retention moves the sweep's prune cutoff into the future.
func TestDeadLetterRetentionThatOverflowsADurationIsRefusedAtLoad(t *testing.T) {
	days := MaxDurationDays + 1
	require.Less(t, time.Duration(days)*24*time.Hour, time.Duration(0), "the regression value must wrap negative, moving the prune cutoff into the future")
	for _, days := range []int{MaxDurationDays + 1, math.MaxInt} {
		t.Run(fmt.Sprint(days), func(t *testing.T) {
			cfg := &UserManagementConfiguration{}
			doc := fmt.Sprintf(`{"deadLetters":{"retentionDays":%d}}`, days)
			err := core.LoadConfiguration([]byte(doc), cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "deadLetters.retentionDays")
		})
	}
}

// Sweep seconds must be refused before their duration conversion overflows.
func TestDeadLetterSweepSecondsThatOverflowADurationAreRefusedAtLoad(t *testing.T) {
	for _, seconds := range []int{MaxDurationSeconds + 1, math.MaxInt} {
		t.Run(fmt.Sprint(seconds), func(t *testing.T) {
			cfg := &UserManagementConfiguration{}
			doc := fmt.Sprintf(`{"deadLetters":{"sweepSeconds":%d}}`, seconds)
			err := core.LoadConfiguration([]byte(doc), cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "deadLetters.sweepSeconds")
		})
	}
}

// The largest safe values load unchanged, 0 takes the defaults, and -1 disables sweeping.
func TestDeadLetterDurationBoundsAndDefaultsStillLoad(t *testing.T) {
	for _, tc := range []struct {
		key          string
		values       []int
		defaultValue int
		read         func(*UserManagementConfiguration) int
	}{
		{"retentionDays", []int{MaxDurationDays, 0}, 30, func(c *UserManagementConfiguration) int { return c.DeadLetters.RetentionDays }},
		{"sweepSeconds", []int{MaxDurationSeconds, 0, -1}, 3600, func(c *UserManagementConfiguration) int { return c.DeadLetters.SweepSeconds }},
	} {
		for _, value := range tc.values {
			t.Run(fmt.Sprintf("%s/%d", tc.key, value), func(t *testing.T) {
				cfg := &UserManagementConfiguration{}
				doc := fmt.Sprintf(`{"deadLetters":{"%s":%d}}`, tc.key, value)
				require.NoError(t, core.LoadConfiguration([]byte(doc), cfg))
				require.NoError(t, cfg.Validate())
				want := value
				if value == 0 {
					want = tc.defaultValue
				}
				assert.Equal(t, want, tc.read(cfg))
				if value < 0 {
					assert.Zero(t, cfg.DeadLetterSweepInterval())
				}
			})
		}
	}
}

// Both hosts reach the browser: the issuer's is compared with the Origin header, which
// omits a default port, and the callback's is copied into a Content-Security-Policy.
func TestProviderLoginOrigins(t *testing.T) {
	validate := func(issuer, callback string) error {
		c := ProviderIdentity{Issuer: issuer, Login: &ProviderLogin{ClientID: "console", Callback: callback}}
		return c.Validate()
	}
	const issuer, callback = "https://login.example", "https://console.example/cb"
	assert.NoError(t, validate(issuer, callback))
	assert.NoError(t, validate(issuer+":8443/um", "https://console.example:8443/cb?from=login"))
	for _, host := range []string{
		"", ":443", "login.example:443", "login.example:", "login.example:0443", "Login.example", "login.example;x", "login.example'x",
		"login.example,x", "*.example", "-login.example", "login.example.", "user@login.example", "login.example:99999",
	} {
		assert.Error(t, validate("https://"+host, callback), "issuer %q", host)
		assert.Error(t, (&ProviderIdentity{Issuer: "https://" + host}).Validate(), "issuer without login %q", host)
		assert.Error(t, validate(issuer, "https://"+host+"/cb"), "callback %q", host)
	}
}
