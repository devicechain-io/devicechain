// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// ShareLinkDefaultTTL is a link's lifetime when its issuer names none.
	ShareLinkDefaultTTL = 24 * time.Hour
	// ShareLinkMaxTTL is the longest lifetime a link may be issued with.
	ShareLinkMaxTTL = 7 * 24 * time.Hour
	// shareLinkMinTTL keeps an issuer from minting links that expire before they can be sent.
	shareLinkMinTTL = 5 * time.Minute
	// maxShareLinksPerDashboard bounds the live (unexpired, unrevoked) links of one dashboard.
	maxShareLinksPerDashboard = 100
	// shareLinkListPage is the largest page of links one list returns.
	shareLinkListPage = 100
)

// Revocation reasons. A closed set, because it is stored and shown.
const (
	ShareRevokedByAdmin     = "revoked"
	ShareRevokedUnshared    = "customer-unshared"
	ShareRevokedDashboardGo = "dashboard-deleted"
)

// errNotSharedWithCustomer refuses a link for a customer the dashboard is not shared with.
var errNotSharedWithCustomer = integrity.NewRefusal(integrity.ClassInvalid,
	"share the dashboard with the customer before issuing a public link for it")

// ErrShareLinkUnavailable is the one answer a public reader gets for every credential that does
// not open a board right now: unknown, malformed, expired, revoked, or no longer backed by the
// dashboard, the share, the customer or the issuer. One answer, so the endpoint is no oracle.
var ErrShareLinkUnavailable = errors.New("this link is not available")

// ErrShareLinksDisabled refuses every share-link operation for a tenant the operator has not
// enabled share links for.
var ErrShareLinksDisabled = &shareLinksDisabledError{}

type shareLinksDisabledError struct{}

func (*shareLinksDisabledError) Error() string {
	return "public share links are not enabled for this tenant"
}

func (*shareLinksDisabledError) Extensions() map[string]any {
	return map[string]any{"code": "SHARE_LINKS_DISABLED"}
}

// IssuerChecker asks user-management for a person's standing as a link issuer in a tenant.
type IssuerChecker interface {
	IssuerStanding(ctx context.Context, tenant, principal string) (sharelink.IssuerStanding, error)
}

// OwnershipChecker asks device-management which of a customer's devices it owns, since when.
type OwnershipChecker interface {
	Eligibility(ctx context.Context, tenant string, in sharelink.EligibilityInput) (sharelink.EligibilityResult, error)
}

// ReadingsReader asks event-management for the readings of series.
type ReadingsReader interface {
	Readings(ctx context.Context, tenant string, in sharelink.ReadingsInput) ([][]sharelink.Point, error)
}

