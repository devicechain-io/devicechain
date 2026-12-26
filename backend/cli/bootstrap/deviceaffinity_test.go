// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	pgx "github.com/jackc/pgx/v5"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func deviceAffinityOverlay(config map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{"functionalAreas": map[string]interface{}{
		"device-state": map[string]interface{}{"config": config},
	}}
}

func TestDeviceAffinityUpgradeRequiresPriorDeviceState(t *testing.T) {
	st := &State{Instance: "acme", Profile: "default"}
	st.ValuesOverlay = deviceAffinityOverlay(map[string]interface{}{
		"projection": map[string]interface{}{"deviceAffinity": "on"},
	})
	client := fake.NewClientset() // A v1.12 ingest-only release has no device-state Deployment.
	err := precheckDeviceAffinityUpgrade(t.Context(), client, st)
	if err == nil || !strings.Contains(err.Error(), "DeviceAffinityUpgradeRequiresExistingDeviceState") {
		t.Fatalf("adding affinity device-state during upgrade returned %v", err)
	}
	_, err = client.AppsV1().Deployments(InstanceNamespace(st.Instance)).Create(t.Context(), &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "device-state", Namespace: InstanceNamespace(st.Instance)},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := precheckDeviceAffinityUpgrade(t.Context(), client, st); err != nil {
		t.Fatalf("device-state already deployed: %v", err)
	}
	st.ValuesOverlay = nil
	if err := precheckDeviceAffinityUpgrade(t.Context(), nil, st); err != nil {
		t.Fatalf("affinity off: %v", err)
	}
}

