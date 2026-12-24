// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"errors"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/singleflight"
)

// CachedApi is a caching decorator over *Api implementing the ADR-022 review B2
// finding: the hot inbound-event resolution path repeats the same lookups for a small
// set of devices, so they are cached here. It embeds *Api so every method of
// DeviceManagementApi is promoted, and overrides only the methods on (and the
// mutations that invalidate) the hot lookups, among them:
//
//   - DevicesByToken: device-token -> *Device (positive hits only).
//   - TrackedRelationshipsForDevice: a device's tracked relationships, the full set
//     the resolver denormalizes onto every event. It is one named method rather than
//     a recognized shape of the general relationship search; the search itself is not
//     cached and goes to the DB by promotion.
//   - ProfileResolutionByDeviceType: a device type's published profile — metric
//     definitions, rule scope and fence-set version — as one entry read once per event.
//   - AuthenticateDevice: a credential that has just verified, with its device, for
//     inMemoryCache.ttlSeconds (Caches.Credentials). Only a success is kept, every hit is checked again
//     exactly as a database row is (expiry, then the constant-time secret compare), and
//     every write that changes a credential or its device evicts it by owning device, on
//     this replica before the write returns and on every other one by broadcast.
//
// AuthenticateDeviceConnect and ResolveDeviceCredential, the MQTT connect checks, are
// deliberately NOT cached and go straight to the DB via method promotion. A connect is
// granted a session that lasts hours, so a connect answered from a copy a revocation had
// not reached would outlive that copy by hours; and the password connect compares through
// credential.Checker under a backoff, from a row (deviceCredentialForConnect) that must
// never reach evaluateCredential.
//
// Tenant scoping: every cache key includes the tenant derived from the context, so
// one tenant can never read another tenant's device or relationships (a
// cross-tenant cache hit would be a tenant-isolation breach). When no tenant is in
// context the cache is bypassed entirely (fail-open to the DB, never cross-tenant).
type CachedApi struct {
	*Api
	caches *Caches
	// fills joins concurrent cache reads and refills on this replica.
	fills singleflight.Group
	// evictionWait bounds how long a committed write waits for the evictions it owes
	// (evictAfterCommit); zero is DefaultEvictionWait. A field only so tests can shorten it.
	evictionWait time.Duration
}

// Caches returns the caches this decorator reads from and evicts. It exists for the tests
// that build the service's Apis as the service does and then look at what they hold.
func (capi *CachedApi) Caches() *Caches { return capi.caches }

// Create a new cached API instance wrapping api with the given caches.
func NewCachedApi(api *Api, caches *Caches) *CachedApi {
	return &CachedApi{
		Api:    api,
		caches: caches,
	}
}

// ErrCredentialReadInvalidated is retryable. Both reads of a cache miss overlapped eviction.
var ErrCredentialReadInvalidated = errors.New("credential lookup invalidated by cache eviction")

// AuthenticateDevice answers a credential this replica verified within the last
// CredentialCacheTTL from memory, and otherwise reads it from the database and keeps it
// if it verifies. Either way the same checks decide: evaluateCredential (expiry, then the
// constant-time secret compare) and credentialDevice. A failure is never kept, so a
// corrected credential works on the next event.
//
// With no cache, no tenant in context, or nothing usable presented it is the plain Api's
// method, which returns the same sentinels as before.
func (capi *CachedApi) AuthenticateDevice(ctx context.Context, presented *PresentedCredential, now time.Time) (*Device, error) {
	creds := capi.caches.Credentials
	tenant, hasTenant := cacheTenant(ctx)
	if creds == nil || !hasTenant || presented == nil || presented.CredentialId == "" ||
		!CredentialType(presented.CredentialType).PresentedById() {
		return capi.Api.AuthenticateDevice(ctx, presented, now)
	}
	key := credentialCacheKey(tenant, presented.CredentialType, presented.CredentialId)
	if cred, ok := creds.lookup(tenant, key); ok {
		// A refusal here leaves the entry where it is: what is held is still the stored
		// row, and only the presented secret or the time was wrong.
		if err := evaluateCredential(capi.DeviceSecretKey, &cred, presented, now); err != nil {
			capi.countMisconfigured(CredentialPathEvent, err)
			return nil, err
		}
		device, err := credentialDevice(&cred)
		if err != nil {
			return nil, err
		}
		return capi.eventDevice(ctx, device, &cred)
	}
	// An eviction during the read can make a successful read stale, since the credential may
	// have been revoked meanwhile. retryCacheFill reads once more after a generation change;
	// authentication stays closed if that fresh read did not settle either, rather than
	// answering from the read an eviction overlapped.
	var rereadErr error
	var invalidated, fresh bool
	var authenticated *DeviceCredential
	device, err := retryCacheFill(ctx, creds.generation, func(gen uint64, retry bool) (*cacheLoadResult[*Device], error) {
		readAt := creds.now()
		cred, device, err := capi.Api.authenticateCredential(ctx, presented, now)
		if err != nil {
			// retryCacheFill keeps the first answer when its reread fails; here that answer
			// may be the credential the reread found revoked, so the error is kept.
			if retry {
				rereadErr = err
			}
			return nil, err
		}
		switch {
		case creds.fill(key, presented.CredentialType, cred, gen, readAt):
			fresh = fresh || retry
		case !retry:
			invalidated = true
		}
		authenticated = cred
		return &cacheLoadResult[*Device]{value: device}, nil
	})
	if err != nil {
		return nil, err
	}
	if rereadErr != nil {
		return nil, rereadErr
	}
	if invalidated && !fresh {
		return nil, ErrCredentialReadInvalidated
	}
	return capi.eventDevice(ctx, device, authenticated)
}

