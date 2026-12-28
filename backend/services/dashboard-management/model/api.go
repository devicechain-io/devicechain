// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// maxDefinitionBytes caps a stored dashboard definition. A definition is a layout
// document (schemaVersion + canvas + widget list), not a blob — image/background
// widgets carry URLs, not embedded data — so 1 MiB is already generous. The cap
// keeps a single tenant from exhausting shared storage with an oversized document.
const maxDefinitionBytes = 1 << 20

// maxDashboardVersions bounds immutable history per dashboard. Capacity is a row
// count, independent of the monotonic version numbers (history may be sparse).
const maxDashboardVersions = 1000

// maxDashboardsPerTenant bounds the live dashboards stored for one tenant.
const maxDashboardsPerTenant = 10000

// ErrDashboardLimit refuses only creation; existing dashboards remain usable.
var ErrDashboardLimit = &dashboardLimitError{}

type dashboardLimitError struct{}

func (*dashboardLimitError) Error() string {
	return fmt.Sprintf("tenant has reached the limit of %d dashboards; delete an unused dashboard to create another; existing dashboards remain fully usable", maxDashboardsPerTenant)
}

func (*dashboardLimitError) Extensions() map[string]any {
	return map[string]any{"code": "DASHBOARD_LIMIT"}
}

// ErrVersionLimit is returned only when publishing would exceed the history cap.
// Existing history and the draft remain available at and above the cap.
var ErrVersionLimit = &versionLimitError{}

type versionLimitError struct{}

func (*versionLimitError) Error() string {
	return fmt.Sprintf("dashboard has reached the limit of %d published versions; publish a new dashboard to continue; existing history and draft remain available", maxDashboardVersions)
}

func (*versionLimitError) Extensions() map[string]any {
	return map[string]any{"code": "DASHBOARD_VERSION_LIMIT"}
}

// ErrInvalidDefinition is returned when a create/update carries a Definition that
// is not a well-formed JSON object or has an invalid device selector.
var ErrInvalidDefinition = errors.New("dashboard definition must be a JSON object")

// selectorError is an invalid device selector. It matches ErrInvalidDefinition with
// errors.Is, but carries its own text: the document IS a JSON object, so the
// sentinel's wording would contradict the actual problem.
type selectorError struct{ widget, detail string }

func (e *selectorError) Error() string {
	return fmt.Sprintf("invalid dashboard definition: widget %q datasource: %s", e.widget, e.detail)
}

func (e *selectorError) Is(target error) bool { return target == ErrInvalidDefinition }

// ErrDefinitionTooLarge is returned when a Definition exceeds maxDefinitionBytes.
var ErrDefinitionTooLarge = errors.New("dashboard definition exceeds the maximum size")

// ErrConflict is returned by UpdateDashboard when the caller passes the version it
// edited (expectedUpdatedAt) and the row has moved on since — a concurrent edit
// (a second tab / another writer). The caller should reload and re-apply.
//
// 🔴 DESPITE THE NAME, IT MUST NEVER BECOME A conflict.Error. That type's code, CONFLICT,
// means "a value that must be unique is already in use", and a client (dcctl among them)
// may treat it as "already exists, carry on" — which, for a lost update, would report a
// save that never happened as done.
var ErrConflict = rdb.NewStaleWriteError("dashboard")

// TenantDeletedError is the refusal for a write on behalf of a tenant that has been
// through the delete door. It answers with the TENANT_DELETED extensions code.
type TenantDeletedError struct{ Tenant string }

func (e *TenantDeletedError) Error() string {
	return "this tenant has been deleted; dashboards can no longer be written"
}

// Extensions types the refusal for the GraphQL layer.
func (*TenantDeletedError) Extensions() map[string]any {
	return map[string]any{"code": "TENANT_DELETED"}
}

