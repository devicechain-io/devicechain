// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// This file holds the per-device configuration revisions and reported state. A device's
// configuration document is built from the declaration frozen into its profile's ACTIVE
// published version and the device's SHARED attributes (BuildConfigurationDocument).
// Revisions are minted eagerly, in the same transaction as a SHARED write or delete of a
// declared key, when the digest or outcome sources change.
// A profile publish does not re-snapshot the fleet: the read API reports `Stale` instead.

// DeviceConfigurationRevisionSearchResults is a page of a device's revisions.
type DeviceConfigurationRevisionSearchResults struct {
	Results    []DeviceConfigurationRevision
	Pagination rdb.SearchResultsPagination
}

// configurationActor is the authenticated subject recorded on a minted revision: the
// caller's username, falling back to email. Never caller-supplied.
func configurationActor(ctx context.Context) string {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return ""
	}
	if claims.Username != "" {
		return claims.Username
	}
	return claims.Email
}

// activeConfigurationDeclaration resolves the declaration a device currently sees: the
// one frozen into its type's profile's ACTIVE published version. A device whose type has
// no profile, or whose profile was never published, declares nothing (nil, nil).
func activeConfigurationDeclaration(db *gorm.DB, deviceId uint) ([]ConfigurationKey, *uint, error) {
	var dev Device
	if err := db.Select("id", "device_type_id").Where("id = ?", deviceId).First(&dev).Error; err != nil {
		return nil, nil, err
	}
	return activeConfigurationDeclarationOfType(db, dev.DeviceTypeId)
}

// activeConfigurationDeclarationOfType is activeConfigurationDeclaration for every device of
// one type: the declaration depends on the type alone.
func activeConfigurationDeclarationOfType(db *gorm.DB, deviceTypeId uint) ([]ConfigurationKey, *uint, error) {
	var types []DeviceType
	if err := db.Select("id", "profile_id").Where("id = ?", deviceTypeId).Find(&types).Error; err != nil {
		return nil, nil, err
	}
	if len(types) == 0 || types[0].ProfileId == nil {
		return nil, nil, nil
	}
	var profiles []DeviceProfile
	if err := db.Select("id", "active_version").Where("id = ?", *types[0].ProfileId).Find(&profiles).Error; err != nil {
		return nil, nil, err
	}
	if len(profiles) == 0 || !profiles[0].ActiveVersion.Valid {
		return nil, nil, nil
	}
	var versions []DeviceProfileVersion
	if err := db.Where("device_profile_id = ? AND version = ?", profiles[0].ID,
		profiles[0].ActiveVersion.Int32).Find(&versions).Error; err != nil {
		return nil, nil, err
	}
	if len(versions) == 0 {
		// The active pointer names a missing version: an invariant breach. Fail loudly
		// rather than build an empty document a device would apply as "clear everything".
		return nil, nil, fmt.Errorf("device profile %d: active version %d is missing",
			profiles[0].ID, profiles[0].ActiveVersion.Int32)
	}
	snap, err := parseProfileSnapshot(versions[0].Snapshot)
	if err != nil {
		return nil, nil, err
	}
	id := versions[0].ID
	return snap.Configuration, &id, nil
}

// computeDeviceConfiguration builds the document a device's current declaration and
// SHARED attributes produce. Only SHARED rows are loaded.
func computeDeviceConfiguration(db *gorm.DB, deviceId uint) (*ConfigurationDocument, *uint, error) {
	declared, versionId, err := activeConfigurationDeclaration(db, deviceId)
	if err != nil {
		return nil, nil, err
	}
	return computeDeclaredConfiguration(db, deviceId, declared, versionId)
}

type configurationDeclaration struct {
	keys    []ConfigurationKey
	version *uint
}

// errConfigurationDeclarationMoved: the active profile version changed between the
// caller's unlocked declaration read and the configuration lock. Minting under the
// earlier declaration would stamp a newer revision with an older profile version, so
// the whole attempt rolls back and is tried again against the current declaration.
var errConfigurationDeclarationMoved = errors.New("the device's active configuration declaration changed")

func sameDeclarationVersion(a, b *uint) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func computeDeclaredConfiguration(db *gorm.DB, deviceId uint, declared []ConfigurationKey, versionId *uint) (*ConfigurationDocument, *uint, error) {
	attrs := make([]*EntityAttribute, 0)
	if err := db.Where("entity_type = ? AND entity_id = ? AND scope = ?",
		string(entity.TypeDevice), deviceId, string(AttributeScopeShared)).Find(&attrs).Error; err != nil {
		return nil, nil, err
	}
	doc, err := BuildConfigurationDocument(declared, attrs)
	if err != nil {
		return nil, nil, err
	}
	return doc, versionId, nil
}