// EvictDeviceCredentials satisfies model.CacheEvictor: it drops the cached credentials of
// each given device of tenant, here first, before the write that called it returns, and
// then, by broadcast, on every other replica. The tenant is the ROW's, passed by the
// caller, not the context's: a write made under a system context still evicts what was
// filed under the credential's own tenant. An empty tenant evicts nothing and is logged
// as the defect it is.
func (capi *CachedApi) EvictDeviceCredentials(_ context.Context, tenant string, deviceIds []uint) {
	creds := capi.caches.Credentials
	if creds == nil || len(deviceIds) == 0 {
		return
	}
	if tenant == "" {
		log.Error().Uints("deviceIds", deviceIds).
			Msg("A credential cache eviction named no tenant, so it evicted nothing; the entries expire when their time to live is up.")
		return
	}
	creds.EvictDevices(tenant, deviceIds)
	creds.publishEviction(tenant, deviceIds)
}

// EvictDeviceByToken satisfies model.CacheEvictor: it drops the device's by-token entry,
// here and, by the cache's eviction broadcast, on every other replica. No tenant in context
// means the cache was bypassed on write, so there is nothing to evict.
func (capi *CachedApi) EvictDeviceByToken(ctx context.Context, token string) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capi.evictAfterCommit(ctx, "device-by-token", func(ctx context.Context) {
		_ = capi.caches.DeviceByToken.Delete(ctx, deviceByTokenKey(tenant, token))
	})
}

// EvictEntityDelete satisfies model.CacheEvictor (ADR-044 F2): it drops the caches
// a delete invalidated. A deleted device loses its by-token entry and its own
// tracked-relationship entry; every device that tracked the deleted entity as a
// target loses its relationship entry (the cached set still lists the gone edge).
// No tenant in context means the caches were bypassed on write, so nothing to evict.
func (capi *CachedApi) EvictEntityDelete(ctx context.Context, etype entity.Type, id uint, token string, trackingSourceDeviceIds []uint) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capi.evictAfterCommit(ctx, "entity-delete", func(ctx context.Context) {
		if etype == entity.TypeDevice {
			_ = capi.caches.DeviceByToken.Delete(ctx, deviceByTokenKey(tenant, token))
			_ = capi.caches.RelationshipsBySource.Delete(ctx, relationshipsBySourceKey(tenant, id))
		}
		capi.evictRelationshipSources(ctx, tenant, trackingSourceDeviceIds)
	})
}

// EvictRelationshipSources drops the cached tracked-relationship set of each given
// source device (ADR-044 F2): after an edge is removed the set still lists the gone
// edge. No tenant in context means the caches were bypassed on write, nothing to
// evict.
func (capi *CachedApi) EvictRelationshipSources(ctx context.Context, sourceDeviceIds []uint) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capi.evictAfterCommit(ctx, "relationship-sources", func(ctx context.Context) {
		capi.evictRelationshipSources(ctx, tenant, sourceDeviceIds)
	})
}

// evictRelationshipSources evicts many sets at once (a relationship type's update touches
// every device with an edge of that type, tens of thousands in a large fleet): with bounded
// concurrency and one broadcast per tenant, not one bucket round trip after another.
func (capi *CachedApi) evictRelationshipSources(ctx context.Context, tenant string, sourceDeviceIds []uint) {
	keys := make([]string, len(sourceDeviceIds))
	for i, sid := range sourceDeviceIds {
		keys[i] = relationshipsBySourceKey(tenant, sid)
	}
	_ = capi.caches.RelationshipsBySource.DeleteMany(ctx, keys)
}

// EvictMemberships satisfies model.CacheEvictor (ADR-062): it drops the cached
// membership entry of each given entity of a family, so a mutated membership is not
// served stale from the negative cache. No tenant in context means the cache was
// bypassed on write, so nothing to evict.
func (capi *CachedApi) EvictMemberships(ctx context.Context, entityType string, entityIds []uint) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capi.evictAfterCommit(ctx, "memberships", func(ctx context.Context) {
		for _, id := range entityIds {
			_ = capi.caches.MembershipsByEntity.Delete(ctx, membershipsByEntityKey(tenant, entityType, id))
		}
	})
}

// membershipsByEntityKey builds the tenant-scoped cache key for an entity's group
// memberships, keyed by family + row id (row ids are per-table, so the family must be
// part of the key to avoid a device/area id collision).
func membershipsByEntityKey(tenant, entityType string, entityId uint) string {
	return tenant + "|" + entityType + "|" + strconv.FormatUint(uint64(entityId), 10)
}

