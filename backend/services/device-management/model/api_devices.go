// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// resolveProfileId maps an optional profile token to a profile id for the
// DeviceType → DeviceProfile reference (ADR-045). A nil/empty token resolves to
// nil (no profile adopted — a valid, capability-limited type); an unknown token
// is a fail-closed error rather than a silently dangling reference.
func (api *Api) resolveProfileId(ctx context.Context, token *string) (*uint, error) {
	if token == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*token)
	if trimmed == "" {
		return nil, nil
	}
	matches, err := api.DeviceProfilesByToken(ctx, []string{trimmed})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: device profile %q", gorm.ErrRecordNotFound, trimmed)
	}
	id := matches[0].ID
	return &id, nil
}

// profileIdForDeviceType resolves a device type's adopted profile id (ADR-045),
// the type → profile hop the capability-resolution path (device → type → profile)
// depends on. Returns (0, false) when the type is unknown or has no profile — a
// valid, capability-limited type whose devices simply have no definitions.
func (api *Api) profileIdForDeviceType(ctx context.Context, deviceTypeId uint) (uint, bool, error) {
	types, err := api.DeviceTypesById(ctx, []uint{deviceTypeId})
	if err != nil {
		return 0, false, err
	}
	if len(types) == 0 || types[0].ProfileId == nil {
		return 0, false, nil
	}
	return *types[0].ProfileId, true, nil
}

// deviceTypeIdsForProfile returns the ids of every device type that adopts the
// given profile (ADR-045). Used to fan cache eviction back out to the type keys the
// ingest path is indexed by when a profile's definitions change.
func (api *Api) deviceTypeIdsForProfile(ctx context.Context, profileId uint) ([]uint, error) {
	var ids []uint
	err := api.RDB.DB(ctx).Model(&DeviceType{}).Where("profile_id = ?", profileId).Pluck("id", &ids).Error
	return ids, err
}

// DeviceTypeCountForProfile returns how many device types currently adopt the
// given profile (ADR-045). A profile is a shared contract, so the authoring UI
// surfaces this to warn that a definition change affects every adopting type.
func (api *Api) DeviceTypeCountForProfile(ctx context.Context, profileId uint) (int32, error) {
	var count int64
	err := api.RDB.DB(ctx).Model(&DeviceType{}).Where("profile_id = ?", profileId).Count(&count).Error
	return int32(count), err
}

// Create a new device type.
func (api *Api) CreateDeviceType(ctx context.Context, request *DeviceTypeCreateRequest) (*DeviceType, error) {
	profileId, err := api.resolveProfileId(ctx, request.ProfileToken)
	if err != nil {
		return nil, err
	}
	windowId, err := api.resolveMaintenanceWindowId(ctx, request.MaintenanceWindowToken)
	if err != nil {
		return nil, err
	}
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	commandChannel, err := normalizeCommandChannel(request.CommandChannel)
	if err != nil {
		return nil, err
	}
	semanticTypes, err := api.semanticTypesOnCreate(ctx, request.SemanticTypes)
	if err != nil {
		return nil, err
	}
	created := &DeviceType{
		TokenReference: rdb.TokenReference{
			Token: request.Token,
		},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		BrandedEntity: rdb.BrandedEntity{
			ImageUrl:        rdb.NullStrOf(request.ImageUrl),
			Icon:            rdb.NullStrOf(request.Icon),
			BackgroundColor: rdb.NullStrOf(request.BackgroundColor),
			ForegroundColor: rdb.NullStrOf(request.ForegroundColor),
			BorderColor:     rdb.NullStrOf(request.BorderColor),
		},
		MetadataEntity: rdb.MetadataEntity{
			Metadata: metadataJSON,
		},
		SemanticTypes:       semanticTypes,
		ProfileId:           profileId,
		MaintenanceWindowId: windowId,
		Manufacturer:        rdb.NullStrOf(request.Manufacturer),
		ModelName:           rdb.NullStrOf(request.Model),
		CommandChannel:      commandChannel,
	}
	if commandChannel.String == CommandChannelHTTPPull && (attributeClaimsEnabled || routeExclusionEnabled) {
		db := api.RDB.DB(ctx)
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := fenceDeviceRoute(tx, RouteHTTPPull); err != nil {
				return err
			}
			if attributeClaimsEnabled {
				if err := api.requireShadowRoute(tx); err != nil {
					return err
				}
			}
			if err := lockAdoptedProfile(tx, profileId, request.ProfileToken); err != nil {
				return err
			}
			return tx.Create(created).Error
		}, fencedTxOptions(db, attributeClaimsEnabled)...)
	} else if profileId != nil {
		db := api.RDB.DB(ctx)
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := lockAdoptedProfile(tx, profileId, request.ProfileToken); err != nil {
				return err
			}
			return tx.Create(created).Error
		}, readCommittedTx(db)...)
	} else {
		err = api.RDB.DB(ctx).Create(created).Error
	}
	if err != nil {
		return nil, err
	}
	return created, nil
}

// lockAdoptedProfile holds the profile a device type is about to name FOR SHARE until the
// write commits (lockDeviceProfileForReference). device_types.profile_id is not a foreign key,
// and the profile was resolved before this transaction: without the lock a profile delete could
// count no type naming it, and commit, in between, and the type would be written naming a
// profile that is gone. The delete takes the profile FOR NO KEY UPDATE before it counts, so it
// waits for this write and then sees the type (ErrEntityInUse), or the write finds the profile
// gone (not found). A nil id adopts no profile and locks nothing.
func lockAdoptedProfile(tx *gorm.DB, profileID *uint, token *string) error {
	if profileID == nil {
		return nil
	}
	named := ""
	if token != nil {
		named = strings.TrimSpace(*token)
	}
	return lockDeviceProfileForReference(tx, *profileID, named)
}

// ErrDeviceTypeProfileMoved is a re-point of a device type whose profile another request changed
// after this one read it. Nothing was written; reread the type and retry.
var ErrDeviceTypeProfileMoved = rdb.NewStaleWriteError("device type")

// ErrDeviceTypeMoved is a re-type of a device whose type, or whose type's profile, another
// request changed after this one read it. Nothing was written; reread the device and retry.
var ErrDeviceTypeMoved = rdb.NewStaleWriteError("device")

// pinDeviceTypeProfile holds the device type FOR SHARE and requires it still to name profile,
// the one the caller has already locked. A device re-type locks the old type's profile in the
// review guard and then lets the device trigger look that profile up again from the type; were
// the type re-pointed in between, the trigger would ask for a profile this transaction never
// ordered while it holds the device, which a concurrent re-point can hold while it waits for
// the device. Holding the type keeps the profile the trigger finds the one already locked, in
// the order a re-point takes them (profile, type, device).
func pinDeviceTypeProfile(tx *gorm.DB, typeID uint, profile *uint) error {
	var pinned []DeviceType
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id", "profile_id").
		Where("id = ?", typeID).Find(&pinned).Error; err != nil {
		return err
	}
	if len(pinned) == 0 {
		return gorm.ErrRecordNotFound
	}
	if !uintPtrEqual(pinned[0].ProfileId, profile) {
		return ErrDeviceTypeMoved
	}
	return nil
}

// retypeSourceGone turns a source type that is not found into ErrDeviceTypeMoved when the device
// is still there on another type: another request moved it and the emptied type was deleted, so
// what the caller named exists and a retry can succeed. Any other error is returned as it is.
func retypeSourceGone(tx *gorm.DB, deviceID, oldTypeID uint, err error) error {
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var current []Device
	if readErr := tx.Select("id", "device_type_id").Where("id = ?", deviceID).Find(&current).Error; readErr != nil {
		return readErr
	}
	if len(current) == 1 && current[0].DeviceTypeId != oldTypeID {
		return ErrDeviceTypeMoved
	}
	return err
}

// Update an existing device type, applying only the fields the caller actually
// sent. The entity is looked up by the `token` ARGUMENT — the request payload no
// longer carries one, so an update cannot move a type's token.
//
// Only named columns are written, so omitted fields retain concurrent edits.
// Explicit null clears a nullable field; an empty request performs no write.
func (api *Api) UpdateDeviceType(ctx context.Context, token string,
	request *DeviceTypeUpdateRequest) (*DeviceType, error) {
	return api.UpdateDeviceTypeWithBreakGlass(ctx, token, request, nil)
}

