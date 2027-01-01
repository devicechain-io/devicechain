// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Refusal codes of the assignment plane (extensions.code on the GraphQL plane).
const (
	CodeDeviceNotFound          = "DEVICE_NOT_FOUND"
	CodeDeviceReplaced          = ota.FleetDeviceReplaced
	CodeIncompatibleProfile     = "INCOMPATIBLE_PROFILE"
	CodeDeviceLookupUnavailable = "DEVICE_LOOKUP_UNAVAILABLE"
	CodeDeviceChannelUnwired    = "DEVICE_CHANNEL_UNAVAILABLE"
	CodeArtifactNotAvailable    = "ARTIFACT_NOT_AVAILABLE"
	CodeUnverifiedRefused       = "UNVERIFIED_ARTIFACT_REFUSED"
	CodeUpdateInProgress        = "UPDATE_IN_PROGRESS"
	CodeAssignmentNotFound      = "ASSIGNMENT_NOT_FOUND"
	CodeAttemptTerminal         = "UPDATE_ALREADY_FINISHED"
	CodeBeyondRecall            = "UPDATE_BEYOND_RECALL"
	CodeInvalidAssignment       = "INVALID_ASSIGNMENT"
	CodeNotUnknown              = "UPDATE_NOT_UNKNOWN"
	CodeInvalidReason           = "INVALID_REASON"
	// CodeDeviceDisabled: an operator has disabled the device (quarantined it), so nothing can be
	// assigned to it. The same code device-management gives a command to a disabled device.
	CodeDeviceDisabled = "DEVICE_DISABLED"
)

// Verdicts the platform adds to the reducer's own: a report that names no assignment this device
// has, which the reducer never sees because there is no attempt to give it.
const (
	VerdictUnknownAssignment ota.Verdict = "UNKNOWN_ASSIGNMENT"
)

// casRetries bounds how many times a write that lost a compare-and-set re-reads and tries again.
// The contenders are one device's reports, a deadline sweep and an operator's cancel, so more than
// a couple of losses in a row means something is wrong rather than busy.
const casRetries = 6

// DeviceFacts is what update-management asks device-management about a device.
type DeviceFacts struct {
	// Incarnation is the non-zero device-management row id, never reused after deletion.
	Incarnation uint64
	Unit        *unitswap.ResolvedUnit
	// CreatedAt is required in device-management answers to fence legacy assignments.
	CreatedAt time.Time
	// Profile is the token of the device-profile the device resolves through, empty for a device
	// whose type has none.
	Profile string
	// Disabled is true while an operator has the device disabled (quarantined).
	Disabled bool
	// Anchors are the device's scope anchors (ADR-081): one "type:token" per tracked
	// relationship, empty for a device nothing owns. An assignment is stamped with them.
	Anchors []string
}

// DeviceLookup resolves a device in device-management. found is false for a device the tenant does
// not have; an error means the answer could not be obtained, which callers treat as a refusal and
// never as "compatible" or "enabled".
type DeviceLookup interface {
	DeviceOf(ctx context.Context, tenant, deviceToken string) (facts DeviceFacts, found bool, err error)
}

func (api *Api) deviceOf(ctx context.Context, tenant, token string) (DeviceFacts, bool, error) {
	if !api.PhysicalUnits {
		return api.Devices.DeviceOf(ctx, tenant, token)
	}
	lookup, ok := api.Devices.(interface {
		DeviceUnitOf(context.Context, string, string) (DeviceFacts, bool, error)
	})
	if !ok {
		return DeviceFacts{}, false, unitswap.ErrUnavailable
	}
	facts, found, err := lookup.DeviceUnitOf(ctx, tenant, token)
	if err == nil && found && (facts.Unit == nil || facts.Unit.Tenant != tenant || uint64(facts.Unit.DeviceID) != facts.Incarnation) {
		return DeviceFacts{}, false, unitswap.ErrUnavailable
	}
	return facts, found, err
}

func (f DeviceFacts) unitGeneration() sql.NullInt64 {
	if f.Unit == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(f.Unit.Generation), Valid: true}
}

// ErrDeviceDisabled is returned by the device-facing operations (a report, a sync answer, a
// download grant) for a device an operator has disabled. It is permanent for as long as the device
// stays disabled, so nothing that receives it should retry.
var ErrDeviceDisabled = errors.New("the device is disabled")

// DisabledCacheTTL bounds how stale the disabled answer behind the device-facing operations can be.
// A disable therefore reaches update-management within this long (an enable likewise). It is
// short on purpose: it exists to spare device-management one lookup per message in a burst (a sync
// storm after a reconnect, a download's progress reports), not to remember a device.
const DisabledCacheTTL = 5 * time.Second

// maxDisabledCache bounds the cache's memory; past it, expired entries are swept and, if it is
// still full, the answer is simply not remembered (the next message asks again).
const maxDisabledCache = 50_000

// A cached miss may be retried twice if its tenant and token are invalidated.
const deviceLookupAttempts = 3

type disabledEntry struct {
	facts DeviceFacts
	found bool
	at    time.Time
}

type pendingDeviceLookups struct{ count int }

// disabledCache remembers existence, incarnation, creation time and quarantine per tenant/device.
// Successful answers are kept for DisabledCacheTTL; a failed lookup is never kept.
type disabledCache struct {
	mu      sync.Mutex
	m       map[string]disabledEntry
	pending map[string]*pendingDeviceLookups
}

// get returns cached facts or registers an in-flight lookup under the same lock.
func (c *disabledCache) get(key string, now time.Time) (DeviceFacts, bool, *pendingDeviceLookups) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, hit := c.m[key]
	if hit && now.Sub(e.at) < DisabledCacheTTL && !now.Before(e.at) {
		return e.facts, e.found, nil
	}
	if c.pending == nil {
		c.pending = make(map[string]*pendingDeviceLookups)
	}
	lookup := c.pending[key]
	if lookup == nil {
		lookup = &pendingDeviceLookups{}
		c.pending[key] = lookup
	}
	lookup.count++
	return DeviceFacts{}, false, lookup
}

// finishLookup rejects results overtaken by forget, even when there was no entry to evict.
func (c *disabledCache) finishLookup(key string, lookup *pendingDeviceLookups, facts DeviceFacts, found bool, now time.Time, err error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending[key] != lookup {
		return false
	}
	lookup.count--
	if lookup.count == 0 {
		delete(c.pending, key)
	}
	if err != nil {
		return true
	}
	if c.m == nil {
		c.m = map[string]disabledEntry{}
	}
	if len(c.m) >= maxDisabledCache {
		for k, e := range c.m {
			if now.Sub(e.at) >= DisabledCacheTTL {
				delete(c.m, k)
			}
		}
		if len(c.m) >= maxDisabledCache {
			return true
		}
	}
	c.m[key] = disabledEntry{facts: facts, found: found, at: now}
	return true
}

func (c *disabledCache) forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pending, key)
	delete(c.m, key)
}

// DeviceRosterChanged reacts to device-management's device-roster fact for a device, which it
// emits whenever an operator disables or enables the device (and on a create or a re-type).
//
// It always drops the device's cached disabled answer, so the change is felt by the very next
// device-facing message instead of up to DisabledCacheTTL later. The fact is only a prompt to
// ask again, never the answer: facts are at-most-once and may arrive out of order, so a stale one
// can do no more than cost a lookup. (The cache is per replica and the fact reaches one of them;
// the others keep the TTL bound.)
//
// Only a fact that marks a disabled-to-enabled TOGGLE (enabled=true) also re-offers the device what
// it should be working on, exactly as a sync would be answered. That is the ENABLE half: a sync the
// device made while disabled was refused without a word, so it cannot tell that from "nothing
// assigned" and would otherwise wait for its next boot. The re-offer asks device-management afresh
// (the cache was just dropped), so a fact that claims an enable for a device that is in truth still
// disabled re-offers nothing. A create, a re-type or a type re-point fact (which a campaign can
// fan out to thousands of devices) and a disable fact drop the cache and cost no lookup; a producer
// that predates the field sends enabled=false, and such a device is caught up by its next sync. An
// error means the re-offer could not be decided and the caller retries; ErrDeviceDisabled never is one.
func (api *Api) DeviceRosterChanged(ctx context.Context, deviceToken string, enabled bool) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return errors.New("a device roster change requires a tenant")
	}
	api.disabled.forget(tenant + "/" + deviceToken)
	if !enabled {
		return nil
	}
	views, err := api.CurrentUpdates(ctx, deviceToken)
	if errors.Is(err, ErrDeviceDisabled) {
		return nil
	}
	if err != nil {
		return err
	}
	return api.publishSyncAnswer(ctx, deviceToken, views, false)
}

// deviceGate checks existence, identity and quarantine through a bounded cache. Assignments
// outlive hard-deleted devices, so a token alone never proves ownership of an assignment.
// Lookup failures are not cached and fail closed.
// CurrentUpdates and ApplyReport have exposure bounded by DisabledCacheTTL; no firmware
// bytes are released without the uncached check in GrantDownload and ResolveDownload.
func (api *Api) deviceGate(ctx context.Context, deviceToken string) (DeviceFacts, bool, error) {
	return api.checkDevice(ctx, deviceToken, !api.PhysicalUnits)
}

func (api *Api) freshDeviceGate(ctx context.Context, deviceToken string) (DeviceFacts, bool, error) {
	return api.checkDevice(ctx, deviceToken, false)
}