// EvictScopedGroupsExist satisfies model.CacheEvictor (ADR-062 Decision 7): it drops the
// tenant's cached scoped-groups-exist flag so the resolver's pay-nothing gate re-evaluates.
func (capi *CachedApi) EvictScopedGroupsExist(ctx context.Context) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capi.evictAfterCommit(ctx, "scoped-groups-exist", func(ctx context.Context) {
		_ = capi.caches.ScopedGroupsExist.Delete(ctx, tenant)
	})
}

// EvictFenceSetVersion satisfies model.CacheEvictor (ADR-078): a geofence mutation minted
// a new tenant fence-set version, and that version rides in the per-type cached
// ProfileResolution, so every device type of the tenant holds a stale copy.
//
// It fires only when a version was actually minted — an edit that leaves the fence set as
// it was mints nothing and reaches neither this nor the fan-out below, because the cached
// version is still exactly right. See announceMintedGeoFenceSet, the one caller.
//
// 🔴 THIS FANS OUT ACROSS THE TENANT'S DEVICE TYPES BECAUSE THE VERSION IS TENANT-WIDE
// WHILE ITS CACHE KEY IS PER-TYPE. That mismatch is the deliberate cost of reusing the
// resolve path's existing lookup instead of adding a second cache: the fan-out runs once
// per authoring action over a set measured in tens, while the alternative would add a
// per-event cache read and a second bucket to keep coherent. Because the version shares
// its entry with the type's metric definitions, the eviction costs the next event of each
// type a FULL resolution miss (type, profile and version snapshot re-read), not a
// scope-only one — still once per authoring action per type. Missing a type is bounded
// by the ProfileResolution cache TTL and is stale-but-coherent (see the interface comment),
// which is why a read failure here is swallowed rather than surfaced — the fence write
// has already committed and must not be reported as failed over a cache sweep.
func (capi *CachedApi) EvictFenceSetVersion(ctx context.Context) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capi.evictAfterCommit(ctx, "fence-set-version", func(ctx context.Context) {
		rctx, cancel := context.WithTimeout(ctx, evictionReadTimeout)
		typeIds, err := capi.Api.deviceTypeIdsForTenant(rctx)
		cancel()
		if err != nil {
			log.Warn().Err(err).Str("tenant", tenant).
				Msg("Could not list the tenant's device types to evict their cached profile resolutions; " +
					"they are served until the cache's time to live expires.")
			return
		}
		for _, typeId := range typeIds {
			capi.dropProfileResolution(ctx, tenant, typeId)
		}
	})
}

// AnyScopedGroups serves the resolver's pay-nothing gate (ADR-062 Decision 7) from a
// per-tenant cache: whether the tenant has any rule-scoped group. A lookup without a
// tenant in context bypasses the cache and goes straight to the DB.
func (capi *CachedApi) AnyScopedGroups(ctx context.Context) (bool, error) {
	tenant, hasTenant := cacheTenant(ctx)
	if !hasTenant {
		return capi.Api.AnyScopedGroups(ctx)
	}
	if cached, answered, _ := capi.cachedAnyScopedGroups(ctx, tenant, false); answered {
		return cached, nil
	}
	return capi.loadAnyScopedGroups(ctx, tenant)
}

// cachedAnyScopedGroups is the cache half of AnyScopedGroups (see readCache for the three
// results).
func (capi *CachedApi) cachedAnyScopedGroups(ctx context.Context, tenant string, memoryOnly bool) (value, answered, settled bool) {
	cached, answered, settled := readScopeCache(ctx, &capi.fills, capi.caches.ScopedGroupsExist,
		heldKey{readScopedGroups, tenant}, cloneBool, memoryOnly)
	if cached != nil {
		value = *cached
	}
	return value, answered, settled
}

// readCache reads key from c: the cache half of every cached read here but the profile
// resolution's (readSharedCache), so all of them treat a miss and a cache error alike, as
// not answered, and go on to the database. It returns a deep clone (see the clone
// functions) of the decoded value the in-process tier keeps, so a hit costs no JSON decode
// and no caller can change what the next one reads.
//
// With memoryOnly it asks only the in-process copy, and settled reports whether that was
// enough to decide: false when memory held nothing live, and the caller must ask again
// without memoryOnly. Without it, settled is always true.
func readCache[T any](ctx context.Context, c *messaging.Cache, key string, clone func(*T) *T,
	memoryOnly bool) (value *T, answered, settled bool) {
	if memoryOnly {
		v, found, err := messaging.GetClonedFromMemory(c, key, clone)
		return settleRead(v, found, err, true)
	}
	v, found, err := messaging.GetCloned(ctx, c, key, clone)
	return settleRead(v, found, err, false)
}

// readSharedCache is readCache for a type that cannot be changed once built
// (messaging.GetShared): every hit returns the one value the in-process tier keeps, with no
// copy. decode builds it, once per entry.
func readSharedCache[T any](ctx context.Context, c *messaging.Cache, key string,
	decode func([]byte) (*T, error), memoryOnly bool) (value *T, answered, settled bool) {
	if memoryOnly {
		v, found, err := messaging.GetSharedFromMemory(c, key, decode)
		return settleRead(v, found, err, true)
	}
	v, found, err := messaging.GetShared(ctx, c, key, decode)
	return settleRead(v, found, err, false)
}