type Api struct {
	RDB *rdb.RdbManager
	// dashboardLimit is a test seam; zero uses the fixed production cap.
	dashboardLimit int64
	// TenantDeleted reports whether a tenant has been through the delete door. When set,
	// every write that creates or changes a dashboard (create, update, publish, rollback)
	// is refused for such a tenant, so a still-valid access token cannot re-land rows
	// behind the purge sweep. Delete is deliberately NOT gated: removing a deleted
	// tenant's rows is what erasure needs. Nil disables the gate, which is how main.go
	// leaves it when user-management is not configured, and how unit tests run.
	TenantDeleted func(tenant string) bool
	// ShareTargets confirms the customers and groups a dashboard is shared with. Nil refuses
	// every share that names one (ErrSharesUnverifiable); it changes nothing else.
	ShareTargets ShareChecker
	// ShareLinks enables public dashboard share links for the tenants it names. Nil
	// leaves them off for every tenant, which is the default.
	ShareLinks *ShareLinkPolicy
	// NoteDevices names the device a note is about. Nil refuses notes about a device
	// (ErrNoteDevicesUnverifiable); notes about the whole dashboard need no lookup.
	NoteDevices DeviceIdentifier
	// noteLimit is a test seam; zero uses the fixed production cap.
	noteLimit int64
}

// refuseDeletedTenant is the lifecycle gate every dashboard write passes through.
func (api *Api) refuseDeletedTenant(ctx context.Context) error {
	if api.TenantDeleted == nil {
		return nil
	}
	if tenant, ok := core.TenantFromContext(ctx); ok && api.TenantDeleted(tenant) {
		return &TenantDeletedError{Tenant: tenant}
	}
	return nil
}

// NewApi creates a new API instance around the given rdb manager.
func NewApi(rdb *rdb.RdbManager) *Api {
	return &Api{RDB: rdb}
}

// definitionJSON validates that raw is a well-formed, size-bounded JSON object
// and returns it as a datatypes.JSON column value. Unlike the registry Metadata
// helper (which drops invalid input silently) a bad definition is rejected — a
// dashboard with a corrupt document is a client bug, not a value to swallow. The
// object requirement rejects well-formed-but-nonsense scalars ("42", true, an
// array) that would only fail later at render time. Explicit device selectors must
// have a string deviceToken and an array of string measurements. Other contents
// remain opaque; the @devicechain/dashboards types own the document shape.
func definitionJSON(raw string) (datatypes.JSON, error) {
	b := []byte(raw)
	// Length-check before parsing so an oversized payload can't cost a full scan.
	if len(b) > maxDefinitionBytes {
		return nil, ErrDefinitionTooLarge
	}
	if !json.Valid(b) {
		return nil, ErrInvalidDefinition
	}
	if trimmed := bytes.TrimSpace(b); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, ErrInvalidDefinition
	}
	// Exact-key lookup: a struct decode would also match "Widgets", which the runtime does not.
	var definition map[string]json.RawMessage
	if err := json.Unmarshal(b, &definition); err != nil {
		return datatypes.JSON(b), nil
	}
	// A non-array widgets field is outside this narrow selector check.
	var widgets []json.RawMessage
	_ = json.Unmarshal(definition["widgets"], &widgets)
	for _, rawWidget := range widgets {
		var widget map[string]json.RawMessage
		if err := json.Unmarshal(rawWidget, &widget); err != nil || widget == nil {
			continue
		}
		var datasource map[string]json.RawMessage
		if err := json.Unmarshal(widget["datasource"], &datasource); err != nil || datasource == nil {
			continue
		}
		var kind string
		if err := json.Unmarshal(datasource["kind"], &kind); err != nil || kind != "device" {
			continue
		}
		var id string
		_ = json.Unmarshal(widget["id"], &id)
		var deviceToken *string
		if err := json.Unmarshal(datasource["deviceToken"], &deviceToken); err != nil || deviceToken == nil {
			return nil, &selectorError{widget: id, detail: "deviceToken must be a string"}
		}
		var measurements []json.RawMessage
		if err := json.Unmarshal(datasource["measurements"], &measurements); err != nil || measurements == nil {
			return nil, &selectorError{widget: id, detail: "measurements must be an array of strings"}
		}
		for _, rawMeasurement := range measurements {
			var measurement *string
			if err := json.Unmarshal(rawMeasurement, &measurement); err != nil || measurement == nil {
				return nil, &selectorError{widget: id, detail: "measurements must be an array of strings"}
			}
		}
	}
	return datatypes.JSON(b), nil
}

