// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/credbinding"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/rs/zerolog/log"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// maxConfigBytes caps a stored connector config. A config is a small connection
// document (broker URL, topic, region, …), not a blob, so 64 KiB is already generous.
// The cap keeps a single tenant from exhausting shared storage with an oversized
// document and bounds the JSON validation cost.
const maxConfigBytes = 64 << 10

// ErrInvalidConfig is returned when a create/update carries a Config that is not a
// well-formed JSON object. The per-type shape is validated separately, at the same write,
// by connectorspec.ValidateConfig (see validateRequest).
var ErrInvalidConfig = errors.New("connector config must be a JSON object")

// ErrConfigTooLarge is returned when a Config exceeds maxConfigBytes.
var ErrConfigTooLarge = errors.New("connector config exceeds the maximum size")

// ErrConflict is returned by RenameConnector or DeleteConnector if the token changed hands, and
// by UpdateConnector/PublishConnector when the caller passes
// the version it edited (expectedUpdatedAt) and the row has moved on since — a
// concurrent edit (a second tab / another writer). The caller should reload and retry.
//
// 🔴 DESPITE THE NAME, IT MUST NEVER BECOME A conflict.Error. That type's code, CONFLICT,
// means "a value that must be unique is already in use", and a client (dcctl among them)
// may treat it as "already exists, carry on" — which, for a lost update, would report a
// save that never happened as done.
var ErrConflict = rdb.NewStaleWriteError("connector")

// Api is the outbound-connectors persistence surface: the versioned Connector entity
// plus its write-only credential (sealed in the ADR-059 secret store). Secrets is
// required — a connector's credential is never a column.
type Api struct {
	RDB     *rdb.RdbManager
	Secrets secrets.SecretStore
}

// NewApi creates a new API instance around the rdb manager and secret store.
func NewApi(rdb *rdb.RdbManager, store secrets.SecretStore) *Api {
	return &Api{RDB: rdb, Secrets: store}
}

// configJSON validates that raw is a well-formed, size-bounded JSON object and returns
// it as a datatypes.JSON column value. A bad config is rejected (not swallowed) — a
// connector with a corrupt document is a client bug. The object requirement rejects
// well-formed-but-nonsense scalars ("42", true, an array) that would only fail later
// at send time. The backend still treats the contents opaquely at this layer.
func configJSON(raw string) (datatypes.JSON, error) {
	b := []byte(raw)
	// Length-check before parsing so an oversized payload can't cost a full scan.
	if len(b) > maxConfigBytes {
		return nil, ErrConfigTooLarge
	}
	if !json.Valid(b) {
		return nil, ErrInvalidConfig
	}
	if trimmed := bytes.TrimSpace(b); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, ErrInvalidConfig
	}
	return datatypes.JSON(b), nil
}

// validateRequest validates a create/update request's type + config and returns the config
// as a column value. The type must be in the registered vocabulary and the config a
// well-formed JSON object; additionally, for a type whose client has shipped, the per-type
// shape — destinations included: schemes, one host:port per entry, no unix sockets — is
// validated here by the same parser dispatch runs (fail early at write, not only at
// dispatch). A vocabulary type without a shipped client (gcp_pubsub) is accepted as
// JSON-object-only and dead-letters at dispatch as unsupported — never silently.
func (api *Api) validateRequest(request *ConnectorCreateRequest) (datatypes.JSON, error) {
	return api.validateTypeAndConfig(request.Type, request.Config)
}

