// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

const (
	DeviceManagement = "device-management"
	CommandDelivery  = "command-delivery"
	SharedAttribute  = "shared_attribute"
	BulkAttribute    = "bulk_attribute"

	GuardArmed     = "ARMED"
	GuardDormant   = "DORMANT"
	GuardMissing   = "MISSING"
	GuardIncorrect = "INCORRECT"
)

// WriterProtocol identifies the writer contract, independently of the ledger
// protocol, tenant activation and qualification of the actual write paths.
const WriterProtocol int32 = 3

// WriterFloorProtocol is the floor each owner raises when it starts (WriterFloor.Ensure). It is not
// WriterProtocol, and must not follow it. A new pod raises the floor while pods of the previous
// release still serve, so it may only name a protocol that the PREVIOUS supported release already
// speaks, or the upgrade locks its own old pods out. Raise it one release after WriterProtocol.
// v2.0 is the exception, both start at 3: its upgrade stops every older pod first.
const WriterFloorProtocol int64 = 3

// RouteEvidence belongs to one full tenant store read. Excluded requires
// proof of both prior drain and a fence against reopening. A missing row,
// an empty subject or an idle device alone never constitutes that proof.
type RouteEvidence struct {
	Route    string
	Subject  string
	Excluded bool
}

// routeCountLimit bounds what the full read spends on a count. The exact size of a large fleet
// does not matter here.
const routeCountLimit = 1000

// RouteSubject names a setting and how many of the query's rows hold it, or is empty when none do.
// A platform operator without the tenant's read authorities sees it, so it never carries a token
// or another value the customer chose.
func RouteSubject(setting string, query *gorm.DB) (string, error) {
	var ids []uint
	if err := query.Limit(routeCountLimit).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return "", err
	}
	if len(ids) == routeCountLimit {
		return fmt.Sprintf("%s: %d or more", setting, routeCountLimit), nil
	}
	return fmt.Sprintf("%s: %d", setting, len(ids)), nil
}

// RouteComponentEvidence is one owner's positive evidence for one part of the
// route manifest, read in the same snapshot as its RouteEvidence. The owner
// reports a component only while its closure stands. The collector adds the
// roster it qualified itself: an owner cannot vouch for its own replicas.
type RouteComponentEvidence struct {
	Route               string
	Part                string
	Generation          int64 `json:"generation,string"`
	Digest              []byte
	AdmissionGeneration int64 `json:"admissionGeneration,string"`
}

// ProveComponents appends the parts a verified closure establishes. Until the
// area's writer floor is raised, an older login can still
// write past the closure, so no part is reported and WriterFloorRaised is false.
func (e *ReadinessEvidence) ProveComponents(tx *gorm.DB, area string, parts ...RouteComponentEvidence) error {
	if area != DeviceManagement && area != CommandDelivery {
		return errors.New("control writer floor: unknown owner " + strconv.Quote(area))
	}
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	var admission []int64
	if err := tx.Raw(`SELECT generation FROM "`+area+`".control_writer_admission WHERE singleton AND minimum_protocol >= ?`,
		WriterFloorProtocol).Scan(&admission).Error; err != nil || len(admission) != 1 {
		return err
	}
	e.WriterFloorRaised = true
	for _, p := range parts {
		p.AdmissionGeneration = admission[0]
		e.RouteComponents = append(e.RouteComponents, p)
	}
	return nil
}

type ReadinessEvidence struct {
	Routes          []RouteEvidence
	RouteComponents []RouteComponentEvidence
	Tenant          string
	WriterUID       string
	WriterProtocol  int32
	CanEnforce      bool
	Transports      []string
	Guard           string
	Paths           []string
	PolicyRevision  string
	Floor           string
	FloorCurrent    bool
	VerdictsCurrent bool
	// WriterFloorRaised: the database refuses every writer below WriterFloorProtocol.
	WriterFloorRaised bool
}

