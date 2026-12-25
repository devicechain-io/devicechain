// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	fixture "github.com/devicechain-io/dc-fleet/internal/provideridentitytest"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
)

func TestFleetPGBrowserAcceptance(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	f := seedAdoptionFixture(t, db)
	c := newConsoleTest(t, fixture.New(t), false)
	c.browser.db = db
	require.NoError(t, c.browser.CheckStore(t.Context()))
	require.NoError(t, db.Exec("UPDATE provider_project_grants SET issuer=?,subject=?,incarnation=? WHERE project_id='project-a'", fixture.BuiltinIssuer, fixture.Principal, auth.IdentityIncarnation(fixture.Epoch)).Error)
	var err error
	c.Handler, err = NewConsoleHandler(f.PostgresStore, func(string) (*auth.Claims, error) { return nil, errSession }, fixture.BuiltinIssuer, "v2.0.0", time.Minute, c.browser)
	require.NoError(t, err)
	cookie, binding := c.start("builtin").complete("")
	post := func(path string, body any, status int) string {
		data, err := json.Marshal(body)
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, consoleOrigin+projectPath+path, strings.NewReader(string(data)))
		r.Header.Set("Origin", consoleOrigin)
		r.Header.Set("X-Fleet-Session", binding)
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	var plan adoptionPlan
	require.NoError(t, json.Unmarshal([]byte(post("instance-plans", planRequest{Action: "adopt", Binding: f.record.Binding}, 200)), &plan))
	require.NotEmpty(t, plan.Digest)
	post("instance-adoptions", map[string]string{"digest": plan.Digest}, 204)
	var count int64
	require.NoError(t, db.Table("provider_adoptions").Where("plan_digest = ? AND actor_subject = ?", plan.Digest, fixture.Principal).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestFleetPGBrowserFlowRace(t *testing.T) {
	a := newConsoleTest(t, fixture.New(t), true)
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	a.browser.db = db
	b := a.replica(a.key, nil)
	x := a.start("external")
	results := make(chan string, 2)
	for _, replica := range []*consoleTest{a, b} {
		path := x.issue("")
		go func() {
			results <- replica.request("GET", path, x.cookie, "").Header().Get("Location")
		}()
	}
	require.ElementsMatch(t, []string{"/?signin=complete", "/?signin=failed"}, []string{<-results, <-results})
	x = a.start("builtin")
	a.browser.standing = standingHook(func() {
		require.Equal(t, 303, b.request("POST", "/auth/logout", x.cookie, "").Code)
	})
	x.refuse(x.issue(""))
}