// CreateDashboard inserts a new dashboard definition.
func (api *Api) CreateDashboard(ctx context.Context, request *DashboardCreateRequest) (*Dashboard, error) {
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	def, err := definitionJSON(request.Definition)
	if err != nil {
		return nil, err
	}

	created := &Dashboard{
		TokenReference: rdb.TokenReference{Token: request.Token},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		Definition: def,
	}
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockTenantForDashboardCreate(ctx, tx); err != nil {
			return err
		}
		// Keep the tenant lock through count and insert so only one creator can
		// consume the final slot. Tenant scoping and soft-delete filters apply.
		var count int64
		if err := tx.Model(&Dashboard{}).Count(&count).Error; err != nil {
			return err
		}
		if count >= api.dashboardCreateLimit() {
			// A duplicate token keeps its normal conflict outcome at capacity: let the
			// insert hit the unique constraint instead of masking it with the limit.
			var same int64
			if err := tx.Model(&Dashboard{}).Where("token = ?", request.Token).Count(&same).Error; err != nil {
				return err
			}
			if same == 0 {
				return ErrDashboardLimit
			}
		}
		return tx.Create(created).Error
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (api *Api) dashboardCreateLimit() int64 {
	if api.dashboardLimit != 0 {
		return api.dashboardLimit
	}
	return maxDashboardsPerTenant
}

// lockTenantForDashboardCreate serializes admission per tenant until commit.
// It is a no-op on SQLite (and other non-Postgres dialects); SQLite unit tests
// do not exercise the concurrency guarantee. That requires PostgreSQL.
func lockTenantForDashboardCreate(ctx context.Context, tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return fmt.Errorf("cannot lock for dashboard creation: %w", core.ErrNoTenant)
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", rdb.AdvisoryLockKey("dashboard-create:"+tenant)).Error
}

// UpdateDashboard applies a PARTIAL update to the dashboard (the mutable draft) with the
// given token. What the three states mean, why the input carries no token, and why
// definition refuses an explicit null are all stated once on DashboardUpdateRequest in
// model.go; this function is where those decisions are carried out. What is said here is
// only what is about the ORDER of operations, which is a property of this code and of
// nowhere else.
//
// When expectedUpdatedAt is non-nil it is an optimistic-concurrency precondition: the
// save is rejected with ErrConflict if the row's current UpdatedAt no longer matches,
// i.e. another writer changed it since the caller loaded it.
func (api *Api) UpdateDashboard(ctx context.Context, token string, request *DashboardUpdateRequest, expectedUpdatedAt *string, clearSettings ...DashboardSetting) (*Dashboard, error) {
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	matches, err := api.DashboardsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	current := matches[0]

	// 🔴 EVERY FOLD AND EVERY VALIDATION HAPPENS BEFORE THE FIRST WRITE, and both halves
	// of that ordering are contract rather than tidiness.
	//
	// Before the write: a request carrying a rename AND a malformed definition is refused
	// WHOLE. Applying the name and then failing on the document would leave a caller who
	// retries having already half-applied their first attempt, with nothing anywhere to
	// say so. Pinned by TestUpdateDashboard_ARefusedDefinitionLeavesTheRenameUnwritten.
	//
	// Before the PRECONDITION: a malformed request is malformed whoever else is writing,
	// so reporting it as ErrConflict would send the caller off to reload and retry a
	// request that can never succeed. Pinned by
	// TestUpdateDashboard_AMalformedRequestIsRefusedAsMalformedNotAsAConflict — without
	// which moving the compare above these folds passes the whole suite.
	//
	// The map holds exactly the columns the request NAMED, which is what makes this a
	// partial update at the SQL level and not merely at the caller's: a column nobody
	// mentioned is not in the statement at all, so it cannot be written from a stale read.
	assignments := map[string]any{}
	if request.Name.Set {
		assignments["name"] = request.Name.ApplyToNullString(current.Name)
	}
	if request.Description.Set {
		assignments["description"] = request.Description.ApplyToNullString(current.Description)
	}
	// definition takes ApplyToRequired, which REFUSES an explicit null — see
	// DashboardUpdateRequest in model.go for why a dashboard may not be left without one.
	//
	// Validation is gated on Set for the same reason the fold is: definitionJSON is a
	// check on what the CALLER SENT. Re-running it over the stored document on every
	// update would make a dashboard that predates a tightening of that check unsavable —
	// its owner could no longer even rename it.
	rawDefinition, err := request.Definition.ApplyToRequired("definition", string(current.Definition))
	if err != nil {
		return nil, err
	}
	var replacement datatypes.JSON
	if request.Definition.Set {
		replacement, err = definitionJSON(rawDefinition)
		if err != nil {
			return nil, err
		}
		assignments["definition"] = replacement
	}

	// 🔴 AN UPDATE THAT NAMES NOTHING WRITES NOTHING — INCLUDING updated_at.
	//
	// It is not a degenerate case to shrug at, because that timestamp is a SHARED
	// precondition: bumping it here would invalidate every other editor's baseline on
	// behalf of a caller who asked for no change at all, and the second tab would be
	// told it had a conflict with a write that wrote nothing.
	//
	// Under a precondition the check below still runs first, so a STALE one is a
	// conflict whether or not any field was named — an empty update is not a way to be
	// told "success" about a row that has moved on. What is returned is the row exactly
	// as it was READ, since nothing above touched it; reloading instead would hand a
	// caller who wrote nothing a baseline advanced past a concurrent writer's content
	// they have never seen.
	//
	// The clean early-out against the caller's stated version. The comparison, and the
	// layout it must share with core/graphql.FormatTime, live in rdb.RefuseIfMoved.
	if err := rdb.RefuseIfMoved(current.UpdatedAt, expectedUpdatedAt, ErrConflict); err != nil {
		return nil, err
	}
	if len(assignments) == 0 {
		return current, nil
	}

	// RETURNING ties the baseline to this write. A separate read after commit can
	// observe a subsequent writer's revision before this mutation responds.
	db := api.RDB.DB(ctx).Clauses(clause.Returning{})
	if request.Definition.Set {
		if len(clearSettings) > 0 && expectedUpdatedAt == nil {
			return nil, ErrDashboardSettingClearRequired
		}
		if err := refuseImplicitSettingClear(current.Definition, replacement, clearSettings); err != nil {
			return nil, err
		}
		// For an unversioned save only the inspected definition must still match.
		// Apply this predicate even with a version to cover a reused timestamp.
		db = db.Where("definition = ?", current.Definition)
	}
	if expectedUpdatedAt != nil {
		if err := rdb.UpdateIfUnmoved(db, current, current.UpdatedAt, assignments, ErrConflict); err != nil {
			return nil, err
		}
	} else if err := rdb.UpdateLoaded(db, current, current.UpdatedAt, assignments); err != nil {
		if request.Definition.Set && errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrConflict
		}
		return nil, err
	}

	// Preserve the missing-row refusal if another writer deleted this dashboard.
	// Read only its identity here. The response still comes entirely from RETURNING.
	if err := api.RDB.DB(ctx).Select("id").Where("id = ? AND token = ?", current.ID, token).First(&Dashboard{}).Error; err != nil {
		return nil, err
	}
	return current, nil
}