// settleRead turns a typed cache read into readCache's three results. A held entry that
// would not decode goes to the database, as Get's decode error does.
func settleRead[T any](v *T, found bool, err error, memoryOnly bool) (*T, bool, bool) {
	switch {
	case err != nil:
		return nil, false, true
	case memoryOnly:
		return v, found, found
	case !found:
		return nil, false, true
	}
	return v, true, true
}

// loadAnyScopedGroups is the database half of AnyScopedGroups: it reads the database and
// stores the answer in the cache.
func (capi *CachedApi) loadAnyScopedGroups(ctx context.Context, tenant string) (bool, error) {
	exists, err := loadScopeCache(ctx, &capi.fills, capi.caches.ScopedGroupsExist,
		heldKey{readScopedGroups, tenant}, cloneBool, func() (*bool, error) {
			value, err := capi.Api.AnyScopedGroups(ctx)
			return &value, err
		})
	if err != nil {
		return false, err
	}
	return *exists, nil
}

// MembershipsForEntity serves the resolve path's per-entity group-membership lookup
// (ADR-062) from cache, including empty results (a non-member is the common case and
// must not query on every event). A lookup without a tenant in context bypasses the
// cache and goes straight to the DB.
//
// Event resolution checks the graph cache entries against the scope version from
// the current-device batch. Other callers use the cache-aside entries and their TTL.
func (capi *CachedApi) MembershipsForEntity(ctx context.Context, entityType string, entityId uint) ([]GroupMembership, error) {
	tenant, hasTenant := cacheTenant(ctx)
	if !hasTenant {
		return capi.Api.MembershipsForEntity(ctx, entityType, entityId)
	}

	key := membershipsByEntityKey(tenant, entityType, entityId)
	if cached, answered, _ := capi.cachedMemberships(ctx, key, false); answered {
		return cached, nil
	}
	return capi.loadMemberships(ctx, key, entityType, entityId)
}

// cachedMemberships is the cache half of MembershipsForEntity (see readCache).
func (capi *CachedApi) cachedMemberships(ctx context.Context, key string, memoryOnly bool) (value []GroupMembership, answered, settled bool) {
	cached, answered, settled := readScopeCache(ctx, &capi.fills, capi.caches.MembershipsByEntity,
		heldKey{readMemberships, key}, cloneMemberships, memoryOnly)
	if cached != nil {
		value = *cached
	}
	return value, answered, settled
}

// loadMemberships is the database half of MembershipsForEntity.
func (capi *CachedApi) loadMemberships(ctx context.Context, key, entityType string, entityId uint) ([]GroupMembership, error) {
	memberships, err := loadScopeCache(ctx, &capi.fills, capi.caches.MembershipsByEntity,
		heldKey{readMemberships, key}, cloneMemberships, func() (*[]GroupMembership, error) {
			value, err := capi.Api.MembershipsForEntity(ctx, entityType, entityId)
			return &value, err
		})
	if err != nil {
		return nil, err
	}
	return *memberships, nil
}

// cacheTenant is the tenant a cached READ is filed under, or false when the read must not
// touch the cache at all. Every cache here is keyed by tenant and nothing narrower, so it
// cannot tell one customer's member from another's: a SCOPED caller (ADR-081) is sent
// to the database, where core/rdb's scope callback filters the rows — or refuses the
// model — exactly as it does for an uncached read. Serving such a caller a hit would hand
// it whatever an unscoped caller had filled, past every predicate. No GraphQL read goes
// through this cache today (GetApi is the plain Api); this is what keeps the next one
// that does from becoming the leak.
func cacheTenant(ctx context.Context) (string, bool) {
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return "", false
	}
	return core.TenantFromContext(ctx)
}

// deviceByTokenKey builds the tenant-scoped cache key for a single device token.
// The tenant is part of the key so a hit can never cross tenant boundaries.
func deviceByTokenKey(tenant string, token string) string {
	return tenant + "|" + token
}

// relationshipsBySourceKey builds the tenant-scoped cache key for a device's
// tracked relationships, keyed by the source device row id.
//
// The three per-event keys are concatenated rather than formatted: they are built for
// every event resolved, and fmt was a few percent of the resolver's CPU in a
// production-shaped profile. TestCacheKeysMatchTheirFormattedShape holds each to the
// format it replaced, since a key that changed shape would read nothing it had written.
func relationshipsBySourceKey(tenant string, sourceId uint) string {
	return tenant + "|" + strconv.FormatUint(uint64(sourceId), 10)
}

// DevicesByToken serves single-token lookups from the device-by-token cache,
// caching positive hits only so a newly-registered device resolves on its very
// next event rather than waiting out the TTL. Multi-token lookups and lookups
// without a tenant in context bypass the cache and go straight to the DB.
func (capi *CachedApi) DevicesByToken(ctx context.Context, tokens []string) ([]*Device, error) {
	found, err := capi.deviceRowsByToken(ctx, tokens)
	if err != nil {
		return nil, err
	}
	// Inventory is never cached. Even a replica that missed the eviction
	// checks the device is live and reads its latest observation.
	if err := loadESIM(capi.RDB.DB(ctx), found...); err != nil {
		return nil, err
	}
	return found, nil
}

