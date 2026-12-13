// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Bulk relationship-edge operations (ADR-013) plus the reserved group-membership
// relationship type. Group membership is just an edge (group -> member) of the
// well-known "member" type, so a single set of generic edge mutations serves both
// membership and future assignment surfaces.

// Reserved relationship-type tokens, auto-provisioned per tenant on first use
// rather than seeded at startup: relationship types are tenant-scoped, and a
// tenant-agnostic service has no tenant roster to seed against at boot (and new
// tenants would be missed anyway).
//
//   - "member"  — group <-> member edges (untracked; organizational only).
//   - "contains" — the built-in ASSET-HIERARCHY edge (untracked; parent contains
//     child). Its structural contract is enforced in api_asset_hierarchy.go.
//   - "assigned" — the built-in device-assignment edge (tracked). Being tracked,
//     the primary assignment is denormalized onto a device's events as their
//     anchor (ADR-013 addendum 2026-07-01), so assigning a device gives its
//     telemetry a customer/area/asset context. Unassigned devices still emit —
//     resolution is anchorless, not dropped.
const (
	MembershipRelationshipType = "member"
	AssignmentRelationshipType = "assigned"
)

// EnsureMembershipType returns the reserved membership type (Tracked=false) for
// the caller's tenant, creating it on first use.
func (api *Api) EnsureMembershipType(ctx context.Context) (*EntityRelationshipType, error) {
	return ensureMembershipTypeOnDB(api.RDB.DB(ctx))
}

func ensureMembershipTypeOnDB(db *gorm.DB) (*EntityRelationshipType, error) {
	return ensureReservedTypeOnDB(db, MembershipRelationshipType, "Member",
		"Built-in group-membership relationship.", false)
}

// EnsureAssignmentType returns the reserved device-assignment type (Tracked=true)
// for the caller's tenant, creating it on first use.
func (api *Api) EnsureAssignmentType(ctx context.Context) (*EntityRelationshipType, error) {
	return api.ensureReservedType(ctx, AssignmentRelationshipType, "Assigned",
		"Built-in device-assignment relationship (tracked).", true)
}

// ensureReservedTypeByToken auto-provisions a reserved relationship type if the
// token names one, returning nil for any other (caller-defined) token so it falls
// through to a normal lookup.
func (api *Api) ensureReservedTypeByToken(ctx context.Context, token string) (*EntityRelationshipType, error) {
	switch token {
	case MembershipRelationshipType:
		return api.EnsureMembershipType(ctx)
	case AssignmentRelationshipType:
		return api.EnsureAssignmentType(ctx)
	case ContainmentRelationshipType:
		return api.EnsureContainmentType(ctx)
	default:
		return nil, nil
	}
}

// ensureReservedType returns the reserved relationship type for the caller's
// tenant, creating it with the given tracked flag on first use. Idempotent and
// safe under concurrent callers via an ON CONFLICT DO NOTHING insert + read-back.
func (api *Api) ensureReservedType(ctx context.Context, token, name, description string,
	tracked bool) (*EntityRelationshipType, error) {
	return ensureReservedTypeOnDB(api.RDB.DB(ctx), token, name, description, tracked)
}

func ensureReservedTypeOnDB(db *gorm.DB, token, name, description string, tracked bool) (*EntityRelationshipType, error) {
	var matches []*EntityRelationshipType
	if err := rdb.FindByKeys(db, &matches, "token", []string{token}); err != nil {
		return nil, err
	} else if len(matches) > 0 {
		return matches[0], nil
	}

	created := &EntityRelationshipType{
		TokenReference: rdb.TokenReference{Token: token},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(&name),
			Description: rdb.NullStrOf(&description),
		},
		Tracked: tracked,
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(created).Error; err != nil {
		return nil, err
	}
	if created.ID != 0 {
		return created, nil
	}
	// Lost the create race (token already existed) — read back the winner.
	if err := rdb.FindByKeys(db, &matches, "token", []string{token}); err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("reserved relationship type %q missing after ensure", token)
	}
	return matches[0], nil
}