func TestDeviceAffinityProvisioning(t *testing.T) {
	st := mintState(t)
	st.Instance, st.Profile = "acme", "default"
	st.ValuesOverlay = deviceAffinityOverlay(map[string]interface{}{
		"Projection": map[string]interface{}{"DEVICEAFFINITY": "off"},
		"projection": map[string]interface{}{"deviceAffinity": "on"},
	})
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	total, serving := need.total(), takeServing(&need)
	pool := servicePoolSize * rolloutSurge
	want := []areaLimit{{Area: "device-state", Limit: pool}, {Area: "device-state-owner", Limit: migrateJobConnections}}
	if !slices.Equal(need.Areas, want) {
		t.Errorf("area logins = %v, want %v", need.Areas, want)
	}
	legacy := legacyInstanceLimit(t, functionalarea.ProfileDefault)
	if need.Instance+serving != legacy-pool || total != legacy+migrateJobConnections {
		t.Errorf("instance connections = %d, total = %d, want %d and %d", need.Instance+serving, total, legacy-pool, legacy+migrateJobConnections)
	}
	for _, area := range want {
		if got := areaDatabaseSecretValues(st)[area.Area]; got != "dci-acme-rdb-"+area.Area {
			t.Errorf("Secret value for %s = %v", area.Area, got)
		}
		if !slices.Contains(areaLoginNames(st.Instance), "acme_"+area.Area) {
			t.Errorf("destroy and admission do not recognize the %s login", area.Area)
		}
	}
	jobs := releaseHookJobs(st)
	if len(jobs) != 3 || jobs[0].name != brokerAdminJobName(st.Instance) || jobs[1].name != "acme-replacement-preflight" ||
		jobs[2].name != "acme-device-state-affinity" {
		t.Errorf("release hook Jobs = %v, want broker admin, the replacement preflight and device-state affinity", jobs)
	}

	client := fake.NewClientset()
	logins, err := ensureAreaDatabaseSecrets(t.Context(), client, st, need.Areas)
	if err != nil || len(logins) != 2 {
		t.Fatalf("minting the runtime and owner Secrets returned %d logins: %v", len(logins), err)
	}
	settleStringDataLikeAnAPIServer(t, client)
	mintPurgeSecret(t, client, st)
	gens, err := areaDatabaseLoginGenerations(t.Context(), client, st)
	if err != nil {
		t.Fatal(err)
	}
	ns := InstanceNamespace(st.Instance)
	for _, login := range logins {
		secret, err := client.CoreV1().Secrets(ns).Get(t.Context(), "dci-acme-rdb-"+login.Area, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if string(secret.Data[secretKeyUsername]) != "acme_"+login.Area ||
			login.Password == "" || string(secret.Data[secretKeyPassword]) != login.Password || gens[login.Area] == "" {
			t.Errorf("%s Secret is missing the minted login or generation", login.Area)
		}
		_, err = client.AppsV1().Deployments(ns).Create(t.Context(), &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: login.Area, Namespace: ns},
		}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
	}
	if logins[0].Password == logins[1].Password {
		t.Error("runtime and owner logins share a password")
	}
	err = restartAreasOnNewLogins(t.Context(), client, st, gens, errors.New("failed hook"))
	if err == nil || !strings.Contains(err.Error(), "Deployment") || strings.Contains(err.Error(), "device-state-owner") {
		t.Fatalf("expected restart report for the runtime only, got %v", err)
	}
	for _, login := range logins {
		dep, err := client.AppsV1().Deployments(ns).Get(t.Context(), login.Area, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var wantGen string
		if login.Area == "device-state" {
			wantGen = gens[login.Area]
		}
		if got := dep.Spec.Template.Annotations[areaDatabaseGenerationAnnotation]; got != wantGen {
			t.Errorf("Deployment %s has generation %q, want %q", dep.Name, got, wantGen)
		}
	}
}

func TestDeviceAffinityReadsFoldedProjection(t *testing.T) {
	st := &State{Instance: "acme", Profile: "default"}
	st.ValuesOverlay = deviceAffinityOverlay(map[string]interface{}{
		"Projection": map[string]interface{}{"DEVICEAFFINITY": "off", "DeviceAffinity": "on"},
		"projection": map[string]interface{}{},
	})
	need, err := instanceConnectionNeed(st)
	if takeServing(&need); err != nil || len(need.Areas) != 2 {
		t.Fatalf("folded overlay needs %+v: %v", need, err)
	}
}

func TestDeviceAffinityInactiveKeepsLegacyProvisioning(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  interface{}
		areas []string
	}{
		{name: "absent"},
		{name: "explicit off wins", mode: "off"},
		{name: "boolean is not on", mode: true},
		{name: "null is not on", mode: nil},
		{name: "area disabled", mode: "on", areas: []string{"device-management"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &State{Instance: "acme", Profile: "default", EnabledAreas: tc.areas}
			if tc.name != "absent" {
				st.ValuesOverlay = deviceAffinityOverlay(map[string]interface{}{
					"Projection": map[string]interface{}{"DEViceAffinity": "on"},
					"projection": map[string]interface{}{"deviceAffinity": tc.mode},
				})
			}
			need, err := instanceConnectionNeed(st)
			if err != nil {
				t.Fatal(err)
			}
			want := legacyInstanceLimit(t, functionalarea.ProfileDefault)
			if len(tc.areas) > 0 {
				want = (servicePoolSize + journalPoolSize + evidencePoolSize) * rolloutSurge
			}
			if total := need.total(); takeServing(&need) == 0 || len(need.Areas) != 0 || total != want {
				t.Errorf("connection need = %+v, want only the instance's %d connections", need, want)
			}
			if jobs := releaseHookJobs(st); len(jobs) != 2 || jobs[0].name != brokerAdminJobName(st.Instance) ||
				jobs[1].name != replacementPreflightHookJob(st.Instance).name {
				t.Errorf("hook Jobs = %v, want only broker admin and the replacement preflight", jobs)
			}
			secrets := areaDatabaseSecretValues(st)
			if secrets["device-state"] != nil || secrets["device-state-owner"] != nil {
				t.Errorf("inactive affinity received Secret values %v", secrets)
			}
		})
	}
}

