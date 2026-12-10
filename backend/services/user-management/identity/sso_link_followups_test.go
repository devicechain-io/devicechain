// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// stateOf is the state parameter a begun link sends the browser to the provider with.
func stateOf(t *testing.T, b *linkBegin) string {
	t.Helper()
	u, err := url.Parse(b.AuthorizationURL)
	require.NoError(t, err)
	return u.Query().Get("state")
}

// A link's return in the wrong browser spends nothing at ANY path: a stranger holding the
// begun address cannot void the link by delivering it at an unknown connection's path, or at
// another connection's, any more than at its own. The browser that began it, delivered at a
// wrong path, is still the mix-up defence's: that spends the state.
func TestAWrongBrowserReturnAtAnyPathLeavesTheLink(t *testing.T) {
	for name, path := range map[string]string{"unknown path": "no-such-idp", "another connection's path": "other-idp"} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.addConnection(t, "other-idp", iam.IdpKindTenant, "other-corp.com", "acme")
			e.createMember(t, linkedEmail, "pw-1")
			token := e.passwordSignIn(t, linkedEmail, "pw-1")
			b, err := e.beginLink(ctx, token, SsoLinkReauth{})
			require.NoError(t, err)
			l := e.callbackIn(t, nil, path, url.Values{"state": {stateOf(t, b)}, "code": {"stolen"}})
			require.Equal(t, http.StatusBadRequest, l.Status, "a state delivered at the wrong path is refused")
			require.Len(t, stateKeys(t, e.m.ssoStateKV), 1, "a stranger's return at %s spent the link's state", path)
			l = e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
			require.True(t, l.Linked, "the beginning browser still links: %+v", l)
		})
	}
	t.Run("the beginning browser at another connection's path", func(t *testing.T) {
		e := newSsoEnv(t)
		ctx := context.Background()
		e.addConnection(t, "other-idp", iam.IdpKindTenant, "other-corp.com", "acme")
		e.createMember(t, linkedEmail, "pw-1")
		token := e.passwordSignIn(t, linkedEmail, "pw-1")
		b, err := e.beginLink(ctx, token, SsoLinkReauth{})
		require.NoError(t, err)
		l := e.callbackIn(t, b.Cookie, "other-idp", url.Values{"state": {stateOf(t, b)}, "code": {"x"}})
		require.Equal(t, http.StatusBadRequest, l.Status)
		require.Empty(t, stateKeys(t, e.m.ssoStateKV), "the mix-up defence spends a bound state delivered at another path")
	})
}

// A database that cannot load the connection judges nothing, so it spends nothing: the return is
// the server's failure, and the same return succeeds once the database is back.
func TestAConnectionStoreFailureSpendsNoState(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)

	var failing atomic.Bool
	failing.Store(true)
	db := e.db()
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:connection-store-down", func(q *gorm.DB) {
		if failing.Load() && q.Statement.Table == "iam_idp_connections" {
			_ = q.AddError(errors.New("the database is unreachable"))
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove("test:connection-store-down") })

	state, code := e.op.authorize(b.AuthorizationURL, "sub-pat", linkedEmail)
	l := e.callbackIn(t, b.Cookie, "acme-idp", url.Values{"state": {state}, "code": {code}})
	require.Equal(t, http.StatusServiceUnavailable, l.Status, "a store failure told the browser to start again")
	require.Equal(t, 1, e.metrics.count("unknown", SsoOutcomeServerError), "a store failure is the server's, not an invalid state")
	require.Zero(t, e.metrics.count("unknown", SsoOutcomeStateInvalid))
	require.Len(t, stateKeys(t, e.m.ssoStateKV), 1, "a store failure spent the state")

	failing.Store(false)
	l = e.callbackIn(t, b.Cookie, "acme-idp", url.Values{"state": {state}, "code": {code}})
	require.True(t, l.Linked, "the same return links once the store is back: %+v", l)
}

// markingKV runs hook once, the first time a state is deleted at a revision: between the
// legitimate return's read of the state and its consuming it.
type markingKV struct {
	nats.KeyValue
	hook  func()
	fired atomic.Bool
}

