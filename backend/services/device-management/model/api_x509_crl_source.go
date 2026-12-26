// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/devicechain-io/dc-microservice/x509trust/ocspclient"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// FETCHED REVOCATION LISTS. A source is an address the tenant names; what it serves is stored by
// PutDeviceRevocationList exactly as an upload is, so nothing here decides whether to believe a
// list. A fetch that fails changes nothing that is enforced: the stored list stays, grows old,
// and the anchor's revocation mode says what an old list means.

const (
	crlFetchTimeout = 10 * time.Second
	// crlFetchRetry is both the lease a claim takes and the wait after a failure.
	crlFetchRetry = 5 * time.Minute
	// A tenant's share of one pass: how long it may hold a worker and how many sources it may read.
	crlTenantBudget  = 30 * time.Second
	crlTenantSources = 20
	crlFetchWorkers  = 4
)

// CrlFetcher downloads one list, or says in a code why there is none.
type CrlFetcher interface {
	// FetchCRL is the background refresh: it waits for a slot.
	FetchCRL(ctx context.Context, url string, maxBytes int) ([]byte, ocspclient.Reason)
	// FetchCRLFor is a tenant's request, from slots the refresh does not use, one per tenant.
	FetchCRLFor(ctx context.Context, tenant, url string, maxBytes int) ([]byte, ocspclient.Reason)
}

// fetchRevocationList downloads the list at url and stores it. asker is the tenant whose request
// this is, or empty for the background refresh. A stored list whose newly revoked
// sessions could not be confirmed ended is a success: that retry has its own queue.
func (api *Api) fetchRevocationList(ctx context.Context, asker, anchorToken, url, chain string) (*RevocationListPutResult, error) {
	if api.CrlFetcher == nil {
		return nil, identity.InvalidAnchor("this instance does not fetch revocation lists")
	}
	maxBytes := api.RevocationLimits().MaxCrlBytes
	fctx, cancel := context.WithTimeout(ctx, crlFetchTimeout)
	var raw []byte
	var reason ocspclient.Reason
	if asker == "" {
		raw, reason = api.CrlFetcher.FetchCRL(fctx, url, maxBytes)
	} else {
		raw, reason = api.CrlFetcher.FetchCRLFor(fctx, asker, url, maxBytes)
	}
	cancel()
	if reason == ocspclient.ReasonSaturated {
		return nil, identity.InvalidAnchor("another revocation list is being fetched right now; try again in a few seconds")
	}
	if reason != ocspclient.ReasonNone {
		return nil, identity.InvalidAnchor("the revocation list could not be fetched: %s", reason)
	}
	res, err := api.PutDeviceRevocationList(ctx, &RevocationListPutRequest{
		AnchorToken: anchorToken, Crl: raw, IssuerChainPem: chain, Fetched: true})
	if _, err = SessionsEndedOf(err); err != nil {
		return nil, err
	}
	return res, nil
}

// nextCrlFetch is when a list just stored is fetched again: after the source's interval, or when
// the list expires if that is sooner, and never sooner than the retry wait.
func nextCrlFetch(now time.Time, refreshSeconds int32, nextUpdate time.Time) time.Time {
	next := now.Add(time.Duration(refreshSeconds) * time.Second)
	if nextUpdate.Before(next) {
		next = nextUpdate
	}
	if floor := now.Add(crlFetchRetry); next.Before(floor) {
		next = floor
	}
	return next.UTC()
}

