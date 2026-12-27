// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAcceptanceLocksInventoryIncarnation(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	require.NoError(t, err)
	query := NewPostgresStore(db).adoptionQuery(t.Context(), "project-a", "id").Find(&[]inventoryRow{})
	require.NoError(t, query.Error)
	require.Equal(t, []any{"project-a", "id"}, query.Statement.Vars)
	require.Contains(t, query.Statement.SQL.String(), `FOR UPDATE OF "provider_instances"`)
}

func TestAdoptionScopeBindsTheProjectKeyForTheTransaction(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	require.NoError(t, err)
	var stmt *gorm.Statement
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("capture-scope", func(tx *gorm.DB) {
		stmt = tx.Statement
	}))
	store := NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": "key-a", "project-b": "key-b"})
	for project, key := range map[string]string{"project-a": "key-a", "project-b": "key-b", "unconfigured": ""} {
		stmt = nil
		// The logging guard before it needs a live server:
		// TestFleetPGAdoptionKeyBindRefusesLoggedParameters.
		require.NoError(t, store.setAdoptionKey(db, project))
		require.NotNil(t, stmt)
		require.Equal(t, "SELECT pg_catalog.set_config('devicechain.adoption_key', $1, true)", stmt.SQL.String())
		require.Equal(t, []any{key}, stmt.Vars)
	}
}

func TestAdoptionBindDiscardsDatabaseDiagnostics(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1"), &gorm.Config{DryRun: true, DisableAutomaticPing: true, Logger: logger.Discard})
	require.NoError(t, err)
	const canary = "synthetic-bind-diagnostic"
	require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
		tx.AddError(&pgconn.PgError{Code: "42501", Message: canary, Detail: canary, Hint: canary, Where: canary, InternalQuery: canary})
	}))
	err = NewPostgresStore(db).setAdoptionKey(db, "project")
	var diagnostic *pgconn.PgError
	if err == nil || strings.Contains(fmt.Sprintf("%+v", err), canary) || errors.As(err, &diagnostic) || errors.Unwrap(err) != nil {
		t.Fatal("expected a bind failure without database diagnostics")
	}
}

func TestManagementRequiresUnspentApproval(t *testing.T) {
	now := time.Now()
	require.False(t, managementApproval{}.available(), "no instance decision")
	require.False(t, managementApproval{ID: "approved", ConsumedAt: &now}.available(), "already authorized")
	require.True(t, managementApproval{ID: "fresh"}.available())
}

func TestManagementBindsLiveInstanceApproval(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	require.NoError(t, err)
	store := deliveryStore{NewPostgresStore(db)}
	for _, lock := range []bool{false, true} {
		query := store.managedQuery(t.Context(), "project-a", "id", lock).Find(&[]inventoryRow{})
		require.NoError(t, query.Error)
		sql := query.Statement.SQL.String()
		require.Contains(t, sql, "p.plan_digest = a.plan_digest")
		require.Contains(t, sql, "p.instance_uid = a.instance_uid")
		require.Contains(t, sql, "p.enrollment_uid = a.enrollment_uid")
		require.Contains(t, sql, "p.revoked_at IS NULL")
		require.Contains(t, sql, "m.approval_id = p.id")
		require.Contains(t, sql, "p.consumed_at IS NOT NULL")
		require.Equal(t, lock, strings.HasSuffix(sql, "FOR SHARE"))
	}
}

func TestAcceptanceRequiresIssuedReview(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	record := observedInstance(now)
	actor, _ := previewActor(t.Context(), "test")
	areas := BuildCatalog(record.Spec.ImageVersion)
	plan, err := buildPlan(record, actor, now.Add(planLifetime), areas)
	require.NoError(t, err)
	issued := issuedPlan{Digest: plan.Digest, ProjectID: record.Project, ClusterID: record.Binding.ClusterID,
		InstanceID: record.ID, ActorIncarnation: actor.Incarnation, ExpiresAt: plan.ExpiresAt}
	check := func(p issuedPlan, r InventoryRecord, a Actor, at time.Time) error {
		return p.check(record.Project, a, r, at, areas, time.Hour)
	}
	require.NoError(t, check(issued, record, actor, plan.ExpiresAt.Add(-time.Microsecond)))
	require.ErrorIs(t, check(issued, record, actor, plan.ExpiresAt), ErrStaleBinding)
	consumed := issued
	consumed.ConsumedAt = &now
	require.ErrorIs(t, check(consumed, record, actor, now), ErrStaleBinding)
	foreign := issued
	foreign.ProjectID = "project-b"
	require.ErrorIs(t, check(foreign, record, actor, now), ErrNotFound)
	recreated := actor
	recreated.Incarnation = "new"
	require.ErrorIs(t, check(issued, record, recreated, now), ErrNotFound)
	other := actor
	other.Subject = "other"
	require.ErrorIs(t, check(issued, record, other, now), ErrStaleBinding)
	for name, edit := range map[string]func(*InventoryRecord){
		"duplicate":             func(r *InventoryRecord) { r.Adopted = true },
		"instance UID":          func(r *InventoryRecord) { r.Binding.InstanceUID = "replacement" },
		"inventory incarnation": func(r *InventoryRecord) { r.ID = "another-row" },
		"enrollment":            func(r *InventoryRecord) { r.CurrentEnrollmentUID = "replacement" },
		"generation":            func(r *InventoryRecord) { r.Generation++ },
		"deleting":              func(r *InventoryRecord) { r.Deleting = true },
		"disconnected":          func(r *InventoryRecord) { r.Connected = false },
		"stale":                 func(r *InventoryRecord) { r.ObservedAt = now.Add(-2 * time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			target := record
			edit(&target)
			require.ErrorIs(t, check(issued, target, actor, now), ErrStaleBinding)
		})
	}
}