// latestConfigurationRevision returns the device's newest revision, or nil.
func latestConfigurationRevision(db *gorm.DB, deviceId uint) (*DeviceConfigurationRevision, error) {
	var rows []DeviceConfigurationRevision
	if err := db.Where("device_id = ?", deviceId).Order("revision DESC").Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// lockDeviceConfiguration serializes revision minting for one device within its tenant.
// Postgres-only (pg_advisory_xact_lock releases at commit); under sqlite the single
// writer already serializes. Taken AFTER the attribute write and BEFORE the document is
// read: under READ COMMITTED each later statement takes a fresh snapshot, so a writer that
// waited here sees the previous holder's committed attribute and revision rows, and mints
// the next number over the combined document. The unique (device_id, revision) index is
// the backstop if this is ever bypassed.
func lockDeviceConfiguration(ctx context.Context, tx *gorm.DB, deviceId uint) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s\x00device-configuration\x00%d", tenant, deviceId)
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(h.Sum64())).Error
}

// configurationScopeEligible reports whether an attribute write can change a device's
// configuration document: only a SHARED attribute of a device can.
func configurationScopeEligible(entityType, scope string) bool {
	return entity.Type(entityType) == entity.TypeDevice && AttributeScope(scope) == AttributeScopeShared
}

// reconcileDeviceConfigurationOnTx runs inside the transaction of a SHARED attribute write
// or delete. When the key is declared by the device's active profile version it checks
// the resulting document — refusing a value the declared type cannot carry, and a
// document over MaxConfigurationDocumentBytes — and mints a new revision if the digest
// or outcome sources change. A key that is not declared cannot change the document, so
// it costs one declaration lookup and nothing else.
//
// written is true for a set (the key must then appear in the document) and false for a
// delete.
//
// admit comes from prepareConfigurationAdmission, called before any membership recompute so
// the locks keep their order. The document holds every declared key, so a write that was
// admitted for its own key can still be refused here for another one.
//
// It returns the revision it minted, or nil when none was (the write did not touch a declared
// key, or the document did not change). The caller delivers it to the device AFTER the
// transaction commits (publishMintedConfiguration): publishing from inside would announce a
// revision that a rollback then erases.
func (api *Api) reconcileDeviceConfigurationOnTx(ctx context.Context, tx *gorm.DB, entityType string,
	deviceId uint, scope, attrKey string, written bool, admit configurationAdmission) (*DeviceConfigurationRevision, error) {
	if !configurationScopeEligible(entityType, scope) {
		return nil, nil
	}
	declared, _, err := activeConfigurationDeclaration(tx, deviceId)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(declared, func(k ConfigurationKey) bool { return k.Key == attrKey }) {
		return nil, nil
	}
	return api.reconcileDeclaredConfiguration(ctx, tx, deviceId, nil, []string{attrKey}, written, admit)
}

func (api *Api) reconcileDeclaredConfiguration(ctx context.Context, tx *gorm.DB, deviceId uint, declared *configurationDeclaration, keys []string, written bool, admit configurationAdmission) (*DeviceConfigurationRevision, error) {
	if err := lockDeviceConfiguration(ctx, tx, deviceId); err != nil {
		return nil, err
	}
	var doc *ConfigurationDocument
	var versionId *uint
	var err error
	if declared == nil {
		doc, versionId, err = computeDeviceConfiguration(tx, deviceId)
	} else {
		// The caller validated against a declaration it read before this lock. A publish
		// that committed since must not be overtaken by a revision built on the old one.
		// readErr, not err: a shadowed err here would hide the document read's
		// failure below from the check after this block, which then dereferences
		// a nil document.
		_, current, readErr := activeConfigurationDeclaration(tx, deviceId)
		if readErr != nil {
			return nil, readErr
		}
		if !sameDeclarationVersion(current, declared.version) {
			return nil, errConfigurationDeclarationMoved
		}
		doc, versionId, err = computeDeclaredConfiguration(tx, deviceId, declared.keys, declared.version)
	}
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if err := validateConfigurationWrite(doc, key, written); err != nil {
			return nil, err
		}
	}
	if len(doc.Canonical) > MaxConfigurationDocumentBytes {
		// A delete can shrink a document still over the cap after a profile change.
		return nil, nil
	}
	if admit != nil {
		latest, err := latestConfigurationRevision(tx, deviceId)
		if err != nil {
			return nil, err
		}
		// An equal-value write can supersede a source. The attribute write
		// already passed admission for that key, and no other value changed.
		if latest != nil && latest.Digest == doc.Digest {
			if len(latest.OutcomeSources) == 0 {
				return nil, nil
			}
		} else if err := admit(tx, doc, latest); err != nil {
			return nil, err
		}
	}
	rev, minted, err := api.mintConfigurationRevision(tx, deviceId, doc, versionId, configurationActor(ctx))
	if err != nil || !minted {
		return nil, err
	}
	return rev, nil
}