// DevicesByTokenForEvent keeps the event hot path on the cached device
// projection. Like credential authentication it needs no eSIM observation.
func DevicesByTokenForEvent(ctx context.Context, api DeviceManagementApi, tokens []string) ([]*Device, error) {
	switch a := api.(type) {
	case *CachedApi:
		return a.deviceRowsByToken(ctx, tokens)
	case *Api:
		return a.deviceRowsByToken(ctx, tokens)
	default:
		return api.DevicesByToken(ctx, tokens)
	}
}

func (capi *CachedApi) deviceRowsByToken(ctx context.Context, tokens []string) ([]*Device, error) {
	tenant, hasTenant := cacheTenant(ctx)
	if !hasTenant || len(tokens) != 1 {
		return capi.Api.deviceRowsByToken(ctx, tokens)
	}

	key := deviceByTokenKey(tenant, tokens[0])
	if device := capi.getDevice(ctx, key); device != nil {
		return []*Device{device}, nil
	}

	cache := capi.caches.DeviceByToken
	matches, err := retryCacheFill(ctx, cache.Generation, func(gen uint64, retry bool) (*cacheLoadResult[[]*Device], error) {
		flightKey := "device-load|" + key + "|" + strconv.FormatUint(gen, 10)
		return joinCacheLoad(ctx, &capi.fills, flightKey, !retry, func() ([]*Device, error) {
			if device, found, _ := readCache(ctx, cache, key, cloneCachedDevice, true); found {
				return []*Device{device}, nil
			}
			matches, err := capi.Api.deviceRowsByToken(ctx, tokens)
			// Cache positive hits only, so a new device resolves on its next event.
			if err == nil && len(matches) == 1 && matches[0] != nil {
				_ = cache.SetIfUnchanged(ctx, key, matches[0], gen)
			}
			return matches, err
		})
	})
	if len(matches) == 1 && matches[0] != nil {
		return []*Device{cloneCachedDevice(matches[0])}, nil
	}
	return matches, err
}

// getDevice returns the cached device for key, or nil on a miss (or any cache
// error, which degrades to a DB lookup by the caller).
func (capi *CachedApi) getDevice(ctx context.Context, key string) *Device {
	device, _, _ := readCache(ctx, capi.caches.DeviceByToken, key, cloneCachedDevice, false)
	return device
}

// TrackedRelationshipsForDevice serves the resolver's tracked-relationship lookup from
// cache (positive results only, keyed by tenant + source device id), falling through to
// the DB when no tenant is in context.
//
// 🔑 THIS USED TO BE A SHAPE-SNIFFING OVERRIDE OF THE GENERIC SEARCH, and deleting that
// predicate is half the reason the read was given a name. Because the resolver expressed
// its lookup as an ordinary EntityRelationshipSearchCriteria, the only way to recognize
// the one query worth caching was to compare five criteria fields against the shape the
// resolver happened to send (isTrackedSourceDeviceShape). That predicate was a second,
// informal definition of this method, living in a different package from the caller it
// described and kept in step with it by hand.
//
// 🔴 AND IT DID NOT COMPARE THE PAGINATION. The cache key is (tenant, source device) with
// no room for a page, so any caller issuing that field shape with a page size would have
// had its PAGE written to the entry the resolver reads as the COMPLETE tracked set —
// silently dropping anchors from every event until the entry expired. Nothing does that
// today: GraphQL reads deliberately go through the uncached Api (see GetApi; only the
// profile publish/rollback MUTATIONS take GetCachedApi, for its eviction), so
// this was one caller away rather than broken. A read that must be complete and a read
// that may be paged are now different methods, so there is no shape left to confuse.
func (capi *CachedApi) TrackedRelationshipsForDevice(ctx context.Context,
	deviceId uint) (*EntityRelationshipSearchResults, error) {
	tenant, hasTenant := cacheTenant(ctx)
	if !hasTenant {
		return capi.Api.TrackedRelationshipsForDevice(ctx, deviceId)
	}

	key := relationshipsBySourceKey(tenant, deviceId)
	if results, answered, _ := capi.cachedRelationships(ctx, key, false); answered {
		return results, nil
	}
	return capi.loadRelationships(ctx, key, deviceId)
}

// loadRelationships is the database half of TrackedRelationshipsForDevice.
func (capi *CachedApi) loadRelationships(ctx context.Context, key string,
	deviceId uint) (*EntityRelationshipSearchResults, error) {
	return loadScopeCache(ctx, &capi.fills, capi.caches.RelationshipsBySource,
		heldKey{readRelationships, key}, cloneRelationshipResults, func() (*EntityRelationshipSearchResults, error) {
			results, err := capi.Api.TrackedRelationshipsForDevice(ctx, deviceId)
			if err == nil && results != nil {
				capi.ceilings.observeTracked(len(results.Results))
			}
			return results, err
		})
}

