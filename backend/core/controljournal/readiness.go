// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"database/sql"
	"errors"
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

// WriterProtocol is the first version with explicit enforcement capabilities.
// It is independent of the ledger protocol and of a tenant's activation epoch.
const WriterProtocol int32 = 1

type ReadinessEvidence struct {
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
}

// ReadinessProbe identifies the process addressed by the writer census. The
// chart supplies the Pod UID through the downward API.
func ReadinessProbe(tenant string) ReadinessEvidence {
	return writerProbe(tenant, "", WriterProtocol, false)
}

// OwnerReadinessProbe includes the capabilities of the authenticated owner.
// An unscoped probe never advertises enforcement.
func OwnerReadinessProbe(tenant, area string) ReadinessEvidence {
	return writerProbe(tenant, area, WriterProtocol, control.Enforced)
}

// gatedTransports names the transports whose every send passes the command
// dispatch gate. Add a transport in the change that connects its sender to the
// gate, never before: an owner that lists one it does not gate would let a
// tenant activate with a path that ignores its holds. None is connected yet, so
// WriterBlocker refuses activation even with the build switch on.
var gatedTransports = []string{}

// Only the protocol-2 candidate can advertise enforcement. The build switch
// is independent of policy, guard installation and the operator's request.
func writerProbe(tenant, area string, protocol int32, enabled bool) ReadinessEvidence {
	out := ReadinessEvidence{Tenant: tenant, WriterUID: os.Getenv("DC_POD_UID"),
		WriterProtocol: protocol, Transports: []string{}, Paths: []string{}}
	if enabled && protocol == 2 {
		switch area {
		case DeviceManagement:
			out.CanEnforce = true
		case CommandDelivery:
			out.CanEnforce = true
			out.Transports = append(out.Transports, gatedTransports...)
		}
	}
	return out
}

// WriterBlocker checks one process, including replicas that supply no store
// evidence. Transport support covers final handoff, retries and outstanding
// grants, including reconnect, HTTP re-pull and nonce rotation.
func (e ReadinessEvidence) WriterBlocker(area string) string {
	if e.WriterProtocol != WriterProtocol {
		return "WRITER_PROTOCOL_UNSUPPORTED"
	}
	if !e.CanEnforce {
		return "WRITER_ENFORCEMENT_UNAVAILABLE"
	}
	switch area {
	case DeviceManagement:
	case CommandDelivery:
		for _, transport := range []string{"mqtt", "lwm2m", "http_pull", "sparkplug", "lpwan"} {
			if !slices.Contains(e.Transports, transport) {
				return "WRITER_TRANSPORT_UNSUPPORTED"
			}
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
	// readinessSpacing is the least time between two reads in one process, so a
	// caller that loops (or a peer that can mint the evidence subject) cannot keep
	// the pool busy: reads use at most a third of it.
	readinessSpacing = time.Second
)

// ErrReadinessBusy refuses an evidence read while another runs or the last one
// finished less than readinessSpacing ago. The caller reports the evidence as
// unavailable; it is never read as an empty store.
var ErrReadinessBusy = errors.New("control admission readiness evidence is busy")

// admitReadiness lets one evidence read run at a time, spaced readinessSpacing
// apart. The returned release must be called when the read ends.
func (j *Journal) admitReadiness(now func() time.Time) (release func(), ok bool) {
	if !j.readinessBusy.CompareAndSwap(false, true) {
		return nil, false
	}
	if now().UnixNano() < j.readinessNext.Load() {
		j.readinessBusy.Store(false)
		return nil, false
	}
	return func() {
		j.readinessNext.Store(now().Add(readinessSpacing).UnixNano())
		j.readinessBusy.Store(false)
	}, true
}

// ReadReadiness uses the same routed, capped pool as the observational journal.
// The transaction is read-only, including the owner's additional evidence, and
// is bounded by readinessBudget, a statement timeout and a lock timeout.
func (j *Journal) ReadReadiness(ctx context.Context, tenant string, guard GuardContract,
	owner func(*gorm.DB, time.Time, *ReadinessEvidence) error,
) (ReadinessEvidence, error) {
	out := OwnerReadinessProbe(tenant, guard.Schema)
	if routed, ok := core.TenantFromContext(ctx); !ok || tenant == "" || routed != tenant || core.IsSystemContext(ctx) {
		return out, core.ErrNoTenant
	}
	release, ok := j.admitReadiness(time.Now)
	if !ok {
		return out, ErrReadinessBusy
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, readinessBudget)
	defer cancel()
	db := j.EvidenceDB(ctx)
	if db == nil || db.Dialector.Name() != "postgres" {
		return out, ErrStoreUnavailable
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
// unavailable observation cannot certify a path.
func ObservedPath(tx *gorm.DB, tenant string, now time.Time, stage Stage, kind control.Kind, baseline string) (bool, error) {
	query := tx.Model(&Row{}).Select("1").Where(
		"tenant_id = ? AND stage = ? AND inserted_at > ? AND inserted_at <= ? AND mode = ? AND action = ? AND baseline = ? AND result IN ?",
		tenant, stage, now.Add(-retention), now.Add(ReadinessClockSkew), control.ModeShadow, control.ActionContinue, baseline,
		[]control.Outcome{control.OutcomeAdmitted, control.OutcomeManualOverHold, control.OutcomeWouldRefuse})
	if kind != "" {
		query = query.Where("kind = ?", kind)
	}
	var observed bool
	err := tx.Raw("SELECT EXISTS (?)", query).Scan(&observed).Error
	return observed, err
}
