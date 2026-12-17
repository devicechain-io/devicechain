// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var fleetSettlementUnknown = prometheus.NewCounter(prometheus.CounterOpts{
	Name: "device_management_bulk_change_settlement_unknown_total",
	Help: "Bulk change lines skipped because a stored vocabulary value is unknown.",
})

func init() {
	if ledger.Served {
		prometheus.MustRegister(fleetSettlementUnknown)
	}
}

// A variable so a test can split a few lines across several page transactions.
var fleetSettlementBatch = 1000

const fleetSettlementPageBytes = 8 << 20

// fleetSettlementFastDispatch is every dispatch state that can hold a POSTED line. A PAUSED
// operation's posted lines keep settling: scope is the line, never the header's dispatch.
const fleetSettlementFastDispatch = "('RUNNING','PAUSED','DISPATCHED','ABORTED')"

// Tenants visited per tick. A fast tick must reach every active tenant well inside the
// 30 s report window (5 s cadence: up to five ticks), or a tenant's reports fall out of
// it and wait for the five-minute sweep; 100 per tick covers 500 active tenants.
// fleetSettlementDeadlineBound caps the lines one deadline pass reads per tenant
// (≤ 10,000). A variable only so a test can exercise the bound without 10k rows.
var fleetSettlementDeadlineBound = 10000

const (
	fleetSettlementFastTenants     = 100
	fleetSettlementDeadlineTenants = 10
)

// Cursor state is process-local; correctness comes from the line CAS, never this cursor.
type fleetSettlementCursor struct {
	sync.Mutex
	after     string
	lineAfter map[string]fleetDeadlineScan // deadline scans, by tenant
}

// A deadline scan cycle reads ids up to the high-water mark fixed when it began,
// then wraps. Lines that arrive later wait for the next cycle, so a tail that
// keeps refilling cannot hold earlier due lines back pass after pass.
type fleetDeadlineScan struct {
	after, upTo uint
	seen        time.Time
}

// An entry unvisited this long is dropped: its tenant has had nothing due since.
const fleetDeadlineScanIdle = time.Hour

func fleetSettlementTable(db *gorm.DB, model string) string {
	return db.Statement.Quote(db.NamingStrategy.TableName(model))
}

func fleetSettlementNow(db *gorm.DB) any {
	if db.Dialector.Name() == "postgres" {
		return gorm.Expr("clock_timestamp()")
	}
	return time.Now().UTC()
}

// An uncorrelated scalar subquery evaluates the volatile wall clock once per
// statement, giving PostgreSQL an index range bound for receive time/deadline.
func fleetSettlementCutoff(db *gorm.DB, ago time.Duration) any {
	if db.Dialector.Name() == "postgres" {
		if ago == 0 {
			return gorm.Expr("(SELECT clock_timestamp())")
		}
		return gorm.Expr("(SELECT clock_timestamp() - (? * interval '1 second'))", ago.Seconds())
	}
	return time.Now().UTC().Add(-ago)
}

// fleetSettlementRead selects candidates, the first log decider, the uncaptured
// tail, the gap marker and the deciding revision's document in ONE snapshot.
// Explicit tenant predicates cover every join, including historical device ids.
func fleetSettlementRead(db *gorm.DB, tenant string, after uint, limit int, fast, due bool) ([]fleetSettlementRow, error) {
	return fleetSettlementReadUpTo(db, tenant, after, 0, limit, fast, due)
}

