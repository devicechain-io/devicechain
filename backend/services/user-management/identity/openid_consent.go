// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/devicechain-io/dc-user-management/iam"
)

const consentCookie = "__Host-dc-provider-consent"

// No SSO resume, tenant selection or identity bearer on the provider endpoint.
// Only the initial request is a navigation. All subsequent forms post to UM.
func (m *providerIssuer) acceptStep(r *http.Request, values url.Values) bool {
	if values.Has(authorizeResumeParam) || values.Has("error") || values.Has("tenant") || values.Has("tenant_override") || values.Has("identity_token") {
		return false
	}
	for key, v := range values {
		if len(v) != 1 && key != "nonce" && key != "scope" {
			return false
		}
	}
	if r.Method == http.MethodGet {
		return !values.Has("step")
	}
	issuer, err := url.Parse(m.issuerUrl)
	if err != nil || r.Header.Get("Origin") != "https://"+issuer.Host {
		return false
	}
	switch values.Get("step") {
	case "login", "mfa", "consent":
		return true
	}
	return false
}

// The two random halves travel separately. A copied form or a copied cookie
// alone cannot name a record. The code bucket enforces the same 60s TTL and
// atomic consumption as an authorization code.
type providerConsent struct {
	Params  AuthorizeParams
	Subject IdentitySubject
}

func consentKey(browser, handle string) string {
	digest := sha256.Sum256([]byte("provider-consent\x00" + browser + "\x00" + handle))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func renderPasswordConsent(w http.ResponseWriter, r *http.Request, svc AuthorizeService, p AuthorizeParams, client *iam.OAuthClient, ident *IdentityAuth) {
	op, ok := svc.(*providerIssuer)
	if !ok {
		renderAuthorizeConsentFor(w, r, svc, p, client, ident, "")
		return
	}
	subject, err := op.IdentitySubject(ident.IdentityToken)
	if err == nil {
		_, _, err = op.openIDIdentity(r.Context(), subject)
	}
	if err != nil {
		if subject.SessionID != "" {
			op.discardSession(subject.Email, subject.SessionID)
		}
		if errors.Is(err, errSessionEnded) {
			renderAuthorizeError(w, http.StatusForbidden, "Sign-in refused", "Sign in with a second factor.")
			return
		}
		renderSignInUnavailable(w)
		return
	}
	browser, err := randomKey()
	var handle string
	if err == nil {
		handle, err = randomKey()
	}
	if err == nil {
		var data []byte
		data, err = json.Marshal(providerConsent{Params: p, Subject: subject})
		if err == nil {
			_, err = op.codesKV.Create(consentKey(browser, handle), data)
		}
	}
	if err != nil {
		// Without a consent record nobody can use the session that was just opened.
		op.discardSession(subject.Email, subject.SessionID)
		renderSignInUnavailable(w)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: consentCookie, Value: browser, Path: "/", MaxAge: int(AuthCodeTTL.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	})
	authorizeFormHeaders(w, p)
	// Browsers also check form-action on the redirect after consent.
	callback, _ := url.Parse(op.callback)
	const csp = "Content-Security-Policy"
	w.Header().Set(csp, strings.Replace(w.Header().Get(csp), "form-action 'self'", "form-action 'self' https://"+callback.Host, 1))
	_ = authorizeConsentTmpl.Execute(w, authorizeConsentData{
		Params: p, ClientName: client.ClientId, SignedInAs: subject.Email, Continuation: handle,
	})
}

func renderSignInUnavailable(w http.ResponseWriter) {
	renderAuthorizeError(w, http.StatusServiceUnavailable, "Sign-in unavailable", "Try again later.")
}

// consumeConsent returns ErrInvalidToken when the request names no usable record, and the
// store's own error when it could not be asked.
func (m *providerIssuer) consumeConsent(r *http.Request, p AuthorizeParams) (IdentitySubject, error) {
	cookie, err := r.Cookie(consentCookie)
	handle := r.PostForm.Get("continuation")
	if err != nil || cookie.Value == "" || handle == "" {
		return IdentitySubject{}, ErrInvalidToken
	}
	data, ok, err := claimKV(m.codesKV, consentKey(cookie.Value, handle))
	if err != nil {
		return IdentitySubject{}, err
	}
	var saved providerConsent
	if !ok || json.Unmarshal(data, &saved) != nil || saved.Params != p {
		return IdentitySubject{}, ErrInvalidToken
	}
	return saved.Subject, nil
}