// ErrNotPublished is returned by PublishedDashboard when the dashboard exists but has
// never been published: there is nothing to serve, and saying so beats a blank board.
var ErrNotPublished = &notPublishedError{}

type notPublishedError struct{}

func (*notPublishedError) Error() string {
	return "dashboard has not been published"
}

// Extensions types the refusal for the GraphQL layer.
func (*notPublishedError) Extensions() map[string]any {
	return map[string]any{"code": "NOT_PUBLISHED"}
}

// PublishDashboard freezes the dashboard's current draft into a new immutable version
// (the next monotonic integer for that dashboard), makes it the version viewers are
// served (publish = activate), and returns it with the dashboard as it stands.
// label and description are optional user annotations; publishedBy is the caller's
// identity.
//
// The version insert and the pointer move are ONE transaction that locks the dashboard
// row, so concurrent publishes serialize into N+1 and N+2 rather than one failing on the
// unique index, and the precondition is checked against the row as locked, not as an
// earlier read saw it.
//
// 🔴 THE POINTER MOVES WITHOUT TOUCHING updated_at. updated_at is the DRAFT's
// optimistic-concurrency token; a publish is not a draft edit, and bumping it would make
// the author's next save conflict with their own publish. The returned dashboard carries
// the unchanged value so a client keeps its baseline.
func (api *Api) PublishDashboard(ctx context.Context, token string, label *string, description *string, publishedBy string, expectedUpdatedAt *string) (*DashboardVersion, *Dashboard, error) {
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, nil, err
	}

	var version *DashboardVersion
	var dash *Dashboard
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := lockDashboard(tx, token)
		if err != nil {
			return err
		}

		// Optimistic precondition (same contract as UpdateDashboard): refuse to freeze a
		// draft that moved on since the caller loaded it -- otherwise publish could
		// snapshot another writer's content while the author believes they froze their
		// own view. Checked against the locked row, so no writer can slip in after it.
		if err := rdb.RefuseIfMoved(locked.UpdatedAt, expectedUpdatedAt, ErrConflict); err != nil {
			return err
		}

		// Hold the parent lock across the capacity check and insert so concurrent
		// publishes cannot both consume the final slot. Refusal writes nothing.
		var count int64
		if err := tx.Model(&DashboardVersion{}).
			Where("dashboard_id = ?", locked.ID).Count(&count).Error; err != nil {
			return err
		}
		if count >= maxDashboardVersions {
			return ErrVersionLimit
		}

		var maxVersion int32
		if err := tx.Model(&DashboardVersion{}).
			Where("dashboard_id = ?", locked.ID).
			Select("COALESCE(MAX(version), 0)").Scan(&maxVersion).Error; err != nil {
			return err
		}
		created := &DashboardVersion{
			DashboardID: locked.ID,
			Version:     maxVersion + 1,
			Label:       rdb.NullStrOf(label),
			Description: rdb.NullStrOf(description),
			Definition:  locked.Definition,
			PublishedBy: publishedBy,
		}
		if err := tx.Create(created).Error; err != nil {
			return err
		}
		if err := movePointer(tx, locked, created.Version); err != nil {
			return err
		}
		version, dash = created, locked
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return version, dash, nil
}