func TestDeviceAffinityOwnerDatabaseGrants(t *testing.T) {
	for _, tc := range []struct {
		name       string
		area       string
		store      affinityGrantStore
		wantCreate bool
		refused    bool
	}{
		{name: "owner", area: "device-state-owner", wantCreate: true},
		{name: "runtime", area: "device-state"},
		{name: "runtime with CREATE", area: "device-state", store: affinityGrantStore{exists: true, create: true}, refused: true},
		{name: "owner with TEMPORARY", area: "device-state-owner", store: affinityGrantStore{exists: true, temp: true}, refused: true},
		{name: "owner with membership", area: "device-state-owner", store: affinityGrantStore{exists: true, members: []string{"other"}}, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := tc.store
			login := areaLogin{Area: tc.area, Password: "test-password", Limit: migrateJobConnections}
			// Run twice to exercise CREATE ROLE and convergence on an existing role.
			for range 2 {
				err := ensureAreaLogin(t.Context(), &store, "acme", login)
				if tc.refused {
					if !errors.Is(err, errInstanceDatabaseNotOurs) || len(store.exec) != 0 {
						t.Fatalf("unsafe privileges were not refused before changing the role: %v", err)
					}
					return
				}
				if err != nil || !store.connect || store.create != tc.wantCreate || !store.exists {
					t.Fatalf("provisioning %s: %v, CONNECT=%t CREATE=%t", tc.area, err, store.connect, store.create)
				}
			}
		})
	}
}

func TestDeviceAffinityOwnerReadsBackCreate(t *testing.T) {
	store := &affinityGrantStore{ignoreCreate: true}
	login := areaLogin{Area: "device-state-owner", Password: "test-password", Limit: migrateJobConnections}
	err := ensureAreaLogin(t.Context(), store, "acme", login)
	if err == nil || !strings.Contains(err.Error(), "still lacks CREATE") {
		t.Fatalf("owner without effective CREATE returned %v", err)
	}
}

type affinityGrantStore struct {
	exists, connect, create, temp bool
	ignoreCreate                  bool
	members                       []string
	exec                          []string
}

func (s *affinityGrantStore) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	switch {
	case sql == instanceLoginSQL:
		if !s.exists {
			return fakeRow(func(...any) error { return pgx.ErrNoRows })
		}
		return (&fakeLoginStore{limit: migrateJobConnections}).QueryRow(ctx, sql, args...)
	case strings.Contains(sql, "from pg_auth_members"):
		return fakeRow(func(dest ...any) error { *dest[0].(*[]string) = s.members; return nil })
	case strings.Contains(sql, "'TEMPORARY'"):
		return fakeRow(func(dest ...any) error {
			*dest[0].(*bool), *dest[1].(*bool) = s.temp, s.create
			return nil
		})
	case strings.Contains(sql, "'CONNECT'"):
		return fakeRow(func(dest ...any) error { *dest[0].(*bool) = s.connect; return nil })
	case strings.Contains(sql, "'CREATE'"):
		return fakeRow(func(dest ...any) error { *dest[0].(*bool) = s.create; return nil })
	}
	return fakeRow(func(...any) error { return fmt.Errorf("unexpected query: %s", sql) })
}

func (s *affinityGrantStore) Exec(_ context.Context, sql string, _ ...any) (pgconnCommandTag, error) {
	s.exec = append(s.exec, sql)
	switch {
	case strings.HasPrefix(sql, "CREATE ROLE "):
		s.exists = true
	case strings.HasPrefix(sql, "GRANT CONNECT ON DATABASE "):
		s.connect = true
	case strings.HasPrefix(sql, "GRANT CONNECT, CREATE ON DATABASE "):
		s.connect, s.create = true, !s.ignoreCreate
	case strings.HasPrefix(sql, "GRANT "):
		return nil, fmt.Errorf("unexpected grant: %s", sql)
	}
	return nil, nil
}