// upTo, when non-zero, bounds the candidate ids from above.
func fleetSettlementReadUpTo(db *gorm.DB, tenant string, after, upTo uint, limit int, fast, due bool) ([]fleetSettlementRow, error) {
	l, o := fleetSettlementTable(db, "FleetOperationLine"), fleetSettlementTable(db, "FleetOperation")
	r, s := fleetSettlementTable(db, "DeviceConfigurationReport"), fleetSettlementTable(db, "DeviceConfigurationState")
	v, d := fleetSettlementTable(db, "DeviceConfigurationRevision"), fleetSettlementTable(db, "Device")
	where := ""
	recent, recentJoin := "", ""
	args := []any{tenant, after}
	if due {
		where += " AND l.settlement IS NULL AND l.settle_by <= ?"
		args = append(args, fleetSettlementCutoff(db, 0))
	}
	if upTo != 0 {
		where += " AND l.id <= ?"
		args = append(args, upTo)
	}
	if fast {
		// Materialize the small indexed receive-time window before joining
		// targets. max(revision) admits candidates only; it NEVER decides them.
		recent = "recent AS (SELECT device_id, max(revision) revision FROM " + r + " WHERE tenant_id=? AND created_at>=? GROUP BY device_id), "
		recentJoin = " JOIN recent ON recent.device_id=l.target_id AND recent.revision>=l.posted_revision"
		where += " AND o.dispatch IN " + fleetSettlementFastDispatch + " AND o.evidence = 'OPEN'"
		cutoff := fleetSettlementCutoff(db, 30*time.Second)
		args = append([]any{tenant, cutoff}, args...)
	}
	args = append(args, limit)
	// IS NOT DISTINCT FROM matches sameCapturedPair, including reported_at.
	tail := "s.reported_revision >= c.posted_revision AND s.reported_status IN ('APPLIED','REJECTED') AND NOT (s.reported_revision IS NOT DISTINCT FROM s.captured_revision AND s.reported_status IS NOT DISTINCT FROM s.captured_status AND s.reported_at IS NOT DISTINCT FROM s.captured_reported_at)"
	decidingRevision := "CASE WHEN r.id IS NOT NULL THEN r.revision WHEN " + tail + " THEN s.reported_revision END"
	const fields = `l.id, l.tenant_id, l.operation_id, l.target_id, l.target_incarnation, l.wave_no,
 l.posting, l.settlement, l.code, l.image_version, l.posted_value, l.posted_revision, l.claim_verdict`
	const header = "o.driver_protocol, o.intent, o.target_kind, o.claims_required, o.contract_digest, o.snapshot_id"
	candidates := `
 SELECT ` + fields + `, ` + header + ` FROM ` + l + ` l JOIN ` + o + ` o ON o.id=l.operation_id AND o.tenant_id=l.tenant_id` + recentJoin + `
 WHERE l.tenant_id=? AND l.id>? AND (` + fleetConfigSettlementSQL + `)
 AND l.posting='POSTED' AND l.evidence_revision IS NULL AND l.redacted_at IS NULL` + where + `
 ORDER BY l.id LIMIT ?`
	if !fast && !due {
		// The sweep's page is cut from the tenant's awaiting lines alone, in id order, so it reads
		// ix_fleet_operation_lines_tenant_awaiting and stops at the page's last row. Joined to the
		// operations first, the planner walks each operation's lines and sorts all of them to keep
		// a page: every page of a sweep then read the tenant's whole awaiting set. The protocol
		// check is per line, as a scalar subquery over the line's own operation, so the page holds
		// only compatible lines. Join the operation afterwards for its intent.
		candidates = `
 SELECT ` + fields + `, ` + header + ` FROM (SELECT ` + fields + ` FROM ` + l + ` l
 WHERE l.tenant_id=? AND l.id>? AND (SELECT ` + fleetConfigSettlementSQL + ` FROM ` + o + ` p WHERE p.id=l.operation_id AND p.tenant_id=l.tenant_id)
 AND l.posting='POSTED' AND l.evidence_revision IS NULL AND l.redacted_at IS NULL
 ORDER BY l.id LIMIT ?) l JOIN ` + o + ` o ON o.id=l.operation_id AND o.tenant_id=l.tenant_id
 ORDER BY l.id`
	}
	contracts := fleetSettlementTable(db, "FleetOperationContract")
	query := `WITH ` + recent + `candidates AS (` + candidates + `)
 SELECT c.*, CASE WHEN fmt.operation_id IS NULL THEN 0 ELSE 1 END AS accounting_format, k.body AS sealed_body, ` + decidingRevision + ` AS deciding_revision,
 CASE WHEN r.id IS NOT NULL THEN r.status WHEN ` + tail + ` THEN s.reported_status END AS deciding_status,
 CASE WHEN r.id IS NOT NULL THEN r.errors ELSE s.reported_errors END AS deciding_errors,
 r.id AS report_id, r.source AS report_source, s.capture_gap_through,
 v.document AS deciding_document, d.disabled_at AS device_disabled_at
 FROM candidates c
 LEFT JOIN ` + fleetSettlementTable(db, "FleetOperationFormat") + ` fmt ON fmt.tenant_id=c.tenant_id AND fmt.operation_id=c.operation_id
 LEFT JOIN ` + contracts + ` k ON c.target_kind='` + fleetTargetKindSnapshot + `' AND k.tenant_id=c.tenant_id
 AND k.operation_id=c.operation_id AND k.version=2 AND k.digest=c.contract_digest AND k.approved_at IS NOT NULL AND k.activated_at IS NOT NULL
 LEFT JOIN ` + s + ` s ON s.tenant_id=c.tenant_id AND s.device_id=c.target_id
 LEFT JOIN ` + r + ` r ON r.tenant_id=c.tenant_id AND r.id=(SELECT first.id FROM ` + r + ` first
 WHERE first.tenant_id=c.tenant_id AND first.device_id=c.target_id AND first.revision>=c.posted_revision ORDER BY first.revision ASC, first.id ASC LIMIT 1)
 LEFT JOIN ` + v + ` v ON v.tenant_id=c.tenant_id AND v.device_id=c.target_id AND v.revision=(` + decidingRevision + `)
 LEFT JOIN ` + d + ` d ON d.tenant_id=c.tenant_id AND d.id=c.target_id
 ORDER BY c.id`
	// Stop scanning at the byte budget. Resume after the last retained ID,
	// even when the page is short. Always consume at least one candidate.
	cursor, err := db.Raw(query, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer cursor.Close()
	var rows []fleetSettlementRow
	remaining := fleetSettlementPageBytes
	for remaining > 0 && cursor.Next() {
		var row fleetSettlementRow
		if err := db.ScanRows(cursor, &row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
		remaining -= row.pageBytes()
	}
	return rows, cursor.Err()
}

// pageBytes is what one candidate costs against fleetSettlementPageBytes.
func (row *fleetSettlementRow) pageBytes() int {
	return len(row.PostedValue.String) + len(row.ClaimVerdict.String) + len(row.Intent) +
		len(row.SealedBody.String) + len(row.DecidingDocument.String) + len(row.DecidingErrors)
}

// fleetSettlementPageDone reports whether a page was the last: short of its row
// limit without being cut by the byte budget. Reading on would only find nothing.
func fleetSettlementPageDone(rows []fleetSettlementRow, limit int) bool {
	if len(rows) >= limit {
		return false
	}
	used := 0
	for i := range rows {
		used += rows[i].pageBytes()
	}
	return used < fleetSettlementPageBytes
}

type fleetSettlementRow struct {
	FleetOperationLine `gorm:"embedded"`
	AccountingFormat   int16
	DriverProtocol     int32
	TargetKind         string
	ClaimsRequired     sql.NullBool
	ContractDigest     string
	SnapshotId         sql.NullInt64
	SealedBody         sql.NullString
	seals              fleetSettlementSeals // per page; nil checks every line
	Intent             string
	DecidingRevision   sql.NullInt64
	DecidingStatus     sql.NullString
	DecidingErrors     []byte
	ReportId           sql.NullInt64
	ReportSource       sql.NullString
	CaptureGapThrough  sql.NullInt64
	DecidingDocument   sql.NullString
	DeviceDisabledAt   sql.NullTime
}

type fleetSettlementDocumentKey struct{ device, revision int64 }

func (row *fleetSettlementRow) verdict(documents map[fleetSettlementDocumentKey]map[string]ledger.Raw) (ledger.Verdict, error) {
	if row.Code == "TARGET_ERASED" || row.RedactedAt.Valid || !ledger.Posting(row.Posting).CanSettle() {
		return ledger.Verdict{}, nil
	}
	if row.Settlement.Valid && !ledger.Settlement(row.Settlement.String).Valid() {
		fleetSettlementUnknown.Inc()
		return ledger.Verdict{}, nil
	}
	// A keyed or unknown image is checked before the no-evidence return, so
	// a deadline can never make an unsupported image AMBIGUOUS. A scalar
	// image keeps its original order: it is decoded only to decide.
	var expected map[string]*ledger.Raw
	var err error
	scalar := row.ImageVersion == 1 && row.TargetKind == fleetTargetKindDeviceList
	if !scalar {
		if expected, err = row.expectedValues(); err != nil {
			fleetSettlementUnknown.Inc()
			return ledger.Verdict{}, fmt.Errorf("bulk change line %d: %w", row.ID, err)
		}
	}
	if !row.PostedRevision.Valid || !row.DecidingRevision.Valid {
		return ledger.Verdict{}, nil
	}
	if !configurationVerdict(row.DecidingStatus.String) {
		fleetSettlementUnknown.Inc()
		return ledger.Verdict{}, nil
	}
	if !row.DecidingDocument.Valid {
		return ledger.Verdict{}, fmt.Errorf("bulk change line %d: deciding revision document missing", row.ID)
	}
	if scalar {
		if expected, err = row.expectedValues(); err != nil {
			return ledger.Verdict{}, fmt.Errorf("bulk change line %d: %w", row.ID, err)
		}
	}
	key := fleetSettlementDocumentKey{row.TargetId.Int64, row.DecidingRevision.Int64}
	document, ok := documents[key]
	if !ok {
		if err := json.Unmarshal([]byte(row.DecidingDocument.String), &document); err != nil {
			return ledger.Verdict{}, err
		}
		documents[key] = document
	}
	if document == nil && !scalar {
		return ledger.Verdict{}, fmt.Errorf("bulk change line %d: invalid deciding document", row.ID)
	}
	report := &ledger.Report{Revision: row.DecidingRevision.Int64, Status: row.DecidingStatus.String, FromLog: row.ReportId.Valid, Source: row.ReportSource.String}
	if row.CaptureGapThrough.Valid {
		report.GapThrough = &row.CaptureGapThrough.Int64
	}
	var errs []string
	_ = json.Unmarshal(row.DecidingErrors, &errs)
	if len(errs) > 0 {
		report.Detail = errs[0]
	}
	var current *ledger.Settlement
	if row.Settlement.Valid {
		s := ledger.Settlement(row.Settlement.String)
		current = &s
	}
	if scalar {
		// The scalar reducer, exactly as before keyed images.
		for key, want := range expected {
			var value *ledger.Raw
			if raw, ok := document[key]; ok {
				value = &raw
			}
			return ledger.Decide(ledger.PostedImage{Revision: &row.PostedRevision.Int64, Value: want}, report, value, current), nil
		}
	}
	return ledger.DecideMany(&row.PostedRevision.Int64, expected, report, document, current), nil
}

// applyFleetSettlement is the device-report settlement writer. Its predicate includes
// the state read by the decision and excludes redaction and foreign protocols.
func applyFleetSettlement(db *gorm.DB, row *fleetSettlementRow, verdict ledger.Verdict, deadline bool) (int64, error) {
	if !ledger.Posting(row.Posting).CanSettle() || row.Code == "TARGET_ERASED" || row.RedactedAt.Valid {
		return 0, nil
	}
	if row.ImageVersion != 1 && row.ImageVersion != 2 || row.Settlement.Valid && !ledger.Settlement(row.Settlement.String).Valid() {
		return 0, nil
	}
	if !verdict.Decided && (!deadline || row.Settlement.Valid || row.DecidingRevision.Valid) {
		return 0, nil
	}
	changes := map[string]any{}
	if verdict.Decided {
		changes["evidence_basis"], changes["evidence_revision"] = verdict.Basis, verdict.Revision
		if row.Settlement.String == "RESOLVED_CONFIRMED" || row.Settlement.String == "RESOLVED_FAILED" {
			changes["evidence_flag"] = ""
			if verdict.Contradicts {
				changes["evidence_flag"] = "EVIDENCE_CONTRADICTS_VERDICT"
			}
		} else {
			changes["settlement"], changes["code"], changes["detail"], changes["settled_at"] = string(verdict.Settlement), verdict.Code, verdict.Detail, fleetSettlementNow(db)
		}
	} else {
		code, detail := "NO_EVIDENCE", ""
		if !row.PostedRevision.Valid {
			code = "NO_REVISION"
		}
		if row.DeviceDisabledAt.Valid {
			detail = "device disabled at deadline"
		}
		changes = map[string]any{"settlement": "AMBIGUOUS", "code": code, "detail": detail, "settled_at": fleetSettlementNow(db)}
	}
	write := func(tx *gorm.DB) (int64, error) {
		op := tx.Model(&FleetOperation{}).Select("id").Scopes(fleetConfigSettlementScope).
			Where("id = ? AND target_kind = ? AND intent = ? AND contract_digest = ? AND claims_required IS NOT DISTINCT FROM ? AND snapshot_id IS NOT DISTINCT FROM ?",
				row.OperationId, row.TargetKind, row.Intent, row.ContractDigest, row.ClaimsRequired, row.SnapshotId)
		q := tx.Model(&FleetOperationLine{}).Where("id = ? AND posting = 'POSTED' AND evidence_revision IS NULL AND redacted_at IS NULL AND code <> 'TARGET_ERASED' AND operation_id IN (?)", row.ID, op).
			Where("tenant_id = ? AND target_id IS NOT DISTINCT FROM ? AND target_incarnation IS NOT DISTINCT FROM ? AND wave_no IS NOT DISTINCT FROM ?", row.TenantId, row.TargetId, row.TargetIncarnation, row.WaveNo).
			Where("image_version = ? AND posted_value IS NOT DISTINCT FROM ? AND posted_revision IS NOT DISTINCT FROM ? AND claim_verdict IS NOT DISTINCT FROM ?",
				row.ImageVersion, row.PostedValue, row.PostedRevision, row.ClaimVerdict)
		if row.Settlement.Valid {
			q = q.Where("settlement = ?", row.Settlement.String)
		} else {
			q = q.Where("settlement IS NULL")
		}
		res := q.UpdateColumns(changes)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.RowsAffected, res.Error
		}
		if verdict.Contradicts {
			event := FleetOperationEvent{OperationId: row.OperationId, LineId: sql.NullInt64{Int64: int64(row.ID), Valid: true}, Kind: "CONTRADICTING_EVIDENCE", At: time.Now().UTC(), Revision: sql.NullInt64{Int64: verdict.Revision, Valid: true}, Status: row.DecidingStatus}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&event).Error; err != nil {
				return 0, err
			}
		}
		return res.RowsAffected, nil
	}
	if verdict.Contradicts {
		var n int64
		err := db.Transaction(func(tx *gorm.DB) error { var err error; n, err = write(tx); return err })
		return n, err
	}
	return write(db)
}