func (api *Api) checkDevice(ctx context.Context, deviceToken string, cached bool) (DeviceFacts, bool, error) {
	if api.Devices == nil {
		return DeviceFacts{}, false, refuse(CodeDeviceLookupUnavailable, "device-facing update traffic requires a device lookup")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return DeviceFacts{}, false, errors.New("a device-facing update operation requires a tenant")
	}
	key := tenant + "/" + deviceToken
	var facts DeviceFacts
	var found bool
	for attempt := 1; ; attempt++ {
		var lookup *pendingDeviceLookups
		if cached {
			facts, found, lookup = api.disabled.get(key, api.now())
			if lookup == nil {
				break
			}
		}
		var err error
		facts, found, err = api.deviceOf(ctx, tenant, deviceToken)
		current := !cached || api.disabled.finishLookup(key, lookup, facts, found, api.now(), err)
		if err == nil && !current {
			if attempt < deviceLookupAttempts {
				continue
			}
			err = errors.New("device changed during lookup")
		}
		if err != nil {
			return DeviceFacts{}, false, fmt.Errorf("checking device %q: %w", deviceToken, err)
		}
		break
	}
	if found && facts.Disabled {
		return facts, found, ErrDeviceDisabled
	}
	return facts, found, nil
}

// assignmentIsForDevice also fences legacy rows, whose incarnation was never stamped.
// Remaining rolling-upgrade exposure: a v1.6 writer can look up the old device, then insert
// a NULL-incarnation row after delete and re-create, newer than the new device. This window
// closes when the last v1.6 update-management pod is replaced.
func assignmentIsForDevice(asg UpdateAssignment, facts DeviceFacts) bool {
	if live := facts.unitGeneration(); asg.UnitGeneration != live {
		// A row written before units were stamped has no generation and belongs to the original
		// unit: it matches only while the device is still on generation 0, so it can never be
		// credited to a replacement. A stamped row never matches a device that reports no unit.
		if asg.UnitGeneration.Valid || !live.Valid || live.Int64 != 0 {
			return false
		}
	}
	if asg.DeviceIncarnation.Valid {
		return asg.DeviceIncarnation.Int64 > 0 && uint64(asg.DeviceIncarnation.Int64) == facts.Incarnation
	}
	return !facts.CreatedAt.IsZero() && !asg.CreatedAt.Before(facts.CreatedAt)
}

// DesiredPublisher puts one encoded message on a device's desired-state channel. The tenant comes
// from ctx. A nil error means the broker acknowledged the publication.
type DesiredPublisher interface {
	// PublishDesired returns nil once the broker holds the message. check, when not nil, runs after every
	// wait and directly before the send; its error refuses the send and is returned.
	PublishDesired(ctx context.Context, deviceToken string, body []byte, check func() error) error
}

func (api *Api) now() time.Time {
	if api.Clock != nil {
		return api.Clock().UTC()
	}
	return time.Now().UTC()
}

// newToken is a random wire identifier: the prefix, then 128 bits of hex. Unguessable on purpose:
// an assignment id on the wire is not a capability, but an id a device could enumerate would turn
// every wrong guess into a free probe.
func newToken(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(b[:]), nil
}

func actorOf(ctx context.Context) string {
	if claims, ok := auth.ClaimsFromContext(ctx); ok {
		return firstNonEmpty(claims.Username, claims.Email)
	}
	return ""
}

// assignmentByToken returns the device's assignment with the given token, current or superseded.
// Both the tenant and the device are part of the lookup: a token alone does not name an assignment
// a different device could read.
func (api *Api) assignmentByToken(ctx context.Context, deviceToken, token string) (*UpdateAssignment, error) {
	var found []UpdateAssignment
	if err := api.RDB.DB(ctx).Where("device_token = ? AND token = ?", deviceToken, token).
		Limit(1).Find(&found).Error; err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, nil
	}
	return &found[0], nil
}

// AssignmentByToken returns the tenant's assignment with the given token and its attempt and
// artifact, or nil when there is none.
func (api *Api) AssignmentByToken(ctx context.Context, token string) (*UpdateAssignmentView, error) {
	var found []UpdateAssignment
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", []string{token}); err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, nil
	}
	views, err := api.viewsOf(ctx, found)
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

func (api *Api) attemptOf(ctx context.Context, assignmentID uint) (*UpdateAttempt, error) {
	var found []UpdateAttempt
	if err := api.RDB.DB(ctx).Where("assignment_id = ?", assignmentID).Limit(1).Find(&found).Error; err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, nil
	}
	return &found[0], nil
}

func (api *Api) artifactByID(ctx context.Context, id uint) (*Artifact, error) {
	var found []Artifact
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "id", []uint{id}); err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, nil
	}
	if err := api.fillTrust(ctx, &found[0]); err != nil {
		return nil, err
	}
	return &found[0], nil
}

