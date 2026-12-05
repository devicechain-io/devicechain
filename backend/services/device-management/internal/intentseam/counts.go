// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"gorm.io/gorm"
)

const (
	CountTimeout       = 20 * time.Second
	countDocumentBytes = 4 << 10
	countBodyBudget    = 128 << 20
	countProfileLimit  = 128
	countEvidenceBatch = 512
	countQuietAfter    = 72 * time.Hour
)

// ReportedCounts partitions the observed members by their last accepted configuration status
// and the evidence for the revision it names.
type ReportedCounts struct {
	NeverReported int64
	Confirmed     int64
	Rejected      int64
	Pending       int64
	Unverified    int64
}

// CohortCounts describes the same members in both count sets. Quiet can overlap any bucket.
type CohortCounts struct {
	MemberCount   int64
	DesiredRecord intent.Counts
	Reported      ReportedCounts
	Quiet         int64
}

// CountWork measures the bounded document reads and parse attempts in one observation.
type CountWork struct {
	BodyBytes int64
	BodyReads int
	Parses    int
}

// CountSnapshot only exists on a successful observation. Profiles is nil when the number of
// active profiles exceeds the output cap. The group tally includes members without a profile.
type CountSnapshot struct {
	ObservedAt         time.Time
	Group              CohortCounts
	Profiles           map[string]CohortCounts
	ProfileUnavailable bool
	Work               CountWork
}

// CountAnswer carries the frozen scope even on a decided refusal. A refusal has no snapshot.
type CountAnswer struct {
	Rejection
	Target        Target
	IntentVersion int64
	Snapshot      *CountSnapshot
}