func fleetEvidenceCompleteSQL(db *gorm.DB) string {
	l := fleetSettlementTable(db, "FleetOperationLine")
	o := fleetSettlementTable(db, "FleetOperation")
	return "NOT EXISTS (SELECT 1 FROM " + l + " l WHERE l.tenant_id=" + o + ".tenant_id AND l.operation_id=" + o + ".id AND l.posting='POSTED' AND (l.settlement IS NULL OR (l.settlement='AMBIGUOUS' AND l.code<>'TARGET_ERASED')))"
}

func closeFleetEvidence(db *gorm.DB, operations map[int64]bool) error {
	for id := range operations {
		res := db.Model(&FleetOperation{}).Where("id = ? AND evidence='OPEN' AND dispatch IN ('DISPATCHED','ABORTED')", id).Scopes(fleetConfigSettlementScope).
			Where(fleetEvidenceCompleteSQL(db)).
			UpdateColumns(map[string]any{"evidence": "CLOSED", "closed_at": fleetSettlementNow(db)})
		if res.Error != nil {
			return res.Error
		}
	}
	return nil
}

// ReconcileFleetLines is callable independently of scheduling. fast uses the
// overlapping 30-second report window; false is the keyset full-sweep seam.
func (api *Api) ReconcileFleetLines(ctx context.Context, fast bool) (int64, error) {
	return api.settleFleetLines(ctx, fast, false)
}

