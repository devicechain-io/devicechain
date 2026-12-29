// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Bounds on the fields a caller writes beside the spec.
const (
	MaxNameLen        = 128
	MaxDescriptionLen = 1024
	MaxNoteBytes      = 1000
)

// SuspendCodeManual is the suspend code of a suspension a person asked for.
const SuspendCodeManual = "MANUAL"

// DefaultLockTimeout bounds every wait a lifecycle transaction makes for a lock: the erasure
// fence's table lock, the tenant's intent lock and any row lock. A wait that runs out is
// CONFLICT, which is retryable.
const DefaultLockTimeout = 5 * time.Second

// Api is the intent resource: its reads and every lifecycle write.
//
// 🔴 EVERY LIFECYCLE WRITER SERIALISES ON ONE LOCK. Each write is one short transaction that, in
// this order, bounds its lock waits (lock_timeout), reads the tenant's erasure fence, takes the
// tenant's intent lock (lockTenant), reads the database clock, re-reads what it decides over,
// and writes the transition, its event row and its audit row together. Publish decides its
// overlap outside any transaction (Phase A, which calls device-management) and then re-reads,
// under the lock, everything it decided from, refusing CONFLICT if any of it moved. Because
// suspend, resume, retire, a draft edit and another publish all take the same lock, nothing a
// publish decided over can change between its re-read and its commit.
//
// The lock is per TENANT rather than per (tenant, point key): the quota a publish checks spans
// every intent in the tenant, and one lock that every writer takes first cannot deadlock and
// serialises nothing a per-key lock would not also have to.
type Api struct {
	OutcomePreview bool // Build opt-in only. No instance configuration key.
	RDB            *rdb.RdbManager
	// Seam is device-management's observation seam. When it is nil (the pod could not build its
	// device-management client at startup), every publish and rollback that needs an answer is
	// refused DEPENDENCY_UNAVAILABLE.
	Seam Seam
	// PromotionStanding checks current human review standing through user-management.
	PromotionStanding PromotionStanding
	// Execution is device-management's side of an acting intent; nil sends it nothing.
	Execution Executor
	// PromotionInstallation identifies this deployment of the automation area.
	PromotionInstallation func() (string, error)
	// AgentDecider asks the tenant's agent policy under the caller's own token. Nil refuses every
	// proposal and approval.
	AgentDecider actiongate.Decider
	// Rulings are the publish core's answers to the open questions (DefaultRulings).
	Rulings Rulings
	// LockTimeout bounds a transaction's lock waits; zero is DefaultLockTimeout.
	LockTimeout time.Duration
	// CompleteIdleTimeout is the idle_in_transaction_session_timeout of a completion transaction;
	// zero is the package constant CompleteIdleTimeout.
	CompleteIdleTimeout time.Duration
	// Now stands in for the database clock where there is none (SQLite); nil is the process clock.
	// On PostgreSQL every claim time is the database's clock_timestamp() and this is unused.
	Now func() time.Time

	admission Admission
	// policyMu serializes a policy revision with admitted writes through transaction commit.
	// Production uses the zero policy throughout v1.12.
	policyMu sync.RWMutex
	policy   admissionPolicy
	// A nil parser uses this build's stored-spec compatibility envelope.
	parseStored storedSpecParser
	// previews is the previews' own per-tenant slot (Preview), apart from admission so that a
	// read never refuses a publish.
	previews Admission
	// betweenPhases runs after Phase A decided and before Phase B opens its transaction. Tests
	// use it to interleave a competing writer; nil in production.
	betweenPhases func()
	// tick holds the claim machinery's test hooks (api_tick.go); zero in production.
	tick tickHooks
	// countAfter is this pod's discovery position after a blocked configuration count pass.
	countAfter atomic.Pointer[configurationCountRow]
	// permitTurns is, per tenant with open permits, how many confirmation passes this pod made. It says
	// where the next one starts; after a restart that may be anywhere.
	permitTurns sync.Map
}

// NewApi builds the intent resource over a relational manager.
func NewApi(r *rdb.RdbManager, seam Seam) *Api {
	return &Api{RDB: r, Seam: seam, Rulings: DefaultRulings()}
}

func tenantOf(ctx context.Context) (string, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return "", errors.New("an intent operation needs a tenant")
	}
	return tenant, nil
}

// lockKey is the tenant's intent lock, length-prefixed so no tenant token can spell another
// tenant's key.
func lockKey(tenant string) string { return fmt.Sprintf("intent:%d:%s", len(tenant), tenant) }