// lockDashboard loads the tenant's dashboard with the given token FOR UPDATE inside tx,
// or gorm.ErrRecordNotFound. The tenant-scope callback confines the read.
func lockDashboard(tx *gorm.DB, token string) (*Dashboard, error) {
	var dash Dashboard
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("token = ?", token).First(&dash).Error; err != nil {
		return nil, err
	}
	return &dash, nil
}

// movePointer sets the dashboard's published version without touching updated_at.
// UpdateColumn, not Updates: Updates stamps updated_at, which is the draft's version.
// The caller has resolved the version row in the same transaction (or just created it).
func movePointer(tx *gorm.DB, dash *Dashboard, version int32) error {
	res := tx.Model(&Dashboard{}).Where("id = ?", dash.ID).UpdateColumn("published_version", version)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	dash.PublishedVersion = &version
	return nil
}

// ActivateDashboardVersion makes an existing published version the one viewers are
// served, WITHOUT touching the draft (its definition and its updatedAt): re-serving an
// older version must not destroy in-progress edits, which rollback does by design.
// Returns gorm.ErrRecordNotFound if the dashboard or the version does not exist.
func (api *Api) ActivateDashboardVersion(ctx context.Context, token string, version int32) (*Dashboard, error) {
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	var dash *Dashboard
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := lockDashboard(tx, token)
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&DashboardVersion{}).
			Where("dashboard_id = ? AND version = ?", locked.ID, version).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := movePointer(tx, locked, version); err != nil {
			return err
		}
		dash = locked
		return nil
	})
	if err != nil {
		return nil, err
	}
	return dash, nil
}