// DeadlineFleetLines first gives committed evidence precedence. Only a line
// without a decider gets an AMBIGUOUS deadline verdict; it remains eligible.
func (api *Api) DeadlineFleetLines(ctx context.Context) (int64, error) {
	return api.settleFleetLines(ctx, false, true)
}

func (api *Api) settleFleetLines(ctx context.Context, fast, due bool) (int64, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return 0, fmt.Errorf("bulk change settlement requires a tenant")
	}
	db := api.RDB.DB(ctx)
	var total int64
	var after, upTo uint
	cursor := &api.fleetSettlementDeadlineCursor
	if due {
		cursor.Lock()
		scan := cursor.lineAfter[tenant]
		cursor.Unlock()
		after, upTo = scan.after, scan.upTo
		if upTo == 0 {
			var err error
			if upTo, err = fleetDeadlineHighWater(db); err != nil {
				return 0, err
			}
			after = 0
		}
	}
	undecided := 0
	var lastUndecided error
	touched := map[int64]bool{}
	limit := fleetSettlementBatch
	for scanned := 0; ; {
		if due {
			limit = min(limit, fleetSettlementDeadlineBound-scanned)
		} else if fast {
			limit = min(limit, 3000-scanned)
		}
		if limit <= 0 {
			break
		}
		rows, err := fleetSettlementReadUpTo(db, tenant, after, upTo, limit, fast, due)
		if err != nil {
			return total, err
		}
		if len(rows) == 0 {
			// The last pass may have hit its bound exactly at the end of its
			// cycle. Start the next cycle here, with a fresh high-water mark.
			if scanned == 0 && after != 0 {
				if upTo, err = fleetDeadlineHighWater(db); err != nil {
					return total, err
				}
				after = 0
				continue
			}
			after = 0
			break
		}
		after = rows[len(rows)-1].ID
		scanned += len(rows)
		last := fleetSettlementPageDone(rows, limit)
		if last {
			after = 0
		}
		documents := make(map[fleetSettlementDocumentKey]map[string]ledger.Raw)
		seals := make(fleetSettlementSeals)
		type decision struct {
			row     *fleetSettlementRow
			verdict ledger.Verdict
		}
		var writes []decision
		var ids []uint
		prelock := false
		for i := range rows {
			row := &rows[i]
			touched[row.OperationId] = true
			row.seals = seals
			verdict, err := row.verdict(documents)
			if err != nil {
				// Leave this line open, even at deadline, and keep processing.
				undecided++
				lastUndecided = err
				continue
			}
			if verdict.Decided || due && !row.DecidingRevision.Valid && !row.Settlement.Valid {
				writes = append(writes, decision{row, verdict})
				ids = append(ids, row.ID)
				prelock = prelock || row.AccountingFormat != fleetAccountingLegacy || verdict.Contradicts
			}
		}
		if len(writes) == 0 {
			if last {
				break
			}
			continue
		}
		// Erasure locks lines by ID before touching any counters. Do the
		// same, then visit counters in trigger order. Each deadline page
		// commits independently, so no later page locks another line here.
		slices.SortFunc(writes, func(a, b decision) int {
			return cmp.Or(cmp.Compare(a.row.OperationId, b.row.OperationId),
				cmp.Compare(a.row.WaveNo.Int32, b.row.WaveNo.Int32), cmp.Compare(a.row.ID, b.row.ID))
		})
		var count int64
		var chunk []fleetSettled
		err = db.Transaction(func(tx *gorm.DB) error {
			q := tx.Model(&FleetOperationLine{}).Where("id IN ?", ids).Scopes(fleetLineLockOrder)
			if prelock {
				var locked []FleetOperationLine
				if err := q.Select("id", "operation_id", "wave_no").Find(&locked).Error; err != nil {
					return err
				}
				// Mixed pages must also acquire legacy totals in operation order.
				// A contradiction may append an event even on the first CAS.
				headers := make(map[int64]*fleetSettlementRow)
				for _, write := range writes {
					headers[write.row.OperationId] = write.row
				}
				if err := fleetLockSettlementCounts(tx, headers, locked); err != nil {
					return err
				}
			} else {
				var locked []uint
				if err := q.Pluck("id", &locked).Error; err != nil {
					return err
				}
			}
			for _, write := range writes {
				row, verdict := write.row, write.verdict
				n, err := applyFleetSettlement(tx, row, verdict, due)
				if err != nil {
					return err
				}
				count += n
				if n > 0 && row.Settlement.String != string(ledger.SettlementResolvedConfirmed) &&
					row.Settlement.String != string(ledger.SettlementResolvedFailed) {
					settled := fleetSettled{settlement: string(ledger.SettlementAmbiguous)}
					if verdict.Decided {
						settled = fleetSettled{settlement: string(verdict.Settlement), basis: verdict.Basis}
					}
					chunk = append(chunk, settled)
				}
			}
			return nil
		})
		if err != nil {
			return total, err
		}
		total += count
		for _, s := range chunk {
			bulkMetrics.settle(s.settlement, s.basis, 1)
		}
		if last {
			break
		}
	}
	// Resume after the last candidate, even if none could be decided.
	// At the end, wrap so earlier lines can be retried on the next pass.
	if due {
		now := time.Now()
		cursor.Lock()
		for t, scan := range cursor.lineAfter {
			if now.Sub(scan.seen) > fleetDeadlineScanIdle {
				delete(cursor.lineAfter, t)
			}
		}
		if after == 0 {
			delete(cursor.lineAfter, tenant)
		} else {
			if cursor.lineAfter == nil {
				cursor.lineAfter = make(map[string]fleetDeadlineScan)
			}
			cursor.lineAfter[tenant] = fleetDeadlineScan{after: after, upTo: upTo, seen: now}
		}
		cursor.Unlock()
	}
	// Retry a prior pass's failed close after its last line left the awaiting
	// index. Filter ready headers before LIMIT so unresolved ones cannot starve it.
	var closable []FleetOperation
	if err := db.Select("id").Scopes(fleetConfigSettlementScope).
		Where("evidence='OPEN' AND dispatch IN ('DISPATCHED','ABORTED')").Where(fleetEvidenceCompleteSQL(db)).Order("id").Limit(100).Find(&closable).Error; err != nil {
		return total, err
	}
	for _, op := range closable {
		touched[int64(op.ID)] = true
	}
	// Autocommit: never close a header while retaining line locks.
	if err := closeFleetEvidence(db, touched); err != nil {
		return total, err
	}
	if undecided > 0 {
		return total, fmt.Errorf("%d bulk change lines could not be decided (last: %w)", undecided, lastUndecided)
	}
	return total, nil
}

