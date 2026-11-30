// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// IntentsSchemaID is NewIntentsSchema's frozen ID.
const IntentsSchemaID = "20261129120000"

// The snapshots below are THIS migration's own shapes (ADR-086 §5, migration 1). They are not
// the live model.Intent* types and must never be replaced by them: a migration's shapes are a
// point in time, and pointing one at a live model silently rewrites an applied migration
// whenever that model changes. The mixins are inlined, the lifecycle vocabulary in the CHECK is
// written out literally, and there is no foreign key anywhere.
//
// Integer columns are int32 (integer) and int64 (bigint) on purpose: gorm maps a bare Go int to
// bigint.
//
// 🔴 ACTIVE IS IN THE CHECK AND NO CODE WRITES IT. Widening the CHECK when activation ships would
// be an ALTER that this release's pods run under; the safety property lives in the code, which
// cannot reach ACTIVE while intent.ActivationServed is false.

type intentSnapshot struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt `gorm:"index"`
	TenantId  string         `gorm:"not null;size:128"`

	Token       string         `gorm:"not null;size:128"`
	Name        string         `gorm:"not null;size:128"`
	Description sql.NullString `gorm:"size:1024"`
	// Owner is the principal that created the intent (its sign-in name). It is immutable in this
	// release and becomes the grantee once intents may act.
	Owner string `gorm:"not null;size:320"`

	Lifecycle   string `gorm:"not null;size:16;check:chk_intents_lifecycle,lifecycle IN ('DRAFT','SHADOW','ACTIVE','SUSPENDED','RETIRED')"`
	SuspendCode string `gorm:"not null;size:32;default:''"`
	// Epoch is bumped by publish, rollback, suspend, resume and retire; never by a draft edit.
	Epoch int64 `gorm:"not null;default:0"`

	// DraftSpec is the canonical JSON of the draft, as TEXT (never jsonb: its bytes are digested).
	DraftSpec        sql.NullString `gorm:"type:text"`
	DraftDigest      sql.NullString `gorm:"size:71"`
	PublishedVersion sql.NullInt32
	ShadowSince      sql.NullTime

	CreatedBy      sql.NullString `gorm:"size:320"`
	StateChangedBy sql.NullString `gorm:"size:320"`
	StateChangedAt sql.NullTime
}

func (intentSnapshot) TableName() string { return "intents" }

type intentVersionSnapshot struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	TenantId  string `gorm:"not null;size:128"`

	IntentId      int64  `gorm:"not null;type:bigint"`
	Version       int32  `gorm:"not null"`
	Spec          string `gorm:"not null;type:text"`
	SpecDigest    string `gorm:"not null;size:71"`
	SpecSchema    int32  `gorm:"not null"`
	CompilerBuild string `gorm:"not null;size:64"`

	// Denormalised to FIND overlap candidates. They are never the overlap answer itself, which
	// only device-management gives.
	GroupToken   string `gorm:"not null;size:255"`
	GroupVersion int32  `gorm:"not null"`
	PointKey     string `gorm:"not null;size:256"`
	Class        string `gorm:"not null;size:16"`

	PublishedBy string `gorm:"not null;size:320"`
}

func (intentVersionSnapshot) TableName() string { return "intent_versions" }

type intentEventSnapshot struct {
	ID       uint      `gorm:"primarykey"`
	TenantId string    `gorm:"not null;size:128"`
	IntentId int64     `gorm:"not null;type:bigint"`
	At       time.Time `gorm:"not null"`
	// Kind: CREATED PUBLISHED ROLLED_BACK SUSPENDED RESUMED RETIRED, and later STATUS,
	// OWNER_STANDING and WOULD_TRIP. Not a CHECK: the reconciler's kinds arrive in a later slice.
	Kind string `gorm:"not null;size:32"`
	Code string `gorm:"not null;size:64;default:''"`
	// Actor is NULL for the reconciler.
	Actor    sql.NullString `gorm:"size:320"`
	Version  sql.NullInt32
	Epoch    sql.NullInt64
	ClaimGen sql.NullInt64
	// Note is untrusted text from the caller. The runtime role may UPDATE only these two
	// columns (grants.go), so a note can be redacted while the event itself stays immutable.
	Note           sql.NullString `gorm:"size:1000"`
	NoteRedactedAt sql.NullTime
}

func (intentEventSnapshot) TableName() string { return "intent_events" }

// intentIndex is a literal index definition: the DDL IS the snapshot, so the table, columns and
// predicate are written out rather than derived.
type intentIndex struct {
	Table   string
	Name    string
	Unique  bool
	Columns []string
	Where   string
}

// intentIndexes are the four indexes of ADR-086 §5 beyond the tag indexes.
//
//   - uix_intents_tenant_token: a token is unique among a tenant's live intents. No mutation
//     deletes an intent, so a retired intent keeps its token for good;
//   - uix_intent_versions_version: one row per (intent, version);
//   - idx_intent_versions_subject: finds the overlap candidates of a publish;
//   - idx_intent_events_intent: an intent's journal in order.
var intentIndexes = []intentIndex{
	{Table: "intents", Name: "uix_intents_tenant_token", Unique: true, Columns: []string{"tenant_id", "token"}, Where: "deleted_at IS NULL"},
	{Table: "intent_versions", Name: "uix_intent_versions_version", Unique: true, Columns: []string{"intent_id", "version"}},
	{Table: "intent_versions", Name: "idx_intent_versions_subject", Columns: []string{"tenant_id", "point_key", "class"}},
	{Table: "intent_events", Name: "idx_intent_events_intent", Columns: []string{"intent_id", "id"}},
}

func createIntentIndex(tx *gorm.DB, ix intentIndex) error {
	quoted := make([]string, len(ix.Columns))
	for i, c := range ix.Columns {
		quoted[i] = `"` + c + `"`
	}
	kind := "INDEX"
	if ix.Unique {
		kind = "UNIQUE INDEX"
	}
	stmt := fmt.Sprintf(`CREATE %s IF NOT EXISTS "%s" ON "%s" (%s)`, kind, ix.Name, ix.Table, strings.Join(quoted, ", "))
	if ix.Where != "" {
		stmt += " WHERE " + ix.Where
	}
	return tx.Exec(stmt).Error
}

// NewIntentsSchema creates the intent resource: the intent header, its immutable published
// versions and its append-only event journal (slice IL-4). It is APPENDED after the baseline and
// creates new tables only, so it touches nothing an earlier pod reads.
//
// # Re-runnability
//
// Migrations run with UseTransaction:false and replay from the top after a failure. Every table
// is AutoMigrate (a no-op when present) and carries its CHECK in the CREATE TABLE statement, so a
// table is never present without it; every extra index is IF NOT EXISTS. No row is seeded.
//
// # Tenant purge
//
// Every table carries tenant_id, so the catalog-driven purge classifies each directly; with no
// foreign key, the purge's ordering is free.
//
// # Privileges
//
// A table added here gets no grant until RuntimeGrants (grants.go) names it, which is the
// direction that fails closed.
func NewIntentsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: IntentsSchemaID,
		Migrate: func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&intentSnapshot{}, &intentVersionSnapshot{}, &intentEventSnapshot{}); err != nil {
				return err
			}
			for _, ix := range intentIndexes {
				if err := createIntentIndex(tx, ix); err != nil {
					return fmt.Errorf("creating index %s: %w", ix.Name, err)
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the intent tables cannot be rolled back: dropping them would discard every published version and its journal")
		},
	}
}