// ReadinessProbe identifies the process addressed by the writer census. The
// chart supplies the Pod UID through the downward API.
func ReadinessProbe(tenant string) ReadinessEvidence {
	// Neither owner yet implements enforcement at every effect boundary.
	// Never infer support from a successful SHADOW read or an installed guard.
	return ReadinessEvidence{Tenant: tenant, WriterUID: os.Getenv("DC_POD_UID"),
		WriterProtocol: WriterProtocol, CanEnforce: false, Transports: []string{}, Paths: []string{}}
}

// WriterBlocker checks one process, including replicas that supply no store
// evidence. Transport support covers final handoff, retries and outstanding
// grants, including reconnect and nonce rotation.
func (e ReadinessEvidence) WriterBlocker(area string) string {
	// The bridge and early v2 writers predate recovery, regardless of
	// any capability fields in its reply.
	if e.WriterProtocol == 1 || e.WriterProtocol == 2 {
		return "LIVE_OLD_WRITER"
	}
	if e.WriterProtocol != WriterProtocol {
		return "WRITER_PROTOCOL_UNSUPPORTED"
	}
	if !e.CanEnforce {
		return "WRITER_ENFORCEMENT_UNAVAILABLE"
	}
	switch area {
	case DeviceManagement, UpdateManagement:
	case CommandDelivery:
		// Only MQTT sends under a hold. The route manifest requires every other
		// transport excluded for the tenant, so none of them has to be capable.
		// Whoever opens another route for enforcing tenants must add its transport here.
		if !slices.Contains(e.Transports, "mqtt") {
			return "WRITER_TRANSPORT_UNSUPPORTED"
		}
	default:
		return "WRITER_UNVERIFIED"
	}
	return ""
}

type ReadinessBlocker struct {
	Area    string
	Code    string
	Subject string
}

// AssessReadiness combines independent evidence. Missing evidence cannot be
// interpreted as an empty store, and a dormant or armed guard proves installation only.
func AssessReadiness(tenant, revision string, evidence map[string]ReadinessEvidence, blockers []ReadinessBlocker) []ReadinessBlocker {
	return assessReadiness(tenant, revision, evidence, blockers, ledger.ControlClaimsSupported && ledger.Drivable(2))
}

func assessReadiness(tenant, revision string, evidence map[string]ReadinessEvidence, blockers []ReadinessBlocker, ledgerReady bool) []ReadinessBlocker {
	if blockers == nil {
		blockers = []ReadinessBlocker{}
	}
	add := func(area, code, subject string) {
		blockers = append(blockers, ReadinessBlocker{Area: area, Code: code, Subject: subject})
	}
	if !ledgerReady {
		add("core", "LEDGER_CONTROL_CLAIMS_UNAVAILABLE", "")
	}
	for _, area := range []string{DeviceManagement, CommandDelivery} {
		owner, ok := evidence[area]
		if !ok || owner.Tenant != tenant {
			add(area, "STORE_EVIDENCE_UNAVAILABLE", "")
			continue
		}
		switch owner.Guard {
		case GuardDormant, GuardArmed:
		case GuardMissing:
			add(area, "DATABASE_GUARD_MISSING", "")
		default:
			add(area, "DATABASE_GUARD_INCORRECT", "")
		}
		if !owner.WriterFloorRaised {
			add(area, "WRITER_FLOOR_NOT_RAISED", "")
		}
		if owner.PolicyRevision == "" || owner.PolicyRevision != revision {
			add(area, "POLICY_FLOOR_STALE", "")
		}
		required := []string{SharedAttribute, BulkAttribute}
		if area == CommandDelivery {
			required = []string{string(StageCommandEnqueue), string(StageCommandDispatch), string(StageCampaignFiring)}
		}
		for _, path := range required {
			if !slices.Contains(owner.Paths, path) {
				add(area, "PATH_OBSERVATION_MISSING", path)
			}
		}
		dm := evidence[DeviceManagement]
		if area == CommandDelivery && (!owner.FloorCurrent || owner.Floor == "" || (dm.Tenant == tenant && owner.Floor != dm.Floor)) {
			add(area, "CLAIM_FLOOR_STALE", "")
		}
		if area == CommandDelivery && !owner.VerdictsCurrent {
			add(area, "COMMAND_VERDICT_STALE", "")
		}
	}
	return blockers
}