// ShareLinkPolicy is everything share links need. Nil on the Api means share links are off for
// every tenant, which is the default.
type ShareLinkPolicy struct {
	// Tenants are the tenants the operator enabled share links for. Every other tenant is
	// refused, for issuing and for reading alike.
	Tenants  map[string]bool
	Key      *credential.ShareLinkKey
	Issuers  IssuerChecker
	Owners   OwnershipChecker
	Readings ReadingsReader
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (p *ShareLinkPolicy) enabled(tenant string) bool {
	return p != nil && p.Tenants[tenant] && p.Key != nil && p.Issuers != nil && p.Owners != nil && p.Readings != nil
}

func (p *ShareLinkPolicy) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

// shareSeries is one entry of a link's manifest: an opaque id the viewer names, and the device
// and measurement only the server knows it stands for.
type shareSeries struct {
	ID          string `json:"id"`
	DeviceID    int64  `json:"deviceId"`
	DeviceToken string `json:"deviceToken"`
	Measurement string `json:"measurement"`
}

// shareLinkIssuer is the caller of an issuing, listing or revoking operation, once it has been
// established that they may. It is a person: a tenant access token of an unscoped member, not
// an agent's, holding dashboard:write and member:write, in a tenant with share links enabled,
// whom user-management still answers for.
type shareLinkIssuer struct {
	tenant    string
	principal string
	standing  sharelink.IssuerStanding
}

func (api *Api) shareLinkIssuer(ctx context.Context) (*shareLinkIssuer, error) {
	for _, required := range []auth.Authority{auth.DashboardWrite, auth.MemberWrite} {
		if err := auth.Authorize(ctx, required); err != nil {
			return nil, err
		}
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	tenant, tok := core.TenantFromContext(ctx)
	if !ok || !tok || claims.TokenType != auth.TokenTypeAccess || claims.Tenant != tenant ||
		claims.Email == "" || claims.ActingAsSuperuser || auth.IsAgentOrigin(claims) {
		return nil, auth.ErrForbidden
	}
	if !api.ShareLinks.enabled(tenant) {
		return nil, ErrShareLinksDisabled
	}
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	standing, err := api.ShareLinks.Issuers.IssuerStanding(ctx, tenant, claims.Email)
	if err != nil {
		return nil, err
	}
	if !standing.Qualifies || standing.Grant == "" {
		return nil, auth.ErrForbidden
	}
	return &shareLinkIssuer{tenant: tenant, principal: claims.Email, standing: standing}, nil
}

// CreateDashboardShareLink issues a link to version of the dashboard, showing customer's
// readings, for ttl (ShareLinkDefaultTTL when nil). It returns the link and its credential;
// the credential is returned here once and never again.
//
// The version must be the one viewers are served now, and the dashboard must already be shared
// with the customer: a link discloses to anyone what the dashboard's signed-in sharing already
// discloses to that customer's members, and nothing else. Every series of the version is
// resolved here to an explicit device and measurement, and every device must be the customer's
// today; a version the public form cannot carry is refused whole, never published in part.
func (api *Api) CreateDashboardShareLink(ctx context.Context, dashboard, customer string, version int32,
	ttl *time.Duration) (*DashboardShareLink, string, error) {
	issuer, err := api.shareLinkIssuer(ctx)
	if err != nil {
		return nil, "", err
	}
	lifetime := ShareLinkDefaultTTL
	if ttl != nil {
		lifetime = *ttl
	}
	if lifetime < shareLinkMinTTL || lifetime > ShareLinkMaxTTL {
		return nil, "", integrity.NewRefusal(integrity.ClassInvalid, "a share link expires after at least 5 minutes and at most 7 days")
	}
	if core.ValidateToken(customer) != nil || version < 1 {
		return nil, "", integrity.NewRefusal(integrity.ClassInvalid, "a share link names a customer and a published version")
	}
	policy := api.ShareLinks

	// Compile and check ownership OUTSIDE the transaction: they call device-management, and a
	// dashboard row lock is not held across a network call. The transaction below re-checks
	// everything they read that could have moved meanwhile.
	dash, snapshot, err := api.publishedSnapshot(ctx, dashboard, version)
	if err != nil {
		return nil, "", err
	}
	if err := api.RDB.DB(ctx).Where("dashboard_id = ? AND anchor_kind = ? AND anchor_token = ?",
		dash.ID, auth.AnchorKindCustomer, customer).Take(&DashboardShare{}).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", errNotSharedWithCustomer
		}
		return nil, "", err
	}
	payload, manifest, err := compileSharePayload(snapshot.Definition)
	if err != nil {
		return nil, "", err
	}
	owned, err := policy.Owners.Eligibility(ctx, issuer.tenant, eligibilityQuestion(sharelink.Ref{Token: customer}, manifest))
	if err != nil {
		return nil, "", err
	}
	if owned.CustomerID == 0 {
		return nil, "", integrity.NewRefusal(integrity.ClassInvalid, "the customer does not exist")
	}
	if err := pinManifest(manifest, owned); err != nil {
		return nil, "", err
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return nil, "", err
	}
	credentialText, digest, err := policy.Key.NewShareLinkCredential()
	if err != nil {
		return nil, "", err
	}
	now := policy.now()
	link := &DashboardShareLink{
		ID: uuid.NewString(), Digest: digest, KeyId: policy.Key.KeyId(),
		DashboardID: dash.ID, DashboardToken: dash.Token, VersionID: snapshot.ID, Version: version,
		CustomerID: owned.CustomerID, CustomerToken: customer,
		Issuer: issuer.principal, IssuerGrant: issuer.standing.Grant,
		Payload: payload, Manifest: manifestJSON,
		CreatedAt: now, ExpiresAt: now.Add(lifetime),
	}
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := lockDashboard(tx, dashboard)
		if err != nil {
			return err
		}
		if locked.ID != dash.ID || locked.PublishedVersion == nil || *locked.PublishedVersion != version {
			return integrity.NewRefusal(integrity.ClassInvalid, "the version is no longer the one viewers are served; review the dashboard again")
		}
		var share DashboardShare
		if err := tx.Where("dashboard_id = ? AND anchor_kind = ? AND anchor_token = ?",
			locked.ID, auth.AnchorKindCustomer, customer).Take(&share).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotSharedWithCustomer
			}
			return err
		}
		link.ShareSince = share.CreatedAt
		var live int64
		if err := tx.Model(&DashboardShareLink{}).Where("dashboard_id = ? AND revoked_at IS NULL AND expires_at > ?",
			locked.ID, now).Count(&live).Error; err != nil {
			return err
		}
		if live >= maxShareLinksPerDashboard {
			return integrity.NewRefusal(integrity.ClassInvalid, "this dashboard has the most live public links it may have; revoke one first")
		}
		if err := tx.Create(link).Error; err != nil {
			return err
		}
		return auditShareLink(tx, link, issuer.principal, "created", "issued")
	})
	if err != nil {
		return nil, "", err
	}
	return link, credentialText, nil
}