func (k *markingKV) Delete(key string, opts ...nats.DeleteOpt) error {
	if len(opts) > 0 && k.fired.CompareAndSwap(false, true) {
		k.hook()
	}
	return k.KeyValue.Delete(key, opts...)
}

// A stranger's wrong-browser return that marks the state just as the beginning browser's return
// consumes it does not spoil the beginning browser's: the mark moves the state's revision, not
// its owner.
func TestAWrongBrowserMarkDoesNotSpoilTheRightBrowsersReturn(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	kv := &markingKV{KeyValue: e.m.ssoStateKV}
	var stranger ssoLanding
	kv.hook = func() {
		stranger = e.callbackIn(t, nil, "acme-idp", url.Values{"state": {stateOf(t, b)}, "code": {"stolen"}})
	}
	e.m.ssoStateKV = kv
	before := e.auditCount(t, rdb.AuditOpSsoRefused)

	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, kv.fired.Load(), "the stranger's return was never staged")
	require.Equal(t, linkErrorBrowser, stranger.Error)
	require.Equal(t, before+1, e.auditCount(t, rdb.AuditOpSsoRefused), "the stranger's return marked the state")
	require.True(t, l.Linked, "the beginning browser's return was spoiled by the mark: %+v", l)
	require.NotNil(t, e.linkOf(t, linkedEmail))
}

// sessionHookKV runs hook on a read of a sign-in record once a link stands for the identity: the
// moment between the link's commit and finishLink reading its sign-in again.
type sessionHookKV struct {
	nats.KeyValue
	linked func() bool
	hook   func() error
	fired  atomic.Bool
}

func (k *sessionHookKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	if k.linked() && k.fired.CompareAndSwap(false, true) {
		if err := k.hook(); err != nil {
			return nil, err
		}
	}
	return leaderGetOf(k.KeyValue, key)
}

// stageAfterLink installs hook to run when finishLink reads the sign-in again after writing the
// link. A hook error is what that read returns.
func (e *ssoEnv) stageAfterLink(t *testing.T, hook func() error) *atomic.Bool {
	t.Helper()
	kv := &sessionHookKV{KeyValue: e.m.refreshKV, hook: hook, linked: func() bool {
		var n int64
		require.NoError(t, e.db().Model(&iam.IdentityLink{}).Where("subject = ?", "sub-pat").Count(&n).Error)
		return n > 0
	}}
	e.m.refreshKV = kv
	return &kv.fired
}

// The link taken back when its sign-in ended is the one written, by its id: an operator who
// unlinked it and linked the identity again meanwhile keeps their link.
func TestALinksTakeBackRemovesOnlyItsOwnRow(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	id, err := e.store.IdentityByEmail(ctx, linkedEmail)
	require.NoError(t, err)
	conn, err := e.store.IdpConnectionByToken(ctx, "acme-idp")
	require.NoError(t, err)
	sessions := e.m.refreshKV
	fired := e.stageAfterLink(t, func() error {
		require.NoError(t, e.db().Where("identity_id = ?", id.ID).Delete(&iam.IdentityLink{}).Error)
		require.NoError(t, e.store.CreateIdentityLink(ctx, &iam.IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID,
			Subject: "sub-operator", CreatedBy: "operator@example.com"}))
		for _, k := range sessionKeysFor(t, sessions, linkedEmail) {
			require.NoError(t, sessions.Delete(k))
		}
		return nil
	})
	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, fired.Load(), "the unlink and relink were never staged")
	e.refusedOnce(t, l, SsoOutcomeRefusedLinkSession, linkErrorSessionEnded)
	got := e.linkOf(t, linkedEmail)
	require.NotNil(t, got, "the take-back removed the operator's link")
	require.Equal(t, "sub-operator", got.Subject)
}

// A sign-in store that cannot be read after the link is written says nothing about the sign-in:
// the link is taken back (it cannot be shown to stand on an open sign-in), and the failure is the
// server's, not "your sign-in ended".
func TestALinkWhoseSignInCannotBeReadAgainIsTakenBackAsAServerError(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	fired := e.stageAfterLink(t, func() error { return nats.ErrConnectionClosed })
	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, fired.Load(), "the store failure was never staged")
	require.False(t, l.Linked)
	require.Equal(t, "idp_error", l.Error, "a store failure told the person their sign-in ended")
	require.Equal(t, 1, e.metrics.count("acme-idp", SsoOutcomeServerError))
	require.Zero(t, e.metrics.count("acme-idp", SsoOutcomeRefusedLinkSession))
	require.Nil(t, e.linkOf(t, linkedEmail), "a link whose sign-in could not be read again was kept")
}