// cachedRelationships is the cache half of TrackedRelationshipsForDevice (see readCache).
func (capi *CachedApi) cachedRelationships(ctx context.Context, key string,
	memoryOnly bool) (*EntityRelationshipSearchResults, bool, bool) {
	results, answered, settled := readScopeCache(ctx, &capi.fills, capi.caches.RelationshipsBySource,
		heldKey{readRelationships, key}, cloneRelationshipResults, memoryOnly)
	if !answered {
		return nil, false, settled
	}
	return results, true, settled
}

// 🔴 THERE IS DELIBERATELY NO UpdateDevice OR CreateEntityRelationship OVERRIDE HERE. Both
// used to sit here, evicting around the plain Api's method, and the GraphQL mutations that
// write a device or an edge run on the PLAIN Api (GetApi), so neither override ever ran for
// an operator's change: the device-by-token entry and the device's tracked set were served
// stale until the bucket's TTL. The eviction lives in Api.UpdateDevice and
// Api.CreateEntityRelationship (through CacheEvictor) now, so it runs for every caller.

// UpdateDeviceType forwards to the DB then evicts the type's cached profile
// resolution. Attaching, changing, or detaching the type's profile (ADR-045)
// changes what the ingest path resolves for this type — the same class of
// resolution change as a publish/rollback on the profile — so the type's cached
// entry must be dropped. Bounded further by the cache TTL if eviction fails.
func (capi *CachedApi) UpdateDeviceType(ctx context.Context, token string,
	request *DeviceTypeUpdateRequest) (*DeviceType, error) {
	return capi.UpdateDeviceTypeWithBreakGlass(ctx, token, request, nil)
}

// UpdateDeviceTypeWithBreakGlass forwards with the break-glass reason and evicts exactly as
// UpdateDeviceType does.
func (capi *CachedApi) UpdateDeviceTypeWithBreakGlass(ctx context.Context, token string,
	request *DeviceTypeUpdateRequest, breakGlassReason *string) (*DeviceType, error) {
	updated, err := capi.Api.UpdateDeviceTypeWithBreakGlass(ctx, token, request, breakGlassReason)
	if err != nil {
		return nil, err
	}
	if updated != nil {
		if tenant, ok := core.TenantFromContext(ctx); ok {
			capi.evictAfterCommit(ctx, "profile-resolution", func(ctx context.Context) {
				capi.dropProfileResolution(ctx, tenant, updated.ID)
			})
		}
	}
	return updated, nil
}

// profileResolutionByTypeKey builds the tenant-scoped cache key for a device type's
// ProfileResolution, keyed by the device type row id.
//
// 🔴 A RESIDUAL OF THE NAMESPACE, ACCEPTED: an older replica that publishes, rolls back, re-profiles
// a type or mints a fence version evicts only the key it knows, so this build's copy under the v2
// key is served until the cache's time to live. Publishing a decoder is therefore documented as
// something to do only after every replica runs this build (the release notes say so), and an
// older replica's publish drops the decoder from its snapshot in any case.
//
// 🔴 THE "v2" SEGMENT IS WHAT KEEPS THIS BUILD AND AN OLDER ONE FROM READING EACH OTHER'S
// ENTRIES. The bucket is shared by every replica, and a rolling upgrade runs both builds at once.
// An older build writes "tenant|id" for a version that HAS a payload decoder, holding the metrics
// alone; read by this build it would be a resolution with no decoder, and every integration
// uplink of the type would be silently flattened instead of decoded, for as long as the entry
// lived. So this build reads and writes only the namespaced key, and an older build never sees it.
//
// The namespace follows the tenant rather than leading the key, because the tenant is read out of
// the front of every key (a tenant's erasure scan, and the cross-replica eviction filed by
// tenant): a leading "v2|" would file these entries under a tenant called "v2", out of reach of
// both.
func profileResolutionByTypeKey(tenant string, deviceTypeId uint) string {
	return tenant + "|v2|" + strconv.FormatUint(uint64(deviceTypeId), 10)
}

// legacyProfileResolutionByTypeKey is the key builds before the payload decoder used. This build
// never reads or writes it; it deletes it, because a replica still running that build serves its
// own copy of it until told otherwise, and a publish here must reach that copy too. Dropped by
// the major release that ends support for rolling past them.
func legacyProfileResolutionByTypeKey(tenant string, deviceTypeId uint) string {
	return tenant + "|" + strconv.FormatUint(uint64(deviceTypeId), 10)
}

// dropProfileResolution evicts a device type's cached resolution in BOTH key namespaces (see
// profileResolutionByTypeKey). Every eviction goes through it.
func (capi *CachedApi) dropProfileResolution(ctx context.Context, tenant string, deviceTypeId uint) {
	_ = capi.caches.ProfileResolutionByType.Delete(ctx, profileResolutionByTypeKey(tenant, deviceTypeId))
	_ = capi.caches.ProfileResolutionByType.Delete(ctx, legacyProfileResolutionByTypeKey(tenant, deviceTypeId))
}