// publishedSnapshot reads the dashboard and the version it names, which must be the version
// viewers are served now.
func (api *Api) publishedSnapshot(ctx context.Context, dashboard string, version int32) (*Dashboard, *DashboardVersion, error) {
	dash, snapshot, err := api.PublishedDashboard(ctx, dashboard)
	if err != nil {
		return nil, nil, err
	}
	if snapshot.Version != version {
		return nil, nil, integrity.NewRefusal(integrity.ClassInvalid, "the version is no longer the one viewers are served; review the dashboard again")
	}
	return dash, snapshot, nil
}

// eligibilityQuestion asks about every distinct device of a manifest.
func eligibilityQuestion(customer sharelink.Ref, manifest []shareSeries) sharelink.EligibilityInput {
	in := sharelink.EligibilityInput{Customer: customer, Devices: []sharelink.Ref{}}
	seen := map[string]bool{}
	for _, s := range manifest {
		if !seen[s.DeviceToken] {
			seen[s.DeviceToken] = true
			in.Devices = append(in.Devices, sharelink.Ref{ID: s.DeviceID, Token: s.DeviceToken})
		}
	}
	return in
}

// pinManifest records each device's row id, refusing the link if any device is not the
// customer's today.
func pinManifest(manifest []shareSeries, owned sharelink.EligibilityResult) error {
	ids := make(map[string]int64, len(owned.Devices))
	for _, d := range owned.Devices {
		ids[d.Token] = d.ID
	}
	for i := range manifest {
		id := ids[manifest[i].DeviceToken]
		if id == 0 {
			return integrity.NewRefusal(integrity.ClassInvalid, "device \""+manifest[i].DeviceToken+
				"\" is not one of the customer's devices; a public link shows only the customer's own devices")
		}
		manifest[i].DeviceID = id
	}
	return nil
}

// DashboardShareLinks lists a dashboard's links, newest first, without their digests or
// payloads. offset pages through them.
func (api *Api) DashboardShareLinks(ctx context.Context, dashboard string, offset int32) ([]DashboardShareLink, error) {
	if _, err := api.shareLinkIssuer(ctx); err != nil {
		return nil, err
	}
	found, err := api.DashboardsByToken(ctx, []string{dashboard})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	links := make([]DashboardShareLink, 0)
	err = api.RDB.DB(ctx).Omit("digest", "payload", "manifest", "issuer_grant").
		Where("dashboard_id = ?", found[0].ID).
		Order("created_at DESC, id ASC").Limit(shareLinkListPage).Offset(max(0, int(offset))).Find(&links).Error
	return links, err
}

