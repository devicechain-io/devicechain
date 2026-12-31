// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/golang-jwt/jwt/v5"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const samlPerson = "ada@" + samlTestDomain

// newOpenSamlEnv is a connection in use: Ada is linked to its subject person-1, and signing in
// with a second factor counts. Only here is the endpoint on a mux.
func newOpenSamlEnv(t *testing.T) *samlEnv {
	t.Helper()
	e := newSamlEnv(t)
	e.open()
	e.link(samlPerson, "acme-saml", "person-1")
	e.mux.Handle(SamlAcsPattern, SamlAcsHandler(e.m))
	return e
}

func (e *samlEnv) link(email, connection, subject string) {
	e.t.Helper()
	id := e.ssoIdentity(e.t, email, "", "", "acme")
	conn, err := e.store.IdpConnectionByToken(e.ctx, connection)
	require.NoError(e.t, err)
	require.NoError(e.t, e.store.CreateIdentityLink(e.ctx, &iam.IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: subject, CreatedBy: "op"}))
}

// samlVisit is one browser's sign-in as far as the provider's page.
type samlVisit struct {
	verifier, relayState string
	// answer is what the provider makes of the request it was sent, for person-1.
	answer *samlAnswer
}

func (e *samlEnv) visit() *samlVisit {
	e.t.Helper()
	b, verifier, err := e.begin(BeginSsoInput{Connection: "acme-saml"})
	require.NoError(e.t, err)
	v := e.arrive(b.AuthorizationURL)
	v.verifier = verifier
	return v
}

// arrive is the provider reading the request. All it knows of us is in there.
func (e *samlEnv) arrive(address string) *samlVisit {
	e.t.Helper()
	request, relayState := e.received(address)
	a := &samlAnswer{t: e.t, by: e.idp.Certs[0]}
	a.want.Issuer, a.want.Now = e.idp.EntityID, time.Now().UTC().Truncate(time.Second)
	a.want.Audience = request.first(samlAssertionNS, "Issuer").text.String()
	a.want.AcsURL, _ = request.attr("AssertionConsumerServiceURL")
	a.want.RequestID, _ = request.attr("ID")
	a.id = "_assertion" + a.want.RequestID
	return &samlVisit{relayState: relayState, answer: a}
}

func (v *samlVisit) form() url.Values {
	return url.Values{"SAMLResponse": {base64.StdEncoding.EncodeToString([]byte(v.answer.doc()))}, "RelayState": {v.relayState}}
}