// A link that cannot be taken back stands, so it is journalled as made: the take-back's failure
// does not leave a link in the database with nothing in the journal.
func TestALinkThatCannotBeTakenBackIsJournalled(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	sessions := e.m.refreshKV
	fired := e.stageAfterLink(t, func() error {
		for _, k := range sessionKeysFor(t, sessions, linkedEmail) {
			require.NoError(t, sessions.Delete(k))
		}
		return nil
	})
	db := e.db()
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:link-delete-fails", func(q *gorm.DB) {
		if q.Statement.Table == "iam_identity_links" {
			_ = q.AddError(errors.New("the database is unreachable"))
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Delete().Remove("test:link-delete-fails") })
	before := e.auditCount(t, rdb.AuditOpIdentityLinked)

	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, fired.Load(), "the sign-out was never staged")
	require.Equal(t, "idp_error", l.Error)
	require.NotNil(t, e.linkOf(t, linkedEmail), "control: the link could not be taken back")
	require.Equal(t, before+1, e.auditCount(t, rdb.AuditOpIdentityLinked), "a link that stands was not journalled")
}

// refusedOnce is refused with the outcome counted exactly once and the link's error class.
func (e *ssoEnv) refusedOnce(t *testing.T, l ssoLanding, outcome, class string) {
	t.Helper()
	require.Equal(t, http.StatusFound, l.Status)
	require.Equal(t, class, l.Error)
	require.Equal(t, 1, e.metrics.count("acme-idp", outcome), "outcome %s", outcome)
}

// countingKV counts the state records written.
type countingKV struct {
	nats.KeyValue
	creates atomic.Int32
}

func (k *countingKV) Create(key string, value []byte) (uint64, error) {
	k.creates.Add(1)
	return k.KeyValue.Create(key, value)
}

// The refusals a client learns what to ask for from (no password, no code) spend nothing and
// write nothing: each would otherwise write a state record and remove it again.
func TestAStepUpPromptWritesNoState(t *testing.T) {
	e := newSsoEnv(t)
	e.withMfa(t)
	ctx := context.Background()
	e.invitedMember(t, linkedEmail, "pw-inv")
	recovery, token := e.enrollTotp(t, linkedEmail, "pw-inv")
	kv := &countingKV{KeyValue: e.m.ssoStateKV}
	e.m.ssoStateKV = kv

	_, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.ErrorIs(t, err, ErrSsoLinkStepUpRequired)
	_, err = e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv"})
	require.ErrorIs(t, err, ErrSsoLinkMfaRequired)
	_, err = e.beginLink(ctx, token, SsoLinkReauth{PasswordGiven: true})
	require.ErrorIs(t, err, ErrSsoLinkStepUpFailed)
	require.Zero(t, kv.creates.Load(), "a step-up prompt wrote a state record")

	// Control: a complete step-up writes its state.
	_, err = e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv", MfaCode: recovery[0]})
	require.NoError(t, err)
	require.Equal(t, int32(1), kv.creates.Load())
}

// A recovery code a link's step-up spends is journalled: the link may never be completed, and
// the code is gone either way.
func TestAStepUpsRecoveryCodeIsJournalled(t *testing.T) {
	e := newSsoEnv(t)
	e.withMfa(t)
	ctx := context.Background()
	e.invitedMember(t, linkedEmail, "pw-inv")
	recovery, token := e.enrollTotp(t, linkedEmail, "pw-inv")
	before := e.auditCount(t, rdb.AuditOpMfaRecoveryCodeUsed)
	_, err := e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv", MfaCode: "ABCD-EFGH-JKMN-PQRS"})
	require.ErrorIs(t, err, ErrSsoLinkStepUpFailed)
	require.Equal(t, before, e.auditCount(t, rdb.AuditOpMfaRecoveryCodeUsed), "control: a code not accepted is not journalled as used")

	_, err = e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv", MfaCode: recovery[0]})
	require.NoError(t, err)
	var rows []rdb.AuditEvent
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).
		Where("operation = ?", rdb.AuditOpMfaRecoveryCodeUsed).Order("id").Find(&rows).Error)
	require.Len(t, rows, int(before)+1, "the step-up's recovery code was not journalled")
	require.Equal(t, linkedEmail, rows[len(rows)-1].Actor)
	require.Equal(t, "reauth", rows[len(rows)-1].EntityLabel)
}