// viewsOf joins assignments to their attempts and artifacts with two reads, however many rows.
//
// The joins run under joinedReadContext: asg was read through the scope predicate, so for a
// member limited to part of the tenant these are the attempts and artifacts of assignments it
// may already see, and nothing else.
func (api *Api) viewsOf(ctx context.Context, asg []UpdateAssignment) ([]UpdateAssignmentView, error) {
	ctx = joinedReadContext(ctx)
	ids := make([]uint, 0, len(asg))
	artIDs := make([]uint, 0, len(asg))
	for _, a := range asg {
		ids = append(ids, a.ID)
		artIDs = append(artIDs, a.ArtifactId)
	}
	var attempts []UpdateAttempt
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &attempts, "assignment_id", ids); err != nil {
		return nil, err
	}
	var artifacts []Artifact
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &artifacts, "id", artIDs); err != nil {
		return nil, err
	}
	byAssignment := make(map[uint]UpdateAttempt, len(attempts))
	for _, at := range attempts {
		byAssignment[at.AssignmentId] = at
	}
	ptrs := make([]*Artifact, len(artifacts))
	for i := range artifacts {
		ptrs[i] = &artifacts[i]
	}
	if err := api.fillTrust(ctx, ptrs...); err != nil {
		return nil, err
	}
	byID := make(map[uint]Artifact, len(artifacts))
	for _, a := range artifacts {
		byID[a.ID] = a
	}
	pins, err := api.pinsOf(api.RDB.DB(ctx), asg)
	if err != nil {
		return nil, err
	}
	out := make([]UpdateAssignmentView, 0, len(asg))
	for _, a := range asg {
		at, ok := byAssignment[a.ID]
		if !ok {
			return nil, fmt.Errorf("update assignment %q has no attempt row", a.Token)
		}
		v := UpdateAssignmentView{Assignment: a, Attempt: at, Artifact: byID[a.ArtifactId]}
		if a.SignatureId.Valid {
			if p, ok := pins[a.ID]; ok {
				v.Pin = &p
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// pinsOf reads the pinned signatures of the assignments, and the signer row of each, with two
// reads however many, keyed by assignment id. A pin whose signature or signer row cannot be found,
// or whose signature belongs to a different artifact than the assignment names, is simply absent
// from the result: the caller tells that apart from "pins nothing" by the assignment's SignatureId.
func (api *Api) pinsOf(db *gorm.DB, asg []UpdateAssignment) (map[uint]SignaturePin, error) {
	ids := make([]uint, 0, len(asg))
	for _, a := range asg {
		if a.SignatureId.Valid {
			ids = append(ids, uint(a.SignatureId.Int64))
		}
	}
	out := make(map[uint]SignaturePin, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var sigs []ArtifactSignature
	if err := rdb.FindByKeys(db, &sigs, "id", ids); err != nil {
		return nil, err
	}
	signerIDs := make([]uint, 0, len(sigs))
	for _, s := range sigs {
		signerIDs = append(signerIDs, s.SignerId)
	}
	var signers []ArtifactSigner
	if len(signerIDs) > 0 {
		if err := rdb.FindByKeys(db, &signers, "id", signerIDs); err != nil {
			return nil, err
		}
	}
	byID := make(map[uint]ArtifactSigner, len(signers))
	for _, s := range signers {
		byID[s.ID] = s
	}
	sigByID := make(map[uint]ArtifactSignature, len(sigs))
	for _, s := range sigs {
		sigByID[s.ID] = s
	}
	for _, a := range asg {
		if !a.SignatureId.Valid {
			continue
		}
		s, ok := sigByID[uint(a.SignatureId.Int64)]
		if !ok || s.ArtifactId != a.ArtifactId {
			continue
		}
		if signer, ok := byID[s.SignerId]; ok {
			out[a.ID] = SignaturePin{Signature: s, Signer: signer}
		}
	}
	return out, nil
}

// UpdateAssignments searches the tenant's assignments, newest first.
func (api *Api) UpdateAssignments(ctx context.Context, c UpdateAssignmentCriteria) (*UpdateAssignmentResults, error) {
	results := make([]UpdateAssignment, 0)
	db, pag := api.RDB.ListOf(ctx, &UpdateAssignment{}, func(q *gorm.DB) *gorm.DB {
		if c.DeviceToken != nil {
			q = q.Where("device_token = ?", *c.DeviceToken)
		}
		if c.Component != nil {
			q = q.Where("component = ?", *c.Component)
		}
		if c.CurrentOnly {
			q = q.Where("superseded_at IS NULL")
		}
		return q
	}, c.Pagination)
	if err := db.Find(&results).Error; err != nil {
		return nil, err
	}
	views, err := api.viewsOf(ctx, results)
	if err != nil {
		return nil, err
	}
	return &UpdateAssignmentResults{Results: views, Pagination: pag}, nil
}

// requireUpdatePlane refuses an operation whose collaborators are not wired. An assignment that
// could not reach its device, or whose device could not be checked, is worse than no assignment.
func (api *Api) requireUpdatePlane() error {
	if api.Devices == nil {
		return refuse(CodeDeviceLookupUnavailable,
			"devices cannot be looked up: the device-management endpoint or service secret is not configured")
	}
	if api.Desired == nil {
		return refuse(CodeDeviceChannelUnwired, "the device channel is not available, so an update cannot be delivered")
	}
	return nil
}

// AssignArtifact tells a device to install an artifact.
//
// The artifact must be AVAILABLE, its trust acceptable under the instance's fixed
// updates.allowUnverifiedArtifacts, and the device's profile one it is compatible with. A device
// is working toward one target per component: assigning while the previous attempt is still live
// is refused (cancel it first), assigning the same artifact again is idempotent, and assigning
// after the previous attempt finished supersedes it without deleting it.
func (api *Api) AssignArtifact(ctx context.Context, deviceToken, artifactToken string) (*UpdateAssignmentView, error) {
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, errors.New("assigning an artifact requires a tenant")
	}
	if err := api.requireUpdatePlane(); err != nil {
		return nil, err
	}
	if err := core.ValidateToken(deviceToken); err != nil {
		return nil, refuse(CodeInvalidAssignment, "deviceToken: %v", err)
	}
	issuers := api.issuers()
	scope, err := issuers.capture(ctx)
	if err != nil {
		return nil, err
	}
	artifact, err := api.ArtifactByToken(ctx, artifactToken)
	if err != nil {
		return nil, err
	}
	if artifact == nil {
		return nil, ErrNotFound(artifactToken)
	}
	if artifact.State != StateAvailable {
		return nil, refuse(CodeArtifactNotAvailable, "artifact %q is %s; only an %s artifact can be assigned",
			artifact.Token, artifact.State, StateAvailable)
	}
	// The gate reads the DERIVED trust (ArtifactByToken filled it), never the stored column.
	if artifact.Trust != TrustSigned && !api.AllowUnverified {
		return nil, refuse(CodeUnverifiedRefused,
			"artifact %q is UNVERIFIED and this instance does not allow assigning unverified artifacts "+
				"(updates.allowUnverifiedArtifacts)", artifact.Token)
	}
	facts, found, err := api.deviceOf(ctx, tenant, deviceToken)
	if err != nil {
		return nil, refuse(CodeDeviceLookupUnavailable, "the device could not be looked up in device-management: %v", err)
	}
	if !found {
		return nil, refuse(CodeDeviceNotFound, "no device with token %q", deviceToken)
	}
	if facts.Disabled {
		return nil, refuse(CodeDeviceDisabled, "device %q is disabled; enable it before assigning an update", deviceToken)
	}
	if err := checkAssignmentProfile(artifact, deviceToken, facts.Profile); err != nil {
		return nil, err
	}
	if err := api.admitUpdate(ctx, deviceToken, artifact.Token); err != nil {
		return nil, err
	}

	var view *UpdateAssignmentView
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := issuers.admitInTx(tx, api.issuerBoot, scope); err != nil {
			return err
		}
		if facts.Unit != nil {
			if err := unitswap.AdmitResolved(tx, *facts.Unit); err != nil {
				return err
			}
		}
		available, err := lockAvailableArtifact(tx, artifact.ID)
		if err != nil {
			return err
		}
		if !available {
			return refuse(CodeArtifactNotAvailable, "artifact %q is no longer available", artifact.Token)
		}
		v, err := api.assignInTx(ctx, tx, deviceToken, artifact, facts, assignmentReuseCurrent, nil)
		view = v
		return err
	})
	if err != nil {
		// PostgreSQL aborts the transaction on a unique violation. Only the
		// tenant/device/component index proves another assignment won.
		if currentAssignmentConflict(err) {
			return nil, refuse(CodeUpdateInProgress, "device %q was assigned an update at the same moment", deviceToken)
		}
		return nil, err
	}
	api.offerCommitted(ctx, view, scope)
	return view, nil
}

func assignmentProfiles(artifact *Artifact) ([]string, error) {
	var profiles []string
	if err := json.Unmarshal(artifact.CompatibleProfiles, &profiles); err != nil {
		return nil, fmt.Errorf("artifact %q has an unreadable compatibleProfiles document: %w", artifact.Token, err)
	}
	return profiles, nil
}

func checkAssignmentProfile(artifact *Artifact, deviceToken, profile string) error {
	profiles, err := assignmentProfiles(artifact)
	if err != nil {
		return err
	}
	if profile == "" || !slices.Contains(profiles, profile) {
		return refuse(CodeIncompatibleProfile,
			"device %q (profile %q) is not on artifact %q's compatible profile list", deviceToken, profile, artifact.Token)
	}
	return nil
}

// lockAvailableArtifact rechecks the preflight read and holds the row through
// commit. PostgreSQL lets dispatchers share the lock but retirement must wait.
func lockAvailableArtifact(tx *gorm.DB, id uint) (bool, error) {
	var found []Artifact
	if tx.Dialector.Name() == "postgres" {
		tx = tx.Clauses(clause.Locking{Strength: clause.LockingStrengthShare})
	}
	res := tx.Select("id").Where("id = ? AND state = ?", id, StateAvailable).Find(&found)
	return len(found) == 1, res.Error
}

type assignmentMode int

const (
	assignmentReuseCurrent assignmentMode = iota
	assignmentCreateOnly
	assignmentCreateSigned
)

// window limits when the device may begin to install a NEW assignment; one that is reused keeps the
// terms it was made under.
func (api *Api) assignInTx(ctx context.Context, tx *gorm.DB, deviceToken string, artifact *Artifact,
	facts DeviceFacts, mode assignmentMode, window *RolloutWindow, approvedSigner ...string) (*UpdateAssignmentView, error) {
	// Without an identity we cannot prove this writer may replace any current assignment.
	if facts.Incarnation == 0 {
		return nil, refuse(CodeDeviceLookupUnavailable, "device %q has no known incarnation", deviceToken)
	}
	// History fences delayed writers even when this component's current slot is empty.
	// device_token is indexed; MAX includes every component and ignores legacy NULLs.
	var latest sql.NullInt64
	if err := tx.Model(&UpdateAssignment{}).Select("MAX(device_incarnation)").
		Where("device_token = ?", deviceToken).Scan(&latest).Error; err != nil {
		return nil, err
	}
	if latest.Valid && latest.Int64 > 0 && uint64(latest.Int64) > facts.Incarnation {
		return nil, refuse(CodeDeviceReplaced, "device %q was replaced after it was looked up", deviceToken)
	}
	now := api.now()
	var current []UpdateAssignment
	if err := tx.Where("device_token = ? AND component = ? AND superseded_at IS NULL", deviceToken, artifact.Component).
		Limit(1).Find(&current).Error; err != nil {
		return nil, err
	}
	if len(current) == 1 {
		cur := current[0]
		// At READ COMMITTED this row may have appeared after the history read.
		// The supersede CAS protects only against changes after this read.
		if inc := cur.DeviceIncarnation; inc.Valid && inc.Int64 > 0 && uint64(inc.Int64) > facts.Incarnation {
			return nil, refuse(CodeDeviceReplaced, "device %q was replaced after it was looked up", deviceToken)
		}
		var at []UpdateAttempt
		if err := tx.Where("assignment_id = ?", cur.ID).Limit(1).Find(&at).Error; err != nil {
			return nil, err
		}
		if len(at) == 0 {
			return nil, fmt.Errorf("update assignment %q has no attempt row", cur.Token)
		}
		if assignmentIsForDevice(cur, facts) && !ota.State(at[0].State).Terminal() {
			if mode == assignmentReuseCurrent && cur.ArtifactId == artifact.ID {
				v := &UpdateAssignmentView{Assignment: cur, Attempt: at[0], Artifact: *artifact}
				if cur.SignatureId.Valid {
					pins, err := api.pinsOf(tx, []UpdateAssignment{cur})
					if err != nil {
						return nil, err
					}
					if p, ok := pins[cur.ID]; ok {
						v.Pin = &p
					}
				}
				return v, nil
			}
			return nil, refuse(CodeUpdateInProgress,
				"device %q is already working on update %q (%s); cancel it before assigning another",
				deviceToken, cur.Token, at[0].State)
		}
		// A replacement committed after our read makes this row's CAS lose. If our read found
		// no row, the partial unique index rejects our insert instead; neither overwrites it.
		res := tx.Model(&UpdateAssignment{ID: cur.ID, Token: cur.Token}).Where("id = ? AND superseded_at IS NULL", cur.ID).
			Update("superseded_at", now)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			return nil, refuse(CodeUpdateInProgress, "device %q was assigned an update at the same moment", deviceToken)
		}
	}

	asgTok, err := newToken("asg")
	if err != nil {
		return nil, err
	}
	attTok, err := newToken("att")
	if err != nil {
		return nil, err
	}
	target := ota.Target{Version: artifact.Version, Digest: artifact.Digest, RequiresReboot: artifact.Kind == KindFirmware}
	seed, err := ota.NewAttempt(attTok, asgTok, artifact.Component, target, now)
	if err != nil {
		return nil, refuse(CodeInvalidAssignment, "%v", err)
	}
	pin, err := api.pinSignature(tx, artifact)
	if err != nil {
		return nil, err
	}
	if pin != nil && len(approvedSigner) != 0 && approvedSigner[0] != pin.Signer.Token {
		return nil, ErrOTASignedArtifactRequired
	}
	if pin == nil && mode == assignmentCreateSigned {
		return nil, ErrOTASignedArtifactRequired
	}
	if pin == nil && !api.AllowUnverified {
		// The trust the gate read was derived outside this transaction; the signer behind it was
		// revoked between that read and this one.
		return nil, refuse(CodeUnverifiedRefused,
			"artifact %q is UNVERIFIED and this instance does not allow assigning unverified artifacts "+
				"(updates.allowUnverifiedArtifacts)", artifact.Token)
	}
	asg := UpdateAssignment{Token: asgTok, DeviceToken: deviceToken, Component: artifact.Component,
		ArtifactId: artifact.ID, Actor: actorOf(ctx), ScopeAnchors: rdb.Anchors(facts.Anchors),
		DeviceIncarnation: sql.NullInt64{Int64: int64(facts.Incarnation), Valid: true}}
	if pin != nil {
		asg.SignatureId = sql.NullInt64{Int64: int64(pin.Signature.ID), Valid: true}
	}
	if window != nil {
		asg.InstallWindow = safetyJSON(window)
		asg.WindowDueAt = sql.NullTime{Time: now, Valid: true} // AdvanceWindows sends it
	}
	asg.UnitGeneration = facts.unitGeneration()
	insert := tx
	if !asg.UnitGeneration.Valid {
		insert = tx.Omit("UnitGeneration")
	}
	if err := insert.Create(&asg).Error; err != nil {
		return nil, err
	}
	att := UpdateAttempt{
		Token: seed.AttemptID, AssignmentId: asg.ID, DeviceToken: deviceToken, Component: seed.Component,
		TargetVersion: target.Version, TargetDigest: target.Digest, RequiresReboot: target.RequiresReboot,
		State: string(seed.State), LastReportAt: seed.LastReportAt,
	}
	if err := tx.Create(&att).Error; err != nil {
		return nil, err
	}
	return &UpdateAssignmentView{Assignment: asg, Attempt: att, Artifact: *artifact, Pin: pin}, nil
}