// validateTypeAndConfig is validateRequest's body, taking the pair directly so the
// UPDATE path can validate what a partial request FOLDS ONTO — which is not what the
// request carries. An update naming only `type` still has to be checked against the
// STORED config, because the per-type field shape is a property of the two together:
// re-pointing an mqtt connector at kafka without touching its config would otherwise
// store a document the new type cannot dispatch, and the failure would surface at send
// time instead of at the write.
func (api *Api) validateTypeAndConfig(connectorType, config string) (datatypes.JSON, error) {
	if err := validateConnectorType(connectorType); err != nil {
		return nil, err
	}
	// A vocabulary type with no delivery client in this build (gcp_pubsub) is refused
	// here: accepting it would let an author create, select and publish a connector that
	// can only dead-letter at its first dispatch.
	if !connectorspec.Supported(connectorType) {
		return nil, &UnsupportedTypeError{Type: connectorType}
	}
	cfg, err := configJSON(config)
	if err != nil {
		return nil, err
	}
	if err := connectorspec.ValidateConfig(connectorType, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// CreateConnector inserts a new connector (draft). The type must be in the registered
// vocabulary and the config a well-formed JSON object; a non-empty request.Secret is
// sealed into the secret store under the connector's handle (never a column).
func (api *Api) CreateConnector(ctx context.Context, request *ConnectorCreateRequest) (*Connector, error) {
	cfg, err := api.validateRequest(request)
	if err != nil {
		return nil, err
	}

	created := &Connector{
		TokenReference: rdb.TokenReference{Token: request.Token},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		Type:   request.Type,
		Config: cfg,
	}
	// Do not expose the draft to updates before its credential is sealed.
	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(created).Error; err != nil {
			return err
		}
		return api.applyConnectorSecret(ctx, tx, created.ID, request.Secret)
	}); err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateConnector updates the connector (draft) with the given (current) token, which
// is the ONLY thing that names the row — the request carries no token, so retargeting a
// second connector is unrepresentable. Renaming is renameConnector's job.
//
// It is a PARTIAL update: an omitted field leaves the stored value alone, an explicit
// null clears it, and a value sets it. `type` and `config` sit on NOT NULL columns and
// refuse a null; `secret` is write-only, so omitting it preserves the stored credential
// (the caller cannot read it back to resend it), a value rotates it, and a null — or an
// empty string — deletes it.
//
// When expectedUpdatedAt is non-nil it is an optimistic-concurrency precondition (same
// contract as the dashboard precedent): the save is rejected with ErrConflict if the
// row's current UpdatedAt no longer matches — another writer changed it since the
// caller loaded it. The comparison is rdb.RefuseIfMoved's: to the nanosecond, in the
// layout core/graphql.FormatTime serves the `updatedAt` query field in, so a value that
// round-trips unchanged always matches.
func (api *Api) UpdateConnector(ctx context.Context, token string, request *ConnectorUpdateRequest, expectedUpdatedAt *string) (*Connector, error) {
	db := api.RDB.DB(ctx)
	var current, updated Connector
	if expectedUpdatedAt != nil {
		if err := db.Where("token = ?", token).First(&current).Error; err != nil {
			return nil, err
		}
		if err := rdb.RefuseIfMoved(current.UpdatedAt, expectedUpdatedAt, ErrConflict); err != nil {
			return nil, err
		}
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		// Unconditional edits fold onto the latest committed draft. A stale
		// full-row save could otherwise undo a concurrent destination change
		// while leaving its credential in place.
		if expectedUpdatedAt == nil {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", token).First(&current).Error; err != nil {
				return err
			}
		}
		if err := api.updateDraft(ctx, tx, &current, request); err != nil {
			return err
		}
		// Return the stored timestamp, at database precision.
		return tx.First(&updated, current.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func (api *Api) updateDraft(ctx context.Context, tx *gorm.DB, current *Connector, request *ConnectorUpdateRequest) error {
	// 🔴 THE FOLD RUNS — AND VALIDATES — BEFORE ANYTHING IS WRITTEN, so a refused null
	// on a required column or a config the new type cannot take rejects the WHOLE
	// update. A caller who retries has not half-applied the first attempt.
	//
	// The pair is validated as a pair, against the values the row will HOLD rather than
	// the ones the request carried: an update naming only `type` re-checks the stored
	// config against it, and one naming only `config` checks it against the stored type.
	connectorType, err := request.Type.ApplyToRequired("type", current.Type)
	if err != nil {
		return err
	}
	configRaw, err := request.Config.ApplyToRequired("config", string(current.Config))
	if err != nil {
		return err
	}
	cfg, err := api.validateTypeAndConfig(connectorType, configRaw)
	if err != nil {
		return err
	}
	beforeBinding, afterBinding := connectorspec.Binding(current.Type, current.Config), connectorspec.Binding(connectorType, cfg)
	if err := credbinding.Guard("connector", current.Token, beforeBinding, afterBinding, request.Secret.Set, func() (bool, error) {
		ref, err := ConnectorSecretRef(ctx, current.ID)
		if err != nil {
			return false, err
		}
		store, err := secrets.BindTx(api.Secrets, tx)
		if err != nil {
			return false, err
		}
		return store.Exists(ctx, ref)
	}); err != nil {
		return err
	}

	// Win the compare-and-set before touching the credential. A failed seal
	// or clear rolls the draft back in the same transaction.
	if err := rdb.UpdateIfUnmoved(tx, current, current.UpdatedAt, map[string]any{
		"name":        request.Name.ApplyToNullString(current.Name),
		"description": request.Description.ApplyToNullString(current.Description),
		"type":        connectorType,
		"config":      cfg,
	}, ErrConflict); err != nil {
		return err
	}
	return api.applyConnectorSecret(ctx, tx, current.ID, updatedSecret(request.Secret))
}

// RenameConnector changes a connector's token, and changes nothing else.
//
// 🔴 IT EXISTS BECAUSE THE RENAME WAS A REAL CAPABILITY THE UPDATE PAYLOAD CARRIED. A
// connector's credential is keyed by its IMMUTABLE ID (ConnectorSecretRef), so a rename
// keeps it bound — TestSecretSurvivesTokenRename is what pins that, and it is now
// pointed here. Dispatch resolves a connector by token to its latest published version,
// so a rename does move what a rule's ConnectorRef must name; that is a property of the
// rename being a real, deliberate operation rather than a reason to forbid it.
//
// The rules, in the order they are applied:
//
//  1. A BLANK new token — empty or WHITESPACE-ONLY — is refused. `token: String!`
//     admits "", and that used to be written straight onto the row, leaving a connector
//     REACT still dispatches to addressable by nothing, with the mutation returning
//     success.
//  2. newToken == token is an idempotent NO-OP SUCCESS returning the connector, so the
//     retry of a rename that half-failed is safe.
//  3. A token another connector in the tenant already holds is refused BY NAME, from
//     inside the transaction that does the write.
//
// The new token is stored VERBATIM, never trimmed: trimming would silently accept
// " pager " as naming "pager", while the token grammar refuses it plainly.
func (api *Api) RenameConnector(ctx context.Context, token string, newToken string) (*Connector, error) {
	if strings.TrimSpace(newToken) == "" {
		return nil, fmt.Errorf("cannot rename connector %q: the new token is blank, and a "+
			"connector named by nothing can never be dispatched to again", token)
	}

	matches, err := api.ConnectorsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	current := matches[0]

	if newToken == current.Token {
		return current, nil
	}

	// 🔴 THE LOOKUP IS THE FAST PATH; THE UNIQUE INDEX IS THE AUTHORITY. Both are made to
	// say the same sentence, and the reason is that the transaction does NOT close the
	// race. At READ COMMITTED a Count that matches nothing takes no lock — there is no
	// row to lock — so two concurrent renames onto one free token both see it free and
	// the loser is stopped by the index instead. Without the translation below it would
	// get the GraphQL boundary's NEUTRAL conflict sentence (with code CONFLICT) rather
	// than this rename's own sentence, which is not what this API promises: a caller
	// cannot write two handlers for one condition that differ only by which of them got
	// there first.
	//
	// The tenant predicate on the Count is the scoping callback's, so it counts within
	// the caller's tenant; the index carries the same predicate plus `deleted_at IS NULL`,
	// which is exactly the set the lookup queries.
	var renamed Connector
	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var taken int64
		if err := tx.Model(&Connector{}).Where("token = ?", newToken).Count(&taken).Error; err != nil {
			return err
		}
		if taken > 0 {
			return ErrConnectorTokenTaken(token, newToken)
		}
		// v1.16 deletes history by ID but the parent by token. Pin a
		// snapshot in the same transaction that releases the token. A stale
		// delete cannot commit (or remove the credential) if this row lives.
		var history []uint
		if err := tx.Model(&ConnectorVersion{}).Where("connector_id = ?", current.ID).
			Order("version ASC").Limit(1).Pluck("id", &history).Error; err != nil {
			return err
		}
		// Leave concurrent draft edits alone and match both ID and token.
		changes := map[string]any{"token": newToken}
		if len(history) != 0 {
			changes["rename_version_id"] = history[0]
		}
		res := rdb.AdvancingFrom(tx, current.UpdatedAt).Model(current).
			Where("token = ?", token).Updates(changes)
		if err := res.Error; err != nil {
			// THE LOSING RACER ARRIVES HERE rather than through the Count above, and it
			// must read exactly as the uncontended refusal does. Any uniqueness conflict
			// on this write is the token's.
			if conflict.Is(err) {
				return ErrConnectorTokenTaken(token, newToken)
			}
			return err
		}
		if res.RowsAffected != 1 {
			return ErrConflict
		}
		// Read the stored timestamp by ID while the update still holds the
		// row lock. After commit the destination token could change hands.
		return tx.First(&renamed, current.ID).Error
	}); err != nil {
		return nil, err
	}
	return &renamed, nil
}

// ErrConnectorTokenTaken is the ONE sentence a caller gets when the token they asked for
// belongs to another connector — whether the pre-write lookup found it or the unique index
// did. Both paths are made to say this, because a client cannot be asked to write two
// handlers for one condition that differ only by timing. It is a conflict.Error, so it
// carries extensions.code CONFLICT on either path.
func ErrConnectorTokenTaken(token, newToken string) error {
	return conflict.Errorf("cannot rename connector %q to %q: that token is already in use "+
		"by another connector in this tenant", token, newToken)
}

// updatedSecret folds the three states of the write-only `secret` field onto the
// *string applyConnectorSecret takes, which has only two: nil means PRESERVE, and a
// pointer is applied (empty clears, non-empty seals).
//
// 🔴 AN EXPLICIT NULL CLEARS, AND THAT IS A NEW OPERATION SPELLED THE PLATFORM'S WAY.
// Under the old pointer the clear was spelled as the empty STRING — a value standing in
// for an absence, because a pointer had no third state to give it. Now null means what
// it means on every other field: remove the stored value. The empty string keeps
// clearing too; a form's "" and a null are the same intent, and refusing one of them
// would only surprise a caller who had cleared a credential the other way yesterday.
func updatedSecret(field dcgraphql.OptionalString) *string {
	if !field.Set {
		return nil
	}
	if field.Value == nil {
		cleared := ""
		return &cleared
	}
	return field.Value
}

// applyConnectorSecret changes the credential in the draft's transaction.
func (api *Api) applyConnectorSecret(ctx context.Context, tx *gorm.DB, id uint, secret *string) error {
	if secret == nil {
		return nil
	}
	ref, err := ConnectorSecretRef(ctx, id)
	if err != nil {
		return err
	}
	store, err := secrets.BindTx(api.Secrets, tx)
	if err != nil {
		return err
	}
	if *secret == "" {
		return store.Delete(ctx, ref)
	}
	return store.Put(ctx, ref, []byte(*secret))
}

// PublishConnector freezes the connector's current draft {type, config} into a new
// immutable version (the next monotonic integer for that connector) and returns it.
// label and description are optional user annotations; publishedBy is the caller's
// identity. Concurrent publishes are safe: the unique (connector_id, version) index
// rejects a duplicate version number. Returns gorm.ErrRecordNotFound if the connector
// does not exist.
//
// expectedUpdatedAt is the same optional optimistic-concurrency precondition as
// UpdateConnector: publish is refused with ErrConflict if the draft moved on since the
// caller loaded it — otherwise publish could snapshot another writer's content while
// the author believes they froze their own view.
func (api *Api) PublishConnector(ctx context.Context, token string, label, description *string, publishedBy string, expectedUpdatedAt *string) (*ConnectorVersion, error) {
	var version *ConnectorVersion
	// The draft is read FOR UPDATE and frozen in the same transaction, so a destination
	// update cannot slip in between the precondition check and the snapshot. An update that
	// arrives meanwhile waits for the lock and lands after this version.
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var conn Connector
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", token).First(&conn).Error; err != nil {
			return err
		}

		// A stored row of a type this build cannot deliver to must not be frozen into a
		// version a rule can then select.
		if !connectorspec.Supported(conn.Type) {
			return &UnsupportedTypeError{Type: conn.Type}
		}

		// The same check as UpdateConnector's, rdb.RefuseIfMoved, against the locked row.
		if err := rdb.RefuseIfMoved(conn.UpdatedAt, expectedUpdatedAt, ErrConflict); err != nil {
			return err
		}

		// Older drafts may predate the downlink webhook header rules.
		if conn.Type == connectorspec.LoRaWANDownlinkType {
			if err := connectorspec.ValidateConfig(conn.Type, conn.Config); err != nil {
				return err
			}
		}

		// Next version = max existing + 1 for this connector (tenant-confined already, both
		// because conn was loaded tenant-scoped and via the scope callback here).
		var maxVersion int32
		if err := tx.Model(&ConnectorVersion{}).
			Where("connector_id = ?", conn.ID).
			Select("COALESCE(MAX(version), 0)").Scan(&maxVersion).Error; err != nil {
			return err
		}

		created := &ConnectorVersion{
			ConnectorID: conn.ID,
			Version:     maxVersion + 1,
			Type:        conn.Type,
			Config:      conn.Config,
			Label:       rdb.NullStrOf(label),
			Description: rdb.NullStrOf(description),
			PublishedBy: publishedBy,
		}
		if err := tx.Create(created).Error; err != nil {
			return err
		}
		version = created
		return nil
	})
	if err != nil {
		return nil, err
	}
	return version, nil
}