// SetDeviceRevocationListSource creates a source of the anchor or replaces its settings.
//
// The list is fetched and stored FIRST, so a wrong address, a list of another CA or one that has
// expired is refused here, to the person who typed it, and the mode below is decided with the list
// in place. The anchor row is locked only afterwards, never across the download.
func (api *Api) SetDeviceRevocationListSource(ctx context.Context, req *DeviceRevocationListSourceSetRequest) (*DeviceRevocationListSource, error) {
	tenant, err := ctxTenant(ctx)
	if err != nil {
		return nil, err
	}
	refresh, err := req.Validate()
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(req.AnchorToken)
	named, err := api.trustAnchorByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	chain := ""
	if req.IssuerChainPem != nil {
		chain = strings.TrimSpace(*req.IssuerChainPem)
	}
	// Everything that does not depend on the list, before it is downloaded and stored.
	if req.RevocationMode != nil {
		if _, ok := identity.RevocationModeFromEnum(*req.RevocationMode); !ok {
			return nil, identity.InvalidAnchor("revocationMode must be ENTRIES or REQUIRE_CURRENT")
		}
	}
	if len(chain) > maxIssuerChainBytes {
		return nil, identity.InvalidAnchor("issuerChainPem is larger than %d bytes", maxIssuerChainBytes)
	}
	// Counted again below under the anchor's lock, which is what holds the limit.
	if _, _, _, err := api.crlSourceSlot(api.RDB.DB(ctx), tenant, named, req.Url); err != nil {
		return nil, err
	}
	stored, err := api.fetchRevocationList(ctx, tenant, token, req.Url, chain)
	if err != nil {
		return nil, err
	}

	var source DeviceRevocationListSource
	kept := false // the list just stored is this anchor's, so a refusal must say it is in force
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := identity.LockTrustAnchorByToken(tx, token)
		if err != nil {
			return err
		}
		kept = stored.List.TrustAnchorId == locked.ID
		if locked.ID != named.ID {
			return identity.InvalidAnchor("trust anchor %q was replaced while its list was being fetched; repeat it", token)
		}
		// The anchor's lock serialises the count with the insert.
		var found, first bool
		source, found, first, err = api.crlSourceSlot(tx, tenant, locked, req.Url)
		if err != nil {
			return err
		}
		mode := req.RevocationMode
		if mode == nil && first {
			safe := string(x509trust.ModeRequireCurrent)
			mode = &safe
		}
		if mode != nil {
			if err := api.applyRevocationSettings(tx, locked, &DeviceTrustAnchorUpdateRequest{
				RevocationMode: OptionalRevocationMode{Set: true, Value: mode}}); err != nil {
				if req.RevocationMode == nil {
					return identity.InvalidAnchor("an anchor's first revocation list source makes it refuse certificates with "+
						"no current list, and that is not possible yet. Send revocationMode ENTRIES to add this source "+
						"without it: %v", err)
				}
				return err
			}
			if err := tx.Save(locked).Error; err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		source.IssuerChainPem, source.RefreshSeconds = chain, refresh
		source.LastAttemptAt, source.LastSuccessAt, source.LastError = &now, &now, nil
		source.NextFetchAt = nextCrlFetch(now, refresh, stored.List.NextUpdate)
		if found {
			return tx.Save(&source).Error
		}
		return tx.Create(&source).Error
	})
	if err != nil && kept {
		return nil, fmt.Errorf("%w. The list itself was fetched and is stored", err)
	}
	if err != nil {
		return nil, err
	}
	return &source, nil
}

// crlSourceSlot is the anchor's source at url, whether it exists, and whether the anchor has none
// yet. It refuses a new one over the limit.
func (api *Api) crlSourceSlot(db *gorm.DB, tenant string, anchor *DeviceTrustAnchor, url string) (source DeviceRevocationListSource, found, first bool, err error) {
	var all []DeviceRevocationListSource
	if err := db.Where("tenant_id = ? AND trust_anchor_id = ?", tenant, anchor.ID).Find(&all).Error; err != nil {
		return source, false, false, err
	}
	for _, s := range all {
		if s.Url == url {
			return s, true, false, nil
		}
	}
	if limit := api.RevocationLimits().MaxListsPerAnchor; len(all) >= limit {
		return source, false, false, identity.InvalidAnchor("trust anchor %q already has %d revocation list sources, the most it may have", anchor.Token, limit)
	}
	return DeviceRevocationListSource{TrustAnchorId: anchor.ID, Url: url}, false, len(all) == 0, nil
}

// DeleteDeviceRevocationListSource stops the fetches from one address and reports whether there was
// such a source. The stored list stays in force and grows old like an uploaded one.
func (api *Api) DeleteDeviceRevocationListSource(ctx context.Context, anchorToken, url string) (bool, error) {
	tenant, err := ctxTenant(ctx)
	if err != nil {
		return false, err
	}
	anchor, err := api.trustAnchorByToken(ctx, strings.TrimSpace(anchorToken))
	if err != nil {
		return false, err
	}
	res := api.RDB.DB(ctx).Where("tenant_id = ? AND trust_anchor_id = ? AND url = ?", tenant, anchor.ID, url).
		Delete(&DeviceRevocationListSource{TrustAnchorId: anchor.ID, Url: url})
	return res.RowsAffected > 0, res.Error
}

