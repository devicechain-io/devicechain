// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package admin is the instance-scoped control plane for user-management
// (ADR-033): the application service behind the admin GraphQL API. It manages the
// global identity directory, the per-tenant memberships, the global role catalog,
// and the tenant registry — all of which are instance-global iam entities reached
// through the system context (see iam.Store).
//
// It is the admin-plane counterpart to identity.Manager: where the Manager owns
// authentication (tokens, the signing key, login), this Service owns the
// administration of the principals those tokens describe. Authorization is
// enforced at the GraphQL resolver layer (auth.Authorize on a system authority);
// the Service itself is unauthenticated business logic.
package admin

import (
	"context"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/credential"
	"time"

	"errors"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/deadletters"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/purge"
)

// TenantActuation notifies area fences after committed tenant lifecycle writes.
type TenantActuation interface {
	TenantDisabled(ctx context.Context, tenant string, generation int) error
	TenantPurgeBegan(ctx context.Context, tenant string) error
}

// SetTenantActuation installs the tenant lifecycle notifier during startup.
func (s *Service) SetTenantActuation(notifier TenantActuation) { s.tenantActuation = notifier }

// SetTenantCreationInitializer installs the Command Delivery handoff at startup.
func (s *Service) SetTenantCreationInitializer(initialize iam.TenantCreationInitializer) {
	s.initializeTenant = initialize
}

// requireTenantActuation refuses incomplete wiring when agent actions can be in flight.
func (s *Service) requireTenantActuation() error {
	if s.tenantActuation == nil && s.agentActuation {
		return errors.New("tenant actuation notifier not wired")
	}
	return nil
}

// Service is the admin control-plane application service. It wraps the iam store
// and (in later phases) adds the cross-cutting logic the raw store should not own:
// password hashing on identity creation and authority validation on role writes.
type Service struct {
	iam *iam.Store

	// agentActuation is the instance flag for agent actions (SetAgentActuation): whether an OAuth
	// client may be registered for an act:* scope.
	agentActuation   bool
	tenantActuation  TenantActuation
	initializeTenant iam.TenantCreationInitializer
	// restrictCreation gives a new tenant the creation proof enforcement needs. It is
	// decided once, from the build and the static configuration: without owner enrolment
	// no proof is possible, so the tenant is created without one and can never enforce.
	// An enrolment that is configured but not ready refuses the creation instead.
	restrictCreation bool

	delegatedAlarmAck bool

	// DiagnosticsPreview is the pod opt-in for future diagnostic role grants.
	DiagnosticsPreview config.DiagnosticsPreview

	// settle and tokenHold are the purge coordinator's two windows (ADR-077), carried here
	// so a caller asking what a deletion is waiting on gets an answer derived from the
	// SAME values the coordinator decides on.
	//
	// 🔴 THEY ARE PASSED IN RATHER THAN READ FROM CONFIG HERE, and rather than restated as
	// constants, because a surface that restated them would keep answering confidently
	// after an operator changed one — telling them a deletion finishes at a time it will
	// not. The zero value is honest about not knowing: see TenantDeletionProgress.
	settle    time.Duration
	tokenHold time.Duration

	// dead is the ADR-024 store.
	//
	// 🔴 A NIL ONE IS AN ERROR, NOT AN EMPTY PAGE, and the first version of this had it
	// the other way round. Tolerating nil meant a service wired without a store answered
	// "no dead letters — nothing has been given up on" to every query, forever, while the
	// table filled — and that is exactly what happened: the store was created AFTER the
	// admin handler captured it. The fail-open did not soften a defect, it concealed one.
	dead *deadletters.Store

	// viewerBaseline is the read-only authority set every enabled tenant member receives
	// on top of its roles (identity.ViewerAuthorities). The tenant plane counts it as held
	// by every member — an administrator holding device:read only through the baseline may
	// still assign the built-in viewer role. Nil until SetViewerBaseline, which is the
	// strict reading: nothing is held that a role does not grant.
	viewerBaseline []string

	// saKey is what service-account secrets are digested under (SetServiceAccountSecretKey).
	// Nil refuses every mint rather than writing a digest nothing could verify.
	saKey *credential.DeviceSecretKey

	// secrets is the secret store an identity's second-factor seed is sealed in
	// (SetSecretStore). Deleting an identity that has a factor needs it, and is refused
	// without it rather than leaving the seed behind.
	secrets secrets.SecretStore
}

// SetSecretStore installs the secret store second-factor seeds are sealed in. main wires it
// beside the identity manager, which seals into the same store.
func (s *Service) SetSecretStore(store secrets.SecretStore) { s.secrets = store }

// SetViewerBaseline tells the service which authorities every enabled tenant member holds
// without a role granting them. main wires it from the identity package, which owns the
// list.
func (s *Service) SetViewerBaseline(authorities []string) {
	s.viewerBaseline = append([]string(nil), authorities...)
}

// NewService builds the admin Service over the iam store, carrying the purge coordinator's
// two windows so deletion progress can be reported from the same values it decides on.
func NewService(store *iam.Store, settle, tokenHold time.Duration,
	dead *deadletters.Store) *Service {
	return &Service{iam: store, settle: settle, tokenHold: tokenHold, dead: dead,
		restrictCreation: control.Enforced && claimreadiness.EnrolmentConfigured()}
}

// DeadLetters returns a page of work the platform gave up on (ADR-024).
func (s *Service) DeadLetters(ctx context.Context,
	criteria deadletters.SearchCriteria) (*deadletters.SearchResults, error) {
	if s.dead == nil {
		return nil, errNoDeadLetterStore
	}
	return s.dead.List(ctx, criteria)
}