// FleetReportCaptureComplete answers only for this operation's targets and its
// relevant history. A missing state or an uncaptured tail is incomplete.
func (api *Api) FleetReportCaptureComplete(ctx context.Context, op *FleetOperation) (bool, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return false, core.ErrNoTenant
	}
	if op.TenantId != tenant {
		return false, gorm.ErrRecordNotFound
	}
	// A Preview-off replica can still read a membership change posted by a peer.
	if fleetServerAppliedKind(op.Kind) {
		return false, nil
	}
	db := api.RDB.DB(ctx)
	l, s := fleetSettlementTable(db, "FleetOperationLine"), fleetSettlementTable(db, "DeviceConfigurationState")
	var count int64
	// Without a gap marker, capture covers the device's entire report history:
	// its first report may arrive after posting. After a gap, continuous capture
	// must have resumed by posting and exclude any relevant missed revisions.
	err := db.Raw(`SELECT count(*) FROM `+l+` l LEFT JOIN `+s+` s ON s.device_id=l.target_id AND s.tenant_id=l.tenant_id
 WHERE l.tenant_id=? AND l.operation_id=? AND (s.capture_complete_since IS NULL
 OR (s.capture_gap_through IS NOT NULL AND s.capture_complete_since > coalesce(l.posted_at,?))
 OR (l.posted_revision IS NOT NULL AND s.capture_gap_through >= l.posted_revision)
 OR NOT (s.reported_revision IS NOT DISTINCT FROM s.captured_revision AND s.reported_status IS NOT DISTINCT FROM s.captured_status AND s.reported_at IS NOT DISTINCT FROM s.captured_reported_at))`, tenant, op.ID, op.CreatedAt).Scan(&count).Error
	return count == 0, err
}