func (e *samlEnv) postRaw(connection, contentType, body, source string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, samlPathPrefix+connection+samlAcsSuffix, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.RemoteAddr = source + ":1000"
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func (e *samlEnv) post(connection string, form url.Values) ssoLanding {
	e.t.Helper()
	rec := e.postRaw(connection, "application/x-www-form-urlencoded", form.Encode(), e.source())
	require.Equal(e.t, "no-store", rec.Header().Get("Cache-Control"))
	require.Equal(e.t, "no-referrer", rec.Header().Get("Referrer-Policy"))
	l := ssoLanding{Status: rec.Code}
	if to := rec.Header().Get("Location"); to != "" {
		u, err := url.Parse(to)
		require.NoError(e.t, err)
		require.Equal(e.t, http.StatusSeeOther, rec.Code)
		l.Location, l.Code, l.Error = u, u.Query().Get("code"), u.Query().Get("error")
	}
	return l
}

// answered posts what the provider made of v and expects to be sent on with a code.
func (e *samlEnv) answered(v *samlVisit) string {
	e.t.Helper()
	l := e.post("acme-saml", v.form())
	require.NotEmpty(e.t, l.Code, "%+v", l)
	require.Equal(e.t, ssoTestReturnTo, l.Location.Scheme+"://"+l.Location.Host+l.Location.Path)
	return l.Code
}

func (e *samlEnv) codes() int {
	keys, _ := e.m.ssoCodesKV.Keys()
	return len(keys)
}

func (e *samlEnv) used() (n int64) {
	e.t.Helper()
	require.NoError(e.t, e.db().WithContext(core.WithSystemContext(e.ctx)).Model(&iam.SamlAssertion{}).Count(&n).Error)
	return n
}

func TestASamlSignInEndsInTheBrowserThatBeganIt(t *testing.T) {
	e := newOpenSamlEnv(t)
	v := e.visit()
	code := e.answered(v)
	require.Empty(t, e.begun(), "the record is spent")
	require.EqualValues(t, 1, e.used())

	stranger, _ := verifierPair()
	_, err := e.m.CompleteSso(e.ctx, code, stranger)
	require.ErrorIs(t, err, ErrSsoCodeInvalid)

	v = e.visit()
	got, err := e.m.CompleteSso(e.ctx, e.answered(v), v.verifier)
	require.NoError(t, err)
	require.Equal(t, 1, e.metrics.count("acme-saml", SsoOutcomeSuccess))
	pair, err := e.m.SelectTenant(e.ctx, got.IdentityToken, "acme")
	require.NoError(t, err)
	_, err = e.m.Refresh(e.ctx, pair.RefreshToken)
	require.NoError(t, err)
	e.addTenant(t, "globex")
	_, err = e.admin.AddMembership(e.ctx, samlPerson, "globex", nil)
	require.NoError(t, err)
	_, err = e.m.SelectTenant(e.ctx, got.IdentityToken, "globex")
	require.Error(t, err, "the connection serves one tenant only")
}

// Whatever does not fit, nobody is signed in, the record is spent and no code is written. The
// browser goes back to the page it began on, with no more than a class of error.
func TestASamlAnswerThatDoesNotFitSignsNobodyIn(t *testing.T) {
	type spoil func(e *samlEnv, v *samlVisit)
	sql := func(q string) spoil { return func(e *samlEnv, _ *samlVisit) { e.exec(q) } }
	for name, c := range map[string]struct {
		outcome string
		spoil   spoil
	}{
		"a stranger's signature":   {SsoOutcomeRefusedTokenInvalid, func(e *samlEnv, v *samlVisit) { v.answer.by = NewSamlCert(t, nil) }},
		"another sign-in's answer": {SsoOutcomeRefusedTokenInvalid, func(e *samlEnv, v *samlVisit) { v.answer.want.RequestID = e.visit().answer.want.RequestID }},
		"another audience":         {SsoOutcomeRefusedTokenInvalid, func(e *samlEnv, v *samlVisit) { v.answer.want.Audience = ssoTestIssuerURL + "/sso/saml/other" }},
		"another address":          {SsoOutcomeRefusedTokenInvalid, func(e *samlEnv, v *samlVisit) { v.answer.want.AcsURL = ssoTestIssuerURL + "/sso/saml/other/acs" }},
		"another provider":         {SsoOutcomeRefusedTokenInvalid, func(e *samlEnv, v *samlVisit) { v.answer.want.Issuer = "https://evil.example" }},
		"the provider said no":     {SsoOutcomeIdpError, func(e *samlEnv, v *samlVisit) { v.answer.response = []string{"status:Success", "status:Responder"} }},
		"no second factor":         {SsoOutcomeRefusedRequiredClaim, func(e *samlEnv, v *samlVisit) { v.answer.assertion = []string{"urn:mfa", "urn:password"} }},
		"no factor was allowed":    {SsoOutcomeRefusedRequiredClaim, sql(`UPDATE iam_saml_connections SET allowed_authn_contexts = '[]'`)},
		"switched off since":       {SsoOutcomeRefusedConnectionUnusable, sql("UPDATE iam_saml_connections SET enabled = false")},
		"its key retired since":    {SsoOutcomeRefusedConnectionUnusable, func(e *samlEnv, v *samlVisit) { e.retire(e.idp.Certs[0]) }},
		"its trust changed since":  {SsoOutcomeRefusedConnectionUnusable, sql("UPDATE iam_saml_connections SET trust_revision = trust_revision + 1")},
		"another tenant since": {SsoOutcomeRefusedConnectionUnusable, func(e *samlEnv, _ *samlVisit) {
			// The tenant was deleted and made again, and the settings are of the new one.
			e.exec("UPDATE iam_tenants SET id = id + 100 WHERE token = 'acme'")
			e.exec("UPDATE iam_saml_connections SET tenant_incarnation = tenant_incarnation + 100")
		}},
		"the tenant is disabled": {SsoOutcomeRefusedConnectionUnusable, sql("UPDATE iam_tenants SET enabled = false")},
		"nobody is linked":       {SsoOutcomeRefusedLinkRequired, sql("DELETE FROM iam_identity_links")},
		"linked on another connection": {SsoOutcomeRefusedLinkRequired, func(e *samlEnv, v *samlVisit) {
			e.link("bob@"+samlTestDomain, "acme-idp", "person-2")
			v.answer.assertion = []string{">person-1<", ">person-2<"}
		}},
		// The address in the assertion is an identity's, which is no reason to sign it in.
		"only the address fits": {SsoOutcomeRefusedLinkRequired, func(e *samlEnv, v *samlVisit) {
			v.answer.assertion = []string{">person-1<", ">person-2<", "ada@acme.com", samlPerson}
		}},
		"the person is disabled":        {SsoOutcomeRefusedIdentityDisabled, sql("UPDATE iam_identities SET enabled = false WHERE email = '" + samlPerson + "'")},
		"the person is an operator now": {SsoOutcomeRefusedSystemRole, func(e *samlEnv, _ *samlVisit) { e.grantSuperuser(t, samlPerson) }},
	} {
		t.Run(name, func(t *testing.T) {
			e := newOpenSamlEnv(t)
			v := e.visit()
			c.spoil(e, v)
			l := e.post("acme-saml", v.form())
			require.NotNil(t, l.Location)
			require.Equal(t, ssoTestReturnTo, l.Location.Scheme+"://"+l.Location.Host+l.Location.Path)
			require.Empty(t, l.Code)
			require.Contains(t, []string{"refused", "idp_error", "link_required"}, l.Error)
			require.Equal(t, 1, e.metrics.count("acme-saml", c.outcome), "%v", e.metrics.logins)
			require.NotContains(t, e.begun(), v.relayState)
			require.Zero(t, e.codes())
			links := int64(0)
			require.NoError(t, e.db().Model(&iam.SsoLinkRequest{}).Count(&links).Error)
			require.Zero(t, links, "a refused answer left something behind")

			// The journal names the connection, the tenant and the person, once the signature held.
			var rows []rdb.AuditEvent
			require.NoError(t, e.db().WithContext(core.WithSystemContext(e.ctx)).Where("operation = ?", rdb.AuditOpSsoRefused).Find(&rows).Error)
			switch c.outcome {
			case SsoOutcomeRefusedTokenInvalid, SsoOutcomeRefusedConnectionUnusable, SsoOutcomeIdpError:
				require.Empty(t, rows, "what a stranger can post reached the journal")
				return
			}
			require.Len(t, rows, 1)
			require.Equal(t, "acme-saml "+c.outcome, rows[0].EntityLabel)
			require.Equal(t, "acme", rows[0].TenantId)
			if c.outcome == SsoOutcomeRefusedLinkRequired {
				require.Empty(t, rows[0].Actor)
			} else {
				require.Equal(t, samlPerson, rows[0].Actor)
			}
		})
	}
}

// The record decides which sign-in an answer belongs to. It is spent by the first answer and
// serves only the address of the connection it was begun for.
func TestASamlSignInIsAnsweredOnceAndAtItsOwnAddress(t *testing.T) {
	invalid := func(e *samlEnv, connection string, form url.Values, name string) {
		e.t.Helper()
		l := e.post(connection, form)
		require.Equal(e.t, http.StatusBadRequest, l.Status, name)
		require.Nil(e.t, l.Location, name)
	}
	e := newOpenSamlEnv(t)
	v := e.visit()
	form := v.form()
	e.answered(v)
	invalid(e, "acme-saml", form, "a second time")
	for _, relayState := range []string{"", "x", "https://evil.example/", b64(randBytes(32)), strings.Repeat("a", 5000)} {
		invalid(e, "acme-saml", url.Values{"SAMLResponse": form["SAMLResponse"], "RelayState": {relayState}}, "a foreign RelayState")
	}

	_, err := e.m.CreateSamlConnection(e.ctx, SamlConnectionInput{Token: "other", Name: "O", Tenant: "acme", Metadata: e.idp.Metadata()})
	require.NoError(t, err)
	for _, at := range []string{"other", "nobody", "acme-idp"} {
		// Posted there it is not spent, so nobody can end a sign-in by posting it elsewhere.
		v = e.visit()
		invalid(e, at, v.form(), at)
		require.Contains(t, e.begun(), v.relayState, at)
		e.answered(v)
	}

	// A record that is too old, or that says to go elsewhere, however it came to.
	for name, change := range map[string]func(st *samlState){
		"old":              func(st *samlState) { st.BeganAt = time.Now().Add(-SsoStateTTL - time.Second) },
		"another place":    func(st *samlState) { st.ReturnTo = "https://evil.example/login/sso/complete" },
		"another path":     func(st *samlState) { st.ReturnTo = ssoTestIssuerURL + "/x" },
		"unknown purpose":  func(st *samlState) { st.Purpose = ssoKindBoundLink },
		"no request ID":    func(st *samlState) { st.RequestID = "" },
		"another protocol": func(st *samlState) { st.Kind = ssoKindLogin },
	} {
		v = e.visit()
		st := e.begun()[v.relayState]
		change(&st)
		e.rewrite(v.relayState, st)
		l := e.post("acme-saml", v.form())
		require.Empty(t, l.Code, name)
		if name != "no request ID" {
			require.Nil(t, l.Location, name)
		}
	}
	require.Equal(t, 4, e.codes())

	// Another protocol's sign-in is not this address's to spend.
	_, challenge := verifierPair()
	b, err := e.m.BeginSso(e.ctx, BeginSsoInput{Connection: "acme-idp", ReturnTo: ssoTestReturnTo, CodeChallenge: challenge}, e.source())
	require.NoError(t, err)
	u, err := url.Parse(b.AuthorizationURL)
	require.NoError(t, err)
	state := u.Query().Get("state")
	invalid(e, "acme-idp", url.Values{"SAMLResponse": {"x"}, "RelayState": {state}}, "an OpenID Connect sign-in")
	require.Contains(t, e.begun(), state)

	// Of answers that arrive together one counts.
	v = e.visit()
	form = v.form()
	pool, err := e.db().DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1) // Each SQLite :memory: connection is its own database.
	landings := make([]ssoLanding, 8)
	var wg sync.WaitGroup
	for i := range landings {
		wg.Go(func() { landings[i] = e.post("acme-saml", form) })
	}
	wg.Wait()
	won := 0
	for _, l := range landings {
		if l.Code != "" {
			won++
		}
	}
	require.Equal(t, 1, won)
}