// UpdateDeviceTypeWithBreakGlass is UpdateDeviceType with the reason a re-point to or from a
// protected device profile is made outside review. The reason is not part of the request:
// it says why this one call bypasses review, not what the type should look like.
func (api *Api) UpdateDeviceTypeWithBreakGlass(ctx context.Context, token string,
	request *DeviceTypeUpdateRequest, breakGlassReason *string) (*DeviceType, error) {
	matches, err := api.DeviceTypesByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	found := matches[0]
	oldProfileId := found.ProfileId

	// The profile hop resolves BEFORE anything is written, so an unknown profile
	// token rejects the whole update rather than half-applying it. An absent
	// profileToken must not re-resolve at all — resolving the type's existing
	// profile token here would turn a rename into a profile re-point whenever the
	// referenced profile had since been deleted.
	profileId := found.ProfileId
	if request.ProfileToken.Set {
		profileId, err = api.resolveProfileId(ctx, request.ProfileToken.Value)
		if err != nil {
			return nil, err
		}
	}

	windowId := found.MaintenanceWindowId
	if request.MaintenanceWindowToken.Set {
		windowId, err = api.resolveMaintenanceWindowId(ctx, request.MaintenanceWindowToken.Value)
		if err != nil {
			return nil, err
		}
	}

	commandChannel := found.CommandChannel
	if request.CommandChannel.Set {
		commandChannel, err = normalizeCommandChannel(request.CommandChannel.Value)
		if err != nil {
			return nil, err
		}
	}

	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata.ApplyTo(dcgraphql.MetadataStr(found.Metadata)))
	if err != nil {
		return nil, err
	}
	semanticTypes, err := api.semanticTypesOnUpdate(ctx, request.SemanticTypes, found.SemanticTypes)
	if err != nil {
		return nil, err
	}
	assignments := map[string]any{}
	if request.Name.Set {
		assignments["name"] = request.Name.ApplyToNullString(found.Name)
	}
	if request.Description.Set {
		assignments["description"] = request.Description.ApplyToNullString(found.Description)
	}
	if request.ImageUrl.Set {
		assignments["image_url"] = request.ImageUrl.ApplyToNullString(found.ImageUrl)
	}
	if request.Icon.Set {
		assignments["icon"] = request.Icon.ApplyToNullString(found.Icon)
	}
	if request.BackgroundColor.Set {
		assignments["background_color"] = request.BackgroundColor.ApplyToNullString(found.BackgroundColor)
	}
	if request.ForegroundColor.Set {
		assignments["foreground_color"] = request.ForegroundColor.ApplyToNullString(found.ForegroundColor)
	}
	if request.BorderColor.Set {
		assignments["border_color"] = request.BorderColor.ApplyToNullString(found.BorderColor)
	}
	if request.Manufacturer.Set {
		assignments["manufacturer"] = request.Manufacturer.ApplyToNullString(found.Manufacturer)
	}
	if request.Model.Set {
		assignments["model"] = request.Model.ApplyToNullString(found.ModelName)
	}
	if request.Metadata.Set {
		assignments["metadata"] = metadataJSON
	}
	if request.SemanticTypes.Set {
		assignments["semantic_types"] = semanticTypes
	}
	// Only a real re-point writes the column; guardProfileBreakGlass then locks the old and the new
	// profile before the write, and refuses a profile that is gone. A restated profile writes
	// nothing: the id resolved before this transaction may name a profile another writer has since
	// re-pointed the type off, and a delete may have removed since.
	repointed := request.ProfileToken.Set && !uintPtrEqual(oldProfileId, profileId)
	if repointed {
		assignments["profile_id"] = profileId
	}
	if request.MaintenanceWindowToken.Set {
		assignments["maintenance_window_id"] = windowId
	}
	if request.CommandChannel.Set {
		assignments["command_channel"] = commandChannel
	}
	if len(assignments) == 0 {
		return found, nil
	}

	onChannel := request.CommandChannel.Set && commandChannel.String == CommandChannelHTTPPull
	db := api.RDB.DB(ctx)
	var txOptions []*sql.TxOptions
	if onChannel {
		txOptions = fencedTxOptions(db, attributeClaimsEnabled)
	}
	err = unitTransaction(db, func(tx *gorm.DB) error {
		if onChannel {
			if err := fenceDeviceRoute(tx, RouteHTTPPull); err != nil {
				return err
			}
			if attributeClaimsEnabled {
				if err := api.requireShadowRoute(tx); err != nil {
					return err
				}
			}
		}
		if repointed {
			var ids []uint
			if oldProfileId != nil {
				ids = append(ids, *oldProfileId)
			}
			if profileId != nil {
				ids = append(ids, *profileId)
			}
			// The old profile may be gone (a reference dangling from an earlier release): moving
			// off it is how that is repaired.
			var gone uint
			if oldProfileId != nil {
				gone = *oldProfileId
			}
			// It takes two profiles in id order, and a tenant purge deletes them in another.
			if err := boundedUnitWrite(tx, func() error {
				return api.guardProfileBreakGlassFrom(ctx, tx, ids, gone, "REPOINT_TYPE", found.Token, breakGlassReason)
			}); err != nil {
				return err
			}
			// The join fence. FOR UPDATE conflicts with the KEY SHARE a device's foreign key takes,
			// a v1.18 insert or re-type included, so no device joins the type before this commits.
			// NOWAIT because profiles are held; the attempt starts again (errDevicesBusy).
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Select("id").First(&DeviceType{}, found.ID).Error; err != nil {
				return err
			}
		}
		// A copy: a refused attempt must not leave its values in found.
		row := *found
		update := rdb.AdvancingFrom(tx, found.UpdatedAt).Model(&row).Omit(clause.Associations).Where("id = ?", found.ID)
		if repointed {
			// Only from the profile the guard above locked. The review trigger locks the type's
			// actual old profile FOR SHARE once it holds the type row; if another re-point moved
			// the type since it was read, that profile is one this transaction never ordered,
			// which a concurrent re-point can hold while it waits for the type. Matching nothing
			// leaves the trigger unfired, and the caller rereads.
			if oldProfileId == nil {
				update = update.Where("profile_id IS NULL")
			} else {
				update = update.Where("profile_id = ?", *oldProfileId)
			}
		}
		res := update.Updates(assignments)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			if repointed {
				var current []DeviceType
				if err := tx.Select("id").Where("id = ?", found.ID).Find(&current).Error; err != nil {
					return err
				}
				if len(current) == 1 {
					return ErrDeviceTypeProfileMoved
				}
			}
			return gorm.ErrRecordNotFound
		}
		if !repointed {
			return nil
		}
		// A re-point moves every device of the type onto another profile, so each one's
		// membership begins NOW — stored in the same transaction as the re-point, because the
		// roster facts below and the detection engine's reconcile both read it back
		// (rosterEntries). UpdateColumn, not Update: a membership change is not an edit of the
		// device, so its updated_at stays.
		//
		// The type is held here, and a tenant purge or a unit writer takes a device before it
		// needs the type or another device. So no device is waited for: one statement takes them
		// all NOWAIT in id order and stamps exactly those it took. None can join meanwhile: the
		// fence above refuses the reference to the type.
		//
		// The time is taken before the statement has the devices, so an enable or a disable can
		// commit a newer one in between. Each row therefore moves strictly past its own instant
		// (nextMembershipInstant), or event-processing would ignore the re-point's fact.
		held := tx.Model(&Device{}).Select("id").Where("device_type_id = ?", found.ID).Order("id").
			Clauses(clause.Locking{Strength: "NO KEY UPDATE", Options: "NOWAIT"})
		var since any = time.Now().UTC().Truncate(time.Microsecond)
		if tx.Dialector.Name() == "postgres" {
			since = gorm.Expr("GREATEST(?::timestamptz, COALESCE(expected_since, created_at) + interval '1 microsecond')", since)
		}
		err := tx.Model(&Device{}).Where("id IN (?)", held).UpdateColumn("expected_since", since).Error
		if rdb.IsLockNotAvailable(err) {
			return errDeviceOfTypeBusy
		}
		return err
	}, txOptions...)
	if errors.Is(err, errDevicesBusy) {
		return nil, ErrDeviceTypeProfileMoved
	}
	if err != nil {
		return nil, staleOnConflict(mapAutomationReviewGuard(err), ErrDeviceTypeProfileMoved)
	}
	// Re-roster POST-COMMIT when the type's adopted profile changed (ADR-051 slice 4c-2):
	// re-pointing a type's profile silently re-binds EVERY device of that type, so the
	// per-device roster rows event-processing armed absence from must follow — otherwise a
	// tenant that adopts a profile onto an existing type (the feature's own migration path)
	// gets zero rostered devices, and a re-point leaves dead-men armed under the old profile.
	// A fan-out over the type's devices is right here: this is a rare admin mutation and the
	// fact is tiny and best-effort — a device missed here is repaired by event-processing's
	// reconcile against this service (at its leadership-term start and every five minutes).
	if repointed {
		api.emitDeviceRosterForType(ctx, found.ID)
	}
	matches, err = api.DeviceTypesById(ctx, []uint{found.ID})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return matches[0], nil
}

// uintPtrEqual reports whether two optional foreign keys name the same profile (both
// nil, or both non-nil and equal) — the "did the adopted profile change" test.
func uintPtrEqual(a, b *uint) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Get device types by id.
func (api *Api) DeviceTypesById(ctx context.Context, ids []uint) ([]*DeviceType, error) {
	return rdb.FindByIds[DeviceType](api.RDB.DB(ctx), ids)
}