// validateConfigurationWrite is shared by preview and committed attribute writes.
func validateConfigurationWrite(doc *ConfigurationDocument, attrKey string, written bool) error {
	if written && slices.Contains(doc.Invalid, attrKey) {
		return &ConfigurationRefusal{Code: CodeConfigurationValueType, Message: fmt.Sprintf(
			"attribute %q is declared as device configuration with a different value type, "+
				"or its value cannot be carried as that type", attrKey)}
	}
	if written && len(doc.Canonical) > MaxConfigurationDocumentBytes {
		return &ConfigurationRefusal{Code: CodeConfigurationTooLarge, Message: fmt.Sprintf(
			"the device's configuration document would be %d bytes, over the %d byte limit",
			len(doc.Canonical), MaxConfigurationDocumentBytes)}
	}
	return nil
}

// previewConfigurationAttribute substitutes the proposed SHARED value in memory.
// It neither writes attributes nor mints or publishes configuration revisions.
func previewConfigurationAttribute(db *gorm.DB, attr *EntityAttribute) error {
	if !configurationScopeEligible(attr.EntityType, attr.Scope) {
		return nil
	}
	declared, _, err := activeConfigurationDeclaration(db, attr.EntityId)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(declared, func(k ConfigurationKey) bool { return k.Key == attr.AttrKey }) {
		return nil
	}
	var attrs []*EntityAttribute
	if err := db.Where("entity_type = ? AND entity_id = ? AND scope = ? AND attr_key <> ?",
		attr.EntityType, attr.EntityId, attr.Scope, attr.AttrKey).Find(&attrs).Error; err != nil {
		return err
	}
	return previewConfigurationDocument(declared, attrs, attr)
}

func previewConfigurationDocument(declared []ConfigurationKey, attrs []*EntityAttribute, attr *EntityAttribute) error {
	doc, err := BuildConfigurationDocument(declared, append(attrs, attr))
	if err != nil {
		return err
	}
	return validateConfigurationWrite(doc, attr.AttrKey, true)
}

// Under lockDeviceConfiguration, match posts to current SHARED heads, even
// after a profile hid and reintroduced a key. Stop does not erase a post.
// The fleet transaction charges its own post only after minting this row.
func configurationOutcomeSources(tx *gorm.DB, deviceId uint, doc *ConfigurationDocument) ([]OutcomeSource, error) {
	var posts []OutcomePost
	err := tx.Select("outcome_posts.line_id, outcome_posts.config_key, outcome_posts.key_generation").
		Joins(`JOIN entity_attribute_generations h ON h.tenant_id = outcome_posts.tenant_id
			AND h.device_id = outcome_posts.incarnation AND h.attr_key = outcome_posts.config_key
			AND h.scope = ? AND h.generation = outcome_posts.key_generation`, string(AttributeScopeShared)).
		Where("outcome_posts.incarnation = ?", deviceId).Find(&posts).Error
	if err != nil {
		return nil, err
	}
	var sources []OutcomeSource
	if len(posts) > 0 {
		keys, err := parseConfigurationDocument(string(doc.Canonical))
		if err != nil {
			return nil, err
		}
		for _, post := range posts {
			if _, present := keys[post.ConfigKey]; present {
				sources = append(sources, OutcomeSource{LineId: post.LineId, ConfigKey: post.ConfigKey, KeyGeneration: post.KeyGeneration})
			}
		}
	}
	state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	if state != nil && state.outcomeSource != nil {
		sources = append(sources, *state.outcomeSource)
	}
	slices.SortFunc(sources, func(a, b OutcomeSource) int { return cmp.Compare(a.LineId, b.LineId) })
	return sources, nil
}