func (e *samlEnv) rewrite(key string, record any) {
	e.t.Helper()
	b, err := json.Marshal(record)
	require.NoError(e.t, err)
	_, err = e.m.ssoStateKV.Put(key, b)
	require.NoError(e.t, err)
}

// Even with a record that fits it again, an assertion that was used is not used twice.
func TestASamlAssertionIsNotReplayed(t *testing.T) {
	e := newOpenSamlEnv(t)
	v := e.visit()
	st, form := e.begun()[v.relayState], v.form()
	e.answered(v)
	again := b64(randBytes(32))
	e.rewrite(again, st)
	form.Set("RelayState", again)
	l := e.post("acme-saml", form)
	require.Equal(t, "refused", l.Error)
	require.Equal(t, 1, e.metrics.count("acme-saml", SsoOutcomeRefusedReplay))
	require.Equal(t, 1, e.codes())

	// It is kept for as long as its own dates would let it in, on the database's clock.
	var kept iam.SamlAssertion
	require.NoError(t, e.db().WithContext(core.WithSystemContext(e.ctx)).First(&kept).Error)
	require.Equal(t, v.answer.id, kept.AssertionID)
	require.False(t, kept.ExpiresAt.Before(v.answer.want.Now.Add(5*time.Minute+samlSkew)))
}