// pinSignature picks the signature an assignment is made under: the OLDEST signature of the
// artifact whose signer is ACTIVE, or nil when there is none. Oldest, so the choice does not move
// when a newer signer is added.
//
// Each candidate signer row is read FOR SHARE (PostgreSQL), so a revoke that is concurrent with
// this assignment serializes with it: either the revoke committed first and the row reads
// REVOKED, or it waits until this transaction commits and the pin it leaves behind is the one
// every later message uses. The lock is a no-op on SQLite, which the unit tests run on.
func (api *Api) pinSignature(tx *gorm.DB, artifact *Artifact) (*SignaturePin, error) {
	return api.selectSignature(tx, artifact, true)
}

func (api *Api) selectSignature(tx *gorm.DB, artifact *Artifact, lock bool) (*SignaturePin, error) {
	var sigs []ArtifactSignature
	if err := tx.Where("artifact_id = ?", artifact.ID).Order("created_at ASC, id ASC").Find(&sigs).Error; err != nil {
		return nil, err
	}
	for _, sig := range sigs {
		q := tx
		if lock && tx.Dialector.Name() == "postgres" {
			q = tx.Clauses(clause.Locking{Strength: "SHARE"})
		}
		var signers []ArtifactSigner
		if err := q.Where("id = ?", sig.SignerId).Limit(1).Find(&signers).Error; err != nil {
			return nil, err
		}
		if len(signers) == 1 && signers[0].State == SignerActive {
			return &SignaturePin{Signature: sig, Signer: signers[0]}, nil
		}
	}
	return nil, nil
}