// Counts observes a published intent's frozen target. The model supplies the same canonical
// value renderer used to build configuration revisions. The caller supplies the published
// intent's effective observation bound.
func (s *Seam) Counts(ctx context.Context, db *gorm.DB, spec intent.Spec, intentVersion int64, bound int,
	canonicalValue func(declaredType, storedType, text string) ([]byte, error)) (*CountAnswer, error) {
	tenant, err := tenantOf(ctx, db)
	if err != nil {
		return nil, err
	}
	if bound < 1 || bound > intent.MaxCompatibleDevicesPerIntent {
		return nil, fmt.Errorf("observationBound must be between 1 and %d, got %d", intent.MaxCompatibleDevicesPerIntent, bound)
	}
	if intentVersion < 1 {
		return nil, fmt.Errorf("intent version must be positive, got %d", intentVersion)
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	var want []byte
	if !spec.Value.Unset {
		want, err = canonicalValue(spec.Value.ValueType, spec.Value.ValueType, *spec.Value.Value)
		if err != nil {
			return nil, err
		}
	}
	target := Target{GroupToken: spec.Target.GroupToken, Version: int32(spec.Target.GroupVersion)}
	return s.runCounts(ctx, db, func(tx *gorm.DB) (*CountAnswer, error) {
		at := s.clock().UTC()
		out := &CountAnswer{Target: target, IntentVersion: intentVersion}
		frozen, refusal, err := resolveTarget(tx, tenant, target)
		if err != nil || refusal.Rejected {
			out.Rejection = refusal
			return out, err
		}
		q, args := countSQL(tenant, spec.Point.ConfigKey, frozen, bound)
		var rows []countRow
		if err := tx.Raw(q, args...).Scan(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) > bound {
			out.Rejection = reject(CodeTargetTooLarge, "entity group %q version %d has more than %d members", target.GroupToken, target.Version, bound)
			return out, nil
		}
		for _, row := range rows {
			if row.Broken {
				out.Rejection = reject(CodeProfileVersionMissing, "device %d's profile names an active version that does not exist", row.DeviceID)
				return out, nil
			}
		}
		evidence, work, err := readCountEvidence(tx, tenant, spec.Point.ConfigKey, want, rows, countDocumentBytes, countBodyBudget)
		if err != nil {
			return nil, err
		}
		out.Snapshot, err = tallyCountRows(tx.Statement.Context, spec, rows, evidence, at, countProfileLimit)
		if err != nil {
			return nil, err
		}
		out.Snapshot.Work = work
		return out, nil
	})
}

func (s *Seam) runCounts(ctx context.Context, db *gorm.DB, read func(*gorm.DB) (*CountAnswer, error)) (*CountAnswer, error) {
	// Cover the slot wait as well as the transaction with the operation ceiling.
	bounded, cancel := context.WithTimeout(ctx, CountTimeout)
	defer cancel()
	var out *CountAnswer
	err := s.Run(bounded, db, OpCounts, func(tx *gorm.DB) (bool, error) {
		var err error
		out, err = read(tx)
		return out != nil && out.Rejected, err
	})
	if errors.Is(bounded.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		err = seamErr(CodeSeamTimeout, "the %s operation exceeded its %s budget", OpCounts, CountTimeout)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

type countRow struct {
	intent.Row
	Broken         bool
	ProfileToken   string
	HasReport      bool
	ReportedStatus string
	ReportedAt     sql.NullTime
	LastSyncAt     sql.NullTime
	EvidenceID     int64
	EvidenceDigest string
}

// Count metadata depends only on the last-report projection. Both joins are row-preserving and
// unique by their keys. Match every reference in its own right before sharing work by digest.
const countEvidenceJoins = `SELECT r.id AS device_id, r.token, r.declared_value_type, r.broken,
r.profile_token, r.present, r.value_type, r.value_digest,
(s.reported_status IS NOT NULL OR s.reported_revision IS NOT NULL OR s.reported_digest IS NOT NULL OR s.reported_at IS NOT NULL) AS has_report,
s.reported_status, s.reported_at, s.last_sync_at, rev.id AS evidence_id, rev.digest AS evidence_digest
FROM r
LEFT JOIN device_configuration_states s ON s.tenant_id = ? AND s.device_id = r.id
LEFT JOIN device_configuration_revisions rev ON rev.tenant_id = ? AND rev.device_id = r.id
AND rev.revision = s.reported_revision AND rev.digest = s.reported_digest`

func countSQL(tenant, key string, frozen *frozenTarget, bound int) (string, []any) {
	q, args := observationSQL(tenant, key, frozen, 0, bound+1, false, true)
	return q + countEvidenceJoins, append(args, tenant, tenant)
}

type countEvidenceRef struct {
	id      int64
	digest  string
	members int
}

type countEvidence struct {
	checked bool
	matches bool
}

const countBodySQL = `SELECT digest, document FROM device_configuration_revisions WHERE tenant_id = ? AND id IN ?`

func countSizeSQL(postgres bool) string {
	length := "octet_length(document)"
	if !postgres {
		// SQLite's test fixtures measure the same byte length on older SQLite versions.
		length = "length(CAST(document AS BLOB))"
	}
	return `SELECT id, ` + length + ` AS size FROM device_configuration_revisions WHERE tenant_id = ? AND id IN ?`
}

// readCountEvidence runs within the same read-only snapshot as the metadata lookup. The SQL
// size probe can obtain a TOASTed value's length without retrieving its body. Read only the
// chosen, bounded IDs, in batches so neither bind parameters nor resident bodies grow with
// the total work budget.
func readCountEvidence(tx *gorm.DB, tenant, key string, want []byte, rows []countRow, maxDoc, remaining int) (map[string]countEvidence, CountWork, error) {
	byDigest := make(map[string]*countEvidenceRef)
	for _, row := range rows {
		if row.EvidenceID == 0 {
			continue
		}
		ref := byDigest[row.EvidenceDigest]
		if ref == nil {
			ref = &countEvidenceRef{id: row.EvidenceID, digest: row.EvidenceDigest}
			byDigest[row.EvidenceDigest] = ref
		}
		ref.id = min(ref.id, row.EvidenceID)
		ref.members++
	}
	refs := make([]*countEvidenceRef, 0, len(byDigest))
	for _, ref := range byDigest {
		refs = append(refs, ref)
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].members != refs[j].members {
			return refs[i].members > refs[j].members
		}
		return refs[i].digest < refs[j].digest
	})

	var work CountWork
	evidence := make(map[string]countEvidence)
	sizeSQL := countSizeSQL(tx.Dialector.Name() == "postgres")
	for batch := range slices.Chunk(refs, countEvidenceBatch) {
		if remaining == 0 {
			break
		}
		ids := make([]int64, 0, len(batch))
		for _, ref := range batch {
			ids = append(ids, ref.id)
		}
		var sizes []struct {
			ID   int64
			Size int
		}
		if err := tx.Raw(sizeSQL, tenant, ids).Scan(&sizes).Error; err != nil {
			return nil, CountWork{}, err
		}
		byID := make(map[int64]int, len(sizes))
		for _, row := range sizes {
			byID[row.ID] = row.Size
		}
		picked := ids[:0]
		for _, ref := range batch {
			size, found := byID[ref.id]
			if !found || size > maxDoc || size > remaining {
				continue
			}
			remaining -= size
			picked = append(picked, ref.id)
		}
		if len(picked) == 0 {
			continue
		}
		var bodies []struct {
			Digest   string
			Document string
		}
		if err := tx.Raw(countBodySQL, tenant, picked).Scan(&bodies).Error; err != nil {
			return nil, CountWork{}, err
		}
		for _, body := range bodies {
			work.BodyBytes += int64(len(body.Document))
			work.BodyReads++
			if documentDigest(body.Document) == body.Digest {
				work.Parses++
				evidence[body.Digest] = checkCountDocument(body.Document, key, want)
			}
		}
	}
	return evidence, work, nil
}

func documentDigest(document string) string {
	sum := sha256.Sum256([]byte(document))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func checkCountDocument(doc, key string, want []byte) countEvidence {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &object); err != nil || object == nil {
		return countEvidence{}
	}
	raw, present := object[key]
	if want == nil {
		return countEvidence{checked: true, matches: !present}
	}
	return countEvidence{checked: true, matches: present && bytes.Equal(raw, want)}
}

type reportedBucket uint8

const (
	reportedNever reportedBucket = iota
	reportedConfirmed
	reportedRejected
	reportedPending
	reportedUnverified
)

func classifyCountRow(spec intent.Spec, row countRow, evidence map[string]countEvidence, at time.Time) (intent.Code, reportedBucket, bool, error) {
	desired, err := intent.Classify(spec, row.Row, at)
	cutoff := at.Add(-countQuietAfter)
	quiet := (row.ReportedAt.Valid || row.LastSyncAt.Valid) &&
		(!row.ReportedAt.Valid || row.ReportedAt.Time.Before(cutoff)) &&
		(!row.LastSyncAt.Valid || row.LastSyncAt.Time.Before(cutoff))
	if !row.HasReport {
		return desired, reportedNever, quiet, err
	}
	doc := evidence[row.EvidenceDigest]
	if row.EvidenceID == 0 || !doc.checked {
		return desired, reportedUnverified, quiet, err
	}
	switch row.ReportedStatus {
	case "RECEIVED":
		return desired, reportedPending, quiet, err
	case "APPLIED":
		if doc.matches {
			return desired, reportedConfirmed, quiet, err
		}
	case "REJECTED":
		if doc.matches {
			return desired, reportedRejected, quiet, err
		}
	default:
		return desired, reportedUnverified, quiet, err
	}
	return desired, reportedPending, quiet, err
}

func tallyCountRows(ctx context.Context, spec intent.Spec, rows []countRow, evidence map[string]countEvidence, at time.Time, profileLimit int) (*CountSnapshot, error) {
	out := &CountSnapshot{ObservedAt: at, Profiles: make(map[string]CohortCounts)}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		desired, reported, quiet, err := classifyCountRow(spec, row, evidence, at)
		if err != nil {
			return nil, err
		}
		out.Group.add(desired, reported, quiet)
		if row.ProfileToken == "" || out.ProfileUnavailable {
			continue
		}
		cohort, found := out.Profiles[row.ProfileToken]
		if !found && len(out.Profiles) == profileLimit {
			out.Profiles = nil
			out.ProfileUnavailable = true
			continue
		}
		cohort.add(desired, reported, quiet)
		out.Profiles[row.ProfileToken] = cohort
	}
	return out, nil
}

func (c *CohortCounts) add(desired intent.Code, reported reportedBucket, quiet bool) {
	c.MemberCount++
	if quiet {
		c.Quiet++
	}
	switch desired {
	case intent.CodeKeyUndeclared:
		c.DesiredRecord.KeyUndeclared++
	case intent.CodeDeclaredTypeMismatch:
		c.DesiredRecord.DeclaredTypeMismatch++
	case intent.CodeInSync:
		c.DesiredRecord.InSync++
	case intent.CodeDrifted:
		c.DesiredRecord.Drifted++
	}
	switch reported {
	case reportedNever:
		c.Reported.NeverReported++
	case reportedConfirmed:
		c.Reported.Confirmed++
	case reportedRejected:
		c.Reported.Rejected++
	case reportedPending:
		c.Reported.Pending++
	case reportedUnverified:
		c.Reported.Unverified++
	}
}
