// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
)

func identityClaims(issuer, subject string, epoch auth.SessionEpoch, audience ...string) *auth.Claims {
	c := &auth.Claims{SessionEpoch: epoch}
	c.Issuer, c.Subject, c.Audience = issuer, subject, audience
	return c
}

// The actor key carries the identity incarnation derived from the token's signed epoch, so
// a re-created identity with the same sign-in name presents a different key.
func TestActorFromIdentityBindsTheIncarnation(t *testing.T) {
	actor, err := ActorFromIdentity(identityClaims("iss", "pat", "epoch-1", "other", "provider"), "iss", "provider")
	if err != nil {
		t.Fatal(err)
	}
	if actor.Issuer != "iss" || actor.Subject != "pat" || actor.Incarnation != auth.IdentityIncarnation("epoch-1") {
		t.Fatalf("actor = %+v", actor)
	}
	recreated, err := ActorFromIdentity(identityClaims("iss", "pat", "epoch-2", "provider"), "iss", "provider")
	if err != nil || recreated.Incarnation == actor.Incarnation {
		t.Fatalf("a new epoch must present a new incarnation: %+v, %v", recreated, err)
	}
	for name, claims := range map[string]*auth.Claims{
		"no epoch":       identityClaims("iss", "pat", "", "provider"),
		"no subject":     identityClaims("iss", "", "epoch-1", "provider"),
		"foreign issuer": identityClaims("other", "pat", "epoch-1", "provider"),
		"other audience": identityClaims("iss", "pat", "epoch-1", "other"),
		"no claims":      nil,
	} {
		if _, err := ActorFromIdentity(claims, "iss", "provider"); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
}

// A verifier that yields no incarnation is refused before any grant lookup.
func TestProviderRefusesAnActorWithoutIncarnation(t *testing.T) {
	store := &recordingStore{oneInstanceStore: oneInstanceStore{observedInstance(time.Now())}}
	h, err := NewHandler(store, func(_ context.Context, _ string) (Actor, error) {
		return Actor{Issuer: "issuer", Subject: "actor"}, nil
	}, BuildCatalog("v1.14.0"), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	previewRequest(t, h, http.MethodGet, "/instances/instance-1", nil, http.StatusUnauthorized)
	if store.asked {
		t.Fatal("the grant store was asked about an actor with no incarnation")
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
			return identityClaims("iss", "pat", "epoch-1", "provider"), nil
		case "no-epoch":
			return identityClaims("iss", "pat", "", "provider"), nil
		}
		return nil, errors.New("bad token")
	}
	h, err := NewStockHandler(store, validate, "iss", "provider", "v1.15.0", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for token, status := range map[string]int{"good": http.StatusOK, "no-epoch": http.StatusUnauthorized, "bad": http.StatusUnauthorized} {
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