// RollbackConnector copies a published version's {type, config} back into the draft
// (the parent Connector row), returning the updated connector. History is append-only
// — no version is deleted; the caller may edit and re-publish. Returns
// gorm.ErrRecordNotFound if the connector or the version does not exist.
func (api *Api) RollbackConnector(ctx context.Context, token string, version int32) (*Connector, error) {
	matches, err := api.ConnectorsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	conn := matches[0]

	var snapshot ConnectorVersion
	if err := api.RDB.DB(ctx).
		Where("connector_id = ? AND version = ?", conn.ID, version).
		First(&snapshot).Error; err != nil {
		return nil, err
	}

	if snapshot.Type == connectorspec.LoRaWANDownlinkType {
		if err := connectorspec.ValidateConfig(snapshot.Type, snapshot.Config); err != nil {
			return nil, err
		}
	}
	if err := credbinding.Guard("connector", token, connectorspec.Binding(conn.Type, conn.Config), connectorspec.Binding(snapshot.Type, snapshot.Config), false, func() (bool, error) {
		ref, err := ConnectorSecretRef(ctx, conn.ID)
		if err != nil {
			return false, err
		}
		return api.Secrets.Exists(ctx, ref)
	}); err != nil {
		return nil, fmt.Errorf("rollback requires re-pointing with updateConnector supplying the credential: %w", err)
	}
	// A concurrent edit can invalidate the credential check above.
	var rolledBack Connector
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := rdb.UpdateIfUnmoved(tx, conn, conn.UpdatedAt, map[string]any{
			"type": snapshot.Type, "config": snapshot.Config,
		}, ErrConflict); err != nil {
			return err
		}
		// Return the stored timestamp while the write still holds the row
		// lock. After commit another connector could own the token.
		return tx.First(&rolledBack, conn.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &rolledBack, nil
}

// ErrNotPublished is returned by LatestPublishedConnector when the connector exists but
// has no published version yet — a rule may reference a draft-only connector. Dispatch
// treats it as terminal (a redelivery cannot make a draft published); the author must
// publish the connector.
var ErrNotPublished = errors.New("connector has no published version")

// LatestPublishedConnector resolves a connector by token to its most recent PUBLISHED
// version (the draft is work-in-progress and never dispatched). It is the dispatch-side
// read: given a rule's ConnectorRef, return the {type, config} + the parent connector id
// (the secret's key). Returns gorm.ErrRecordNotFound if the connector does not exist, or
// ErrNotPublished if it exists but was never published. Tenant-confined via the scope
// callback on both reads.
func (api *Api) LatestPublishedConnector(ctx context.Context, token string) (*ConnectorVersion, error) {
	matches, err := api.ConnectorsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return api.LatestPublishedConnectorByID(ctx, matches[0].ID)
}

// ConnectorIDsAfter pages through immutable IDs for link discovery. A deletion
// or rename on an earlier page cannot shift a later ID behind this cursor.
func (api *Api) ConnectorIDsAfter(ctx context.Context, after uint) ([]uint, error) {
	var ids []uint
	err := api.RDB.DB(ctx).Model(&Connector{}).Where("id > ?", after).
		Order("id ASC").Limit(rdb.MaxPageSize).Pluck("id", &ids).Error
	return ids, err
}

// LatestPublishedConnectorByID keeps the snapshot lookup bound to the listed
// connector even if its token has since changed hands.
func (api *Api) LatestPublishedConnectorByID(ctx context.Context, id uint) (*ConnectorVersion, error) {
	var version ConnectorVersion
	err := api.RDB.DB(ctx).
		Where("connector_id = ?", id).
		Order("version DESC").First(&version).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotPublished
	}
	if err != nil {
		return nil, err
	}
	return &version, nil
}