// DeviceRevocationListSourcesOf reads the anchor's sources.
func (api *Api) DeviceRevocationListSourcesOf(ctx context.Context, anchorId uint) ([]DeviceRevocationListSource, error) {
	tenant, err := ctxTenant(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DeviceRevocationListSource, 0)
	err = api.RDB.DB(ctx).Where("tenant_id = ? AND trust_anchor_id = ?", tenant, anchorId).Order("url").Find(&out).Error
	return out, err
}

// FetchDueRevocationLists is one background pass: every source that is due, a few tenants at a
// time, each within its own budget, so a tenant whose servers never answer delays only itself.
// A source that fails is recorded on its row and is not a failed pass.
func (api *Api) FetchDueRevocationLists(ctx context.Context) error {
	if api.CrlFetcher == nil {
		return nil
	}
	tenants, err := api.RDB.TenantsWithMatching(ctx, &DeviceRevocationListSource{}, func(db *gorm.DB) *gorm.DB {
		return db.Where("next_fetch_at <= ?", time.Now().UTC())
	})
	if err != nil {
		return err
	}
	_, err = core.ForEachTenantN(core.WithoutSystemContext(ctx), tenants, crlFetchWorkers, func(ctx context.Context, tenant string) error {
		ctx, cancel := context.WithTimeout(ctx, crlTenantBudget)
		defer cancel()
		return api.fetchDueRevocationListsOf(ctx, tenant)
	})
	return err
}

func (api *Api) fetchDueRevocationListsOf(ctx context.Context, tenant string) error {
	var due []DeviceRevocationListSource
	if err := api.RDB.DB(ctx).Where("tenant_id = ? AND next_fetch_at <= ?", tenant, time.Now().UTC()).
		Order("next_fetch_at, trust_anchor_id, url").Limit(crlTenantSources).Find(&due).Error; err != nil {
		return err
	}
	for i := range due {
		if ctx.Err() != nil {
			return nil // The tenant's budget is spent. What is left is still due on the next pass.
		}
		if err := api.fetchDueRevocationList(ctx, tenant, &due[i]); err != nil {
			return err
		}
	}
	return nil
}

func (api *Api) fetchDueRevocationList(ctx context.Context, tenant string, s *DeviceRevocationListSource) error {
	now := time.Now().UTC()
	row := func(ctx context.Context) *gorm.DB {
		return api.RDB.DB(ctx).Model(&identity.CrlSourceProgress{}).
			Where("tenant_id = ? AND trust_anchor_id = ? AND url = ?", tenant, s.TrustAnchorId, s.Url)
	}
	// The claim: of the replicas that read this source as due, one still finds it due here.
	claim := row(ctx).Where("next_fetch_at <= ?", now).
		Updates(map[string]any{"next_fetch_at": now.Add(crlFetchRetry), "last_attempt_at": now})
	if claim.Error != nil || claim.RowsAffected == 0 {
		return claim.Error
	}
	var anchor DeviceTrustAnchor
	if err := api.RDB.DB(ctx).Select("token").Where("id = ?", s.TrustAnchorId).First(&anchor).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil // Deleted meanwhile, and its sources with it.
		}
		return err
	}
	stored, err := api.fetchRevocationList(ctx, "", anchor.Token, s.Url, s.IssuerChainPem)
	// The outcome is written even when the tenant's budget ran out during the fetch.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), crlFetchTimeout)
	defer cancel()
	if err != nil {
		reason := "internal error"
		if class, ok := integrity.Refused(err); ok && class == integrity.ClassInvalid {
			reason = err.Error()
		}
		log.Warn().Err(err).Str("tenant", tenant).Str("anchor", anchor.Token).Msg("A revocation list was not refreshed from its source.")
		return row(wctx).Update("last_error", strings.ToValidUTF8(reason[:min(len(reason), 512)], "")).Error
	}
	return row(wctx).Updates(map[string]any{"last_success_at": now, "last_error": nil,
		"next_fetch_at": nextCrlFetch(now, s.RefreshSeconds, stored.List.NextUpdate)}).Error
}