// A factor removed between the step-up finding it and checking the code leaves the password as
// the whole step-up: reauthenticateWithCode has checked it by then, and its "no factor" is not a
// refusal the person could act on.
func TestAStepUpWhoseFactorWentMeanwhileIsThePasswordAlone(t *testing.T) {
	for name, password := range map[string]string{"right password": "pw-inv", "wrong password": "nope"} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			e.withMfa(t)
			ctx := context.Background()
			e.invitedMember(t, linkedEmail, "pw-inv")
			recovery, _ := e.enrollTotp(t, linkedEmail, "pw-inv")
			id, err := e.store.IdentityByEmail(ctx, linkedEmail)
			require.NoError(t, err)
			var reads atomic.Int32
			db := e.db()
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:factor-removed", func(q *gorm.DB) {
				if q.Statement.Table == "iam_mfa_factors" && reads.Add(1) == 2 {
					require.NoError(t, q.Session(&gorm.Session{NewDB: true}).
						Where("identity_id = ?", id.ID).Delete(&iam.MfaFactor{}).Error)
				}
			}))
			t.Cleanup(func() { _ = db.Callback().Query().Remove("test:factor-removed") })
			err = e.m.linkStepUp(ctx, id, SsoLinkReauth{Password: password, MfaCode: recovery[0]}, e.source())
			require.GreaterOrEqual(t, reads.Load(), int32(2), "the removal was never staged")
			if password == "pw-inv" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrSsoLinkStepUpFailed)
		})
	}
}

// failingUpdateKV fails every update, as a store that is down for writes would.
type failingUpdateKV struct{ nats.KeyValue }

func (failingUpdateKV) Update(string, []byte, uint64) (uint64, error) {
	return 0, nats.ErrConnectionClosed
}

// A wrong-browser return whose mark the store fails is journalled all the same: the mark only
// keeps replays out of the journal, and losing it must not lose the first refusal too.
func TestAWrongBrowserReturnTheStoreCannotMarkIsStillJournalled(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	state := e.m.ssoStateKV
	e.m.ssoStateKV = failingUpdateKV{state}
	before := e.auditCount(t, rdb.AuditOpSsoRefused)
	l := e.linkReturn(t, b, nil, "sub-pat", linkedEmail)
	require.Equal(t, linkErrorBrowser, l.Error)
	require.Equal(t, before+1, e.auditCount(t, rdb.AuditOpSsoRefused), "a refusal the store could not mark was not journalled")
	e.m.ssoStateKV = state
	l = e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, l.Linked, "the beginning browser still links: %+v", l)
}

// A browser that gives up (its request context cancelled) just after the link is written does
// not leave standing a link whose sign-in ended: the take-back is not bound to the request.
func TestALinksTakeBackOutlivesTheRequest(t *testing.T) {
	e := newSsoEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(context.Background(), token, SsoLinkReauth{})
	require.NoError(t, err)
	sessions := e.m.refreshKV
	fired := e.stageAfterLink(t, func() error {
		for _, k := range sessionKeysFor(t, sessions, linkedEmail) {
			require.NoError(t, sessions.Delete(k))
		}
		cancel()
		return nil
	})
	state, code := e.op.authorize(b.AuthorizationURL, "sub-pat", linkedEmail)
	res := e.m.HandleSsoCallback(ctx, "acme-idp", url.Values{"state": {state}, "code": {code}}, b.Cookie.Value)
	require.True(t, fired.Load(), "the sign-out was never staged")
	require.Equal(t, SsoOutcomeRefusedLinkSession, res.Outcome)
	require.Nil(t, e.linkOf(t, linkedEmail), "a cancelled request left the link standing")
}