// Settlement passes discover ids under system context, then leave that context
// before reading evidence. A bounded number of tenants per tick, cursor plus wrap
// for fairness.
func (api *Api) settlementTenants(ctx context.Context, cursor *fleetSettlementCursor, fast, due bool) ([]string, error) {
	cursor.Lock()
	after := cursor.after
	cursor.Unlock()
	discover := func(wrap bool, limit int) ([]string, error) {
		var tenants []string
		db := api.RDB.DB(core.WithSystemContext(ctx))
		if due {
			if wrap {
				return fleetDueTenants(db, "", after, limit)
			}
			return fleetDueTenants(db, after, "", limit)
		}
		q := db.Model(&FleetOperation{}).Scopes(fleetConfigSettlementScope)
		if fast {
			q = q.Where("dispatch IN " + fleetSettlementFastDispatch + " AND evidence='OPEN'")
		}
		predicate := "tenant_id > ?"
		if wrap {
			predicate = "tenant_id <= ?"
		}
		err := q.Where(predicate, after).Distinct("tenant_id").Order("tenant_id").Limit(limit).Pluck("tenant_id", &tenants).Error
		return tenants, err
	}
	limit := fleetSettlementDeadlineTenants
	if fast {
		limit = fleetSettlementFastTenants
	}
	tenants, err := discover(false, limit)
	if err != nil {
		return nil, err
	}
	if after != "" && len(tenants) < limit {
		more, err := discover(true, limit-len(tenants))
		if err != nil {
			return nil, err
		}
		tenants = append(tenants, more...)
	}
	if len(tenants) > 0 {
		cursor.Lock()
		cursor.after = tenants[len(tenants)-1]
		cursor.Unlock()
	}
	return tenants, nil
}

