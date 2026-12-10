// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
)

func identityClaims(issuer, subject string, epoch auth.SessionEpoch) *auth.Claims {
	c := &auth.Claims{SessionEpoch: epoch, SessionID: "sid-1"}
	c.Issuer, c.Subject = issuer, subject
	return c
}

// The actor key carries the identity incarnation derived from the token's signed epoch, so
// a re-created identity with the same sign-in name presents a different key.
func TestActorFromIdentityBindsTheIncarnation(t *testing.T) {
	actor, err := ActorFromIdentity(identityClaims("iss", "pat", "epoch-1"), "iss")
	if err != nil {
		t.Fatal(err)
	}
	if actor.Issuer != "iss" || actor.Subject != "pat" || actor.Incarnation != auth.IdentityIncarnation("epoch-1") || actor.Sid != "sid-1" {
		t.Fatalf("actor = %+v", actor)
	}
	recreated, err := ActorFromIdentity(identityClaims("iss", "pat", "epoch-2"), "iss")
	if err != nil || recreated.Incarnation == actor.Incarnation {
		t.Fatalf("a new epoch must present a new incarnation: %+v, %v", recreated, err)
	}
	agent := func(edit func(*auth.Claims)) *auth.Claims {
		c := identityClaims("iss", "pat", "epoch-1")
		edit(c)
		return c
	}
	for name, claims := range map[string]*auth.Claims{
		"no epoch":           identityClaims("iss", "pat", ""),
		"no sign-in":         agent(func(c *auth.Claims) { c.SessionID = "" }),
		"no subject":         identityClaims("iss", "", "epoch-1"),
		"foreign issuer":     identityClaims("other", "pat", "epoch-1"),
		"no claims":          nil,
		"audience":           agent(func(c *auth.Claims) { c.Audience = []string{"provider"} }),
		"oauth client":       agent(func(c *auth.Claims) { c.ClientId = "client" }),
		"scope":              agent(func(c *auth.Claims) { c.Scope = "inventory" }),
		"proposal authority": agent(func(c *auth.Claims) { c.Authorities = []string{"device:propose"} }),
	} {
		if _, err := ActorFromIdentity(claims, "iss"); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
}

// A real identity token, as user-management's sign-in mints it (no audience), is admitted by
// the stock handler and bound to the incarnation of the epoch it was minted under.
func TestStockHandlerAdmitsAnIssuedIdentityToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	issuer := auth.NewIssuer(key, "https://fleet.example/um", 15*time.Minute, time.Hour)
	minted, err := issuer.IssueIdentity("pat@example.com", "epoch-1", "sid-1", nil, nil, "jti-1")
	if err != nil {
		t.Fatal(err)
	}
	record := observedInstance(time.Now())
	store := &recordingStore{oneInstanceStore: oneInstanceStore{record}}
	h, err := NewStockHandler(store, auth.NewValidator(&key.PublicKey).ValidateIdentity,
		"https://fleet.example/um", "v1.15.0", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/provider/v1/projects/project-a/instances/instance-1", nil)
	r.Header.Set("Authorization", "Bearer "+minted.Token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if store.actor.Subject != "pat@example.com" || store.actor.Incarnation != auth.IdentityIncarnation("epoch-1") || store.actor.Sid != "sid-1" {
		t.Fatalf("grant lookup actor = %+v", store.actor)
	}
}

// A verifier that yields no incarnation is refused before any grant lookup.
func TestProviderRefusesAnActorWithoutIncarnation(t *testing.T) {
	store := &recordingStore{oneInstanceStore: oneInstanceStore{observedInstance(time.Now())}}
	h, err := NewHandler(store, func(_ context.Context, _ string) (Actor, error) {
		// A sign-in is named, so only the missing incarnation can refuse it.
		return Actor{Issuer: "issuer", Subject: "actor", Sid: "sid-1"}, nil
	}, BuildCatalog("v1.14.0"), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	previewRequest(t, h, http.MethodGet, "/instances/instance-1", nil, http.StatusUnauthorized)
	if store.asked {
		t.Fatal("the grant store was asked about an actor with no incarnation")
	}
}

// A verifier that yields no sign-in is refused before any grant lookup, as one with no
// incarnation is.
func TestProviderRefusesAnActorWithoutSid(t *testing.T) {
	store := &recordingStore{oneInstanceStore: oneInstanceStore{observedInstance(time.Now())}}
	h, err := NewHandler(store, func(_ context.Context, _ string) (Actor, error) {
		return Actor{Issuer: "issuer", Subject: "actor", Incarnation: "inc1.test"}, nil
	}, BuildCatalog("v1.14.0"), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	previewRequest(t, h, http.MethodGet, "/instances/instance-1", nil, http.StatusUnauthorized)
	if store.asked {
		t.Fatal("the grant store was asked about an actor with no sign-in")
	}
}

// The stock handler admits through ActorFromIdentity and plans with StockCatalog.
func TestStockHandlerWiring(t *testing.T) {
	record := observedInstance(time.Now())
	record.Spec.ImageVersion = "v1.14.0"
	store := &recordingStore{oneInstanceStore: oneInstanceStore{record}}
	validate := func(token string) (*auth.Claims, error) {
		switch token {
		case "good":
			return identityClaims("iss", "pat", "epoch-1"), nil
		case "no-epoch":
			return identityClaims("iss", "pat", ""), nil
		case "no-sid":
			c := identityClaims("iss", "pat", "epoch-1")
			c.SessionID = ""
			return c, nil
		}
		return nil, errors.New("bad token")
	}
	h, err := NewStockHandler(store, validate, "iss", "v1.15.0", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for token, status := range map[string]int{"good": http.StatusOK, "no-epoch": http.StatusUnauthorized, "no-sid": http.StatusUnauthorized, "bad": http.StatusUnauthorized} {
		r := httptest.NewRequest(http.MethodPost, "/provider/v1/projects/project-a/instance-plans",
			jsonBody(t, planRequest{Action: "adopt", Binding: record.Binding}))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: status = %d, want %d: %s", token, w.Code, status, w.Body)
		}
	}
	if store.actor.Incarnation != auth.IdentityIncarnation("epoch-1") {
		t.Fatalf("grant lookup actor = %+v, want the token's incarnation", store.actor)
	}
}

type recordingStore struct {
	oneInstanceStore
	asked bool
	actor Actor
}

func (s *recordingStore) Authorized(ctx context.Context, project string, actor Actor, permission string) (bool, error) {
	s.asked, s.actor = true, actor
	return s.oneInstanceStore.Authorized(ctx, project, actor, permission)
}

func jsonBody(t *testing.T, v any) io.Reader {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(data)
}