// RevokeDashboardShareLink revokes one link. Revoking a revoked link changes nothing.
func (api *Api) RevokeDashboardShareLink(ctx context.Context, id string) (*DashboardShareLink, error) {
	issuer, err := api.shareLinkIssuer(ctx)
	if err != nil {
		return nil, err
	}
	if uuid.Validate(id) != nil {
		return nil, gorm.ErrRecordNotFound
	}
	var link DashboardShareLink
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("digest", "payload", "manifest", "issuer_grant").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", id).Take(&link).Error; err != nil {
			return err
		}
		if link.RevokedAt != nil {
			return nil
		}
		return revokeShareLinks(tx, issuer.principal, ShareRevokedByAdmin, api.ShareLinks.now(), "id = ?", id)
	})
	if err != nil {
		return nil, err
	}
	if link.RevokedAt == nil {
		now := api.ShareLinks.now()
		reason := ShareRevokedByAdmin
		link.RevokedAt, link.RevokedReason = &now, &reason
	}
	return &link, nil
}

// RevokeDashboardShareLinks revokes every live link of a dashboard and reports how many.
func (api *Api) RevokeDashboardShareLinks(ctx context.Context, dashboard string) (int64, error) {
	issuer, err := api.shareLinkIssuer(ctx)
	if err != nil {
		return 0, err
	}
	found, err := api.DashboardsByToken(ctx, []string{dashboard})
	if err != nil {
		return 0, err
	}
	if len(found) == 0 {
		return 0, gorm.ErrRecordNotFound
	}
	var revoked int64
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockDashboard(tx, dashboard); err != nil {
			return err
		}
		var err error
		revoked, err = countLive(tx, "dashboard_id = ?", found[0].ID)
		if err != nil {
			return err
		}
		return revokeShareLinks(tx, issuer.principal, ShareRevokedByAdmin, api.ShareLinks.now(), "dashboard_id = ?", found[0].ID)
	})
	return revoked, err
}

func countLive(tx *gorm.DB, where string, args ...any) (int64, error) {
	var n int64
	err := tx.Model(&DashboardShareLink{}).Where(where, args...).Where("revoked_at IS NULL").Count(&n).Error
	return n, err
}

// revokeShareLinks revokes the live links matching where, auditing each, inside tx.
func revokeShareLinks(tx *gorm.DB, actor, reason string, now time.Time, where string, args ...any) error {
	var links []DashboardShareLink
	if err := tx.Select("tenant_id", "id", "dashboard_id", "customer_token", "version").
		Where(where, args...).Where("revoked_at IS NULL").Find(&links).Error; err != nil {
		return err
	}
	if len(links) == 0 {
		return nil
	}
	ids := make([]string, len(links))
	for i := range links {
		ids[i] = links[i].ID
	}
	if err := tx.Model(&DashboardShareLink{}).Where("id IN ? AND revoked_at IS NULL", ids).
		Updates(map[string]any{"revoked_at": now, "revoked_reason": reason}).Error; err != nil {
		return err
	}
	for i := range links {
		if err := auditShareLink(tx, &links[i], actor, "revoked", reason); err != nil {
			return err
		}
	}
	return nil
}

func auditShareLink(tx *gorm.DB, link *DashboardShareLink, actor, action, reason string) error {
	return tx.Create(&DashboardShareLinkAudit{
		LinkID: link.ID, DashboardID: link.DashboardID, CustomerToken: link.CustomerToken, Version: link.Version,
		Actor: actor, Action: action, Reason: reason, CreatedAt: time.Now().UTC(),
	}).Error
}