// fleetDueTenants lists, in order, up to limit tenants after lo (and, when hi is set, at or before
// hi) that hold a line past its settle_by whose operation this release drives: the deadline pass's
// discovery.
//
// It walks idx_fleet_operation_lines_deadline, whose partial predicate is "posted and unsettled",
// one tenant at a time: each step is a single index probe for the next tenant id, so the walk costs
// one probe per tenant with an unsettled line, and each tenant found costs one probe of its own due
// range, which stops at the first due line of a drivable operation. The protocol check is a scalar
// subquery per line so it cannot be turned around into a scan of the tenant's operations.
//
// 🔴 What it replaced asked the same question from the other side: every operation the instance
// still retains, each with an EXISTS over its lines. That cost grew with the operations retained
// (180 days of them), whether or not any line was due, and ran every 30 s on every replica.
//
// Like the listing it replaced, it runs under system context and returns tenant ids only.
func fleetDueTenants(db *gorm.DB, lo, hi string, limit int) ([]string, error) {
	l, o := fleetSettlementTable(db, "FleetOperationLine"), fleetSettlementTable(db, "FleetOperation")
	next := func(from string) string {
		return `(SELECT n.tenant_id FROM ` + l + ` n WHERE n.posting='POSTED' AND n.settlement IS NULL AND n.tenant_id > ` + from + ` ORDER BY n.tenant_id LIMIT 1)`
	}
	args := []any{lo}
	step, bound := "", ""
	if hi != "" {
		// Nothing past hi is wanted, so the walk stops there.
		step, bound = " AND walk.tenant_id < ?", " AND walk.tenant_id <= ?"
		args = append(args, hi, hi)
	}
	args = append(args, fleetSettlementCutoff(db, 0), limit)
	query := `WITH RECURSIVE walk(tenant_id) AS (
 SELECT ` + next("?") + `
 UNION ALL
 SELECT ` + next("walk.tenant_id") + ` FROM walk WHERE walk.tenant_id IS NOT NULL` + step + `
)
SELECT walk.tenant_id FROM walk WHERE walk.tenant_id IS NOT NULL` + bound + `
 AND EXISTS (SELECT 1 FROM ` + l + ` d WHERE d.tenant_id=walk.tenant_id AND d.posting='POSTED' AND d.settlement IS NULL AND d.settle_by <= ?
 AND (SELECT ` + fleetConfigSettlementSQL + ` FROM ` + o + ` o WHERE o.id=d.operation_id AND o.tenant_id=d.tenant_id))
ORDER BY walk.tenant_id LIMIT ?`
	var tenants []string
	err := db.Raw(query, args...).Scan(&tenants).Error
	return tenants, err
}