// CreateEntityRelationships creates many relationship edges in one transaction, so a
// bulk "add members" / "assign" either fully applies or not at all. Each request's
// source and target are resolved from (type, token) like the single create. If any
// request uses the reserved membership type it is auto-provisioned first.
func (api *Api) CreateEntityRelationships(ctx context.Context,
	requests []*EntityRelationshipCreateRequest) ([]*EntityRelationship, error) {
	if len(requests) == 0 {
		return []*EntityRelationship{}, nil
	}

	// Resolve each distinct relationship type once up front — a bulk add of N
	// edges of the same type does one lookup, not N. The reserved types (member,
	// assigned) are auto-provisioned on first use and seeded into the map.
	if len(requests) > MaxRelationshipBatch {
		return nil, limit.Exceeded("relationships in one request", len(requests), MaxRelationshipBatch)
	}
	typesByToken := make(map[string]*EntityRelationshipType)
	plainTokens := make([]string, 0)
	for _, request := range requests {
		if _, ok := typesByToken[request.RelationshipType]; ok {
			continue
		}
		if reserved, err := api.ensureReservedTypeByToken(ctx, request.RelationshipType); err != nil {
			return nil, err
		} else if reserved != nil {
			typesByToken[request.RelationshipType] = reserved
			continue
		}
		typesByToken[request.RelationshipType] = nil // mark as needing a lookup
		plainTokens = append(plainTokens, request.RelationshipType)
	}
	if len(plainTokens) > 0 {
		matches, err := api.EntityRelationshipTypesByToken(ctx, plainTokens)
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			typesByToken[m.Token] = m
		}
	}

	created := make([]*EntityRelationship, 0, len(requests))
	var queued ownershipQueued
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// A batch carrying a containment edge takes the tenant's hierarchy lock FIRST,
		// before it inserts anything. Taking it at the first containment edge instead
		// would hold the row and index locks of the edges inserted before it while
		// waiting, the opposite order to every other door.
		for _, request := range requests {
			if request.RelationshipType == ContainmentRelationshipType {
				if err := lockAssetHierarchy(tx); err != nil {
					return err
				}
				break
			}
		}
		// Resolve endpoints before taking any head locks. The writes below must stay
		// in request order for containment admission and the tracked-edge ceiling,
		// but overlapping batches must acquire their membership heads in key order.
		resolved := make([]EntityRelationship, len(requests))
		for i, request := range requests {
			rt := typesByToken[request.RelationshipType]
			if rt == nil {
				return gorm.ErrRecordNotFound
			}
			sourceId, err := api.ResolveEntityToken(ctx, request.SourceType, request.Source)
			if err != nil {
				return fmt.Errorf("source: %w", err)
			}
			targetId, err := api.ResolveEntityToken(ctx, request.TargetType, request.Target)
			if err != nil {
				return fmt.Errorf("target: %w", err)
			}
			resolved[i] = EntityRelationship{SourceType: request.SourceType, SourceId: sourceId,
				TargetType: request.TargetType, TargetId: targetId, RelationshipTypeId: rt.ID}
		}
		if err := lockRelationshipGroupsForCreate(tx, resolved); err != nil {
			return err
		}
		// Advance every head before any edge write, so missing heads also acquire their
		// unique-index locks in key order. A later refusal rolls these advances back.
		generations, err := advanceStaticMembershipHeadsTx(tx, newStaticMembershipClassifier(tx), resolved)
		if err != nil {
			return err
		}
		for i, request := range requests {
			rt := typesByToken[request.RelationshipType]
			sourceId, targetId := resolved[i].SourceId, resolved[i].TargetId
			// The asset hierarchy's structural contract (ADR-072), enforced on the bulk
			// path too. It is checked INSIDE the loop and inside the transaction, so an
			// earlier edge in this same batch is visible to a later one's single-parent
			// and cycle checks — a batch that built a loop out of two edges would
			// otherwise pass, each edge legal against the state before the batch.
			if err := api.admitContainmentEdge(tx, request.RelationshipType,
				request.SourceType, sourceId, request.TargetType, targetId); err != nil {
				return fmt.Errorf("relationship %q: %w", request.Token, err)
			}
			// Counted on the transaction, so edges this batch already created for the same
			// device are in the total.
			if err := api.checkTrackedCeiling(ctx, tx, rt, request.SourceType, sourceId, 1); err != nil {
				return fmt.Errorf("relationship %q: %w", request.Token, err)
			}
			// Named, for the same reason "source:"/"target:" above are: the batch is
			// all-or-nothing, so a refusal that does not say which edge is a refusal the
			// caller cannot act on.
			metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
			if err != nil {
				return fmt.Errorf("relationship %q: %w", request.Token, err)
			}
			edge := &EntityRelationship{
				TokenReference:       rdb.TokenReference{Token: request.Token},
				MetadataEntity:       rdb.MetadataEntity{Metadata: metadataJSON},
				SourceType:           request.SourceType,
				SourceId:             sourceId,
				TargetType:           request.TargetType,
				TargetId:             targetId,
				TargetToken:          request.Target,
				RelationshipTypeId:   rt.ID,
				MembershipGeneration: generations[i],
			}
			if err := tx.Create(edge).Error; err != nil {
				return err
			}
			edge.RelationshipType = *rt
			created = append(created, edge)
		}
		// Every device that now has a new edge has a stale cached tracked set, and may have
		// a new owner: its ownership fact is queued with the edges.
		sources := make([]uint, 0, len(created))
		for _, edge := range created {
			if edge.SourceType == string(entity.TypeDevice) {
				sources = append(sources, edge.SourceId)
			}
		}
		queued, err = queueOwnershipOnTx(tx, sources)
		return err
	})
	if err != nil {
		return nil, err
	}
	api.evictRelationshipSources(ctx, queued)
	return created, nil
}