// PublishedDashboard returns the dashboard and the version viewers are served.
// gorm.ErrRecordNotFound when the dashboard does not exist (in this tenant);
// ErrNotPublished when it exists but was never published.
func (api *Api) PublishedDashboard(ctx context.Context, token string) (*Dashboard, *DashboardVersion, error) {
	matches, err := api.DashboardsByToken(ctx, []string{token})
	if err != nil {
		return nil, nil, err
	}
	if len(matches) == 0 {
		return nil, nil, gorm.ErrRecordNotFound
	}
	dash := matches[0]
	if dash.PublishedVersion == nil {
		return nil, nil, ErrNotPublished
	}
	// A replacement can reuse both the token and version number, but not the ID.
	version, err := api.dashboardVersionByID(ctx, dash.ID, *dash.PublishedVersion)
	if err != nil {
		return nil, nil, err
	}
	return dash, version, nil
}

// PublishedAt is when the given version of the dashboard with the given id was published
// (the row's creation time), read without loading the definition.
func (api *Api) PublishedAt(ctx context.Context, dashboardID uint, version int32) (time.Time, error) {
	var row DashboardVersion
	if err := api.RDB.DB(ctx).Select("created_at").
		Where("dashboard_id = ? AND version = ?", dashboardID, version).
		First(&row).Error; err != nil {
		return time.Time{}, err
	}
	return row.CreatedAt, nil
}

// DashboardVersion reads one version row including its definition snapshot -- the
// single-row body read that the metadata-only DashboardVersions list leaves out.
// gorm.ErrRecordNotFound if the dashboard or the version does not exist.
func (api *Api) DashboardVersion(ctx context.Context, token string, version int32) (*DashboardVersion, error) {
	matches, err := api.DashboardsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return api.dashboardVersionByID(ctx, matches[0].ID, version)
}

func (api *Api) dashboardVersionByID(ctx context.Context, dashboardID uint, version int32) (*DashboardVersion, error) {
	var row DashboardVersion
	if err := api.RDB.DB(ctx).
		Where("dashboard_id = ? AND version = ?", dashboardID, version).
		First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// RollbackDashboard copies a published version's definition back into the draft
// (the parent Dashboard row), returning the updated dashboard. History is
// append-only — no version is deleted; the caller may edit and re-publish. Returns
// gorm.ErrRecordNotFound if the dashboard or the version does not exist.
//
// When expectedUpdatedAt is non-nil it is the same optimistic-concurrency precondition
// UpdateDashboard offers: the rollback is refused with ErrConflict if the draft moved
// on since the caller loaded it. A rollback REPLACES the whole draft, so it is the
// write that most needs one: without it, an edit another writer saved is silently
// overwritten by a snapshot the caller picked from a stale view.
func (api *Api) RollbackDashboard(ctx context.Context, token string, version int32, expectedUpdatedAt *string) (*Dashboard, error) {
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	matches, err := api.DashboardsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	dash := matches[0]

	// The precondition is checked before the snapshot is resolved, so a stale caller
	// learns it is stale whether or not the version it named exists.
	if err := rdb.RefuseIfMoved(dash.UpdatedAt, expectedUpdatedAt, ErrConflict); err != nil {
		return nil, err
	}

	var snapshot DashboardVersion
	if err := api.RDB.DB(ctx).
		Where("dashboard_id = ? AND version = ?", dash.ID, version).
		First(&snapshot).Error; err != nil {
		return nil, err
	}

	// Only the definition column is written. With a precondition the write is ATOMIC and
	// guarded (UPDATE ... WHERE updated_at = <the value just read>): a writer slipping in
	// between the read above and this write moves updated_at and matches zero rows,
	// instead of being clobbered. Without one it is the unconditional last-write-wins
	// the other writes offer.
	assignments := map[string]any{"definition": snapshot.Definition}
	if expectedUpdatedAt != nil {
		if err := rdb.UpdateIfUnmoved(api.RDB.DB(ctx), dash, dash.UpdatedAt, assignments, ErrConflict); err != nil {
			return nil, err
		}
	} else {
		res := rdb.AdvancingFrom(api.RDB.DB(ctx), dash.UpdatedAt).Model(dash).Where("id = ?", dash.ID).Updates(assignments)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			return nil, gorm.ErrRecordNotFound
		}
	}
	return api.reloadDraft(ctx, token, dash.ID)
}