func (api *Api) RunFleetSettlement(ctx context.Context, fast, due bool) error {
	cursor := &api.fleetSettlementFastCursor
	if due {
		cursor = &api.fleetSettlementDeadlineCursor
	}
	tenants, err := api.settlementTenants(ctx, cursor, fast, due)
	if err != nil {
		return err
	}
	failed := 0
	var last error
	for _, tenant := range tenants {
		if _, err := api.settleFleetLines(core.WithTenant(ctx, tenant), fast, due); err != nil {
			failed++
			last = err
		}
	}
	return core.PassResult(len(tenants), failed, last)
}

// SweepFleetSettlement runs at startup and every five minutes. It scans every
// tenant, including CLOSED operations and uncaptured state tails.
func (api *Api) SweepFleetSettlement(ctx context.Context) error {
	pass := func() error {
		var tenants []string
		// System context lists tenant IDs only; each tenant's sweep runs under core.WithTenant.
		err := api.RDB.DB(core.WithSystemContext(ctx)).Model(&FleetOperation{}).Scopes(fleetConfigSettlementScope).Distinct("tenant_id").Order("tenant_id").Pluck("tenant_id", &tenants).Error
		if err != nil {
			return err
		}
		// One tenant's failure must not starve the tenants after it.
		failed := 0
		var last error
		for _, tenant := range tenants {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := api.ReconcileFleetLines(core.WithTenant(ctx, tenant), false); err != nil {
				failed++
				last = err
			}
		}
		return core.PassResult(len(tenants), failed, last)
	}
	if api.RDB.Database.Dialector.Name() != "postgres" {
		return pass()
	}
	return api.RDB.SingletonPass(ctx, "device-management-bulk-change-settlement-sweep", pass)
}

// fleetSettled is one settlement written by a pass, counted once its transaction commits.
type fleetSettled struct{ settlement, basis string }

// The newest line id when a deadline cycle begins. Ids are global, so the
// primary key answers this without reading the tenant's lines.
func fleetDeadlineHighWater(db *gorm.DB) (uint, error) {
	var high sql.NullInt64
	if err := db.Raw("SELECT max(id) FROM " + fleetSettlementTable(db, "FleetOperationLine")).Scan(&high).Error; err != nil {
		return 0, err
	}
	if !high.Valid || high.Int64 <= 0 {
		return 0, nil // no lines yet: nothing to bound
	}
	return uint(high.Int64), nil
}