// FloorVersion ties the dispatch floor to the primary claim source and placement.
func FloorVersion(f control.ClaimFloor) string {
	if !f.Valid() {
		return ""
	}
	return f.Presence + "/" + strconv.Itoa(f.Group) + "/" + strconv.FormatUint(f.Placement, 10) +
		"/" + strconv.FormatInt(f.Incarnation, 10) + "/" + strconv.FormatInt(f.Generation, 10) +
		"/" + strconv.FormatInt(f.CoverageEpoch, 10)
}

// AuthorizeReadinessEvidence requires a token signed for this tenant and pod by
// user-management's local issuer. Shared-secret mint callers can choose a subject
// but cannot stamp this binding, including when their mint is an older binary.
func AuthorizeReadinessEvidence(ctx context.Context, area string) (string, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return "", auth.ErrUnauthenticated
	}
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return "", auth.ErrScopeUnsupported
	}
	if claims.TokenType != auth.TokenTypeService || claims.Subject != auth.ReadinessCaller || auth.IsAgentOrigin(claims) {
		return "", auth.ErrForbidden
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return "", core.ErrNoTenant
	}
	uid := os.Getenv("DC_POD_UID")
	if claims.Readiness == nil || claims.Readiness.Tenant != tenant || claims.Readiness.Area != area || uid == "" || claims.Readiness.WriterUID != uid {
		return "", auth.ErrForbidden
	}
	return tenant, nil
}

// ReadinessClockSkew is how far a stamp written by another clock (a pod's, or
// another store's) may sit ahead of this store's statement time and still count
// as current. Rows are stamped by pod clocks, and readiness compares them with
// the store's own clock, so a zero tolerance would report ordinary NTP drift
// between nodes as a stale floor or verdict on every read.
const ReadinessClockSkew = 250 * time.Millisecond

const (
	// readinessBudget bounds one evidence read. It shares the shard's one-connection
	// journal pool with the live SHADOW writer and the floor workers, whose own
	// deadlines are a second, so a read must finish well inside one.
	readinessBudget = 500 * time.Millisecond
	// ReadinessSpacing is the least time between two reads in one process, so a
	// caller that loops (or a peer that can mint the evidence subject) cannot keep
	// the pool busy: reads use at most a third of it.
	ReadinessSpacing = time.Second
	// ReadinessWait is the longest a read waits for its turn, and readinessQueue the
	// most reads that wait. Every user-management pod keeps reviewing the tenants that
	// enforce, one read at a time, so an activation often finds a few reads ahead of it.
	ReadinessWait  = 4 * time.Second
	readinessQueue = 8
)

// ErrReadinessBusy refuses an evidence read that got no turn: too many reads were
// waiting, or it waited ReadinessWait. The caller reports the evidence as
// unavailable; it is never read as an empty store.
var ErrReadinessBusy = errors.New("control admission readiness evidence is busy")

// admitReadiness lets one evidence read run at a time, spaced ReadinessSpacing
// apart. Others wait in order. The returned release must be called when the read ends.
func (j *Journal) admitReadiness(ctx context.Context) (release func(), err error) {
	j.readinessOnce.Do(func() { j.readinessTurn = make(chan struct{}, 1) })
	defer j.readinessQueued.Add(-1)
	if j.readinessQueued.Add(1) > readinessQueue {
		return nil, ErrReadinessBusy
	}
	ctx, cancel := context.WithTimeout(ctx, ReadinessWait)
	defer cancel()
	select {
	case j.readinessTurn <- struct{}{}:
	case <-ctx.Done():
		return nil, ErrReadinessBusy
	}
	select {
	case <-time.After(time.Until(j.readinessNext)):
		return func() {
			j.readinessNext = time.Now().Add(ReadinessSpacing)
			<-j.readinessTurn
		}, nil
	case <-ctx.Done():
		<-j.readinessTurn
		return nil, ErrReadinessBusy
	}
}