func isPostgres(db *gorm.DB) bool { return db.Dialector.Name() == "postgres" }

// isLockTimeout reports whether err is a lock wait that ran past lock_timeout (55P03).
func isLockTimeout(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "55P03"
}

// write runs fn as one lifecycle transaction (see Api). On SQLite, which the unit tests use,
// the lock wait bound and the advisory lock do not exist; every write there is serialised by
// the database's single writer, and the database clock is the process clock.
func (api *Api) write(ctx context.Context, tenant string, fn func(tx *gorm.DB, now time.Time) error) error {
	timeout := api.LockTimeout
	if timeout <= 0 {
		timeout = DefaultLockTimeout
	}
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		pg := isPostgres(tx)
		// 🔴 FIRST, BEFORE ANYTHING THAT CAN WAIT. The fence read below takes a lock on the
		// fence table, so the bound has to be in force before it, not only before the intent
		// lock.
		if pg {
			if err := tx.Exec("SELECT set_config('lock_timeout', ?, true)", fmt.Sprintf("%dms", timeout.Milliseconds())).Error; err != nil {
				return err
			}
		}
		if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
			return err
		}
		now := time.Now().UTC()
		if pg {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", lockKey(tenant)).Error; err != nil {
				return err
			}
			// The database clock, after the lock: a timestamp shared by every pod.
			if err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
				return err
			}
		}
		return fn(tx, now)
	})
	if isLockTimeout(err) {
		return refuse(CodeConflict, "another change to this tenant's intents held the lock for more than %s; retry", timeout)
	}
	return err
}

// findIntent loads the tenant's intent by token, or NOT_FOUND. Another tenant's intent is
// indistinguishable from none: the tenant scope confines the read.
func findIntent(db *gorm.DB, tenant, token string) (*Intent, error) {
	var rows []Intent
	if err := db.Where("tenant_id = ? AND token = ?", tenant, token).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, rdb.NewNotFound(fmt.Sprintf("no intent %q exists", token))
	}
	return &rows[0], nil
}

// IntentByToken returns the tenant's intent, or NOT_FOUND.
func (api *Api) IntentByToken(ctx context.Context, token string) (*Intent, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	return findIntent(api.RDB.DB(ctx), tenant, token)
}

// IntentSearchResults is one page of intents.
type IntentSearchResults struct {
	Results    []Intent
	Pagination rdb.SearchResultsPagination
}

// Intents lists the tenant's intents, newest first, optionally in one lifecycle.
func (api *Api) Intents(ctx context.Context, lifecycle *string, pag rdb.Pagination) (*IntentSearchResults, error) {
	if lifecycle != nil && !validLifecycle(*lifecycle) {
		return nil, refuse(CodeInvalidSpec, "unknown lifecycle %q", *lifecycle)
	}
	results := make([]Intent, 0)
	db, p := api.RDB.ListOf(ctx, &Intent{}, func(q *gorm.DB) *gorm.DB {
		if lifecycle != nil {
			q = q.Where("lifecycle = ?", *lifecycle)
		}
		return q
	}, pag)
	if err := db.Find(&results).Error; err != nil {
		return nil, err
	}
	return &IntentSearchResults{Results: results, Pagination: p}, nil
}

// IntentVersionSearchResults is one page of an intent's versions.
type IntentVersionSearchResults struct {
	Results    []IntentVersion
	Pagination rdb.SearchResultsPagination
}

// IntentVersions lists one intent's published versions, newest first.
func (api *Api) IntentVersions(ctx context.Context, token string, pag rdb.Pagination) (*IntentVersionSearchResults, error) {
	in, err := api.IntentByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if pag.PageNumber < 1 {
		pag.PageNumber = 1
	}
	db := api.RDB.DB(ctx).Model(&IntentVersion{}).Where("intent_id = ?", int64(in.ID))
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, err
	}
	size := pag.EffectivePageSize()
	results := make([]IntentVersion, 0)
	if err := api.RDB.DB(ctx).Where("intent_id = ?", int64(in.ID)).Order("version DESC").
		Scopes(rdb.Paginate(pag)).Find(&results).Error; err != nil {
		return nil, err
	}
	start := int64(pag.PageNumber-1)*int64(size) + 1
	end := start + int64(len(results)) - 1
	return &IntentVersionSearchResults{Results: results, Pagination: rdb.SearchResultsPagination{
		PageStart: clamp32(start), PageEnd: clamp32(end), TotalRecords: clamp32(total)}}, nil
}

