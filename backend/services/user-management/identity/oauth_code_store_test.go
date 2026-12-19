// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// laggingCodesKV answers a direct get as a replica that has not applied the write yet.
type laggingCodesKV struct{ nats.KeyValue }

func (k laggingCodesKV) Get(string) (nats.KeyValueEntry, error) { return nil, nats.ErrKeyNotFound }
func (k laggingCodesKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	return leaderGetOf(k.KeyValue, key)
}

func codeForRedemption(t *testing.T) (*sessionEnv, string) {
	t.Helper()
	e := newSessionEnv(t)
	e.createMember(t, "pat@example.com", "pw-1")
	idTok, _ := e.login(t, "pat@example.com", "pw-1")
	code, err := e.issueCode(t, idTok)
	require.NoError(t, err)
	return e, code
}

// A client redeems its code within milliseconds, so a replica that answers before applying
// the write must not turn a valid sign-in into an expired one.
func TestACodeIsRedeemedPastALaggingReplica(t *testing.T) {
	e, code := codeForRedemption(t)
	e.m.codesKV = laggingCodesKV{e.m.codesKV}
	_, err := e.redeem(code)
	require.NoError(t, err)
	_, err = e.redeem(code)
	assertOAuthErrorCode(t, err, "invalid_grant")
}

// A store that does not answer says nothing about the code. A client treats invalid_grant
// as final and starts over; server_error leaves it free to retry the same code.
func TestACodeStoreOutageIsNotAnInvalidCode(t *testing.T) {
	e, code := codeForRedemption(t)
	store := e.m.codesKV
	for name, down := range map[string]*faultyKV{
		"read":  {KeyValue: store, failGet: true},
		"claim": {KeyValue: store, failDelete: true},
	} {
		e.m.codesKV = down
		_, err := e.redeem(code)
		assertOAuthErrorCode(t, err, "server_error")
		require.NotContains(t, err.Error(), errStoreDown.Error(), name)
	}
	e.m.codesKV = store
	_, err := e.redeem(code)
	require.NoError(t, err, "the outage spent the code")
}

// What is final stays final: no such code, a code that cannot be a key, and a code somebody
// else claimed between the read and the claim.
func TestACodeThatCannotBeClaimedIsInvalid(t *testing.T) {
	e, code := codeForRedemption(t)
	for _, unknown := range []string{"never-issued", "not a key", "*", ""} {
		_, err := e.redeem(unknown)
		assertOAuthErrorCode(t, err, "invalid_grant")
	}
	store := e.m.codesKV
	e.m.codesKV = &hookKV{KeyValue: store, beforeDelete: func(key string) {
		entry, err := store.Get(key)
		require.NoError(t, err)
		_, err = store.Update(key, entry.Value(), entry.Revision())
		require.NoError(t, err)
	}}
	_, err := e.redeem(code)
	assertOAuthErrorCode(t, err, "invalid_grant")
}

// Old and new pods run side by side during an upgrade and share the store. This is the
// record v1.18 writes and reads, spelled out: a code written by either must redeem at the other.
func TestACodeRecordIsSharedWithTheReleaseBefore(t *testing.T) {
	e, code := codeForRedemption(t)
	entry, err := e.m.codesKV.Get(code)
	require.NoError(t, err)
	var rec AuthorizationCode
	require.NoError(t, json.Unmarshal(entry.Value(), &rec))
	v118 := `{"kind":"oauth","client_id":"` + sessClient + `","redirect_uri":"` + sessRedirect +
		`","code_challenge":"` + rec.CodeChallenge + `","email":"pat@example.com","sep":"` + string(rec.SessionEpoch) +
		`","sid":"` + string(rec.SessionID) + `","tenant":"acme","scope":"` + rec.Scope + `"}`
	require.JSONEq(t, v118, string(entry.Value()))
	_, err = e.m.codesKV.Create("from-v118", []byte(v118))
	require.NoError(t, err)
	_, err = e.m.RedeemAuthorizationCode(context.Background(), "from-v118", sessClient, sessRedirect, sessVerifier, nil)
	require.NoError(t, err)
}

// The redirect's address carries the code, so neither a cache nor a Referer may keep it.
func TestAuthorizeRedirectsAreNotStored(t *testing.T) {
	for _, action := range []string{"allow", "deny"} {
		form := validParams()
		form.Set("step", "consent")
		form.Set("action", action)
		form.Set("identity_token", "id-tok")
		w := postAuthorize(&fakeAuthorizeSvc{client: validClient(), email: "a@b.c", code: "the-code"}, form)
		require.Equal(t, http.StatusFound, w.Code, action)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"), action)
		require.Equal(t, "no-cache", w.Header().Get("Pragma"), action)
		require.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"), action)
	}
}