// Reload the stored updated_at for the caller's next precondition. A dashboard
// recreated under the same token cannot supply that baseline.
func (api *Api) reloadDraft(ctx context.Context, token string, id uint) (*Dashboard, error) {
	reloaded, err := api.DashboardsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(reloaded) == 0 || reloaded[0].ID != id {
		return nil, gorm.ErrRecordNotFound
	}
	return reloaded[0], nil
}

// DashboardVersions lists a dashboard's published versions, newest first, one page at a
// time. limit and offset are optional: a nil or non-positive limit means the default page
// and a limit above rdb.MaxPageSize is clamped to it, so no request reads an unbounded
// history. The snapshot definitions (up to 1 MiB each) are NOT loaded — a version is
// listed by its metadata, and rollback resolves a snapshot server-side. Returns
// gorm.ErrRecordNotFound if the dashboard does not exist.
func (api *Api) DashboardVersions(ctx context.Context, token string, limit, offset *int32) ([]*DashboardVersion, error) {
	matches, err := api.DashboardsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	dash := matches[0]

	page := rdb.DefaultPageSize
	if limit != nil && *limit > 0 {
		page = int(*limit)
	}
	if page > rdb.MaxPageSize {
		page = rdb.MaxPageSize
	}
	skip := 0
	if offset != nil && *offset > 0 {
		skip = int(*offset)
	}

	versions := make([]*DashboardVersion, 0)
	if err := api.RDB.DB(ctx).Omit("definition").
		Where("dashboard_id = ?", dash.ID).
		Order("version DESC").Limit(page).Offset(skip).Find(&versions).Error; err != nil {
		return nil, err
	}
	return versions, nil
}