// saveAttempt writes the columns a reducer step decided, only if nobody changed the row since it
// was read. It reports whether it won; a loser re-reads and tries again.
func (api *Api) saveAttempt(db *gorm.DB, row UpdateAttempt, next ota.Attempt, guards ...clause.Expression) (bool, error) {
	if row.closedForReplacement() {
		return false, nil
	}
	if api.beforeSave != nil {
		api.beforeSave(row)
	}
	cols := otaColumns(next)
	if next.State == ota.StateUpdated && ota.State(row.State) != ota.StateUpdated {
		cols["updated_observed_at"] = api.observedAt(db.Statement.Context)
	}
	cols["version"] = row.Version + 1
	cols["window_hold_until"] = sql.NullTime{}
	cols["updated_at"] = api.now()
	res := db.Model(&UpdateAttempt{ID: row.ID, Token: row.Token}).Clauses(guards...).
		Where("id = ? AND version = ?", row.ID, row.Version).Updates(cols)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

func (api *Api) saveIssuerAttempt(ctx context.Context, scope issuerScope, row UpdateAttempt, next ota.Attempt) (bool, error) {
	s := api.issuers()
	if !s.enabled {
		return api.saveAttempt(api.RDB.DB(ctx), row, next)
	}
	var won bool
	err := s.transaction(ctx, func(tx *gorm.DB) error {
		if err := s.admitInTx(tx, api.issuerBoot, scope); err != nil {
			return err
		}
		var err error
		won, err = api.saveAttempt(tx, row, next)
		return err
	})
	return won, err
}

// CancelUpdate stops an update. From QUEUED it takes effect at once; while the device is before
// installation it records the request and waits for the device's ABANDONED; from installation on it
// is refused as beyond recall. In every accepted case the device is told, because it may already
// hold the assignment.
func (api *Api) CancelUpdate(ctx context.Context, assignmentToken string) (*UpdateAssignmentView, error) {
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	if api.Desired == nil {
		return nil, refuse(CodeDeviceChannelUnwired, "the device channel is not available, so a cancel cannot be delivered")
	}
	view, err := api.AssignmentByToken(ctx, assignmentToken)
	if err != nil {
		return nil, err
	}
	if view == nil {
		return nil, refuse(CodeAssignmentNotFound, "no update assignment with token %q", assignmentToken)
	}
	return api.cancelAssignment(ctx, view.Assignment, true)
}

func (api *Api) cancelAssignment(ctx context.Context, asg UpdateAssignment, publish bool) (*UpdateAssignmentView, error) {
	scope, err := api.issuers().capture(ctx)
	if err != nil {
		return nil, err
	}
	assignmentToken := asg.Token
	for range casRetries {
		view, err := api.AssignmentByToken(ctx, assignmentToken)
		if err != nil {
			return nil, err
		}
		if view == nil {
			return nil, refuse(CodeAssignmentNotFound, "no update assignment with token %q", assignmentToken)
		}
		if view.Attempt.closedForReplacement() {
			return nil, refuse(CodeAttemptTerminal, "update %q was superseded by replacement", assignmentToken)
		}
		cur := view.Attempt.ToOTA(view.Assignment.Token)
		next, err := ota.Cancel(cur, api.now())
		switch {
		case errors.Is(err, ota.ErrTerminal):
			return nil, refuse(CodeAttemptTerminal, "update %q has already finished (%s)", assignmentToken, view.Attempt.State)
		case errors.Is(err, ota.ErrBeyondRecall):
			return nil, refuse(CodeBeyondRecall, "update %q is %s; installation has begun and cannot be recalled",
				assignmentToken, view.Attempt.State)
		case err != nil:
			return nil, err
		}
		won, err := api.saveIssuerAttempt(ctx, scope, view.Attempt, next)
		if err != nil {
			return nil, err
		}
		if !won {
			continue
		}
		if publish {
			api.publishCancel(ctx, view.Assignment, view.Attempt.Token, scope)
		}
		return api.AssignmentByToken(ctx, assignmentToken)
	}
	return nil, fmt.Errorf("update %q changed too often to cancel; try again", assignmentToken)
}

// AbandonUnknown ends an UNKNOWN attempt because an operator decided to stop waiting for the device
// to say what it runs. It is a separate, explicit act from CancelUpdate, which refuses UNKNOWN: the
// device may have installed the update, and nothing here learns whether it did. The attempt ends
// CANCELLED with the reason stored on it (the failure detail, code OPERATOR_ABANDONED), the write is
// journaled under the operator, and the device is sent an update.cancel as for any other cancel.
// Afterwards the component is free for a new assignment. Check the device inventory: its state is
// unknown, not reverted.
func (api *Api) AbandonUnknown(ctx context.Context, assignmentToken, reason string) (*UpdateAssignmentView, error) {
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	if api.Desired == nil {
		return nil, refuse(CodeDeviceChannelUnwired, "the device channel is not available, so the device cannot be told")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, refuse(CodeInvalidReason, "a reason is required to abandon an update whose outcome is unknown")
	}
	scope, err := api.issuers().capture(ctx)
	if err != nil {
		return nil, err
	}
	for range casRetries {
		view, err := api.AssignmentByToken(ctx, assignmentToken)
		if err != nil {
			return nil, err
		}
		if view == nil {
			return nil, refuse(CodeAssignmentNotFound, "no update assignment with token %q", assignmentToken)
		}
		if view.Attempt.closedForReplacement() {
			return nil, refuse(CodeAttemptTerminal, "update %q was superseded by replacement", assignmentToken)
		}
		next, err := ota.Abandon(view.Attempt.ToOTA(view.Assignment.Token), reason)
		switch {
		case errors.Is(err, ota.ErrTerminal):
			return nil, refuse(CodeAttemptTerminal, "update %q has already finished (%s)", assignmentToken, view.Attempt.State)
		case errors.Is(err, ota.ErrNotUnknown):
			return nil, refuse(CodeNotUnknown, "update %q is %s; only an UNKNOWN update can be abandoned (use cancelUpdate)",
				assignmentToken, view.Attempt.State)
		case err != nil:
			return nil, refuse(CodeInvalidReason, "%v", err)
		}
		won, err := api.saveIssuerAttempt(ctx, scope, view.Attempt, next)
		if err != nil {
			return nil, err
		}
		if !won {
			continue
		}
		log.Warn().Str("assignment", assignmentToken).Str("device", view.Assignment.DeviceToken).Str("by", actorOf(ctx)).
			Str("reason", reason).Msg("An UNKNOWN update was abandoned by an operator; the device state is not known.")
		api.publishCancel(ctx, view.Assignment, view.Attempt.Token, scope)
		return api.AssignmentByToken(ctx, assignmentToken)
	}
	return nil, fmt.Errorf("update %q changed too often to abandon; try again", assignmentToken)
}

// offerCommitted is publishCurrentAssignment for a caller whose write already committed and that has
// no error to return. A send refused on a lock is logged; nothing else would show it.
func (api *Api) offerCommitted(ctx context.Context, saved *UpdateAssignmentView, scope issuerScope) {
	if err := api.publishCurrentAssignment(ctx, saved, scope); rdb.IsLockNotAvailable(err) {
		log.Warn().Err(err).Str("assignment", saved.Assignment.Token).Str("device", saved.Assignment.DeviceToken).
			Msg("An update assignment was not sent: a database lock stayed unavailable.")
	}
}

// publishCurrentAssignment revalidates a committed write before its best-effort publication.
// A failed check must never fail the write that already committed, so most callers go through
// offerCommitted. It is nil only when the message was sent.
func (api *Api) publishCurrentAssignment(ctx context.Context, saved *UpdateAssignmentView, scope issuerScope) error {
	facts, found, err := api.freshDeviceGate(ctx, saved.Assignment.DeviceToken)
	if err != nil || !found {
		log.Debug().Err(err).Str("assignment", saved.Assignment.Token).Msg("Skipping assignment publication: device lookup refused.")
		if err == nil || errors.Is(err, ErrDeviceDisabled) {
			return errOfferHeld // enabling the device offers it again
		}
		return err
	}
	v, err := api.AssignmentByToken(ctx, saved.Assignment.Token)
	if err != nil || v == nil || v.Assignment.SupersededAt.Valid || ota.State(v.Attempt.State).Terminal() ||
		!v.Assignment.DeviceIncarnation.Valid || !assignmentIsForDevice(v.Assignment, facts) {
		log.Debug().Err(err).Str("assignment", saved.Assignment.Token).Msg("Skipping assignment publication: assignment is no longer current for the device.")
		return cmp.Or(err, errNotSent)
	}
	return api.publishAssignment(ctx, v, scope)
}

func (api *Api) publishAssignment(ctx context.Context, v *UpdateAssignmentView, scope issuerScope) error {
	if v.Attempt.CancelRequested || ota.State(v.Attempt.State).Terminal() {
		return errNotSent
	}
	trust, sig := ota.TrustUnverified, (*ota.AssignmentSignature)(nil)
	if !v.Assignment.SignatureId.Valid && !api.AllowUnverified {
		// An assignment that pins no signature was made while the instance allowed unverified
		// artifacts. The instance no longer does, so it is not (re)sent: the device keeps what it
		// had, and the operator re-assigns a signed artifact.
		api.Undelivered.Add(1)
		log.Warn().Str("assignment", v.Assignment.Token).Str("device", v.Assignment.DeviceToken).
			Msg("An unsigned update assignment is not delivered: this instance no longer allows unverified artifacts (updates.allowUnverifiedArtifacts).")
		return errNotSent
	}
	if v.Assignment.SignatureId.Valid {
		// The assignment was made under a signature. If that signature or its signer cannot be
		// read, the message is NOT sent: sending it as UNVERIFIED would silently downgrade an
		// assignment the platform decided was signed, which a device that does not require
		// signatures would then install.
		if v.Pin == nil {
			api.Undelivered.Add(1)
			log.Error().Str("assignment", v.Assignment.Token).Int64("signature", v.Assignment.SignatureId.Int64).
				Msg("An update assignment's pinned signature or signer cannot be read; it is not delivered.")
			return errNotSent
		}
		alg, err := WireAlgorithm(v.Pin.Signer.Algorithm)
		if err != nil {
			api.Undelivered.Add(1)
			log.Error().Err(err).Str("assignment", v.Assignment.Token).
				Msg("An update assignment's pinned signer has an unmappable algorithm; it is not delivered.")
			return errNotSent
		}
		trust = ota.TrustSigned
		sig = &ota.AssignmentSignature{
			Signature: base64.StdEncoding.EncodeToString(v.Pin.Signature.Signature),
			KeyID:     v.Pin.Signer.KeyId, Algorithm: alg,
		}
	}
	frame := func(opening *InstallOpening) ([]byte, error) {
		var w *ota.InstallWindow
		if opening != nil {
			w = &ota.InstallWindow{Opens: opening.Start, Closes: opening.End}
			if !opening.Start.After(api.now()) {
				w.SyncID = v.SyncID
			}
		}
		return ota.EncodeUpdateAssignment(v.Attempt.Token, v.Assignment.Token, v.Assignment.Component, trust, sig, ota.AssignmentArtifact{
			Version: v.Artifact.Version, Digest: v.Artifact.Digest, Size: v.Artifact.SizeBytes, RequiresReboot: v.Attempt.RequiresReboot,
		}, w)
	}
	opening, err := api.sendableOpening(ctx, v)
	if err != nil {
		return err
	}
	if _, err := frame(opening); err != nil {
		log.Error().Err(err).Str("assignment", v.Assignment.Token).Msg("An update assignment could not be framed; it is not delivered.")
		return errNotSent
	}
	// Shared by the post-commit path and every sync answer.
	if err := api.admitUpdate(ctx, v.Assignment.DeviceToken, v.Artifact.Token); err != nil {
		api.Undelivered.Add(1)
		return fmt.Errorf("%w: %w", errNotSent, err)
	}
	// A refused unit check sends nothing, so it settles the ticket it took.
	started, err := api.runPublication(ctx, scope, v.Assignment, func() error {
		if err := api.checkPublicationUnit(ctx, v.Assignment); err != nil {
			return notIssued(err)
		}
		// Asked again after every wait: the window may have closed or the rollout stopped meanwhile.
		opening, err := api.sendableOpening(ctx, v)
		if err != nil {
			return notIssued(err)
		}
		body, err := frame(opening)
		if err != nil {
			return notIssued(err)
		}
		var check func() error
		if opening != nil && v.Attempt.State == string(ota.StateQueued) {
			// The writer waits too, for the device's turn and for the broker.
			check = func() error { _, err := api.sendableOpening(ctx, v); return err }
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, opening.End.Sub(api.now()))
			defer cancel()
		}
		return api.publish(ctx, v.Assignment.DeviceToken, body, "update.assignment", check)
	})
	if !started || errors.Is(err, unitswap.ErrBlocked) {
		api.Undelivered.Add(1)
	}
	return err
}

// errNotForDevice is the permanent refusal of an assignment whose device is gone, was created again
// or was replaced. A replacement in progress is refused with ErrBlocked itself, and can be retried.
var errNotForDevice = fmt.Errorf("%w: the assignment is no longer the device's", unitswap.ErrBlocked)

func (api *Api) checkPublicationUnit(ctx context.Context, asg UpdateAssignment) error {
	if !api.PhysicalUnits && !asg.UnitGeneration.Valid {
		return nil
	}
	facts, found, err := api.freshDeviceGate(ctx, asg.DeviceToken)
	if err != nil {
		return err
	}
	if !found || !assignmentIsForDevice(asg, facts) {
		return errNotForDevice
	}
	if !api.PhysicalUnits {
		return nil
	}
	// device-management names the old unit until the swap commits, so the local gate is asked too,
	// after the ticket is committed. It waits for a close in progress.
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		return unitswap.AdmitResolved(tx, *facts.Unit)
	})
}

func (api *Api) publishCancel(ctx context.Context, asg UpdateAssignment, attemptToken string, scope issuerScope) error {
	body, err := ota.EncodeUpdateCancel(attemptToken, asg.Token)
	if err != nil {
		log.Error().Err(err).Str("assignment", asg.Token).Msg("An update cancel could not be framed; it is not delivered.")
		return err
	}
	started, err := api.runPublication(ctx, scope, asg, func() error {
		if api.Desired == nil {
			return notIssued(refuse(CodeDeviceChannelUnwired, "the device channel is not available"))
		}
		if err := api.checkPublicationUnit(ctx, asg); err != nil {
			return notIssued(err)
		}
		return api.publish(ctx, asg.DeviceToken, body, "update.cancel", nil)
	})
	if !started && rdb.IsLockNotAvailable(err) {
		log.Warn().Err(err).Str("assignment", asg.Token).Str("device", asg.DeviceToken).
			Msg("Could not send update.cancel because the database lock remained unavailable.")
	}
	return err
}