// DeadLetter returns one record, or (nil, nil) when there is none.
func (s *Service) DeadLetter(ctx context.Context, id uint) (*deadletters.DeadLetter, error) {
	if s.dead == nil {
		return nil, errNoDeadLetterStore
	}
	return s.dead.ByID(ctx, id)
}

// errNoDeadLetterStore is what a caller gets from a service that was built without one.
// It names the wiring rather than the symptom, because the symptom — an empty list — is
// indistinguishable from the good news it would otherwise be mistaken for.
var errNoDeadLetterStore = errors.New(
	"this service has no dead-letter store wired, so it cannot say what has been given " +
		"up on; an empty answer here would be a claim it is not entitled to make")

// ListIdentities returns the full identity directory (system roles + memberships
// preloaded) for the admin console.
func (s *Service) ListIdentities(ctx context.Context) ([]iam.Identity, error) {
	return s.iam.ListIdentities(ctx)
}

// ListTenants returns every control-plane tenant row (ADR-033).
func (s *Service) ListTenants(ctx context.Context) ([]iam.Tenant, error) {
	return s.iam.ListTenants(ctx)
}

// AuditEvents lists this instance's user-management audit journal for the admin
// console — auth events plus identity/role/tenant/membership administration,
// newest first. Instance-wide (cross-tenant) via the store's system-context read.
func (s *Service) AuditEvents(ctx context.Context, criteria rdb.AuditEventSearchCriteria) (*rdb.AuditEventSearchResults, error) {
	return s.iam.AuditEvents(ctx, criteria)
}

// TenantDeletion reads one deletion record with its per-store ledger lines.
//
// epoch is optional. Nil asks for the token's IN-FLIGHT deletion, which is unambiguous
// because at most one can be in flight at a time; a historical one must name its epoch,
// because a token is reusable and only the pair identifies a deletion.
func (s *Service) TenantDeletion(ctx context.Context, token string, epoch *time.Time) (
	*iam.TenantPurge, []iam.TenantPurgeStore, error) {
	var (
		rec *iam.TenantPurge
		err error
	)
	if epoch != nil {
		rec, err = s.iam.PurgeRecordFor(ctx, token, *epoch)
	} else {
		rec, err = s.iam.PurgeRecordForToken(ctx, token)
	}
	if err != nil {
		return nil, nil, err
	}
	lines, err := s.iam.PurgeStores(ctx, rec.ID)
	if err != nil {
		return nil, nil, err
	}
	return rec, lines, nil
}

// TenantDeletions returns one page of deletion records, newest cut first, optionally filtered
// by completion. The store bounds the page (ADR-029) whatever the caller asks for, and there
// is no longer any value of the embedded Pagination that asks for something else.
func (s *Service) TenantDeletions(ctx context.Context, criteria iam.PurgeSearchCriteria) (
	*iam.PurgeSearchResults, error) {
	return s.iam.PurgeRecords(ctx, criteria)
}

// TenantDeletionStores reads one deletion's per-store ledger lines.
func (s *Service) TenantDeletionStores(ctx context.Context, purgeID uint) ([]iam.TenantPurgeStore, error) {
	return s.iam.PurgeStores(ctx, purgeID)
}

// TenantDeletionStoresFor reads the ledger lines for a page of deletions in one query, keyed by
// deletion id. A deletion with no lines yet is absent from the map.
func (s *Service) TenantDeletionStoresFor(ctx context.Context, purgeIDs []uint) (
	map[uint][]iam.TenantPurgeStore, error) {
	return s.iam.PurgeStoresFor(ctx, purgeIDs)
}

// TenantDeletionProgress reports what a deletion is waiting on, through the coordinator's own
// decision function rather than a restatement of it.
//
// A COMPLETED record waits on nothing, and that is checked first rather than left to fall out
// of the arithmetic: a finished purge's lines are all clean and both its windows are long
// elapsed, so the arithmetic would reach the same answer today — but only by coincidence, and
// a completed deletion reporting a countdown would be a plain lie if either window grew.
//
// A Service built with zero windows reports WaitNone with nothing blocking rather than
// pretending the windows have elapsed. That case is not reachable from main, which always
// passes the configured values; it is what a test or a future caller that forgot them gets,
// and reporting "nothing outstanding" is the reading least likely to be mistaken for fact.
func (s *Service) TenantDeletionProgress(rec *iam.TenantPurge, lines []iam.TenantPurgeStore) purge.Progress {
	if rec.CompletedAt != nil {
		return purge.Progress{Awaiting: purge.WaitNone}
	}
	// 🔴 A RECORD WITH NO LEDGER LINES IS A DELETION NOBODY HAS CHECKED YET, NOT A CLEAN ONE.
	// The record is opened in the same transaction as the delete, so it exists for the
	// interval before the coordinator's first pass; Waiting over zero lines would read
	// "nothing blocking, settled" and report the token hold for data no store has been asked
	// about.
	if len(lines) == 0 {
		return purge.Progress{Awaiting: purge.WaitStores,
			BlockedBy: []string{"no storage system has been checked yet; the first pass has not run"}}
	}
	return purge.Waiting(lines, rec.Epoch, time.Now().UTC(), s.settle, s.tokenHold)
}

// SetAgentActuation installs the instance flag for agent actions. Off (the default), no OAuth
// client may be registered for an act:* scope.
func (s *Service) SetAgentActuation(enabled bool) { s.agentActuation = enabled }