// ResolveConnectorSecret reads the live credential only for its intended
// destination. The shared row lock keeps the draft and secret consistent
// until the read finishes. Never cache this value by the parent handle alone:
// the handle survives a change of destination.
func (api *Api) ResolveConnectorSecret(ctx context.Context, version *ConnectorVersion) (string, error) {
	ref, err := ConnectorSecretRef(ctx, version.ConnectorID)
	if err != nil {
		return "", err
	}
	var value []byte
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var draft Connector
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).First(&draft, version.ConnectorID).Error; err != nil {
			return err
		}
		published := connectorspec.Binding(version.Type, version.Config)
		current := connectorspec.Binding(draft.Type, draft.Config)
		if len(published.Diff(current)) != 0 {
			return errors.New("published connector and draft have different credential destinations")
		}
		store, err := secrets.BindTx(api.Secrets, tx)
		if err != nil {
			return err
		}
		value, err = store.Resolve(ctx, ref)
		return err
	})
	if err != nil {
		return "", err
	}
	return string(value), nil
}

// ConnectorVersions lists a connector's published versions, newest first. Returns
// gorm.ErrRecordNotFound if the connector does not exist.
//
// The list is always bounded: every publish adds a snapshot row and nothing caps versions per
// connector, so an unbounded read grows with the connector's age. limit nil, below 1 or above
// rdb.MaxPageSize is rdb.MaxPageSize (newest first, so the newest versions are the ones kept);
// offset nil or negative is 0. Both are optional so a caller that names neither still gets the
// newest page.
func (api *Api) ConnectorVersions(ctx context.Context, token string, limit, offset *int32) ([]*ConnectorVersion, error) {
	matches, err := api.ConnectorsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	conn := matches[0]

	versions := make([]*ConnectorVersion, 0)
	if err := api.RDB.DB(ctx).
		Where("connector_id = ?", conn.ID).
		Order("version DESC").Limit(versionListLimit(limit)).Offset(versionListOffset(offset)).
		Find(&versions).Error; err != nil {
		return nil, err
	}
	return versions, nil
}