func (api *Api) publish(ctx context.Context, deviceToken string, body []byte, kind string, check func() error) error {
	if api.Desired == nil {
		return refuse(CodeDeviceChannelUnwired, "the device channel is not available")
	}
	err := api.Desired.PublishDesired(ctx, deviceToken, body, check)
	if err != nil && !errors.Is(err, errOfferHeld) {
		log.Error().Err(err).Str("device", deviceToken).Str("kind", kind).
			Msg("Unable to publish to a device's desired channel.")
	}
	return err
}

// PublishCancelFor tells a device to drop an assignment the platform no longer holds for it. The
// attempt may be unknown (empty). An assignment of an earlier device or unit gets no cancel, and that
// is not an error: no retry could change it.
func (api *Api) PublishCancelFor(ctx context.Context, deviceToken, attemptToken, assignmentToken string) error {
	scope, err := api.issuers().capture(ctx)
	if err != nil {
		return err
	}
	asg := UpdateAssignment{DeviceToken: deviceToken, Token: assignmentToken}
	if api.PhysicalUnits {
		current, err := api.assignmentByToken(ctx, deviceToken, assignmentToken)
		if err != nil || current == nil {
			return err
		}
		asg = *current
	}
	err = api.publishCancel(ctx, asg, attemptToken, scope)
	if errors.Is(err, errNotForDevice) {
		log.Debug().Str("assignment", assignmentToken).Str("device", deviceToken).
			Msg("Update cancel not sent: the assignment is no longer the device's.")
		return nil
	}
	return err
}

// ApplyReport folds one update.progress or update.inventory report from a device into its attempt
// with the core reducer, and stores the result when the reducer applied it. The device is the one
// the subject named; a report can only ever reach that device's own assignments.
func (api *Api) ApplyReport(ctx context.Context, deviceToken string, rep ota.Report) (ota.Verdict, error) {
	facts, found, err := api.deviceGate(ctx, deviceToken)
	if err != nil {
		return "", err
	}
	if !found {
		return VerdictUnknownAssignment, nil
	}
	if api.PhysicalUnits {
		generation, stamped := ctx.Value(reportUnitKey{}).(uint)
		if stamped && generation != facts.Unit.Generation || !stamped && rep.Kind == ota.KindInventory {
			return VerdictStaleIncarnation, nil
		}
	}
	if rep.Kind == ota.KindInventory {
		return api.applyInventory(ctx, deviceToken, rep, facts)
	}
	for range casRetries {
		asg, err := api.assignmentByToken(ctx, deviceToken, rep.AssignmentID)
		if err != nil {
			return "", err
		}
		if asg == nil || !assignmentIsForDevice(*asg, facts) || api.PhysicalUnits && asg.SupersededAt.Valid {
			return VerdictUnknownAssignment, nil
		}
		row, err := api.attemptOf(ctx, asg.ID)
		if err != nil {
			return "", err
		}
		if row == nil {
			return "", fmt.Errorf("update assignment %q has no attempt row", asg.Token)
		}
		next, verdict := ota.Apply(row.ToOTA(asg.Token), rep, api.now())
		if verdict != ota.VerdictApplied {
			// A current assignment's duplicate can repair an installed-version write that failed after
			// the attempt reached UPDATED (the two are separate statements). It is stamped with the
			// completing report's own observation time, the key the first write was ordered by: a device
			// resend is a new message whose append time must not displace a newer observation, and the
			// replica's receive time can run ahead of the broker's and outrank one.
			if verdict == ota.VerdictDuplicate && ota.State(row.State) == ota.StateUpdated && !asg.SupersededAt.Valid {
				if err := api.recordUpdated(WithObservedAt(ctx, completionObservedAt(*row)), deviceToken, facts, *asg, *row); err != nil {
					return "", err
				}
			}
			return verdict, nil
		}
		won, err := api.saveAttempt(api.RDB.DB(ctx), *row, next)
		if err != nil {
			return "", err
		}
		if won {
			if next.State == ota.StateUpdated {
				// The device reached the target: that is also an observation of what it runs. It is a separate
				// statement from the attempt's, so a failure here is retried by the redelivery (see above).
				if err := api.recordUpdated(ctx, deviceToken, facts, *asg, *row); err != nil {
					return "", err
				}
			}
			return ota.VerdictApplied, nil
		}
	}
	return "", fmt.Errorf("update attempt %q changed too often to apply a report", rep.AttemptID)
}

// applyInventory reconciles a device's current attempt for the reported component, if that attempt
// is UNKNOWN. An inventory is attempt-independent truth: with nothing to reconcile it changes
// nothing and says so.
func (api *Api) applyInventory(ctx context.Context, deviceToken string, rep ota.Report, facts DeviceFacts) (ota.Verdict, error) {
	// A report the broker appended before this device claimed its token was sent for the deleted
	// device the token belonged to before: it may neither record what this device runs nor
	// reconcile this device's assignment. The broker's append time is required once fenced.
	if api.tokenQuarantineRolloutFenceRaised() {
		appended, stamped := ctx.Value(observedAtKey{}).(time.Time)
		if !stamped {
			return "", fmt.Errorf("%w: broker append time is missing", ErrInventoryIncarnationUnavailable)
		}
		stale, err := api.inventoryPredatesIncarnation(ctx, deviceToken, facts, appended)
		if err != nil {
			return "", err
		}
		if stale {
			return VerdictStaleIncarnation, nil
		}
	}
	// Whatever the device says it runs is recorded first, whether or not there is an attempt to reconcile:
	// the installed version is an observation in its own right.
	observed := api.observedAt(ctx)
	if rep.Running != nil && rep.Running.Version != "" {
		if err := api.recordDeviceInstalled(ctx, deviceToken, facts, rep.Component, rep.Running.Version, rep.Running.Digest,
			observed, InstalledSourceInventory); err != nil {
			return "", err
		}
	}
	for range casRetries {
		var current []UpdateAssignment
		if err := api.RDB.DB(ctx).Where("device_token = ? AND component = ? AND superseded_at IS NULL",
			deviceToken, rep.Component).Limit(1).Find(&current).Error; err != nil {
			return "", err
		}
		if len(current) == 0 || !assignmentIsForDevice(current[0], facts) {
			return VerdictUnknownAssignment, nil
		}
		row, err := api.attemptOf(ctx, current[0].ID)
		if err != nil {
			return "", err
		}
		if row == nil {
			return "", fmt.Errorf("update assignment %q has no attempt row", current[0].Token)
		}
		next, verdict := ota.Reconcile(row.ToOTA(current[0].Token), rep, api.now())
		if verdict != ota.VerdictApplied {
			return verdict, nil
		}
		// Require this observation to still be current at the attempt write. The upsert may have
		// lost to newer inventory, or another replica may have overtaken it since. A redelivery
		// of the winning observation can still finish an interrupted reconciliation.
		evidence := api.inventoryStillCurrent(ctx, deviceToken, facts.Incarnation, rep.Component, *rep.Running, observed)
		won, err := api.saveAttempt(api.RDB.DB(WithObservedAt(ctx, observed)), *row, next, gorm.Expr("EXISTS (?)", evidence))
		if err != nil {
			return "", err
		}
		if won {
			return ota.VerdictApplied, nil
		}
		// Retry a lost attempt version, but never retry superseded evidence.
		var matches int64
		if err := evidence.Count(&matches).Error; err != nil {
			return "", err
		}
		if matches == 0 {
			return ota.VerdictUnconfirmed, nil
		}
	}
	return "", errors.New("update attempt changed too often to reconcile an inventory")
}

// inventoryStillCurrent selects the installed-version row only while it still holds exactly this
// inventory observation: the same broker time, source, version and digest. A newer observation that
// overtook it, or one that lost the upsert in the first place, selects nothing.
func (api *Api) inventoryStillCurrent(ctx context.Context, deviceToken string, incarnation uint64, component string, running ota.Running, observed time.Time) *gorm.DB {
	return api.RDB.DB(ctx).Model(&DeviceInstalledComponent{}).Select("id").
		Where("device_token = ? AND device_incarnation = ? AND component = ?", deviceToken, incarnation, component).
		Where("observed_at = ? AND source = ? AND version = ? AND digest = ?", observed, InstalledSourceInventory, running.Version, running.Digest)
}

func terminalAttemptStates() []ota.State {
	return []ota.State{ota.StateUpdated, ota.StateFailed, ota.StateTimedOut, ota.StateCancelled}
}