// mintConfigurationRevision appends a revision for doc unless the latest revision already
// carries its digest and sources. The caller holds the device's configuration lock.
func (api *Api) mintConfigurationRevision(tx *gorm.DB, deviceId uint, doc *ConfigurationDocument,
	versionId *uint, actor string) (*DeviceConfigurationRevision, bool, error) {
	latest, err := latestConfigurationRevision(tx, deviceId)
	if err != nil {
		return nil, false, err
	}
	// A profile can hide a key and bring it back, so a new document can hold a setting that an
	// outcome posted earlier, whatever the latest revision and the approved list say. With no
	// approved profile an unchanged document costs no read, and a new one costs one, by index.
	var sources []OutcomeSource
	if len(api.OutcomeProfiles) > 0 || latest == nil || latest.Digest != doc.Digest || len(latest.OutcomeSources) > 0 {
		if sources, err = configurationOutcomeSources(tx, deviceId, doc); err != nil {
			return nil, false, err
		}
	}
	if latest != nil && latest.Digest == doc.Digest && slices.Equal(latest.OutcomeSources, sources) {
		return latest, false, nil
	}
	next := int64(1)
	if latest != nil {
		next = latest.Revision + 1
	}
	rev := &DeviceConfigurationRevision{
		DeviceId:         deviceId,
		Revision:         next,
		ProfileVersionId: versionId,
		Document:         string(doc.Canonical),
		Digest:           doc.Digest,
		Actor:            actor,
		OutcomeSources:   sources,
	}
	if err := tx.Create(rev).Error; err != nil {
		return nil, false, err
	}
	return rev, true, nil
}

// deviceIdByToken resolves a device token in the caller's tenant.
func (api *Api) deviceIdByToken(ctx context.Context, token string) (uint, error) {
	var rows []Device
	if err := api.RDB.DB(ctx).Select("id").Where("token = ?", token).Limit(1).Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, gorm.ErrRecordNotFound
	}
	return rows[0].ID, nil
}

// DeviceConfigurationByToken reads a device's configuration: the latest revision, the
// last report, and the derived pending / stale flags. Nothing is minted by a read.
func (api *Api) DeviceConfigurationByToken(ctx context.Context, deviceToken string) (*DeviceConfiguration, error) {
	deviceId, err := api.deviceIdByToken(ctx, deviceToken)
	if err != nil {
		return nil, err
	}
	db := api.RDB.DB(ctx)
	latest, err := latestConfigurationRevision(db, deviceId)
	if err != nil {
		return nil, err
	}
	var states []DeviceConfigurationState
	if err := db.Where("device_id = ?", deviceId).Limit(1).Find(&states).Error; err != nil {
		return nil, err
	}
	var reported *DeviceConfigurationState
	if len(states) == 1 {
		reported = &states[0]
	}
	doc, _, err := computeDeviceConfiguration(db, deviceId)
	if err != nil {
		return nil, err
	}
	return &DeviceConfiguration{
		Desired:    latest,
		Reported:   reported,
		Pending:    IsPending(latest, reported),
		Stale:      isStale(latest, doc),
		Undeclared: doc.Undeclared,
		Invalid:    doc.Invalid,
	}, nil
}

// isStale: the computed document differs from the latest minted one. With nothing minted,
// an empty document is not stale (there is nothing to deliver) and any other one is.
func isStale(latest *DeviceConfigurationRevision, doc *ConfigurationDocument) bool {
	if latest == nil {
		return string(doc.Canonical) != "{}"
	}
	return latest.Digest != doc.Digest
}

// DeviceConfigurationRevisions pages a device's revisions, newest first. An unknown device
// token is gorm.ErrRecordNotFound.
func (api *Api) DeviceConfigurationRevisions(ctx context.Context, deviceToken string,
	pagination rdb.Pagination) (*DeviceConfigurationRevisionSearchResults, error) {
	deviceId, err := api.deviceIdByToken(ctx, deviceToken)
	if err != nil {
		return nil, err
	}
	results := make([]DeviceConfigurationRevision, 0)
	db, pag := api.RDB.ListOf(ctx, &DeviceConfigurationRevision{}, func(result *gorm.DB) *gorm.DB {
		return result.Where("device_id = ?", deviceId)
	}, pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}
	return &DeviceConfigurationRevisionSearchResults{Results: results, Pagination: pag}, nil
}

// deleteDeviceConfigurationOnTx removes a device's revisions and reported state with it.
func deleteDeviceConfigurationOnTx(tx *gorm.DB, deviceId uint) error {
	if err := tx.Where("device_id = ?", deviceId).Delete(&DeviceConfigurationReport{}).Error; err != nil {
		return err
	}
	if err := tx.Where("device_id = ?", deviceId).Delete(&DeviceConfigurationRevision{}).Error; err != nil {
		return err
	}
	return tx.Where("device_id = ?", deviceId).Delete(&DeviceConfigurationState{}).Error
}