// What is not a form post with each field once is not looked at, and spends nothing.
func TestTheSamlAddressTakesOnlyAProvidersFormPost(t *testing.T) {
	e := newOpenSamlEnv(t)
	v := e.visit()
	good := v.form()
	const form = "application/x-www-form-urlencoded"
	for name, c := range map[string]struct {
		contentType, body string
		status            int
	}{
		"no type":           {"", good.Encode(), 400},
		"plain text":        {"text/plain", good.Encode(), 400},
		"JSON":              {"application/json", `{}`, 400},
		"multipart":         {"multipart/form-data; boundary=x", "--x--", 400},
		"no answer":         {form, url.Values{"RelayState": good["RelayState"]}.Encode(), 400},
		"no RelayState":     {form, url.Values{"SAMLResponse": good["SAMLResponse"]}.Encode(), 400},
		"two answers":       {form, good.Encode() + "&SAMLResponse=x", 400},
		"two RelayStates":   {form, good.Encode() + "&RelayState=x", 400},
		"a broken form":     {form, good.Encode() + "&%zz", 400},
		"far too much":      {form, good.Encode() + "&x=" + strings.Repeat("x", maxSamlAcsBody), 413},
		"a field too large": {form, url.Values{"SAMLResponse": {strings.Repeat("A", maxSamlAcsBody)}, "RelayState": good["RelayState"]}.Encode(), 413},
	} {
		rec := e.postRaw("acme-saml", c.contentType, c.body, e.source())
		require.Equal(t, c.status, rec.Code, name)
		require.Contains(t, e.begun(), v.relayState, name)
	}
	rec := e.postRaw("acme-saml/acs?"+good.Encode()+"#", form, "", e.source())
	require.NotEqual(t, http.StatusSeeOther, rec.Code)
	req := httptest.NewRequest(http.MethodPost, samlPathPrefix+"acme-saml"+samlAcsSuffix+"?"+good.Encode(), nil)
	req.Header.Set("Content-Type", form)
	rec = httptest.NewRecorder()
	SamlAcsHandler(e.m).ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code, "in the address")
	req.Method = http.MethodGet
	rec = httptest.NewRecorder()
	SamlAcsHandler(e.m).ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	require.Contains(t, e.begun(), v.relayState)

	// The limits of the other sign-in calls, before anything is read, and with an allowance of
	// their own: whoever has used up the begins can still finish.
	const source = "192.0.2.9"
	for range ssoBeginPerSourceBurst {
		require.Equal(t, http.StatusBadRequest, e.postRaw("acme-saml", form, "", source).Code)
	}
	require.Equal(t, http.StatusTooManyRequests, e.postRaw("acme-saml", form, good.Encode(), source).Code)
	require.Equal(t, 1, e.metrics.count("unknown", SsoOutcomeRateLimited))
	require.Contains(t, e.begun(), v.relayState)
	require.True(t, e.m.ssoLimiter.allow(source))

	// What everybody shares is charged only for a sign-in that was begun here, which stays.
	for range ssoBeginGlobalBurst + 1 {
		require.Equal(t, http.StatusBadRequest, e.postRaw("acme-saml", form, "RelayState=x&SAMLResponse=x", e.source()).Code)
		require.Equal(t, http.StatusBadRequest, e.postRaw("acme-idp", form, good.Encode(), e.source()).Code)
	}
	limits := e.m.samlLimiter
	for limits.allowGlobal() {
	}
	require.Equal(t, http.StatusTooManyRequests, e.post("acme-saml", good).Status)
	require.Contains(t, e.begun(), v.relayState)
	e.m.samlLimiter = newBeginLimiter()

	e.m.SetSamlPreview(false)
	require.Equal(t, http.StatusBadRequest, e.post("acme-saml", good).Status)
	require.Contains(t, e.begun(), v.relayState)
	e.m.SetSamlPreview(true)
	e.answered(v)
}