// CurrentUpdates returns the device's current assignments whose attempt is still live, for a sync
// to answer with. A cancel-requested attempt is included so the device is told again.
func (api *Api) CurrentUpdates(ctx context.Context, deviceToken string) ([]UpdateAssignmentView, error) {
	scope, err := api.issuers().capture(ctx)
	if err != nil {
		return nil, err
	}
	current := api.RDB.DB(ctx).Model(&UpdateAssignment{}).
		Joins("JOIN update_attempts ON update_attempts.assignment_id = update_assignments.id AND update_attempts.tenant_id = update_assignments.tenant_id").
		Where("update_assignments.device_token = ? AND update_assignments.superseded_at IS NULL", deviceToken).
		Where("update_attempts.state NOT IN ?", terminalAttemptStates())
	var ids []uint
	if err := current.Session(&gorm.Session{}).Limit(1).Pluck("update_assignments.id", &ids).Error; err != nil || len(ids) == 0 {
		return nil, err
	}
	facts, found, err := api.deviceGate(ctx, deviceToken)
	if err != nil || !found {
		return nil, err
	}
	// Match assignmentIsForDevice, including the creation-time fence on legacy rows. A row with no
	// generation is the original unit's, so it matches only generation 0; that holds for a row with
	// no incarnation too, since the generation test is applied to both branches below.
	if facts.Unit != nil {
		current = current.Where("COALESCE(update_assignments.unit_generation, 0) = ?", facts.Unit.Generation)
	}
	var owned []UpdateAssignment
	if err := current.Select("update_assignments.*").
		Where("((update_assignments.device_incarnation > 0 AND update_assignments.device_incarnation = ?) OR "+
			"(update_assignments.device_incarnation IS NULL AND ? AND update_assignments.created_at >= ?))",
			int64(facts.Incarnation), !facts.CreatedAt.IsZero(), facts.CreatedAt).
		Order("update_assignments.created_at DESC, update_assignments.id DESC").
		Limit(MaxComponentsPerSync).Find(&owned).Error; err != nil {
		return nil, err
	}
	if len(owned) == 0 {
		return nil, nil
	}
	views, err := api.viewsOf(ctx, owned)
	if err != nil {
		return nil, err
	}
	live := views[:0]
	for _, v := range views {
		if !ota.State(v.Attempt.State).Terminal() {
			v.issuerScope = scope
			live = append(live, v)
		}
	}
	return live, nil
}

// MaxComponentsPerSync bounds how many components one device is answered for in a single sync.
const MaxComponentsPerSync = 16

// PublishSyncAnswer offers each live assignment or its outstanding cancel.
// The desired writer gives each component its own publish budget after
// waiting up to five seconds for the device turn. Only the caller can cut short the list.
func (api *Api) PublishSyncAnswer(ctx context.Context, deviceToken string, views []UpdateAssignmentView) error {
	return api.publishSyncAnswer(ctx, deviceToken, views, true)
}

func (api *Api) publishSyncAnswer(ctx context.Context, deviceToken string, views []UpdateAssignmentView, retryPublish bool) error {
	var failed error
	for i := range views {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		v := &views[i]
		var err error
		if v.Attempt.CancelRequested {
			err = api.publishCancel(ctx, v.Assignment, v.Attempt.Token, v.issuerScope)
		} else {
			err = api.publishAssignment(ctx, v, v.issuerScope)
		}
		if err != nil && retryPublish && !errors.Is(err, errNotSent) {
			failed = err
		}
	}
	// The writer uses a separate timer for a caller deadline. It can
	// time out on the last component before our Done channel closes.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return errors.Join(ctx.Err(), failed)
}

// Download refusal reasons: a closed vocabulary, used as metric labels and in the consumer's log.
const (
	GrantUnknownAssignment = "unknown_assignment"
	GrantSuperseded        = "superseded"
	GrantFinished          = "finished"
	GrantCancelRequested   = "cancel_requested"
	GrantArtifactGone      = "artifact_unavailable"
	GrantNotConfigured     = "not_configured"
)

// GrantRefusal is the platform declining to mint a download capability. Reason is one of the
// Grant* values; Stale says the device should be told to drop the assignment.
type GrantRefusal struct {
	Reason       string
	AttemptToken string
	Stale        bool
}

func (g *GrantRefusal) Error() string { return "download grant refused: " + g.Reason }

// Grant is a minted capability URL and when it stops working.
type Grant struct {
	URL         string
	ExpiresAt   time.Time
	issuerScope issuerScope
	assignment  UpdateAssignment
}

// GrantDownload mints a capability for a device's CURRENT assignment. Identity cannot change by
// asking again: a refresh names the same artifact and assignment, and the digest it covers is the
// attempt's target digest.
func (api *Api) GrantDownload(ctx context.Context, deviceToken, assignmentToken string) (*Grant, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, errors.New("a download grant requires a tenant")
	}
	scope, err := api.issuers().capture(ctx)
	if err != nil {
		return nil, err
	}
	facts, found, err := api.freshDeviceGate(ctx, deviceToken)
	if err != nil {
		return nil, err
	}
	asg, err := api.assignmentByToken(ctx, deviceToken, assignmentToken)
	if err != nil {
		return nil, err
	}
	if asg == nil || !found || !assignmentIsForDevice(*asg, facts) {
		return nil, &GrantRefusal{Reason: GrantUnknownAssignment, Stale: true}
	}
	row, err := api.attemptOf(ctx, asg.ID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("update assignment %q has no attempt row", asg.Token)
	}
	switch {
	case asg.SupersededAt.Valid:
		return nil, &GrantRefusal{Reason: GrantSuperseded, AttemptToken: row.Token, Stale: true}
	case ota.State(row.State).Terminal():
		return nil, &GrantRefusal{Reason: GrantFinished, AttemptToken: row.Token, Stale: true}
	case row.CancelRequested:
		return nil, &GrantRefusal{Reason: GrantCancelRequested, AttemptToken: row.Token, Stale: true}
	}
	// Only now: with downloads off, an assignment that is stale or unknown must still be answered
	// with its cancel (Stale), so the device stops asking for something that is gone. Only a
	// CURRENT assignment is refused as not_configured.
	if api.DownloadBaseURL == "" {
		return nil, &GrantRefusal{Reason: GrantNotConfigured}
	}
	artifact, err := api.artifactByID(ctx, asg.ArtifactId)
	if err != nil {
		return nil, err
	}
	if artifact == nil || artifact.State != StateAvailable || !artifact.BlobRef.Valid {
		return nil, &GrantRefusal{Reason: GrantArtifactGone, AttemptToken: row.Token}
	}
	ttl := api.CapabilityTTL
	if ttl <= 0 || ttl > MaxCapabilityTTL {
		ttl = MaxCapabilityTTL
	}
	if err := api.admitUpdate(ctx, deviceToken, assignmentToken); err != nil {
		return nil, err
	}
	exp := api.now().Add(ttl).Truncate(time.Second)
	claim := Capability{Tenant: tenant, DeviceToken: deviceToken,
		AssignmentID: asg.Token, Digest: row.TargetDigest, ArtifactTok: artifact.Token, Expires: exp}
	if asg.UnitGeneration.Valid {
		claim.UnitGeneration = &asg.UnitGeneration.Int64
	}
	capability, err := api.mintCapability(ctx, scope, claim)
	if err != nil {
		return nil, err
	}
	return &Grant{URL: DownloadURL(api.DownloadBaseURL, artifact.Token, capability), ExpiresAt: exp, issuerScope: scope, assignment: *asg}, nil
}

// PublishGrant sends a minted capability and returns any error to the reports consumer.
func (api *Api) PublishGrant(ctx context.Context, deviceToken, assignmentToken string, g *Grant) error {
	if api.Desired == nil {
		return errors.New("the device channel is not available, so a download grant cannot be delivered")
	}
	body, err := ota.EncodeDownloadGrant(assignmentToken, g.URL, g.ExpiresAt)
	if err != nil {
		// A grant that cannot be framed would be rejected by the device however often it is
		// retried; the device asks again and gets the same refusal, which is counted.
		return fmt.Errorf("framing a download grant: %w", err)
	}
	if err := api.admitUpdate(ctx, deviceToken, assignmentToken); err != nil {
		return err
	}
	unit := func() error {
		if api.PhysicalUnits && (g.assignment.Token != assignmentToken || g.assignment.DeviceToken != deviceToken) {
			return unitswap.ErrBlocked
		}
		return api.checkPublicationUnit(ctx, g.assignment)
	}
	_, err = api.runPublication(ctx, g.issuerScope, g.assignment, func() error {
		if err := unit(); err != nil {
			return notIssued(err)
		}
		return api.Desired.PublishDesired(ctx, deviceToken, body, nil)
	})
	return err
}

// DownloadTarget is what a verified capability resolves to once the database agrees with it.
type DownloadTarget struct {
	Artifact Artifact
	Ref      string
}

// Why a download is refused after its capability verified. The handler maps each to a status.
var (
	// ErrDownloadStale: the assignment is gone, superseded, finished or cancelled. 403.
	ErrDownloadStale = errors.New("the assignment this capability was minted for is no longer current")
	// ErrDownloadGone: the artifact was retired or its bytes are not available. 410.
	ErrDownloadGone = errors.New("the artifact is no longer available")
	// ErrDownloadDisabled: an operator has disabled the device the capability was minted for. A
	// capability minted earlier does not outlive the quarantine. 403.
	ErrDownloadDisabled = errors.New("the device this capability was minted for is disabled")
)