type acceptanceStore struct {
	oneInstanceStore
	issued, accepted string
	allowAccept      bool
	refuse           error
	refusePlan       error
}

func (s *acceptanceStore) Authorized(_ context.Context, _ string, _ Actor, permission string) (bool, error) {
	return permission == PermissionPlan || permission == PermissionRead || permission == PermissionAccept && s.allowAccept, nil
}

func (s *acceptanceStore) RecordPlan(ctx context.Context, record InventoryRecord, actor Actor, areas ResolveAreas) (adoptionPlan, error) {
	if s.refusePlan != nil {
		return adoptionPlan{}, s.refusePlan
	}
	plan, err := s.oneInstanceStore.RecordPlan(ctx, record, actor, areas)
	s.issued = plan.Digest
	return plan, err
}

func (s *acceptanceStore) AcceptPlan(_ context.Context, project string, actor Actor, digest string, _ ResolveAreas, _ time.Duration) error {
	if s.refuse != nil {
		return s.refuse
	}
	if project != s.record.Project || actor.Incarnation != "inc1.test" || digest != s.issued {
		return ErrNotFound
	}
	s.accepted = digest
	return nil
}

func TestAdoptionRequiresExplicitProjectGrant(t *testing.T) {
	s := &acceptanceStore{oneInstanceStore: oneInstanceStore{observedInstance(time.Now())}}
	h, err := NewHandler(s, previewActor, BuildCatalog(s.record.Spec.ImageVersion), time.Minute)
	require.NoError(t, err)
	raw := previewRequest(t, h, http.MethodPost, "/instance-plans", planRequest{Action: "adopt", Binding: s.record.Binding}, http.StatusOK)
	var plan adoptionPlan
	require.NoError(t, json.Unmarshal(raw, &plan))
	require.NotEmpty(t, plan.Digest)
	require.Equal(t, plan.Digest, s.issued)
	// The grant can be revoked after the request was admitted; the store then issues nothing.
	s.refusePlan = ErrNotFound
	require.Equal(t, `{"code":"NotFound"}`+"\n", string(previewRequest(t, h, http.MethodPost, "/instance-plans",
		planRequest{Action: "adopt", Binding: s.record.Binding}, http.StatusNotFound)))
	accept := func(request map[string]string, status int, body string) {
		t.Helper()
		require.Equal(t, body, string(previewRequest(t, h, http.MethodPost, "/instance-adoptions", request, status)))
	}
	const missing, invalid = `{"code":"NotFound"}` + "\n", `{"code":"InvalidPlanDigest"}` + "\n"
	req := map[string]string{"digest": plan.Digest}
	accept(req, http.StatusNotFound, missing)
	s.allowAccept = true
	accept(map[string]string{"digest": strings.Repeat("0", 64)}, http.StatusNotFound, missing)
	accept(map[string]string{"digest": plan.Digest, "project": "other"}, http.StatusBadRequest, invalid)
	accept(map[string]string{"digest": "bogus"}, http.StatusBadRequest, invalid)
	accept(map[string]string{"digest": strings.ToUpper(plan.Digest)}, http.StatusBadRequest, invalid)
	require.Empty(t, s.accepted)
	// A refusal carries its code alone, whatever the store's error says.
	s.refuse = fmt.Errorf("%w: project-b holds uid-2", ErrStaleBinding)
	accept(req, http.StatusConflict, `{"code":"StaleBinding"}`+"\n")
	s.refuse = fmt.Errorf("%w: project-b holds uid-2", ErrNotFound)
	accept(req, http.StatusNotFound, missing)
	s.refuse = errors.New("dial project-b.internal: refused")
	accept(req, http.StatusServiceUnavailable, `{"code":"InventoryUnavailable"}`+"\n")
	s.refuse = nil
	require.Empty(t, s.accepted)
	accept(req, http.StatusNoContent, "")
	require.Equal(t, plan.Digest, s.accepted)
}