func clamp32(n int64) int32 {
	switch {
	case n < 0:
		return 0
	case n > 1<<31-1:
		return 1<<31 - 1
	}
	return int32(n)
}

func validLifecycle(l string) bool {
	switch intent.Lifecycle(l) {
	case intent.LifecycleDraft, intent.LifecycleShadow, intent.LifecycleActive, intent.LifecycleSuspended, intent.LifecycleRetired:
		return true
	}
	return false
}

// draftOf parses a submitted spec and returns its canonical form and digest.
func draftOf(spec string, policy admissionPolicy) (string, string, error) {
	s, err := policy.parse([]byte(spec))
	if err != nil {
		return "", "", refuse(CodeInvalidSpec, "%v", err)
	}
	canonical, err := intent.Canonical(s)
	if err != nil {
		return "", "", refuse(CodeInvalidSpec, "%v", err)
	}
	digest, err := intent.SpecDigest(s)
	if err != nil {
		return "", "", refuse(CodeInvalidSpec, "%v", err)
	}
	return string(canonical), digest, nil
}

func nullString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}

func actorString(actor string) sql.NullString { return sql.NullString{String: actor, Valid: true} }

func checkActor(actor string) error {
	if strings.TrimSpace(actor) == "" || len(actor) > 320 {
		return errors.New("an intent mutation needs the caller's sign-in name")
	}
	return nil
}

// CreateRequest is a new intent.
type CreateRequest struct {
	Token       string
	Name        string
	Description *string
	Spec        string
}

// Create records a new DRAFT intent owned by actor. A token any intent of the tenant holds,
// retired ones included, is CONFLICT: no mutation deletes an intent.
func (api *Api) Create(ctx context.Context, req CreateRequest, actor string) (*Intent, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkActor(actor); err != nil {
		return nil, err
	}
	policy := api.admissionSnapshot()
	d, err := newDraft(req, policy)
	if err != nil {
		return nil, err
	}
	var created *Intent
	err = api.writeAdmitted(ctx, tenant, policy, func(tx *gorm.DB, now time.Time) error {
		created, err = d.insert(tx, tenant, actor, []string{actor}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// freshDraft is a checked CreateRequest with its canonical spec.
type freshDraft struct {
	CreateRequest
	canonical, digest string
}

func newDraft(req CreateRequest, policy admissionPolicy) (*freshDraft, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > MaxNameLen {
		return nil, refuse(CodeInvalidSpec, "name must be 1 to %d characters", MaxNameLen)
	}
	if req.Description != nil && utf8.RuneCountInString(*req.Description) > MaxDescriptionLen {
		return nil, refuse(CodeInvalidSpec, "description must be at most %d characters", MaxDescriptionLen)
	}
	canonical, digest, err := draftOf(req.Spec, policy)
	if err != nil {
		return nil, err
	}
	return &freshDraft{CreateRequest: req, canonical: canonical, digest: digest}, nil
}

// insert writes d as a new DRAFT intent inside a lifecycle transaction. authors are who wrote it.
func (d *freshDraft) insert(tx *gorm.DB, tenant, actor string, authors []string, now time.Time) (*Intent, error) {
	out, err := Transition(NoLifecycle, OpCreate)
	if err != nil {
		return nil, err
	}
	var live []QuotaEntry
	if err := tx.Model(&Intent{}).Select("id AS intent_id, token, lifecycle").
		Where("tenant_id = ? AND lifecycle <> ?", tenant, string(intent.LifecycleRetired)).
		Find(&live).Error; err != nil {
		return nil, err
	}
	if err := CheckCreate(live); err != nil {
		return nil, err
	}
	created := Intent{
		CreatedAt: now, UpdatedAt: now, TenantId: tenant, Token: d.Token, Name: d.Name,
		Description: nullString(d.Description), Owner: actor, Lifecycle: string(out.To),
		DraftSpec:   sql.NullString{String: d.canonical, Valid: true},
		DraftDigest: sql.NullString{String: d.digest, Valid: true},
		CreatedBy:   actorString(actor), StateChangedBy: actorString(actor),
		StateChangedAt: sql.NullTime{Time: now, Valid: true},
	}
	if err := tx.Create(&created).Error; err != nil {
		if conflict.Is(err) {
			return nil, refuse(CodeConflict, "an intent with token %q already exists in this tenant", d.Token)
		}
		return nil, err
	}
	if err := created.saveDraftAuthors(tx, authors); err != nil {
		return nil, err
	}
	return &created, recordEvent(tx, &created, out.Event, actor, now, sql.NullInt32{}, nil)
}

// recordEvent appends one journal entry for a transition of in (after it was applied).
func recordEvent(tx *gorm.DB, in *Intent, kind, actor string, now time.Time, version sql.NullInt32, note *string) error {
	if kind == "" {
		return nil
	}
	ev := IntentEvent{
		TenantId: in.TenantId, IntentId: int64(in.ID), At: now, Kind: kind, Actor: actorString(actor),
		Version: version, Epoch: sql.NullInt64{Int64: in.Epoch, Valid: true}, Note: nullString(note),
	}
	return tx.Create(&ev).Error
}

// casUpdate applies set to in, only while the row still has the epoch, lifecycle and draft
// digest in read. Under the tenant lock nothing can have moved them, so a miss means the lock
// protocol was broken and the write must not land; it is refused CONFLICT.
func casUpdate(tx *gorm.DB, in *Intent, set map[string]any) error {
	// The model carries the row's identity, so the audit journal records which intent changed.
	row := Intent{ID: in.ID, Token: in.Token, TenantId: in.TenantId}
	res := tx.Model(&row).
		Where("tenant_id = ? AND id = ? AND epoch = ? AND lifecycle = ? AND draft_digest IS NOT DISTINCT FROM ?",
			in.TenantId, in.ID, in.Epoch, in.Lifecycle, in.DraftDigest).
		Updates(set)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return refuse(CodeConflict, "intent %s changed under this request; re-read it and retry", in.Token)
	}
	return nil
}

// Missing attribution from an old writer is unknown. Read failures propagate.
func (in *Intent) authors(tx *gorm.DB, version int32) ([]string, error) {
	var row intentAuthorship
	err := tx.Where("tenant_id = ? AND intent_id = ? AND version = ?", in.TenantId, in.ID, version).Limit(1).Find(&row).Error
	if err != nil {
		return nil, err
	}
	if version != 0 {
		return decodeAuthors(row.Authors), nil
	}
	digest, doc, found := strings.Cut(row.DraftAuthors.String, "\n")
	if !row.DraftAuthors.Valid || !in.DraftDigest.Valid || !found || digest != in.DraftDigest.String {
		return nil, nil
	}
	return decodeAuthors(sql.NullString{String: doc, Valid: true}), nil
}

func (in *Intent) saveDraftAuthors(tx *gorm.DB, authors []string) error {
	row := intentAuthorship{TenantId: in.TenantId, IntentId: int64(in.ID), DraftAuthors: bindDraftAuthors(in.DraftDigest.String, authors)}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "intent_id"}, {Name: "version"}},
		DoUpdates: clause.AssignmentColumns([]string{"draft_authors"}),
	}).Create(&row).Error
}