// ResolveDownload checks that the database state a verified capability refers to still holds: the
// assignment is the device's current one, its attempt is live and not being cancelled, and the
// artifact in the URL is the assignment's own, AVAILABLE, with the digest the capability covers.
// ctx must carry the capability's tenant.
func (api *Api) ResolveDownload(ctx context.Context, c *Capability) (*DownloadTarget, error) {
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, ErrDownloadStale
	}
	asg, err := api.assignmentByToken(ctx, c.DeviceToken, c.AssignmentID)
	if err != nil {
		return nil, err
	}
	if asg == nil || asg.SupersededAt.Valid {
		return nil, ErrDownloadStale
	}
	row, err := api.attemptOf(ctx, asg.ID)
	if err != nil {
		return nil, err
	}
	if row == nil || ota.State(row.State).Terminal() || row.CancelRequested || row.TargetDigest != c.Digest {
		return nil, ErrDownloadStale
	}
	// After the cheap staleness checks, so a stale request costs no lookup. A capability minted
	// before the device was disabled does not outlive the quarantine.
	facts, found, err := api.freshDeviceGate(ctx, c.DeviceToken)
	if err != nil {
		if errors.Is(err, ErrDeviceDisabled) {
			return nil, ErrDownloadDisabled
		}
		return nil, err
	}
	if !found || !assignmentIsForDevice(*asg, facts) {
		return nil, ErrDownloadStale
	}
	var generation sql.NullInt64
	if c.UnitGeneration != nil {
		generation = sql.NullInt64{Int64: *c.UnitGeneration, Valid: true}
	}
	if generation != asg.UnitGeneration {
		return nil, ErrDownloadStale
	}
	artifact, err := api.artifactByID(ctx, asg.ArtifactId)
	if err != nil {
		return nil, err
	}
	if artifact == nil || artifact.Token != c.ArtifactTok || artifact.Digest != c.Digest {
		return nil, ErrDownloadStale
	}
	if artifact.State != StateAvailable || !artifact.BlobRef.Valid {
		return nil, ErrDownloadGone
	}
	if err := api.admitUpdate(ctx, c.DeviceToken, c.AssignmentID); err != nil {
		return nil, err
	}
	return &DownloadTarget{Artifact: *artifact, Ref: artifact.BlobRef.String}, nil
}

// deadlineGroups pairs each phase's deadline with the states it governs, as the reducer's Tick
// does. The sweep selects with these so that a row not yet past its OWN deadline is not read again
// on every pass.
func deadlineGroups(p ota.Policy) []struct {
	states []string
	after  time.Duration
} {
	return []struct {
		states []string
		after  time.Duration
	}{
		{[]string{string(ota.StateQueued), string(ota.StateInitiated)}, p.Acknowledge},
		{[]string{string(ota.StateDownloading), string(ota.StateDownloaded)}, p.Download},
		{[]string{string(ota.StateVerified)}, p.Verify},
		{[]string{string(ota.StateUpdating)}, p.Install},
		{[]string{string(ota.StateRebooting)}, p.Confirm},
	}
}

// SweepResult counts what one deadline pass did.
type SweepResult struct {
	Examined int
	TimedOut int
	Unknown  int
	Failed   int
	LastErr  error
}

// maxSweepPages is the number of tenant turns a pass may take beyond one per attempt it may move,
// so turns that move nothing (a deleted tenant, a write that keeps failing) cannot starve the rest.
// A pass takes at most limit+maxSweepPages turns in all.
const maxSweepPages = 20

type deadlinePosition struct {
	reportAt time.Time
	id       uint
}

// Only positions are kept between passes. A restart can rediscover the work from stored attempts.
type deadlineSweepState struct {
	mu         sync.Mutex
	lastTenant string
	after      map[string]deadlinePosition
}

// SweepDeadlines moves up to limit overdue attempts to TIMED_OUT or UNKNOWN. Each due tenant
// gets one page before any gets a second, and the next pass starts after the last tenant served.
// Within each tenant, the sweep moves past failed rows and retries them when the scan wraps.
func (api *Api) SweepDeadlines(ctx context.Context, limit int) (SweepResult, error) {
	var res SweepResult
	if err := api.Policy.Validate(); err != nil {
		return res, err
	}
	if limit <= 0 {
		return res, nil
	}
	s := &api.deadlineSweep
	s.mu.Lock()
	defer s.mu.Unlock()

	// One clock sample for candidate selection and every CAS recheck in this pass.
	discovery := api.RDB.DB(core.WithSystemContext(ctx))
	now, err := rdb.WallNow(discovery, api.now)
	if err != nil {
		return res, err
	}
	var clauses []string
	var args []any
	for _, g := range deadlineGroups(api.Policy) {
		clauses = append(clauses, "(state IN ? AND last_report_at < ?)")
		args = append(args, g.states, now.Add(-g.after))
	}
	due := "(" + strings.Join(clauses, " OR ") + ") AND (window_hold_until IS NULL OR window_hold_until <= ?)"
	args = append(args, now)
	if api.PhysicalUnits {
		due += " AND NOT (failure_platform AND failure_code = ?)"
		args = append(args, CodeDeviceReplaced)
	}

	// System scope discovers only tenant IDs with due rows. All attempt reads and writes below
	// run with the tenant predicate enabled.
	var tenants []string
	if err := discovery.Model(&UpdateAttempt{}).Where(due, args...).Distinct().Pluck("tenant_id", &tenants).Error; err != nil {
		return res, err
	}
	slices.Sort(tenants)
	for tenant := range s.after {
		if _, due := slices.BinarySearch(tenants, tenant); !due {
			delete(s.after, tenant)
		}
	}
	if s.after == nil {
		s.after = make(map[string]deadlinePosition)
	}
	start, found := slices.BinarySearch(tenants, s.lastTenant)
	if found {
		start++
	}
	turns := slices.Concat(tenants[start:], tenants[:start])
	ctx = core.WithoutSystemContext(ctx)
	maxTurns := math.MaxInt
	if limit <= math.MaxInt-maxSweepPages {
		maxTurns = limit + maxSweepPages
	}
	for page := 0; page < maxTurns && page < len(turns); page++ {
		remaining := limit - res.TimedOut - res.Unknown
		if remaining == 0 {
			break
		}
		tenant := turns[page]
		s.lastTenant = tenant
		tenantCtx := core.WithTenant(ctx, tenant)
		q := api.RDB.DB(tenantCtx).Where(due, args...)
		if after := s.after[tenant]; after.id != 0 {
			q = q.Where("(last_report_at > ? OR (last_report_at = ? AND id > ?))", after.reportAt, after.reportAt, after.id)
		}
		if api.TenantDeleted != nil && api.TenantDeleted(tenant) {
			delete(s.after, tenant)
			continue
		}
		// Detect an exhausted page even when it filled the move budget exactly.
		readLimit := min(remaining, math.MaxInt-1) + 1
		var rows []UpdateAttempt
		if err := q.Order("last_report_at ASC, id ASC").Limit(readLimit).Find(&rows).Error; err != nil {
			return res, err
		}
		if len(rows) > remaining {
			rows = rows[:remaining]
			last := rows[len(rows)-1]
			s.after[tenant] = deadlinePosition{reportAt: last.LastReportAt, id: last.ID}
			turns = append(turns, tenant)
		} else {
			delete(s.after, tenant)
		}
		for _, d := range rows {
			res.Examined++
			if api.TenantDeleted != nil && api.TenantDeleted(tenant) {
				continue
			}
			out, err := api.tickOne(tenantCtx, d.ID, now)
			if err != nil {
				res.Failed++
				res.LastErr = err
				log.Warn().Err(err).Str("attempt", d.Token).Msg("An update attempt deadline could not be applied; it will be retried on a later pass.")
				continue
			}
			switch out {
			case ota.StateTimedOut:
				res.TimedOut++
			case ota.StateUnknown:
				res.Unknown++
			}
		}
	}
	return res, nil
}

// tickOne applies Tick to one attempt under its tenant's context and returns the state it moved to,
// or "" when it did not move.
func (api *Api) tickOne(ctx context.Context, attemptID uint, now time.Time) (ota.State, error) {
	scope, err := api.issuers().capture(ctx)
	if err != nil {
		return "", err
	}
	for range casRetries {
		var rows []UpdateAttempt
		if err := rdb.FindByKeys(api.RDB.DB(ctx), &rows, "id", []uint{attemptID}); err != nil {
			return "", err
		}
		if len(rows) == 0 {
			return "", nil
		}
		row := rows[0]
		if row.closedForReplacement() {
			return "", nil
		}
		var asg []UpdateAssignment
		if err := rdb.FindByKeys(api.RDB.DB(ctx), &asg, "id", []uint{row.AssignmentId}); err != nil {
			return "", err
		}
		if len(asg) == 0 {
			return "", fmt.Errorf("update attempt %q has no assignment row", row.Token)
		}
		next, moved, err := ota.Tick(row.ToOTA(asg[0].Token), api.Policy, now)
		if err != nil {
			return "", err
		}
		if !moved {
			return "", nil
		}
		if held, err := api.holdForWindow(ctx, asg[0], row, now); err != nil || held {
			return "", err
		}
		won, err := api.saveIssuerAttempt(ctx, scope, row, next)
		if err != nil {
			return "", err
		}
		if !won {
			continue
		}
		if next.State == ota.StateTimedOut {
			api.publishCancel(ctx, asg[0], row.Token, scope)
		}
		return next.State, nil
	}
	return "", nil
}

// completionObservedAt is the observation time of the report that took an attempt to UPDATED. An
// attempt an earlier release completed has none stored and falls back to its last report time.
func completionObservedAt(row UpdateAttempt) time.Time {
	if row.UpdatedObservedAt.Valid {
		return row.UpdatedObservedAt.Time
	}
	return row.LastReportAt
}

// recordUpdated writes the version an assignment's artifact carries as installed, once the device's
// attempt for it has reached UPDATED.
func (api *Api) recordUpdated(ctx context.Context, deviceToken string, facts DeviceFacts, asg UpdateAssignment, row UpdateAttempt) error {
	var artifact Artifact
	if err := api.RDB.DB(ctx).First(&artifact, asg.ArtifactId).Error; err != nil {
		return err
	}
	return api.recordDeviceInstalled(ctx, deviceToken, facts, asg.Component, artifact.Version, row.TargetDigest, api.observedAt(ctx), InstalledSourceUpdated)
}