// ReadReadiness uses the same routed, capped pool as the observational journal.
// The transaction is read-only, including the owner's additional evidence, and
// is bounded by readinessBudget, a statement timeout and a lock timeout.
func (j *Journal) ReadReadiness(ctx context.Context, tenant string, guard GuardContract,
	owner func(*gorm.DB, time.Time, *ReadinessEvidence) error,
) (ReadinessEvidence, error) {
	out := ReadinessProbe(tenant)
	if routed, ok := core.TenantFromContext(ctx); !ok || tenant == "" || routed != tenant || core.IsSystemContext(ctx) {
		return out, core.ErrNoTenant
	}
	release, err := j.admitReadiness(ctx)
	if err != nil {
		return out, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, readinessBudget)
	defer cancel()
	db := j.EvidenceDB(ctx)
	if db == nil || db.Dialector.Name() != "postgres" {
		return out, ErrStoreUnavailable
	}
	j.refreshIdlePolicy(ctx, db, tenant)
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL statement_timeout = 450").Error; err != nil {
			return err
		}
		if err := tx.Exec("SET LOCAL lock_timeout = 100").Error; err != nil {
			return err
		}
		var now time.Time
		if err := tx.Raw("SELECT statement_timestamp()").Scan(&now).Error; err != nil {
			return err
		}
		var err error
		out.Guard, err = guard.Inspect(tx)
		if err != nil {
			return err
		}
		var policy Policy
		err = tx.Where("tenant_id = ?", tenant).Take(&policy).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		out.PolicyRevision = readinessPolicyRevision(policy, now)
		return owner(tx, now, &out)
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return out, err
}

func readinessPolicyRevision(policy Policy, now time.Time) string {
	age := now.Sub(policy.SyncedAt)
	if _, err := control.ResolveV112Mode(policy.Requested, policy.Effective); err != nil ||
		policy.Effective != control.ModeShadow || policy.Revision < 0 || age < -ReadinessClockSkew || age >= 2*policyRefreshInterval {
		return ""
	}
	return strconv.FormatInt(policy.Revision, 10)
}

// ObservedPath checks for a recent committed SHADOW decision. A missing or
// unavailable observation cannot certify a path. It says that the effect passed
// the journalled boundary, not what a hold would have decided. A command is often
// sent before its verdict is computed, so a dispatch deferred only for a late
// verdict or floor counts too, when the floor it read existed (generation is set).
// An enforcing dispatch decides again and never reads this row.
func ObservedPath(tx *gorm.DB, tenant string, now time.Time, stage Stage, kind control.Kind, baseline string) (bool, error) {
	query := tx.Model(&Row{}).Select("1").Where(
		"tenant_id = ? AND stage = ? AND inserted_at > ? AND inserted_at <= ? AND mode = ? AND action = ? AND baseline = ?",
		tenant, stage, now.Add(-retention), now.Add(ReadinessClockSkew), control.ModeShadow, control.ActionContinue, baseline)
	decided := []control.Outcome{control.OutcomeAdmitted, control.OutcomeManualOverHold, control.OutcomeWouldRefuse}
	if stage == StageCommandDispatch {
		query = query.Where("(result IN ? OR (result = ? AND reason IN ? AND generation IS NOT NULL))", decided,
			control.OutcomeWouldDefer, []control.Reason{control.ReasonVerdictExpired, control.ReasonFloorStale})
	} else {
		query = query.Where("result IN ?", decided)
	}
	if kind != "" {
		query = query.Where("kind = ?", kind)
	}
	var observed bool
	err := tx.Raw("SELECT EXISTS (?)", query).Scan(&observed).Error
	return observed, err
}