func bindDraftAuthors(digest string, authors []string) sql.NullString {
	if authors == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: digest + "\n" + encodeAuthors(authors).String, Valid: true}
}

func encodeAuthors(authors []string) sql.NullString {
	if authors == nil {
		return sql.NullString{}
	}
	doc, _ := json.Marshal(authors) // A slice of strings always marshals.
	return sql.NullString{String: string(doc), Valid: true}
}

func decodeAuthors(doc sql.NullString) []string {
	var authors []string
	if !doc.Valid || json.Unmarshal([]byte(doc.String), &authors) != nil {
		return nil
	}
	return authors
}

// ReplaceDraft replaces the intent's draft with spec, while its draft digest is still
// expectedDraftDigest. The lifecycle and the epoch do not move, and no event is recorded; the
// audit journal records the edit.
func (api *Api) ReplaceDraft(ctx context.Context, token, spec, expectedDraftDigest, actor string) (*Intent, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkActor(actor); err != nil {
		return nil, err
	}
	policy := api.admissionSnapshot()
	canonical, digest, err := draftOf(spec, policy)
	if err != nil {
		return nil, err
	}
	var in *Intent
	err = api.writeAdmitted(ctx, tenant, policy, func(tx *gorm.DB, now time.Time) error {
		var err error
		if in, err = findIntent(tx, tenant, token); err != nil {
			return err
		}
		if _, err := Transition(intent.Lifecycle(in.Lifecycle), OpUpdateDraft); err != nil {
			return err
		}
		if !in.DraftDigest.Valid || in.DraftDigest.String != expectedDraftDigest {
			return refuse(CodeConflict, "the draft of intent %s changed since it was read; re-read it and edit again", token)
		}
		if digest == in.DraftDigest.String {
			return nil
		}
		authors, err := in.authors(tx, 0)
		if err != nil {
			return err
		}
		if authors != nil && !slices.Contains(authors, actor) {
			authors = append(authors, actor)
		}
		// A draft equal to the latest published version holds no unpublished work, whoever
		// wrote it or however its author set was lost (an older pod's publish, a rollback,
		// an edit that returned to the published digest). The window restarts as known with
		// this editor alone. Anything else stays as it was, unknown included.
		if published, err := publishedDigestOf(tx, in); err != nil {
			return err
		} else if published != "" && published == in.DraftDigest.String {
			authors = []string{actor}
		}
		if err := casUpdate(tx, in, map[string]any{
			"draft_spec": canonical, "draft_digest": digest, "updated_at": now,
		}); err != nil {
			return err
		}
		in.DraftSpec = sql.NullString{String: canonical, Valid: true}
		in.DraftDigest = sql.NullString{String: digest, Valid: true}
		in.UpdatedAt = now
		return in.saveDraftAuthors(tx, authors)
	})
	if err != nil {
		return nil, err
	}
	return in, nil
}