// shareLinkActor names whoever changed a dashboard in a way that revoked links.
func shareLinkActor(ctx context.Context) string {
	if claims, ok := auth.ClaimsFromContext(ctx); ok {
		if claims.Email != "" {
			return claims.Email
		}
		return claims.Subject
	}
	return "system"
}

// OpenShareLink is the grant check of every public read. It returns the link a credential
// opens right now, under that link's tenant, or ErrShareLinkUnavailable.
//
// 🔴 THE DIGEST LOOKUP IS THE ONLY STATEMENT NOT CONFINED TO A TENANT, AND IT READS ONE COLUMN.
// An anonymous credential carries no tenant, so the first read finds which tenant's row has
// this digest, and nothing else. Everything after it runs under that tenant, and every
// identity the reads use comes from the stored row, never from the request. The checks are, in
// order: the tenant is still enabled for share links and not deleted; the link is unrevoked and
// unexpired; the dashboard and the pinned version rows still exist; the dashboard is still
// shared with the customer by the same share; and user-management still answers the issuer
// with the same grant.
func (api *Api) OpenShareLink(ctx context.Context, presented string) (*DashboardShareLink, error) {
	policy := api.ShareLinks
	if policy == nil || policy.Key == nil {
		return nil, ErrShareLinkUnavailable
	}
	digest, ok := policy.Key.ShareLinkDigest(presented)
	if !ok {
		return nil, ErrShareLinkUnavailable
	}
	now := policy.now()
	const live = "digest = ? AND key_id = ? AND revoked_at IS NULL AND expires_at > ?"
	var locator []DashboardShareLink
	// The one cross-tenant read: an anonymous viewer has no tenant until its link names one.
	if err := api.RDB.DB(core.WithSystemContext(ctx)).Select("tenant_id").
		Where(live, digest, policy.Key.KeyId(), now).Limit(1).Find(&locator).Error; err != nil || len(locator) != 1 {
		return nil, ErrShareLinkUnavailable
	}
	tenant := locator[0].TenantId
	if !policy.enabled(tenant) {
		return nil, ErrShareLinkUnavailable
	}
	ctx = core.WithTenant(ctx, tenant)
	if api.refuseDeletedTenant(ctx) != nil {
		return nil, ErrShareLinkUnavailable
	}
	db := api.RDB.DB(ctx)
	var link DashboardShareLink
	if err := db.Where(live, digest, policy.Key.KeyId(), now).Take(&link).Error; err != nil {
		return nil, ErrShareLinkUnavailable
	}
	var versions int64
	if err := db.Model(&DashboardVersion{}).Where("id = ? AND dashboard_id = ? AND version = ?",
		link.VersionID, link.DashboardID, link.Version).Count(&versions).Error; err != nil || versions != 1 {
		return nil, ErrShareLinkUnavailable
	}
	var dashboards int64
	if err := db.Model(&Dashboard{}).Where("id = ?", link.DashboardID).Count(&dashboards).Error; err != nil || dashboards != 1 {
		return nil, ErrShareLinkUnavailable
	}
	var share DashboardShare
	if err := db.Where("dashboard_id = ? AND anchor_kind = ? AND anchor_token = ?",
		link.DashboardID, auth.AnchorKindCustomer, link.CustomerToken).Take(&share).Error; err != nil ||
		!share.CreatedAt.Equal(link.ShareSince) {
		return nil, ErrShareLinkUnavailable
	}
	standing, err := policy.Issuers.IssuerStanding(ctx, tenant, link.Issuer)
	if err != nil || !standing.Qualifies || standing.Grant == "" || standing.Grant != link.IssuerGrant {
		return nil, ErrShareLinkUnavailable
	}
	return &link, nil
}

// PruneShareBudgets removes the public endpoint's counters idle for seven days.
func (api *Api) PruneShareBudgets(ctx context.Context) error {
	cutoff := time.Now().Add(-7*24*time.Hour).Unix() / 60
	return api.RDB.DB(ctx).Where("window_minute < ?", cutoff).Delete(&DashboardShareBudget{}).Error
}