// ProfileResolutionByDeviceType serves the resolve path's per-device-type profile read
// from cache, including empty resolutions (an untyped or unpublished device type is
// common and must not query on every event). A lookup without a tenant in context
// bypasses the cache and goes straight to the DB.
//
// A hit is the cached resolution itself, shared by every event of the type and never
// copied: ProfileResolution cannot be changed once built (see its comment), and it is
// returned by value, so the holder's copy is the only thing it can assign to.
func (capi *CachedApi) ProfileResolutionByDeviceType(ctx context.Context, deviceTypeId uint) (ProfileResolution, error) {
	tenant, hasTenant := cacheTenant(ctx)
	if !hasTenant {
		return capi.Api.ProfileResolutionByDeviceType(ctx, deviceTypeId)
	}

	key := profileResolutionByTypeKey(tenant, deviceTypeId)
	if cached, answered, _ := capi.cachedProfileResolution(ctx, key, false); answered {
		return *cached, nil
	}
	return capi.loadProfileResolution(ctx, key, deviceTypeId)
}

// cachedProfileResolution is the cache half of ProfileResolutionByDeviceType (see
// readSharedCache). The pointer is the one the cache shares; it stays in this package.
func (capi *CachedApi) cachedProfileResolution(ctx context.Context, key string,
	memoryOnly bool) (*ProfileResolution, bool, bool) {
	read := func(memoryOnly bool) (*ProfileResolution, bool, bool) {
		return readSharedCache(ctx, capi.caches.ProfileResolutionByType, key,
			capi.decodeOnce(key), memoryOnly)
	}
	if memoryOnly {
		return read(true)
	}
	// The hot path is a memory hit, which takes no flight.
	if v, answered, settled := read(true); answered {
		return v, answered, settled
	}
	// A bucket hit decodes the entry, and decoding COMPILES the version's payload decoder
	// (tens of milliseconds for a large one). Every event of the type that arrives while this
	// replica holds nothing would otherwise do it at once, so they share one. The generation
	// in the flight key keeps an eviction from handing the pre-eviction read to a caller that
	// arrived after it.
	out, _, _ := capi.fills.Do("read|"+key+"|"+strconv.FormatUint(capi.caches.ProfileResolutionByType.Generation(), 10),
		func() (any, error) {
			v, answered, settled := read(false)
			return resolutionRead{v, answered, settled}, nil
		})
	r := out.(resolutionRead)
	return r.v, r.answered, r.settled
}

// decodeOnce is decodeProfileResolution with concurrent decodes of one key joined into one.
//
// 🔴 A MEMORY HIT CAN STILL DECODE. A fill from the database stores the encoded entry and not the
// decoded value, so the first reads after it find bytes with nothing attached and each decodes
// them, which compiles the decoder. The cache keeps one of those decodes; the others were the
// stampede. The decode of a hit that already has its value never runs, so the hot path pays
// nothing for this.
func (capi *CachedApi) decodeOnce(key string) func([]byte) (*ProfileResolution, error) {
	return func(raw []byte) (*ProfileResolution, error) {
		// 🔴 THE FLIGHT IS KEYED ON THE BYTES BEING DECODED, NOT ON A CACHE GENERATION. A caller
		// that read the bytes of version 2 before a publish, and one that reads the refilled bytes
		// of version 3 after it, can both see the same generation (a fill does not move it); one
		// flight for both would hand version 2's decode to the second, and attach it to version 3's
		// entry, which then serves the superseded decoder and metrics until it expires. Same
		// bytes, same decode; different bytes never share. The joiner also checks the bytes the
		// leader decoded are its own, whatever the key says.
		h := fnv.New64a()
		_, _ = h.Write(raw)
		out, err, _ := capi.fills.Do("decode|"+key+"|"+strconv.FormatUint(h.Sum64(), 16)+"|"+strconv.Itoa(len(raw)),
			func() (any, error) {
				res, err := decodeProfileResolution(raw)
				return decoded{raw, res}, err
			})
		if err != nil {
			return nil, err
		}
		if d := out.(decoded); bytes.Equal(d.raw, raw) {
			return d.res, nil
		}
		return decodeProfileResolution(raw)
	}
}

// decoded is a decode and the bytes it was made from.
type decoded struct {
	raw []byte
	res *ProfileResolution
}

// resolutionRead is what one read of the cache answered, carried through a flight.
type resolutionRead struct {
	v                 *ProfileResolution
	answered, settled bool
}

// loadProfileResolution is the database half of ProfileResolutionByDeviceType.
//
// Concurrent loads of one key on this replica are ONE load: building the resolution compiles the
// version's payload decoder, and a publish evicts the entry for every event in flight at once. The
// generation is part of the flight's key, so a load that began before an eviction is never handed
// to a caller that arrived after it (it would be the superseded version), and the leader's
// cancellation does not fail the callers that joined it.
func (capi *CachedApi) loadProfileResolution(ctx context.Context, key string, deviceTypeId uint) (ProfileResolution, error) {
	cache := capi.caches.ProfileResolutionByType
	return retryCacheFill(ctx, cache.Generation, func(gen uint64, retry bool) (*cacheLoadResult[ProfileResolution], error) {
		flightKey := "load|" + key + "|" + strconv.FormatUint(gen, 10)
		return joinCacheLoad(ctx, &capi.fills, flightKey, !retry, func() (ProfileResolution, error) {
			// A caller arriving after a fill finished can reuse its result in memory.
			if cached, answered, _ := capi.cachedProfileResolution(ctx, key, true); answered {
				return *cached, nil
			}
			if hook := profileResolutionLoadHook; hook != nil {
				hook()
			}
			res, err := capi.Api.ProfileResolutionByDeviceType(ctx, deviceTypeId)
			if err == nil {
				_ = cache.SetIfUnchanged(ctx, key, res, gen)
			}
			return res, err
		})
	})
}