// versionListLimit resolves the optional limit of a version list.
func versionListLimit(limit *int32) int {
	if limit == nil || *limit < 1 || *limit > rdb.MaxPageSize {
		return rdb.MaxPageSize
	}
	return int(*limit)
}

// versionListOffset resolves the optional offset of a version list.
func versionListOffset(offset *int32) int {
	if offset == nil || *offset < 0 {
		return 0
	}
	return int(*offset)
}

// ConnectorsByToken looks up connectors by their current tokens.
func (api *Api) ConnectorsByToken(ctx context.Context, tokens []string) ([]*Connector, error) {
	found := make([]*Connector, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// Connectors searches connectors by criteria (type filter + pagination).
func (api *Api) Connectors(ctx context.Context, criteria ConnectorSearchCriteria) (*ConnectorSearchResults, error) {
	results := make([]Connector, 0)
	db, pag := api.RDB.ListOf(ctx, &Connector{}, func(result *gorm.DB) *gorm.DB {
		if criteria.Type != nil {
			result = result.Where("type = ?", *criteria.Type)
		}
		return result
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}
	return &ConnectorSearchResults{Results: results, Pagination: pag}, nil
}

// DeleteConnector hard-deletes the connector with the given token, its version
// history, and its stored credential. It reports whether a row was deleted (false when
// no connector has that token). The tenant-scope callback confines the delete to the
// caller's tenant.
//
// The delete is Unscoped (a real DELETE, not a soft-delete): a connector has no
// trash/restore semantics, and the token unique index does not exclude soft-deleted
// rows, so a soft-delete would lock the token forever (mirrors the dashboard rationale).
//
// A rule referencing a since-deleted connector fails to publish (the C4b executor
// dead-letters a dangling ConnectorRef, and C4d's publish-time existence check rejects
// authoring a new one) rather than silently mis-delivering — the delete does not check
// for referencing rules here (they live in a different service), matching the
// notification "dangling reference renders as nothing" precedent.
func (api *Api) DeleteConnector(ctx context.Context, token string) (bool, error) {
	// Resolve first (tenant-scoped) so we can drop the version history and the secret
	// too — ConnectorVersion.ConnectorID is a plain column with no FK cascade, so a bare
	// connector delete would orphan every snapshot forever.
	matches, err := api.ConnectorsByToken(ctx, []string{token})
	if err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}
	connectorID := matches[0].ID

	// Match both identity and token: a rename may have freed the token for reuse.
	// Delete the parent first so we wait for any publisher holding its row lock
	// before removing snapshots, including the one that publisher just committed.
	var deleted bool
	remove := func(tx *gorm.DB) error {
		res := tx.Unscoped().Where("id = ? AND token = ?", connectorID, token).Delete(&Connector{})
		if res.Error != nil {
			return res.Error
		}
		deleted = res.RowsAffected == 1
		if !deleted {
			if res.RowsAffected != 0 {
				return ErrConflict
			}
			// Another delete is a no-op only if neither the original connector
			// nor a new owner of its token remains in this tenant.
			var remaining int64
			if err := tx.Model(&Connector{}).Where("id = ? OR token = ?", connectorID, token).Count(&remaining).Error; err != nil {
				return err
			}
			if remaining == 0 {
				return nil
			}
			return ErrConflict
		}
		return tx.Unscoped().Where("connector_id = ?", connectorID).Delete(&ConnectorVersion{}).Error
	}
	// v1.16 deletes versions first. If PostgreSQL aborts us during overlap,
	// retry the whole transaction once, still bound to the original identity.
	err = api.RDB.DB(ctx).Transaction(remove)
	if rdb.IsTransactionConflict(err) {
		err = api.RDB.DB(ctx).Transaction(remove)
		if rdb.IsTransactionConflict(err) {
			return false, ErrConflict
		}
	}
	if err != nil || !deleted {
		return false, err
	}

	// Remove the connector's credential so a deleted connector leaves no orphaned secret
	// (Delete is idempotent, so a connector that never had one is a no-op). The rows are
	// already hard-deleted, so a failure to remove the (now unreachable) secret must not
	// report the connector as undeleted: log and continue. The orphaned ciphertext is
	// benign — ids are never recycled, so it can never be resolved by a future connector.
	ref, err := ConnectorSecretRef(ctx, connectorID)
	if err != nil {
		return false, err
	}
	if err := api.Secrets.Delete(ctx, ref); err != nil {
		log.Warn().Err(err).Str("token", token).
			Msg("Deleted connector but failed to remove its stored secret (orphaned ciphertext)")
	}
	return true, nil
}