// stalledBody is a body of which nothing arrives until it is released.
type stalledBody struct {
	reading func()
	release <-chan struct{}
}

func (b stalledBody) Read([]byte) (int, error) {
	b.reading()
	<-b.release
	return 0, io.EOF
}

// Bodies that never come, however many, leave the other endpoints alone, and one from a source
// over its allowance is not waited for.
func TestStalledSamlAnswersDoNotStopTheTokenEndpoint(t *testing.T) {
	e := newOpenSamlEnv(t)
	release := make(chan struct{})
	var posts, reading sync.WaitGroup
	post := func(source string, arrived func()) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, samlPathPrefix+"acme-saml"+samlAcsSuffix, stalledBody{arrived, release})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = source + ":1000"
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		return rec
	}
	const stalled = core.BodyBufferBudget/maxSamlAcsBody + 1
	reading.Add(stalled)
	for range stalled {
		source, arrived := e.source(), sync.OnceFunc(reading.Done)
		posts.Go(func() {
			post(source, arrived)
			arrived() // A post that was refused is not waited for.
		})
	}
	defer posts.Wait()
	defer close(release)
	reading.Wait()

	req := httptest.NewRequest(http.MethodPost, TokenPath, strings.NewReader("a=b"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	newTestHandler(nil, nil).ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	for e.m.samlLimiter.allowSource("192.0.2.77") {
	}
	require.Equal(t, http.StatusTooManyRequests, post("192.0.2.77", func() { t.Error("the body was read") }).Code)
}

// brokenKV fails the calls named.
type brokenKV struct {
	nats.KeyValue
	get, del, create bool
}

var errBroken = errors.New("the store is down")

func (b brokenKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	if b.get {
		return nil, errBroken
	}
	return leaderGetOf(b.KeyValue, key)
}

func (b brokenKV) Delete(key string, opts ...nats.DeleteOpt) error {
	if b.del {
		return errBroken
	}
	return b.KeyValue.Delete(key, opts...)
}

func (b brokenKV) Create(key string, value []byte) (uint64, error) {
	if b.create {
		return 0, errBroken
	}
	return b.KeyValue.Create(key, value)
}

// racedKV has another pod take the record between the read and the delete.
type racedKV struct{ nats.KeyValue }

func (r racedKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	entry, err := leaderGetOf(r.KeyValue, key)
	if err == nil {
		err = r.KeyValue.Delete(key)
	}
	return entry, err
}

// The pod that loses the record stops there, before the answer is looked at.
func TestASamlSignInAnotherPodTookIsNotJudged(t *testing.T) {
	e := newOpenSamlEnv(t)
	v := e.visit()
	e.m.ssoStateKV = racedKV{e.m.ssoStateKV}
	require.Equal(t, http.StatusBadRequest, e.post("acme-saml", v.form()).Status)
	require.Equal(t, 1, e.metrics.count("acme-saml", SsoOutcomeStateInvalid))
	require.Zero(t, e.used())
	require.Zero(t, e.codes())
}

// A provider the person is already signed in at answers at once, so a replica that has not applied
// the record yet must not make a stranger of them.
func TestASamlAnswerFindsItsSignInPastALaggingReplica(t *testing.T) {
	e := newOpenSamlEnv(t)
	v := e.visit()
	e.m.ssoStateKV = laggingCodesKV{e.m.ssoStateKV}
	require.Equal(t, http.StatusSeeOther, e.post("acme-saml", v.form()).Status)
	require.Equal(t, 1, e.codes())
}

func TestASamlSignInFailsClosedWithItsStores(t *testing.T) {
	failing := func(e *samlEnv, table string, write bool) {
		fail := func(q *gorm.DB) {
			if q.Statement.Table == table {
				_ = q.AddError(errBroken)
			}
		}
		db := e.m.db.Database
		if write {
			require.NoError(e.t, db.Callback().Create().Before("gorm:create").Register("test:broken", fail))
		} else {
			require.NoError(e.t, db.Callback().Query().Before("gorm:query").Register("test:broken", fail))
		}
	}
	for name, c := range map[string]struct {
		spoil func(e *samlEnv)
		// spent is whether the sign-in was used up.
		spent bool
	}{
		"reading the record":     {func(e *samlEnv) { e.m.ssoStateKV = brokenKV{KeyValue: e.m.ssoStateKV, get: true} }, false},
		"spending the record":    {func(e *samlEnv) { e.m.ssoStateKV = brokenKV{KeyValue: e.m.ssoStateKV, del: true} }, false},
		"writing the code":       {func(e *samlEnv) { e.m.ssoCodesKV = brokenKV{KeyValue: e.m.ssoCodesKV, create: true} }, true},
		"reading the connection": {func(e *samlEnv) { failing(e, "iam_idp_connections", false) }, false},
		"reading the trust":      {func(e *samlEnv) { failing(e, "iam_saml_connections", false) }, true},
		"reading the links":      {func(e *samlEnv) { failing(e, "iam_identity_links", false) }, true},
		"writing the assertion":  {func(e *samlEnv) { failing(e, "iam_saml_assertions", true) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newOpenSamlEnv(t)
			v := e.visit()
			states, codes := e.m.ssoStateKV, e.m.ssoCodesKV
			c.spoil(e)
			l := e.post("acme-saml", v.form())
			require.Empty(t, l.Code)
			require.Equal(t, 1, e.metrics.count("acme-saml", SsoOutcomeServerError)+e.metrics.count("unknown", SsoOutcomeServerError))
			e.m.ssoStateKV, e.m.ssoCodesKV = states, codes
			require.Zero(t, e.codes())
			require.Equal(t, c.spent, e.begun()[v.relayState].Kind == "")
			if !c.spent {
				require.Equal(t, http.StatusServiceUnavailable, l.Status)
			}
		})
	}
}

// A code is worth something only while the connection is what it was when the answer was judged.
func TestASamlLoginCodeStandsOnlyWithItsConnection(t *testing.T) {
	for name, spoil := range map[string]func(e *samlEnv){
		"":                   func(*samlEnv) {},
		"the Preview is off": func(e *samlEnv) { e.m.SetSamlPreview(false) },
		"switched off":       func(e *samlEnv) { e.exec("UPDATE iam_saml_connections SET enabled = false") },
		"the trust changed":  func(e *samlEnv) { e.exec("UPDATE iam_saml_connections SET trust_revision = 99") },
		"the tenant is another": func(e *samlEnv) {
			e.exec("UPDATE iam_tenants SET id = 99 WHERE token = 'acme'")
			e.exec("UPDATE iam_saml_connections SET tenant_incarnation = 99")
		},
		"unlinked":              func(e *samlEnv) { e.exec("DELETE FROM iam_identity_links") },
		"signed out everywhere": func(e *samlEnv) { _, err := e.m.RevokeSessions(e.ctx, samlPerson); require.NoError(t, err) },
		"an operator now":       func(e *samlEnv) { e.grantSuperuser(t, samlPerson) },
	} {
		e := newOpenSamlEnv(t)
		v := e.visit()
		code := e.answered(v)
		spoil(e)
		_, err := e.m.CompleteSso(e.ctx, code, v.verifier)
		if name == "" {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrSsoCodeInvalid, name)
		}
	}

	// A code of one protocol is not redeemed on a connection of the other.
	e := newOpenSamlEnv(t)
	e.linkedPat(t)
	recode := func(code string, change func(rec *ssoCode)) {
		entry, err := e.m.ssoCodesKV.Get(code)
		require.NoError(t, err)
		var rec ssoCode
		require.NoError(t, json.Unmarshal(entry.Value(), &rec))
		change(&rec)
		b, err := json.Marshal(rec)
		require.NoError(t, err)
		_, err = e.m.ssoCodesKV.Put(code, b)
		require.NoError(t, err)
	}
	v := e.visit()
	code := e.answered(v)
	recode(code, func(rec *ssoCode) { rec.Saml = nil })
	_, err := e.m.CompleteSso(e.ctx, code, v.verifier)
	require.ErrorIs(t, err, ErrSsoCodeInvalid)
	l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
	recode(l.Code, func(rec *ssoCode) { rec.Saml = &samlCode{} })
	_, err = e.m.CompleteSso(e.ctx, l.Code, verifier)
	require.ErrorIs(t, err, ErrSsoCodeInvalid)
}