// DashboardsByToken looks up dashboards by their current tokens.
func (api *Api) DashboardsByToken(ctx context.Context, tokens []string) ([]*Dashboard, error) {
	found := make([]*Dashboard, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// MaxNameContainsBytes generously allows 256 UTF-8 bytes of substring search text while
// bounding escaping and LIKE pattern construction. Measure the original input so
// whitespace padding cannot evade the work bound.
const MaxNameContainsBytes = 256

// maxDashboardIDs bounds a lookup independently of the requested page size.
const maxDashboardIDs = 100

func validateNameContains(text *string) error {
	if text != nil && len(*text) > MaxNameContainsBytes {
		return limit.Exceeded("name bytes", len(*text), MaxNameContainsBytes)
	}
	return nil
}

// Dashboards searches dashboard metadata by name and record IDs.
func (api *Api) Dashboards(ctx context.Context, criteria DashboardSearchCriteria) (*DashboardSearchResults, error) {
	if err := validateNameContains(criteria.Name); err != nil {
		return nil, err
	}
	results := make([]Dashboard, 0)
	filters := func(result *gorm.DB) *gorm.DB {
		if criteria.Name != nil {
			result = result.Where(`name LIKE ? ESCAPE '\'`, rdb.ContainsPattern(*criteria.Name))
		}
		// Dashboard.ScopedBy enforces shares. ID lookups also require publication
		// for tenant-wide viewers. Authorize refuses scoped writers too.
		_, scoped := auth.ScopeFromContext(ctx)
		if scoped || (criteria.Ids != nil && auth.Authorize(ctx, auth.DashboardWrite) != nil) {
			result = result.Where("published_version IS NOT NULL")
		}
		return result.Omit("definition")
	}
	if criteria.Ids != nil {
		if n := len(*criteria.Ids); n > maxDashboardIDs {
			return nil, limit.Exceeded("dashboard ids", n, maxDashboardIDs)
		}
		ids, err := dcgraphql.AsUintIds(*criteria.Ids)
		if err != nil {
			return nil, fmt.Errorf("invalid dashboard id: %w", err)
		}
		// At most 100 keys. Read the ordered matches once so the total
		// and page reflect exactly the same shares and publication state.
		query := filters(api.RDB.DB(ctx)).Order(Dashboard{}.DefaultOrder())
		if err := rdb.FindByKeys(query, &results, "id", ids); err != nil {
			return nil, err
		}
		page, pag := rdb.PageSlice(results, criteria.Pagination)
		return &DashboardSearchResults{Results: page, Pagination: pag}, nil
	}
	db, pag := api.RDB.ListOf(ctx, &Dashboard{}, filters, criteria.Pagination)
	if err := db.Find(&results).Error; err != nil {
		return nil, err
	}

	return &DashboardSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// DeleteDashboard hard-deletes the dashboard with the given token. It reports
// whether a row was deleted (false when no dashboard has that token). The
// tenant-scope callback confines the delete to the caller's tenant.
//
// The delete is Unscoped (a real DELETE, not a soft-delete) because a dashboard
// has no trash/restore semantics. The per-tenant partial unique index excludes
// soft-deleted rows, so token reuse works with either kind of deletion; hard
// deletion also removes the stored dashboard and its version history.
func (api *Api) DeleteDashboard(ctx context.Context, token string) (bool, error) {
	// Resolve the dashboard first (tenant-scoped) so we can drop its version history
	// too — DashboardVersion.DashboardID is a plain column with no FK cascade, so a
	// bare dashboard delete would orphan every snapshot (up to 1 MiB each) forever.
	matches, err := api.DashboardsByToken(ctx, []string{token})
	if err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}
	dashboardID := matches[0].ID

	var deleted bool
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Publishers lock this row before inserting. Hold it through cleanup so
		// none can add a version after the sweep. Never follow a reused token.
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
			Where("id = ?", dashboardID).First(&Dashboard{}).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.Unscoped().Where("dashboard_id = ?", dashboardID).Delete(&DashboardVersion{}).Error; err != nil {
			return err
		}
		// Its shares go with it. The foreign key cascades them as well; deleting them here
		// keeps the statement that removes a dashboard the one that says what it removes,
		// and holds on a database that enforces no foreign keys.
		if err := tx.Where("dashboard_id = ?", dashboardID).Delete(&DashboardShare{}).Error; err != nil {
			return err
		}
		// So do its notes, for the same reasons.
		if err := tx.Where("dashboard_id = ?", dashboardID).Delete(&DashboardNote{}).Error; err != nil {
			return err
		}
		// Its public links are revoked with it, in this transaction, so the list says why they
		// stopped. (A link whose version row is gone opens nothing anyway.)
		if _, err := revokeShareLinks(tx, shareLinkActor(ctx), ShareRevokedDashboardGo, time.Now().UTC(),
			"dashboard_id = ?", dashboardID); err != nil {
			return err
		}
		result := tx.Unscoped().Where("id = ?", dashboardID).Delete(&Dashboard{})
		deleted = result.RowsAffected == 1
		return result.Error
	})
	if err != nil {
		return false, err
	}
	return deleted, nil
}