// profileResolutionLoadHook, when set by a test before it starts goroutines, runs inside a load
// flight before it reads the database, so a test can hold a leader while others join it.
var profileResolutionLoadHook func()

// PublishDeviceProfile forwards to the DB then evicts the cached resolution of
// every device type adopting the profile: resolution serves the active PUBLISHED
// version (ADR-045 slice c), so a publish is exactly when the cached set changes and
// must be dropped (a draft edit does not change resolution, so def create/update no
// longer evict). Bounded further by the cache TTL if the eviction fan-out fails.
func (capi *CachedApi) PublishDeviceProfile(ctx context.Context, token string,
	label, description *string, publishedBy string) (*DeviceProfileVersion, error) {
	version, err := capi.Api.PublishDeviceProfile(ctx, token, label, description, publishedBy)
	if err != nil {
		return nil, err
	}
	capi.evictProfileResolution(ctx, version.DeviceProfileId)
	return version, nil
}

// RollbackDeviceProfile forwards to the DB then evicts the cached resolution of
// every device type adopting the profile, since the active version pointer (what
// resolution reads) just moved.
func (capi *CachedApi) RollbackDeviceProfile(ctx context.Context, token string, version int32) (*DeviceProfile, error) {
	profile, err := capi.Api.RollbackDeviceProfile(ctx, token, version)
	if err != nil {
		return nil, err
	}
	if profile != nil {
		capi.evictProfileResolution(ctx, profile.ID)
	}
	return profile, nil
}

// 🔴 THERE IS DELIBERATELY NO UpdateDeviceProfile OR RenameDeviceProfile OVERRIDE HERE,
// AND ITS ABSENCE IS AN INVARIANT RATHER THAN AN OMISSION.
//
// One used to sit here: updateDeviceProfile carried the rename in its payload token, and
// a rename changes the denormalized ProfileVersionToken "{profileToken}@{version}"
// (ADR-051) that resolution stamps onto every event — a dependency the metric definitions
// alone did not have — so the override dropped the cached scope of every device type adopting
// the profile.
//
// Two things ended that. The rename moved to its own mutation (Api.RenameDeviceProfile),
// so an update can no longer move a token at all; and a rename is REFUSED once the
// profile has any published version or any adopting device type. evictProfileResolution
// fans out across the ADOPTING TYPES, so on the only path that can still move a token
// there are provably none to evict.
//
// If that guard is ever relaxed — if a published or adopted profile becomes renameable —
// this override has to come back, because the stamped scope token would then be stale in
// every ingest cache. The guard and this absence are one decision, and the guard's
// comment in api_profiles.go is where it is argued.

// evictProfileResolution drops the cached resolution of every device type adopting
// the profile whose active version changed. The ingest cache is keyed by device
// type (what the hot path has), but versioning lives on the profile (ADR-045), so
// eviction fans back out across the adopting types. A shared profile is rare and
// this is off the hot path; the cache TTL bounds any miss.
func (capi *CachedApi) evictProfileResolution(ctx context.Context, profileId uint) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capi.evictAfterCommit(ctx, "profile-resolution", func(ctx context.Context) {
		rctx, cancel := context.WithTimeout(ctx, evictionReadTimeout)
		typeIds, err := capi.Api.deviceTypeIdsForProfile(rctx, profileId)
		cancel()
		if err != nil {
			log.Warn().Err(err).Str("tenant", tenant).Uint("profileId", profileId).
				Msg("Could not list the device types adopting a profile to evict their cached profile " +
					"resolutions; they are served until the cache's time to live expires.")
			return
		}
		for _, typeId := range typeIds {
			capi.dropProfileResolution(ctx, tenant, typeId)
		}
	})
}

func (capi *CachedApi) PublishDeviceProfileReviewed(ctx context.Context, token string, label, description *string, publishedBy string, automationReviewToken *string, publishedById *string) (*DeviceProfileVersion, error) {
	version, err := capi.Api.PublishDeviceProfileReviewed(ctx, token, label, description, publishedBy, automationReviewToken, publishedById)
	if err != nil {
		return nil, err
	}
	capi.evictProfileResolution(ctx, version.DeviceProfileId)
	return version, nil
}
func (capi *CachedApi) RollbackDeviceProfileWithReason(ctx context.Context, token string, version int32, reason *string) (*DeviceProfile, error) {
	profile, err := capi.Api.RollbackDeviceProfileWithReason(ctx, token, version, reason)
	if err != nil {
		return nil, err
	}
	if profile != nil {
		capi.evictProfileResolution(ctx, profile.ID)
	}
	return profile, nil
}