// A session lasts no longer than the provider's own, and no longer than the connection.
func TestASamlSessionEndsWithWhatItRestsOn(t *testing.T) {
	signedIn := func(e *samlEnv, change ...func(*samlAnswer)) *TokenPair {
		v := e.visit()
		for _, c := range change {
			c(v.answer)
		}
		got, err := e.m.CompleteSso(e.ctx, e.answered(v), v.verifier)
		require.NoError(t, err)
		pair, err := e.m.SelectTenant(e.ctx, got.IdentityToken, "acme")
		require.NoError(t, err)
		return pair
	}
	for name, c := range map[string]struct {
		spoil func(e *samlEnv)
		ends  bool
	}{
		"nothing happened": {func(*samlEnv) {}, false},
		"a new key was confirmed": {func(e *samlEnv) {
			next := e.idp.AddCert(t)
			require.NoError(t, e.importAll())
			require.NoError(t, e.confirm(next))
		}, false},
		// It is around the same key, so the old certificate's retirement withdraws nothing.
		"its certificate was renewed": {func(e *samlEnv) {
			old := e.idp.Certs[0]
			next := NewSamlCert(t, old.Key)
			e.idp.Certs = append(e.idp.Certs, next)
			require.NoError(t, e.importAll())
			require.NoError(t, e.confirm(next))
			e.retire(old)
		}, false},
		"its key was withdrawn beside another": {func(e *samlEnv) {
			old := e.idp.Certs[0]
			next := e.idp.AddCert(t)
			require.NoError(t, e.importAll())
			require.NoError(t, e.confirm(next))
			e.retire(old)
		}, true},
		"its key is not known any more": {func(e *samlEnv) {
			old := e.idp.Certs[0]
			next := e.idp.AddCert(t)
			require.NoError(t, e.importAll())
			require.NoError(t, e.confirm(next))
			e.exec("DELETE FROM iam_saml_certificates WHERE fingerprint = ?", old.Fingerprint())
		}, true},
		"the last key is gone":   {func(e *samlEnv) { e.retire(e.idp.Certs[0]) }, true},
		"switched off":           {func(e *samlEnv) { e.exec("UPDATE iam_saml_connections SET enabled = false") }, true},
		"the Preview is off":     {func(e *samlEnv) { e.m.SetSamlPreview(false) }, true},
		"unlinked":               {func(e *samlEnv) { e.exec("DELETE FROM iam_identity_links") }, true},
		"the connection is gone": {func(e *samlEnv) { _, err := e.m.DeleteSamlConnection(e.ctx, "acme-saml"); require.NoError(t, err) }, true},
		"before the provider's":  {func(e *samlEnv) { e.m.now = func() time.Time { return time.Now().Add(7 * time.Hour) } }, false},
		"after the provider's":   {func(e *samlEnv) { e.m.now = func() time.Time { return time.Now().Add(8*time.Hour + time.Minute) } }, true},
	} {
		e := newOpenSamlEnv(t)
		pair := signedIn(e)
		c.spoil(e)
		_, err := e.m.Refresh(e.ctx, pair.RefreshToken)
		if c.ends {
			require.ErrorIs(t, err, ErrInvalidToken, name)
		} else {
			require.NoError(t, err, name)
		}
	}
	// No token of any kind is good for longer than the provider's session.
	e := newOpenSamlEnv(t)
	soon := time.Now().UTC().Truncate(time.Second).Add(40 * time.Second)
	v := e.visit()
	v.answer.assertion = []string{(&samlAnswer{want: v.answer.want}).at(8 * time.Hour), soon.Format(time.RFC3339)}
	got, err := e.m.CompleteSso(e.ctx, e.answered(v), v.verifier)
	require.NoError(t, err)
	require.True(t, soon.Equal(got.ExpiresAt), "%v", got.ExpiresAt)
	short, err := e.m.SelectTenant(e.ctx, got.IdentityToken, "acme")
	require.NoError(t, err)
	agent := e.oauthSession(t, got.IdentityToken)
	for _, raw := range []string{short.AccessToken, short.RefreshToken, agent.AccessToken, agent.RefreshToken} {
		var claims jwt.RegisteredClaims
		_, _, err := jwt.NewParser().ParseUnverified(raw, &claims)
		require.NoError(t, err)
		require.True(t, soon.Equal(claims.ExpiresAt.Time), "%v", claims.ExpiresAt)
	}

	// A provider that does not say leaves it to the connection's own ceiling.
	e = newOpenSamlEnv(t)
	pair := signedIn(e, func(a *samlAnswer) {
		a.assertion = []string{` SessionNotOnOrAfter="` + a.at(8*time.Hour) + `"`, ""}
	})
	e.m.now = func() time.Time { return time.Now().Add(9 * time.Hour) }
	_, err = e.m.Refresh(e.ctx, pair.RefreshToken)
	require.NoError(t, err)
}

// The authorize page of an MCP client reaches the same connection, and ends on its own page in
// its own browser.
func TestTheAuthorizePageSignsInThroughSaml(t *testing.T) {
	e := newOpenSamlEnv(t)
	address, cookie := e.beginAuthz(t, samlPerson)
	l := e.post("acme-saml", e.arrive(address).form())
	require.NotNil(t, l.Location)
	require.Equal(t, ssoTestIssuerURL+AuthorizePath, l.Location.Scheme+"://"+l.Location.Host+l.Location.Path)
	require.Empty(t, l.Code)
	other := *cookie
	other.Value = b64(randBytes(32))
	require.NotEqual(t, http.StatusOK, e.resume(l.Location, &other).Code)

	address, cookie = e.beginAuthz(t, samlPerson)
	l = e.post("acme-saml", e.arrive(address).form())
	consentOK(t, e.resume(l.Location, cookie))
}