// Suspend stops a SHADOW intent being observed, recording note (untrusted, at most
// MaxNoteBytes) on its event.
func (api *Api) Suspend(ctx context.Context, token string, note *string, actor string) (*Intent, error) {
	if note != nil && (len(*note) > MaxNoteBytes || !utf8.ValidString(*note)) {
		return nil, refuse(CodeInvalidSpec, "a note must be valid text of at most %d bytes", MaxNoteBytes)
	}
	return api.move(ctx, token, OpSuspend, actor, note, func(map[string]any, time.Time) map[string]any {
		return map[string]any{"suspend_code": SuspendCodeManual}
	})
}

// Resume returns a SUSPENDED intent to SHADOW. Its shadow_since restarts (ruling R4), which is
// the conservative reading for any dwell measured from it.
func (api *Api) Resume(ctx context.Context, token, actor string) (*Intent, error) {
	return api.move(ctx, token, OpResume, actor, nil, func(_ map[string]any, now time.Time) map[string]any {
		return map[string]any{"suspend_code": "", "shadow_since": now}
	})
}

// Retire ends an intent for good. Its token is never reusable.
func (api *Api) Retire(ctx context.Context, token, actor string) (*Intent, error) {
	return api.move(ctx, token, OpRetire, actor, nil, nil)
}

// move applies a transition that writes no version: suspend, resume, retire.
func (api *Api) move(ctx context.Context, token string, op Op, actor string, note *string,
	extra func(map[string]any, time.Time) map[string]any) (*Intent, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkActor(actor); err != nil {
		return nil, err
	}
	var in *Intent
	err = api.write(ctx, tenant, func(tx *gorm.DB, now time.Time) error {
		var err error
		if in, err = findIntent(tx, tenant, token); err != nil {
			return err
		}
		out, err := Transition(intent.Lifecycle(in.Lifecycle), op)
		if err != nil {
			return err
		}
		if op == OpResume {
			if !in.PublishedVersion.Valid {
				return refuse(CodeStoredSpecInvalid, "intent %s has no published version to resume", in.Token)
			}
			v, err := versionOf(tx, tenant, int64(in.ID), in.PublishedVersion.Int32)
			if err != nil {
				return err
			}
			if _, err := api.parseStored.read([]byte(v.Spec)); err != nil {
				return refuse(CodeStoredSpecInvalid, "intent %s's published spec is not valid in this build: %v", in.Token, err)
			}
		}
		set := map[string]any{
			"lifecycle": string(out.To), "state_changed_by": actor, "state_changed_at": now, "updated_at": now,
		}
		if out.BumpEpoch {
			set["epoch"] = in.Epoch + 1
		}
		if extra != nil {
			for k, v := range extra(set, now) {
				set[k] = v
			}
		}
		if err := casUpdate(tx, in, set); err != nil {
			return err
		}
		if err := tx.Where("tenant_id = ? AND id = ?", tenant, in.ID).Take(in).Error; err != nil {
			return err
		}
		return recordEvent(tx, in, out.Event, actor, now, in.PublishedVersion, note)
	})
	if err != nil {
		return nil, err
	}
	if op != OpResume {
		api.stopActing(ctx, tenant, token)
	}
	return in, nil
}