// Get device types by token.
func (api *Api) DeviceTypesByToken(ctx context.Context, tokens []string) ([]*DeviceType, error) {
	found := make([]*DeviceType, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// Search for device types that meet criteria.
func (api *Api) DeviceTypes(ctx context.Context, criteria DeviceTypeSearchCriteria) (*DeviceTypeSearchResults, error) {
	if err := validateNameContains(criteria.NameContains); err != nil {
		return nil, err
	}
	results := make([]DeviceType, 0)
	db, pag := api.RDB.ListOf(ctx, &DeviceType{}, func(result *gorm.DB) *gorm.DB {
		return whereNameContains(result, "device_types", criteria.NameContains)
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}

	// Wrap as search results.
	return &DeviceTypeSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// disabledAtOnCreate is the stored form of a create request's enabled flag: NULL (enabled)
// unless the caller sent false, in which case the device is disabled from now. Stored at
// microsecond precision, which is what the column keeps, so the answer a create returns is
// the value a read of it returns.
func disabledAtOnCreate(enabled *bool, now time.Time) sql.NullTime {
	if enabled == nil || *enabled {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: now.UTC().Truncate(time.Microsecond), Valid: true}
}

// applyEnabled applies a partial update's enabled flag to the stored disabled-since
// instant. Omitted leaves it alone and null is refused. Disabling a device that is already
// disabled keeps the instant it was first disabled, so "disabled since" does not move when
// the same request is sent twice.
func applyEnabled(field dcgraphql.OptionalBool, current sql.NullTime, now time.Time) (sql.NullTime, error) {
	enabled, err := field.ApplyToRequired("enabled", !current.Valid)
	if err != nil {
		return current, err
	}
	switch {
	case enabled:
		return sql.NullTime{}, nil
	case current.Valid:
		return current, nil
	default:
		return sql.NullTime{Time: now.UTC().Truncate(time.Microsecond), Valid: true}, nil
	}
}

// Create a new device.
func (api *Api) CreateDevice(ctx context.Context, request *DeviceCreateRequest) (*Device, error) {
	return api.createDevice(ctx, request, 0)
}

func (api *Api) CreateDeviceWithTokenOverride(ctx context.Context, request *DeviceCreateRequest, generation int64) (*Device, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	return api.createDevice(ctx, request, generation)
}

func (api *Api) createDevice(ctx context.Context, request *DeviceCreateRequest, generation int64) (*Device, error) {
	matches, err := api.DeviceTypesByToken(ctx, []string{request.DeviceTypeToken})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	aliases, err := normalizeAliasInputs(aliasListOf(request.Aliases))
	if err != nil {
		return nil, err
	}
	created := &Device{
		TokenReference: rdb.TokenReference{
			Token: request.Token,
		},
		ExternalReference: rdb.ExternalReference{
			ExternalId: rdb.NullStrOf(request.ExternalId),
		},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		MetadataEntity: rdb.MetadataEntity{
			Metadata: metadataJSON,
		},
		DeviceTypeId:    matches[0].ID,
		DeviceType:      matches[0],
		DisabledAt:      disabledAtOnCreate(request.Enabled, time.Now()),
		StateGeneration: newStateGeneration(),
	}
	// A device created behind a gateway is checked and inserted in ONE transaction holding the
	// gateway's row lock, the lock AssignDeviceGateway and DeleteDevice take: checked outside it,
	// a gateway put behind another gateway, or deleted, in between would leave the new device two
	// levels deep or naming a gateway that is gone.
	var change membershipChange
	initial := *created
	var profileID, gatewayID uint
	err = unitTransaction(api.RDB.DB(ctx), func(tx *gorm.DB) error {
		*created = initial
		// An earmark is checked and its profile locked BEFORE the device is inserted (see
		// lockEarmarkProfiles for why the order matters).
		if token := earmarkToken(request.ProvisioningProfileToken); token != "" {
			profile, err := lockEarmarkProfile(tx, token, matches[0])
			if err != nil {
				return err
			}
			if profileID != 0 && profileID != profile.ID {
				return rdb.NewStaleWriteError("provisioning profile")
			}
			profileID = profile.ID
			// A certificate profile's devices carry the token derived from their external id.
			if created.Token, err = x509EarmarkToken(profile, created.Token, request.ExternalId); err != nil {
				return err
			}
			id := profile.ID
			created.ExpectedProvisioningProfileId = &id
		}
		if err := api.checkDeviceTokenOnTx(tx, "", created.Token, generation, ""); err != nil {
			return err
		}
		// Bounded: a token recovery holds the token's tombstone by now, and a tenant purge locks
		// the devices before it deletes tombstones.
		var gatewayId *uint
		if err := boundedUnitWrite(tx, func() (err error) {
			gatewayId, err = gatewayForNewDevice(tx, created.Token, request.GatewayToken, profileID != 0)
			return err
		}); err != nil {
			return err
		}
		if gatewayId != nil {
			if gatewayID != 0 && gatewayID != *gatewayId {
				return rdb.NewStaleWriteError("gateway")
			}
			gatewayID = *gatewayId
		}
		created.GatewayId = gatewayId
		// The type was read before this transaction, so the association is a copy: written
		// back, a type deleted meanwhile would be inserted again, past every check a type write
		// makes. The foreign key refuses the device instead.
		if err := boundedUnitWrite(tx, func() error { return tx.Omit(clause.Associations).Create(created).Error }); err != nil {
			return mapTokenQuarantineError(created.Token, err)
		}
		// The aliases land with the device or not at all: an alias another device holds fails
		// the whole create (CONFLICT) rather than leaving a device a sender cannot find.
		// Bounded: the alias index can make this wait while the gateway is held.
		if err := boundedUnitWrite(tx, func() error { return insertAliasesOnTx(tx, created.ID, aliases) }); err != nil {
			return err
		}
		change, err = api.enrollNewEntitiesOnTx(ctx, tx, "device", []uint{created.ID})
		if err != nil {
			return err
		}
		return queueAccessChangeOnTx(tx, "device", created.ID, change)
	})
	if err != nil {
		return nil, err
	}
	if generation != 0 {
		api.invalidateDeviceGeneration(created.TenantId, created.Token)
	}
	// Roster the new device with event-processing (ADR-051 slice 4c-2), POST-COMMIT and
	// best-effort, so the DETECT engine can arm absence for it even if it never reports.
	// The entry is read back (rosterEntries): the profile its just-bound type adopts, and
	// expected-since = the row's creation time (the dead-man clock base). A resolution/emit
	// failure never fails the create — the device is durable; a missed roster fact is repaired
	// by event-processing's reconcile against this service (at its leadership-term start and
	// every five minutes).
	api.emitDeviceRosterForDevice(ctx, created, false)
	api.afterMembershipRecompute(ctx, "device", created.ID, change)
	return created, nil
}

// CreateDevices creates many devices in one transaction, so a bulk provisioning
// (a whole fleet) either fully applies or not at all — the same all-or-nothing
// contract CreateEntityRelationships gives bulk assignment. Each request's device
// type is resolved from its token like the single create, but the DISTINCT types
// are resolved once up front rather than once per device, so provisioning N
// devices of one type does one type lookup, not N.
//
// The device-roster emits (ADR-051 slice 4c-2) happen AFTER the transaction
// commits, one per created device, matching the single create's post-commit
// best-effort contract: a roster failure never rolls back a durable device, and a
// missed roster fact is repaired by event-processing's reconcile against this
// service. Emitting inside the transaction would publish a roster fact for a device
// a later request in the same batch could still roll back.
func (api *Api) CreateDevices(ctx context.Context, requests []*DeviceCreateRequest) ([]*Device, error) {
	if len(requests) == 0 {
		return []*Device{}, nil
	}

	// Resolve each distinct device-type token once. An unknown type fails the
	// whole batch (fail-closed) rather than silently dropping the devices that
	// referenced it — the transaction below makes that all-or-nothing.
	typesByToken := make(map[string]*DeviceType)
	distinct := make([]string, 0)
	for _, request := range requests {
		if _, ok := typesByToken[request.DeviceTypeToken]; !ok {
			typesByToken[request.DeviceTypeToken] = nil
			distinct = append(distinct, request.DeviceTypeToken)
		}
	}
	matches, err := api.DeviceTypesByToken(ctx, distinct)
	if err != nil {
		return nil, err
	}
	for _, m := range matches {
		typesByToken[m.Token] = m
	}

	// Convert every row's metadata BEFORE the transaction opens, for the same reason the
	// device types are resolved up here: a bad row is a property of the request, and a
	// request that cannot succeed should not first insert N-1 rows and roll them back. It
	// also means the refusal names the offending device without the caller having to
	// correlate it against a transaction that left nothing behind.
	metadataByIndex := make([]*datatypes.JSON, len(requests))
	for i, request := range requests {
		metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
		if err != nil {
			return nil, fmt.Errorf("device %q: %w", request.Token, err)
		}
		metadataByIndex[i] = metadataJSON
	}
	aliasesByIndex := make([][]DeviceAliasInput, len(requests))
	for i, request := range requests {
		aliases, err := normalizeAliasInputs(aliasListOf(request.Aliases))
		if err != nil {
			return nil, fmt.Errorf("device %q: %w", request.Token, err)
		}
		aliasesByIndex[i] = aliases
	}

	created := make([]*Device, 0, len(requests))
	var change membershipChange
	ids := make([]uint, 0, len(requests))
	now := time.Now()
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// The profiles the batch earmarks for are locked once, before any device is inserted.
		earmarkTokens := make([]string, 0)
		for _, request := range requests {
			if token := earmarkToken(request.ProvisioningProfileToken); token != "" && !slices.Contains(earmarkTokens, token) {
				earmarkTokens = append(earmarkTokens, token)
			}
		}
		earmarkProfiles, err := lockEarmarkProfiles(tx, earmarkTokens)
		if err != nil {
			return err
		}
		planned := make([]*Device, 0, len(requests))
		tokens := make([]string, 0, len(requests))
		for i, request := range requests {
			dt := typesByToken[request.DeviceTypeToken]
			if dt == nil {
				return fmt.Errorf("device type %q: %w", request.DeviceTypeToken, gorm.ErrRecordNotFound)
			}
			var earmarkId *uint
			deviceToken := request.Token
			if token := earmarkToken(request.ProvisioningProfileToken); token != "" {
				if err := checkEarmark(token, earmarkProfiles[token], dt.ID, dt.Token); err != nil {
					return fmt.Errorf("device %q: %w", request.Token, err)
				}
				id := earmarkProfiles[token].ID
				earmarkId = &id
				// A certificate profile's devices carry the token derived from their external id.
				if deviceToken, err = x509EarmarkToken(earmarkProfiles[token], request.Token, request.ExternalId); err != nil {
					return fmt.Errorf("device %q: %w", request.Token, err)
				}
			}
			metadataJSON := metadataByIndex[i]
			device := &Device{
				TokenReference:    rdb.TokenReference{Token: deviceToken},
				ExternalReference: rdb.ExternalReference{ExternalId: rdb.NullStrOf(request.ExternalId)},
				NamedEntity: rdb.NamedEntity{
					Name:        rdb.NullStrOf(request.Name),
					Description: rdb.NullStrOf(request.Description),
				},
				MetadataEntity: rdb.MetadataEntity{Metadata: metadataJSON},
				// Set the FK by id (not the association) so a bulk create of N
				// devices sharing a type does not re-touch device_types per row.
				DeviceTypeId:    dt.ID,
				DisabledAt:      disabledAtOnCreate(request.Enabled, now),
				StateGeneration: newStateGeneration(),

				ExpectedProvisioningProfileId: earmarkId,
			}
			planned = append(planned, device)
			tokens = append(tokens, device.Token)
		}
		slices.Sort(tokens)
		for _, token := range slices.Compact(tokens) {
			if err := api.checkDeviceTokenOnTx(tx, "", token, 0, ""); err != nil {
				return err
			}
		}
		// Claim each unique index in one order across the whole batch. A
		// transaction blocked on an external ID has not claimed any aliases.
		insertOrder := slices.Clone(planned)
		slices.SortStableFunc(insertOrder, func(a, b *Device) int {
			return strings.Compare(a.ExternalId.String, b.ExternalId.String)
		})
		for _, device := range insertOrder {
			if err := tx.Create(device).Error; err != nil {
				return mapTokenQuarantineError(device.Token, err)
			}
		}
		var claims []DeviceAlias
		for i, device := range planned {
			for _, alias := range aliasesByIndex[i] {
				claims = append(claims, DeviceAlias{DeviceId: device.ID, Scheme: alias.Scheme, Value: alias.Value})
			}
			device.DeviceType = typesByToken[requests[i].DeviceTypeToken]
			created = append(created, device)
			ids = append(ids, device.ID)
		}
		slices.SortFunc(claims, func(a, b DeviceAlias) int {
			return cmp.Or(strings.Compare(a.Scheme, b.Scheme), strings.Compare(a.Value, b.Value))
		})
		for _, claim := range claims {
			if err := tx.Create(&claim).Error; err != nil {
				return err
			}
		}
		for _, claim := range claims {
			if err := clearSightingsOnTx(tx, []DeviceAliasInput{{Scheme: claim.Scheme, Value: claim.Value}}); err != nil {
				return err
			}
		}
		change, err = api.enrollNewEntitiesOnTx(ctx, tx, "device", ids)
		if err != nil {
			return err
		}
		if change.access {
			_, err = queueOwnershipOnTx(tx, ids)
		}
		return err
	})
	if err != nil {
		return nil, err
	}

	// Post-commit, best-effort roster emit (see the doc comment). The entries are read
	// back in chunks, so a 1000-device batch is a couple of joined reads after the
	// transaction rather than a lookup per device.
	if change.touched {
		api.evictMemberships(ctx, "device", ids)
	}
	api.emitDeviceRosterBatch(ctx, created)
	return created, nil
}

// rosterEmitChunk bounds the id list of one read-back in emitDeviceRosterBatch, so a bulk
// create of MaxBulkDeviceCount devices is a handful of statements with bounded parameter lists.
const rosterEmitChunk = 500

// emitDeviceRosterBatch emits a device-roster fact (ADR-051 slice 4c-2) for every
// device in a bulk create, POST-COMMIT and best-effort — semantically identical to
// emitDeviceRosterForDevice per device, but reading the entries back a chunk at a time
// rather than one device at a time. A nil publisher short-circuits before any read. A read
// error skips that chunk's devices; each is repaired by event-processing's reconcile
// against this service, exactly like the single-device path.
func (api *Api) emitDeviceRosterBatch(ctx context.Context, devices []*Device) {
	if api.DeviceRosterPublisher == nil {
		return // no publisher wired: skip the read-back entirely
	}
	for start := 0; start < len(devices); start += rosterEmitChunk {
		end := min(start+rosterEmitChunk, len(devices))
		ids := make([]uint, 0, end-start)
		for _, d := range devices[start:end] {
			ids = append(ids, d.ID)
		}
		if !api.emitRosterEntries(ctx, false, func(q *gorm.DB) *gorm.DB { return q.Where("devices.id IN ?", ids) },
			"devices", fmt.Sprintf("%d created devices", len(ids))) {
			if skipped := len(devices) - end; skipped > 0 {
				log.Warn().Int("skipped", skipped).
					Msg("Not announcing the rest of a bulk create on the roster after a refused publish; the detection engine's reconcile rosters them.")
			}
			return
		}
	}
}

// emitRosterEntries reads roster entries back through rosterEntries — the query the detection
// engine's reconcile reads, so the fact and the repair cannot disagree — and emits one fact per
// device. A read error is logged and swallowed (what names the skipped devices for the log).
//
// 🔴 IT STOPS AT THE FIRST PUBLISH REFUSED WHILE THE BROKER CONNECTION IS DOWN
// (ErrRosterBrokerUnreachable), and reports false. The facts are sent one after another on the
// caller's request, and each publish the broker does not answer waits out the publish ceiling
// (5 s). A type re-point or a bulk create of a thousand devices made while the broker was
// unreachable therefore held its caller for over an hour, for facts the broker was refusing
// anyway. With the connection down every later publish is refused too, so stopping drops nothing
// that carrying on would have delivered; what the refused facts would have said is left to
// event-processing's reconcile, exactly as before. A refusal on a LIVE connection may be
// transient, so the fan-out carries on past it: skipping the facts after it could drop ones that
// would have been delivered, and the reconcile does not repair everything a roster fact carries
// (a re-dated membership under an unchanged profile, or a disabled create seen by a
// command-delivery that runs with no sync source). A read error reports true, since nothing was
// refused.
func (api *Api) emitRosterEntries(ctx context.Context, enabledTransition bool, where func(*gorm.DB) *gorm.DB, key, what string) bool {
	entries, err := api.rosterEntries(ctx, where)
	if err != nil {
		log.Error().Err(err).Str(key, what).
			Msg("Unable to read device roster entries; skipping roster emit (the detection engine's reconcile repairs it).")
		return true
	}
	for i, e := range entries {
		if err := api.emitDeviceRoster(ctx, &DeviceRosterEvent{
			DeviceToken:       e.DeviceToken,
			ProfileToken:      e.ProfileToken,
			ExpectedSince:     e.ExpectedSince,
			Disabled:          e.Disabled,
			Enabled:           enabledTransition && !e.Disabled,
			DeviceIncarnation: uint64(e.DeviceId),
			StateGeneration:   &e.StateGeneration,
		}); errors.Is(err, ErrRosterBrokerUnreachable) {
			if skipped := len(entries) - i - 1; skipped > 0 {
				log.Warn().Err(err).Str(key, what).Int("skipped", skipped).
					Msg("Not announcing the remaining devices on the roster after a refused publish; the detection engine's reconcile rosters them.")
			}
			return false
		}
	}
	return true
}

// CreateDevicesFromTemplate renders a bulk request's templates into concrete
// device create requests and creates them transactionally (CreateDevices). The
// render + validate step is pure (expandBulkDeviceRequest) and fails the whole
// call before any write if the request is malformed — count out of range, a
// token template that would not vary per device, or a rendered token that breaks
// the grammar or collides within the batch.
func (api *Api) CreateDevicesFromTemplate(ctx context.Context, request *DeviceBulkCreateRequest) ([]*Device, error) {
	requests, err := expandBulkDeviceRequest(request)
	if err != nil {
		return nil, err
	}
	return api.CreateDevices(ctx, requests)
}

// expandBulkDeviceRequest renders a DeviceBulkCreateRequest into per-device create
// requests. Pure (no DB, no clock) so it is exhaustively unit-testable: the only
// randomness is the external-id "{random}" substitution, and a caller that needs
// determinism simply omits it. It rejects, fail-closed:
//   - a count below 1 or above MaxBulkDeviceCount;
//   - an empty tokenTemplate, or one with no index placeholder (every device would
//     render the same token and collide on the unique key — caught here with a
//     clear message rather than as an opaque duplicate-key error mid-transaction);
//   - a rendered token that violates the global token grammar;
//   - a rendered token that repeats within the batch (belt-and-braces alongside the
//     index-placeholder check — e.g. a pathological template).
func expandBulkDeviceRequest(request *DeviceBulkCreateRequest) ([]*DeviceCreateRequest, error) {
	if request == nil {
		return nil, fmt.Errorf("bulk create request is required")
	}
	count := int(request.Count)
	if count < 1 {
		return nil, fmt.Errorf("count must be at least 1")
	}
	if count > MaxBulkDeviceCount {
		return nil, fmt.Errorf("count %d exceeds the maximum of %d devices per bulk create", count, MaxBulkDeviceCount)
	}
	if strings.TrimSpace(request.TokenTemplate) == "" {
		return nil, fmt.Errorf("tokenTemplate is required")
	}
	// Bound every template's length and pad width BEFORE rendering anything: an
	// unbounded "{n:0Wd}" pad renders a megabyte per placeholder, which across a
	// 1000-device batch is a memory-amplification DoS on this shared service. "{random}"
	// is only meaningful for external ids (a fresh business id per device); in a token
	// or name template it is left literal, so reject it there rather than silently
	// storing "{random}" or failing the token grammar with a confusing message.
	if err := core.ValidateTemplate(request.TokenTemplate); err != nil {
		return nil, fmt.Errorf("tokenTemplate: %w", err)
	}
	if strings.Contains(request.TokenTemplate, "{random}") {
		return nil, fmt.Errorf("tokenTemplate must not use {random}; a token must be reproducible — use {n} or {n:0Wd}")
	}
	if !core.HasIndexPlaceholder(request.TokenTemplate) {
		return nil, fmt.Errorf("tokenTemplate %q must contain an index placeholder ({n} or {n:0Wd}) so each device gets a distinct token", request.TokenTemplate)
	}
	if request.NameTemplate != nil {
		if err := core.ValidateTemplate(*request.NameTemplate); err != nil {
			return nil, fmt.Errorf("nameTemplate: %w", err)
		}
		if strings.Contains(*request.NameTemplate, "{random}") {
			return nil, fmt.Errorf("nameTemplate must not use {random}; it is only meaningful for external ids")
		}
	}
	if request.ExternalIdTemplate != nil {
		if err := core.ValidateTemplate(*request.ExternalIdTemplate); err != nil {
			return nil, fmt.Errorf("externalIdTemplate: %w", err)
		}
	}
	// A provided external-id template must VARY per device when creating more than
	// one: devices carry a per-tenant unique index on external_id (partial, non-null),
	// so a fixed external-id would render N identical ids and the whole batch would
	// fail on the unique constraint deep in the transaction. Catch it here with a
	// clear message. "{random}" counts as varying (a fresh id per device); an index
	// placeholder counts; a literal string does not. A single device (count == 1) may
	// carry any fixed external id.
	if request.ExternalIdTemplate != nil {
		ext := strings.TrimSpace(*request.ExternalIdTemplate)
		varying := core.HasIndexPlaceholder(ext) || strings.Contains(ext, "{random}")
		if ext != "" && count > 1 && !varying {
			return nil, fmt.Errorf("externalIdTemplate %q must vary per device (include {n}, {n:0Wd} or {random}) when creating more than one device, since external ids are unique per tenant", ext)
		}
	}

	// Indices are 1-based. A start below 1 is rejected rather than rendered: a
	// negative index pads differently than a client preview expects ("%0*d" places
	// the sign before the zero padding) and a zero/negative index is not a
	// meaningful device number.
	start := 1
	if request.StartIndex != nil {
		start = int(*request.StartIndex)
	}
	if start < 1 {
		return nil, fmt.Errorf("startIndex must be at least 1")
	}

	out := make([]*DeviceCreateRequest, 0, count)
	seen := make(map[string]bool, count)
	for k := 0; k < count; k++ {
		i := start + k
		token := core.RenderTemplate(request.TokenTemplate, i, nil)
		if err := core.ValidateToken(token); err != nil {
			return nil, fmt.Errorf("rendered token at index %d: %w", i, err)
		}
		if seen[token] {
			return nil, fmt.Errorf("rendered token %q is not unique across the batch", token)
		}
		seen[token] = true

		dr := &DeviceCreateRequest{
			Token:           token,
			DeviceTypeToken: request.DeviceTypeToken,
			Metadata:        request.Metadata,
		}
		if request.NameTemplate != nil {
			name := core.RenderTemplate(*request.NameTemplate, i, nil)
			// Rendered values must fit their storage columns (name size:128,
			// external_id size:256) — checked here so an over-long render is a clear
			// per-index error, not a truncation or an opaque DB failure mid-batch.
			if len(name) > maxDeviceNameLen {
				return nil, fmt.Errorf("rendered name at index %d is %d characters, exceeding the maximum of %d", i, len(name), maxDeviceNameLen)
			}
			dr.Name = &name
		}
		if request.ExternalIdTemplate != nil {
			ext := core.RenderTemplate(*request.ExternalIdTemplate, i, core.RandomHexToken)
			if len(ext) > maxDeviceExternalIdLen {
				return nil, fmt.Errorf("rendered external id at index %d is %d characters, exceeding the maximum of %d", i, len(ext), maxDeviceExternalIdLen)
			}
			dr.ExternalId = &ext
		}
		out = append(out, dr)
	}
	return out, nil
}

// Storage-column bounds for rendered device fields (rdb.NamedEntity.Name is
// size:128, rdb.ExternalReference.ExternalId is size:256). Mirrored here so a
// bulk render that would overflow a column fails with a clear per-index error
// instead of a truncation or an opaque driver error inside the transaction.
const (
	maxDeviceNameLen       = 128
	maxDeviceExternalIdLen = 256
)

// emitDeviceRosterForDevice emits a device-roster fact for one device (ADR-051 slice 4c-2),
// read back through rosterEntries: the stable token of the profile its type adopts, and the
// base of the never-reported dead-man clock — the device's creation time, or the moment its
// current membership began when a re-type stored one (an old device re-typed into a profile
// whose absence rule was published long ago must get a fresh timeout of grace, not an instant
// fire: the fleet-burst the grace-period base exists to prevent). Best-effort: a read error is
// logged and swallowed rather than failing the caller's already-committed write — the roster is
// a convenience projection, never the source of truth.
func (api *Api) emitDeviceRosterForDevice(ctx context.Context, device *Device, enabledTransition bool) {
	if api.DeviceRosterPublisher == nil {
		return // no publisher wired: skip the read-back entirely
	}
	api.emitRosterEntries(ctx, enabledTransition, func(q *gorm.DB) *gorm.DB { return q.Where("devices.id = ?", device.ID) },
		"device", device.Token)
}

// emitDeviceRosterForType fans a device-roster fact out to every device of a type after
// the type's adopted profile changed (ADR-051 slice 4c-2), so the roster's device→profile
// binding follows a type re-point. UpdateDeviceType stored expected_since = the re-point on
// every device of the type in the same transaction: the membership under the new profile
// begins there, so each device gets a fresh timeout of grace before absence can fire. The
// entries are read back through rosterEntries. Best-effort like the per-device path — a read
// error is logged and skipped, and event-processing's reconcile against this service repairs
// any device missed here.
func (api *Api) emitDeviceRosterForType(ctx context.Context, deviceTypeId uint) {
	if api.DeviceRosterPublisher == nil {
		return
	}
	api.emitRosterEntries(ctx, false, func(q *gorm.DB) *gorm.DB { return q.Where("devices.device_type_id = ?", deviceTypeId) },
		"deviceType", strconv.FormatUint(uint64(deviceTypeId), 10))
}

// Update an existing device, applying only the fields the caller actually sent.
//
// Only named columns are written; omitted fields stay untouched even when
// another writer changes them after the read.
//
// The device is located by the `token` ARGUMENT. It used to be located by
// request.Token with the argument ignored outright, so a caller who named one
// device in the argument and another in the payload silently updated the second and
// got a 200 for it. The payload no longer carries a token at all.
func (api *Api) UpdateDevice(ctx context.Context, token string, request *DeviceUpdateRequest) (*Device, error) {
	return api.UpdateDeviceWithBreakGlass(ctx, token, request, nil)
}

// UpdateDeviceWithBreakGlass is UpdateDevice with the reason a device is moved out of a type
// bound to a protected device profile outside review.
func (api *Api) UpdateDeviceWithBreakGlass(ctx context.Context, token string, request *DeviceUpdateRequest, breakGlassReason *string) (*Device, error) {
	lock := api.replayDeviceLock.Load()
	if lock == nil || !request.Enabled.Set {
		return api.updateDevice(ctx, token, request, breakGlassReason)
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	var device *Device
	err := (*lock)(ctx, messaging.ReplayDeviceLock(tenant, token), func(locked context.Context) error {
		var err error
		device, err = api.updateDevice(locked, token, request, breakGlassReason)
		return err
	})
	return device, err
}

func (api *Api) updateDevice(ctx context.Context, token string, request *DeviceUpdateRequest, breakGlassReason *string) (*Device, error) {
	matches, err := api.deviceRowsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	matches = api.withOptionalESIM(ctx, matches)
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	updated := matches[0]
	oldTypeId := updated.DeviceTypeId

	// The type hop resolves BEFORE anything is written, so an unknown device type
	// refuses the WHOLE update rather than applying the fields it liked first. The
	// nil guard is not decoration: the preload comes back nil for a dangling FK, and
	// the comparison this replaces dereferenced it unconditionally.
	currentTypeToken := ""
	if updated.DeviceType != nil {
		currentTypeToken = updated.DeviceType.Token
	}
	retypeTo, retyped, err := resolveRequiredTypeRef(request.DeviceTypeToken, currentTypeToken, "deviceTypeToken")
	if err != nil {
		return nil, err
	}
	if retyped {
		types, err := api.DeviceTypesByToken(ctx, []string{retypeTo})
		if err != nil {
			return nil, err
		}
		if len(types) == 0 {
			return nil, gorm.ErrRecordNotFound
		}
		updated.DeviceType = types[0]
		// The FK is set explicitly for the named-column update and for the
		// post-commit roster resolve below, which reads DeviceTypeId directly.
		updated.DeviceTypeId = types[0].ID
	}

	if proposed := request.ExternalId.ApplyToNullString(updated.ExternalId); proposed != updated.ExternalId {
		// A device earmarked for a certificate profile has the token derived from its external id,
		// which is the certificate common name; changing the one would orphan the other.
		if err := api.refuseExternalIdChangeUnderCertificateEarmark(ctx, updated); err != nil {
			return nil, err
		}
	}
	updated.ExternalId = request.ExternalId.ApplyToNullString(updated.ExternalId)
	updated.Name = request.Name.ApplyToNullString(updated.Name)
	updated.Description = request.Description.ApplyToNullString(updated.Description)
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata.ApplyTo(dcgraphql.MetadataStr(updated.Metadata)))
	if err != nil {
		return nil, err
	}
	updated.Metadata = metadataJSON
	// The alias set is validated before anything is written, like the type hop above: a bad
	// alias refuses the WHOLE update.
	var aliases []DeviceAliasInput
	aliasesSet := false
	if proposed, set := request.Aliases.ApplyTo(); set {
		if aliases, err = normalizeAliasInputs(proposed); err != nil {
			return nil, err
		}
		aliasesSet = true
	}
	now := time.Now()
	disabledAt, err := applyEnabled(request.Enabled, updated.DisabledAt, now)
	if err != nil {
		return nil, err
	}
	// An enable or a disable changes what the detection engine expects of the device: a
	// disabled device is rostered with no profile so no absence rule raises "device silent"
	// for the traffic it is refused (rosterEntries), and an enabled one is rostered under its
	// profile again. Disabling a device that is already disabled changes nothing.
	//
	// Known and accepted: `toggled` is decided from the unlocked read, so an enable/disable that races
	// an opposite toggle can skip the expected_since stamp and the post-enable publish for this call.
	// disabled_at itself is written from the request, so the stored state is never wrong; only the
	// roster nudge and the configuration resend are, and the next reconcile repairs them.
	toggled := disabledAt.Valid != updated.DisabledAt.Valid
	updated.DisabledAt = disabledAt
	// After a re-type or a toggle the membership of the (possibly new) profile begins now, and it
	// is STORED with it, by the transaction below: the roster fact and the detection engine's
	// reconcile both read it back. After an enable it is the base of a fresh grace window.

	// expected_since is written only by a re-type or an enable/disable. Otherwise it is omitted, because
	// `updated` was loaded before this Save: writing it whole would let an edit racing a
	// concurrent re-point of the device's type (UpdateDeviceType stamps expected_since on
	// every device of the type) put the stale membership instant back, and the roster page
	// would then disagree with the fact that re-point emitted.
	//
	// disabled_at is written only by an update that names `enabled`, for the same reason:
	// a rename racing a disable would otherwise write back the enabled state it loaded and
	// silently re-enable a device an operator had just quarantined.
	//
	// gateway_id is NEVER written here: AssignDeviceGateway and ClearDeviceGateway are its only
	// writers, under a row lock. Written whole, an edit racing a clear would put the gateway it
	// loaded back, and a gateway an operator had just taken a device away from would speak for
	// it again with nothing recording that it had been re-granted.
	//
	// expected_provisioning_profile_id is NEVER written here either: the earmark is set at creation,
	// and a profile's delete clears it in the database (ON DELETE SET NULL). Written whole, an
	// edit that loaded the device before the profile was deleted would write back an earmark for
	// a profile that no longer exists, and be refused by the constraint for it.
	assignments := map[string]any{}
	if request.ExternalId.Set {
		assignments["external_id"] = updated.ExternalId
	}
	if request.Name.Set {
		assignments["name"] = updated.Name
	}
	if request.Description.Set {
		assignments["description"] = updated.Description
	}
	if request.Metadata.Set {
		assignments["metadata"] = updated.Metadata
	}
	if retyped {
		assignments["device_type_id"] = updated.DeviceTypeId
	}
	if request.Enabled.Set {
		assignments["disabled_at"] = updated.DisabledAt
		assignments["state_generation"] = gorm.Expr("COALESCE(state_generation, 0) + 1")
	}
	// The row and its alias set are written in ONE transaction, so an alias another device holds
	// (CONFLICT) refuses the whole update rather than applying the fields it liked first.
	storedDisabled := false
	if err := unitTransaction(api.RDB.DB(ctx), func(tx *gorm.DB) error {
		if retyped && !api.skipReviewGuardForOldPodTest {
			var oldType DeviceType
			if err := tx.First(&oldType, oldTypeId).Error; err != nil {
				return retypeSourceGone(tx, updated.ID, oldTypeId, err)
			}
			if oldType.ProfileId != nil {
				// The profile may be gone: the type was re-pointed since and the profile deleted,
				// which the pin below refuses as stale, or the type names a dead profile, which
				// must not keep its devices.
				if err := api.guardProfileBreakGlassFrom(ctx, tx, []uint{*oldType.ProfileId}, *oldType.ProfileId, "MOVE_DEVICE", updated.Token, breakGlassReason); err != nil {
					return err
				}
			}
			if err := pinDeviceTypeProfile(tx, oldTypeId, oldType.ProfileId); err != nil {
				return retypeSourceGone(tx, updated.ID, oldTypeId, err)
			}
			// The device comes after the type, and a tenant purge takes them the other way round.
			if err := lockHeldParentRow[Device](tx, updated.ID, "NO KEY UPDATE", errDeviceBusy); err != nil {
				return err
			}
		}

		if retyped || toggled {
			// The membership instant is taken here, on every attempt and with the device held: an
			// instant from before a wait or a retry could be older than one another re-type or
			// toggle committed meanwhile, and event-processing would ignore this one's roster fact.
			var held Device
			if err := tx.Clauses(clause.Locking{Strength: unitLockStrength}).Select("id", "created_at", "expected_since").
				First(&held, updated.ID).Error; err != nil {
				return err
			}
			updated.ExpectedSince = sql.NullTime{Time: nextMembershipInstant(&held, time.Now()), Valid: true}
			assignments["expected_since"] = updated.ExpectedSince
		}
		if len(assignments) == 0 && aliasesSet {
			// No UPDATE takes the device row's lock, and the alias replacement is serialized by it.
			if err := lockDeviceRow(tx, updated.ID); err != nil {
				return err
			}
		}
		if len(assignments) != 0 {
			write := func() error {
				row := *updated
				update := rdb.AdvancingFrom(tx, updated.UpdatedAt).Model(&row).Omit(clause.Associations).
					Where("id = ?", updated.ID)
				if retyped {
					// Only from the type pinned above: the device trigger looks the profile up from the
					// device's actual old type, and one another re-type moved it to is not pinned.
					update = update.Where("device_type_id = ?", oldTypeId)
				}
				res := update.Updates(assignments)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 0 {
					return nil
				}
				if retyped {
					var current []Device
					if err := tx.Select("id").Where("id = ?", updated.ID).Find(&current).Error; err != nil {
						return err
					}
					if len(current) == 1 {
						return ErrDeviceTypeMoved
					}
				}
				return gorm.ErrRecordNotFound
			}
			if retyped || request.ExternalId.Set {
				if err := boundedUnitWrite(tx, write); err != nil {
					return err
				}
			} else if err := write(); err != nil {
				return err
			}
		}
		// 🔴 THE KICK IS RECORDED WITH THE DISABLE, in this transaction, the way a trust anchor's
		// is: a kick that could not be confirmed after the commit is then retried by the background
		// drain, not only by an operator who repeats the call. A disabled device's events are
		// refused anyway (resolve_device_disabled_total), but its session is the only thing that
		// still shows it connected and the only way its commands and configuration channel stay
		// open. Re-enabling clears the debt: it would otherwise end the session of a device that
		// has just reconnected.
		//
		// 🔴 DECIDED FROM THE ROW AS STORED, UNDER THE LOCK THE SAVE JUST TOOK, not from the copy
		// read before the transaction: a metadata edit that read the device disabled must not queue
		// a debt for one that was enabled in between (the save omits DisabledAt, so the stored value
		// is the other request's), and an enable whose read was stale must still clear the debt.
		// The debt is cleared whenever the call asked to enable, kicker wired or not: a process
		// restarted without the callout must not leave a row for one that has it to act on later.
		var stored []sql.NullTime
		if err := tx.Model(&Device{}).Where("id = ?", updated.ID).Pluck("disabled_at", &stored).Error; err != nil {
			return err
		}
		storedDisabled = len(stored) == 1 && stored[0].Valid
		if storedDisabled || request.Enabled.Set {
			if err := api.syncDeviceKickOnTx(tx, updated, storedDisabled); err != nil {
				return err
			}
		}
		if !aliasesSet {
			return nil
		}
		return boundedUnitWrite(tx, func() error { return replaceAliasesOnTx(tx, updated.ID, aliases) })
	}); err != nil {
		return nil, staleOnConflict(mapAutomationReviewGuard(err), errDeviceBusy)
	}
	if err := api.evictAndDrainDevice(ctx, updated, storedDisabled); err != nil {
		return updated, err
	}
	// Re-roster POST-COMMIT only when the device was re-typed (ADR-051 slice 4c-2): a
	// re-type may change the adopted profile, so the roster's device→profile binding must
	// follow. Metadata-only updates leave the binding unchanged, so they emit nothing. The
	// dead-man clock base is the membership-began instant stored above, not the device's
	// creation time — a device moved to a new profile gets a fresh grace window, and re-using
	// the old creation time would instantly fire absence under a long-standing rule. (A re-type
	// between two types that adopt the SAME profile also emits and refreshes the window; that is
	// a benign fresh grace, never a false fire, and not worth a second profile resolve to
	// suppress.) Best-effort, exactly like the create path.
	//
	// `retyped` now means "the caller named a DIFFERENT type", where it used to mean
	// "the caller named a type that differs from the stored one" — a full replace had
	// to send the token on every update, so an unchanged token was the common case and
	// the comparison did the filtering. Under partial semantics an untouched type is
	// simply absent, and resolveRequiredTypeRef still filters a re-send of the same
	// token, so the emission set is unchanged.
	//
	// A device token rename remains unreachable through this method — the update input
	// carries no token — so the roster's device-token key is stable here; a future
	// rename path would need its own re-roster/removal.
	//
	// An enable or disable re-rosters for the reason given where `toggled` is computed.
	if retyped || toggled {
		api.emitDeviceRosterForDevice(ctx, updated, toggled && !updated.DisabledAt.Valid)
	}
	// An ENABLE resends the device its latest configuration revision (publishLatestConfiguration):
	// nothing else would, and the device cannot tell its refused syncs from "nothing new".
	if toggled && !updated.DisabledAt.Valid {
		api.publishLatestConfiguration(ctx, updated)
	}
	if len(assignments) == 0 && !aliasesSet {
		return updated, nil
	}
	matches, err = rdb.FindByIds[Device](api.RDB.DB(ctx).Preload("DeviceType"), []uint{updated.ID})
	if err != nil {
		return nil, err
	}
	matches = api.withOptionalESIM(ctx, matches)
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return matches[0], nil
}

// syncDeviceKickOnTx records the kick with the disable and withdraws it on enable,
// even when this replica has no kicker. The caller holds the device row lock.
func (api *Api) syncDeviceKickOnTx(tx *gorm.DB, device *Device, disabled bool) error {
	if disabled {
		return api.queueSessionKicksOnTx(tx, device.TenantId, kickOriginDeviceDisabled, []string{device.Token})
	}
	return tx.Where("tenant_id = ? AND device_token = ? AND origin = ?",
		device.TenantId, device.Token, kickOriginDeviceDisabled).Delete(&PendingSessionKick{}).Error
}

func (api *Api) evictAndDrainDevice(ctx context.Context, updated *Device, storedDisabled bool) error {
	// A credentialed event takes its device from the credential cache, which holds the
	// device as it was read: drop it so the next event sees the new type, external id and
	// the rest.
	api.evictDeviceCredentials(ctx, updated.TenantId, updated.ID)
	// And the device-by-token entry, which holds the same row for an event that resolves on
	// its token (auth disabled or optional, or a transport-authenticated event). A re-type
	// is what makes it wrong: the event would resolve to the old type's profile.
	api.evictDeviceByToken(ctx, updated.Token)
	// A device that is DISABLED (quarantined) has its open sessions ended, on every update that
	// leaves it disabled. A kick that is not confirmed stays queued (recorded above, with the
	// disable) for the background drain, and repeating the call asks again. Enabling it, or
	// editing an enabled device, ends nothing.
	if !storedDisabled {
		return nil
	}
	return api.drainSessionKicks(ctx, updated.TenantId, 0, func(db *gorm.DB) *gorm.DB {
		return db.Where("origin = ? AND device_token = ?", kickOriginDeviceDisabled, updated.Token)
	})
}

// nextMembershipInstant is the expected_since a re-type or an enable/disable stores: now, at
// the column's microsecond precision, but STRICTLY after the instant the device's current
// roster entry carries. event-processing applies a roster fact only when it is strictly newer
// than the one it holds, so a disable and an enable landing in the same clock tick (a coarse
// clock, or two quick clicks) would otherwise leave the second one ignored there — a device
// left armed for absence while disabled, or never re-armed after it was enabled.
func nextMembershipInstant(d *Device, now time.Time) time.Time {
	stamp := now.UTC().Truncate(time.Microsecond)
	current := d.CreatedAt
	if d.ExpectedSince.Valid {
		current = d.ExpectedSince.Time
	}
	if !stamp.After(current) {
		stamp = current.UTC().Truncate(time.Microsecond).Add(time.Microsecond)
	}
	return stamp
}

// Get devices by id.
func (api *Api) DevicesById(ctx context.Context, ids []uint) ([]*Device, error) {
	found, err := rdb.FindByIds[Device](api.RDB.DB(ctx).Preload("DeviceType"), ids)
	if err != nil {
		return nil, err
	}
	if err := loadESIM(api.RDB.DB(ctx), found...); err != nil {
		return nil, err
	}
	return found, nil
}

// withOptionalESIM fills in the eSIM inventory of devices an update reads back, as an optional
// part of its answer: a failed read of it must not turn an update into an error (v1.18 had no
// such part and returned success, including after a commit), so the devices stay without it,
// logged, the way the other optional parts behave.
func (api *Api) withOptionalESIM(ctx context.Context, found []*Device) []*Device {
	if err := loadESIM(api.RDB.DB(ctx), found...); err != nil {
		log.Warn().Err(err).Msg("Device eSIM inventory could not be read for an update's answer; returning the device without it")
	}
	return found
}

// Get devices by token.
func (api *Api) DevicesByToken(ctx context.Context, tokens []string) ([]*Device, error) {
	found, err := api.deviceRowsByToken(ctx, tokens)
	if err != nil {
		return nil, err
	}
	if err := loadESIM(api.RDB.DB(ctx), found...); err != nil {
		return nil, err
	}
	return found, nil
}

// deviceRowsByToken is also the event resolver's cache fill. It never
// puts identifiers into either cache tier.
func (api *Api) deviceRowsByToken(ctx context.Context, tokens []string) ([]*Device, error) {
	found := make([]*Device, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx).Preload("DeviceType"), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// Get devices by their customer-owned external id (ADR-049). Only rows that carry
// a matching non-null external id are returned; the token remains the addressing id.
func (api *Api) DevicesByExternalId(ctx context.Context, externalIds []string) ([]*Device, error) {
	found := make([]*Device, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx).Preload("DeviceType"), &found, "external_id", externalIds); err != nil {
		return nil, err
	}
	if err := loadESIM(api.RDB.DB(ctx), found...); err != nil {
		return nil, err
	}
	return found, nil
}

// MaxNameContainsBytes generously allows 256 UTF-8 bytes of substring search text while
// bounding normalization, escaping and LIKE pattern construction. Measure the original
// input before trimming so whitespace padding cannot evade the work bound.
const MaxNameContainsBytes = 256

func validateNameContains(text *string) error {
	if text != nil && len(*text) > MaxNameContainsBytes {
		return limit.Exceeded("nameContains bytes", len(*text), MaxNameContainsBytes)
	}
	return nil
}

// whereNameContains narrows a list to rows whose name or token contains the text, ignoring
// case. The token is searched as well because a name is optional: an unnamed row is shown
// (and so looked for) by its token. A blank or absent filter is no filter. The text is escaped,
// so % and _ match themselves rather than every row.
func whereNameContains(db *gorm.DB, table string, text *string) *gorm.DB {
	if text == nil {
		return db
	}
	needle := strings.TrimSpace(*text)
	if needle == "" {
		return db
	}
	like := "%" + likeEscaper.Replace(strings.ToLower(needle)) + "%"
	return db.Where("(LOWER("+table+".name) LIKE ? ESCAPE '\\' OR LOWER("+table+".token) LIKE ? ESCAPE '\\')", like, like)
}

// Search for devices that meet criteria.
func (api *Api) Devices(ctx context.Context, criteria DeviceSearchCriteria) (*DeviceSearchResults, error) {
	if err := validateNameContains(criteria.NameContains); err != nil {
		return nil, err
	}
	hasExactESIMFilter := criteria.EID != nil || criteria.ICCID != nil
	var iccid *string
	if hasExactESIMFilter {
		if _, err := auth.AuthorizeScoped(ctx, auth.DeviceESIMIdentifiersRead); err != nil {
			return nil, err
		}
		var err error
		iccid, err = canonicalESIMIdentifiers(criteria.EID, criteria.ICCID)
		if err != nil {
			return nil, err
		}
	}
	if !validESIMLabel(criteria.ESIMProvider) {
		return nil, errESIMLabel
	}
	var aliasSearch *DeviceAliasInput
	if criteria.Alias != nil {
		normalized, err := normalizeAliasInputs([]DeviceAliasInput{*criteria.Alias})
		if err != nil {
			return nil, err
		}
		aliasSearch = &normalized[0]
	}
	base := api.RDB.DB(ctx)
	results := make([]Device, 0)
	filters := func(result *gorm.DB) *gorm.DB {
		result = whereNameContains(result, "devices", criteria.NameContains)
		// Correlate both keys to the scoped, live outer device. The same
		// semi-join runs for COUNT and the page, without duplicating devices.
		const inventory = "SELECT 1 FROM device_esim e WHERE e.tenant_id = devices.tenant_id AND e.device_id = devices.id"
		if criteria.HasESIM != nil && !*criteria.HasESIM {
			result = result.Where("NOT EXISTS (" + inventory + ")")
		}
		if hasExactESIMFilter || criteria.ESIMProvider != nil || (criteria.HasESIM != nil && *criteria.HasESIM) {
			match := inventory
			var args []any
			if criteria.ESIMProvider != nil {
				match += " AND e.connectivity_provider = ?"
				args = append(args, *criteria.ESIMProvider)
			}
			if criteria.EID != nil {
				match += " AND e.eid = ?"
				args = append(args, *criteria.EID)
			}
			if iccid != nil {
				match += " AND e.iccid = ?"
				args = append(args, *iccid)
			}
			result = result.Where("EXISTS ("+match+")", args...)
		}
		if criteria.DeviceType != nil {
			result = result.Where("device_type_id = (?)",
				api.RDB.DB(ctx).Model(&DeviceType{}).Select("id").Where("token = ?", criteria.DeviceType))
		}
		// Provenance: the devices holding a credential a profile issued (revoked ones too).
		if criteria.ProvisioningProfile != nil {
			result = result.Where("id IN (?)",
				api.RDB.DB(ctx).Model(&DeviceCredential{}).Select("device_id").Where("provisioning_profile_id = (?)",
					api.RDB.DB(ctx).Model(&ProvisioningProfile{}).Select("id").Where("token = ?", *criteria.ProvisioningProfile)))
		}
		// The alias: the device a sender's identifier names. The value is normalized exactly as
		// a write normalizes it, so the spelling in the query does not matter.
		if aliasSearch != nil {
			result = result.Where("id IN (?)",
				api.RDB.DB(ctx).Model(&DeviceAlias{}).Select("device_id").
					Where("scheme = ? AND value = ?", aliasSearch.Scheme, aliasSearch.Value))
		}
		// The earmark: the devices a profile may adopt.
		if criteria.ExpectedProvisioningProfile != nil {
			result = result.Where("expected_provisioning_profile_id = (?)",
				api.RDB.DB(ctx).Model(&ProvisioningProfile{}).Select("id").Where("token = ?", *criteria.ExpectedProvisioningProfile))
		}
		return result.Preload("DeviceType")
	}
	var pag rdb.SearchResultsPagination
	err := rdb.ReadSnapshotDB(ctx, base, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		if hasExactESIMFilter {
			tx = tx.Session(&gorm.Session{Logger: logger.Discard})
			if err := protectESIMSQL(tx); err != nil {
				return err
			}
		}
		query, page := api.RDB.ListOfDB(tx, &Device{}, filters, criteria.Pagination)
		if err := query.Find(&results).Error; err != nil {
			return err
		}
		pag = page
		return loadDevicePageESIM(tx, results)
	})
	if err != nil {
		if hasExactESIMFilter && !errors.Is(err, errESIMSQLLogging) {
			return nil, errESIMRead
		}
		return nil, err
	}

	// Wrap as search results.
	return &DeviceSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// CustomerDevices pages the devices with a live edge of the criteria's relationship type
// to the customer, newest first. It is AnchorDevices over a customer anchor with the type
// REQUIRED: an empty customer or type is an empty page, as a half-authored dashboard
// binding sends, never "any type".
func (api *Api) CustomerDevices(ctx context.Context, criteria CustomerDeviceSearchCriteria) (*DeviceSearchResults, error) {
	target := criteria.Customer
	if criteria.RelationshipType == "" {
		target = ""
	}
	return api.AnchorDevices(ctx, AnchorDeviceSearchCriteria{
		Pagination:       criteria.Pagination,
		TargetType:       string(entity.TypeCustomer),
		Target:           target,
		RelationshipType: criteria.RelationshipType,
		OwnershipOnly:    criteria.OwnershipOnly,
	})
}

// AnchorDevices pages the devices with a live edge (of the criteria's type, or any) to one
// anchor - a customer, an area or an asset - newest first. The edge is matched by the
// anchor's TOKEN, which the edge carries (ADR-044) and a deleted anchor never hands on (its
// token is retired), so an unknown anchor or type is an empty page rather than an error.
//
// 🔴 THE DEVICE ROWS ARE READ LIKE EVERY OTHER DEVICE READ: a scoped caller's device rule
// (rdb.DeviceEdge) applies beside the filter, so this can narrow what a caller sees and
// never widen it, and the page AND its total count only the caller's own devices. For an
// area or an asset that intersection IS the visibility rule (ADR-081 decision 12): a scoped
// caller asking about an anchor none of its devices is on gets an empty page, which
// discloses nothing it did not already know. Who may ask about which CUSTOMER is the
// resolver's to decide (a customer outside the scope would name a co-owner), and it must
// set OwnershipOnly for a scoped caller so an untracked edge is not disclosed either.
func (api *Api) AnchorDevices(ctx context.Context, criteria AnchorDeviceSearchCriteria) (*DeviceSearchResults, error) {
	results := make([]Device, 0)
	db, pag := api.RDB.ListOf(ctx, &Device{}, func(result *gorm.DB) *gorm.DB {
		if criteria.Target == "" || !IsAnchorDevicesTargetType(criteria.TargetType) {
			return result.Where("1 = 0")
		}
		return result.Scopes(rdb.EdgeTo(deviceOwnership, rdb.EdgeTarget{
			Kind:        criteria.TargetType,
			Token:       criteria.Target,
			Type:        criteria.RelationshipType,
			TrackedOnly: criteria.OwnershipOnly,
		})).Preload("DeviceType")
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}
	if err := loadDevicePageESIM(api.RDB.DB(ctx), results); err != nil {
		return nil, err
	}
	return &DeviceSearchResults{Results: results, Pagination: pag}, nil
}

// IsAnchorDevicesTargetType reports whether kind is an anchor AnchorDevices serves.
func IsAnchorDevicesTargetType(kind string) bool {
	switch kind {
	case string(entity.TypeCustomer), string(entity.TypeArea), string(entity.TypeAsset):
		return true
	}
	return false
}