// RemoveEntityRelationships hard-deletes many relationship edges by token (a bulk
// "remove members" / "unassign"). Tenant scoping still applies via the global
// callback. Returns true if any edge was removed.
func (api *Api) RemoveEntityRelationships(ctx context.Context, tokens []string) (bool, error) {
	if len(tokens) == 0 {
		return false, nil
	}
	if len(tokens) > rdb.MaxLookupKeys {
		return false, limit.Exceeded("lookup keys", len(tokens), rdb.MaxLookupKeys)
	}
	// Capture the source devices before the edges are gone so their cached tracked
	// sets can be evicted (ADR-044 F2); the targets survive, so the sweep won't
	// repair a stale set here.
	var queued ownershipQueued
	removed := false
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Discover immutable endpoints without taking row locks. Pin the
		// subsequent reads to those IDs so a reused token cannot switch
		// groups under us while we wait.
		var edges []EntityRelationship
		if err := tx.Unscoped().Select("id", "source_type", "source_id", "target_type", "target_id").
			Where("token IN ?", tokens).Find(&edges).Error; err != nil || len(edges) == 0 {
			return err
		}
		if _, err := lockRelationshipGroups(tx, edges); err != nil {
			return err
		}
		ids := make([]uint, len(edges))
		for i := range edges {
			ids[i] = edges[i].ID
		}
		sources, err := sourceDevicesOnTx(tx, "id IN ?", ids)
		if err != nil {
			return err
		}
		count, err := removeRelationshipsWithGenerationTx(tx, "id IN ?", ids)
		if err != nil || count == 0 {
			return err
		}
		removed = true
		queued, err = queueOwnershipOnTx(tx, sources)
		return err
	})
	if err != nil {
		return false, err
	}
	if removed {
		api.evictRelationshipSources(ctx, queued)
	}
	return removed, nil
}
