// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// MaxBulkCommandTTL is the longest life a bulk change may give a command it sends.
const MaxBulkCommandTTL = 7 * 24 * time.Hour

// BulkCommandAction is what the bulk change wants of a line that may be decided already. The first
// decision stands whatever is asked.
type BulkCommandAction string

const (
	// BulkCommandSend creates the command.
	BulkCommandSend BulkCommandAction = "SEND"
	// BulkCommandWithdraw decides that the line will never be sent: its change was aborted.
	BulkCommandWithdraw BulkCommandAction = "WITHDRAW"
	// BulkCommandLookup only asks. No decision is an answer: its change is paused.
	BulkCommandLookup BulkCommandAction = "LOOKUP"
)

const (
	// RejectChangeAborted is the recorded decision of a withdrawn line.
	RejectChangeAborted RejectionCode = "CHANGE_ABORTED"
)

var (
	// ErrBulkCommandConflict means the line was already handed over with a different request.
	ErrBulkCommandConflict = errors.New("this line of the bulk change already names a different command")
	// ErrBulkCommandInvalid means the handoff itself is malformed: a defect in the caller, never a
	// verdict about the device.
	ErrBulkCommandInvalid = errors.New("invalid bulk command handoff")
	// errBulkCommandDecided aborts an enqueue whose line another request has decided meanwhile.
	errBulkCommandDecided = errors.New("this line of the bulk change is already decided")
	// errBulkCommandLate aborts an enqueue whose permission to send has run out. It decides nothing.
	errBulkCommandLate = errors.New("the bulk change's permission to send this line has run out")
)

// BulkCommandOperation names one bulk change of the source instance, in the life of the tenant it
// was approved in.
type BulkCommandOperation struct {
	SourceInstance string
	OperationID    int64
	TenantEpoch    time.Time
}

// BulkCommandRequest is one approved line: this command, to exactly this device, in the name of the
// person who approved it.
type BulkCommandRequest struct {
	BulkCommandOperation
	LineID            int64
	ChangeToken       string
	Approver          string
	DeviceToken       string
	DeviceIncarnation int64
	UnitGeneration    sql.NullInt64
	Command           string
	Payload           *string
	TTL               time.Duration
	// ValidUntil ends the permission a SEND carries, by the database clock. The change may be paused,
	// aborted or lose its approver right after it was given, so a delayed SEND must create nothing.
	ValidUntil time.Time
}

// BulkCommandDecision is the committed answer to one line: the command that was created, or why
// none was. An error from DecideBulkCommand means nothing is decided, and the caller asks again.
type BulkCommandDecision struct {
	CommandToken  string
	RefusalCode   string
	RefusalDetail string
}

// BulkCommandOutcome is what is known of one decided line. Version only grows as more is known.
type BulkCommandOutcome struct {
	LineID int64
	BulkCommandDecision
	Status  string
	Outcome string
	Detail  string
	Version int64
}

// bulkCommandReceipt makes a repeated handoff answer with its first decision. It is written in the
// transaction that inserts the command, so neither exists without the other.
type bulkCommandReceipt struct {
	TenantId            string `gorm:"primaryKey"`
	SourceInstance      string `gorm:"primaryKey"`
	OperationID         int64  `gorm:"primaryKey;autoIncrement:false"`
	LineID              int64  `gorm:"primaryKey;autoIncrement:false"`
	RequestDigest       string
	DeviceToken         string
	BulkCommandDecision `gorm:"embedded"`
	CreatedAt           time.Time
}

// bulkCommandHandoff is the part of a handoff that CreateCommand carries out inside its own checks.
type bulkCommandHandoff struct {
	api     *Api
	request BulkCommandRequest
}

// expectedUnit refuses a line whose device was removed and made again, or exchanged, since the
// person approved the change. The generation is compared under the unit's gate.
func (h *bulkCommandHandoff) expectedUnit(confirmed bool, incarnation uint64) (*frozenUnit, error) {
	if !confirmed {
		return nil, errors.New("cannot enqueue a bulk command: device validation is not configured")
	}
	if incarnation != uint64(h.request.DeviceIncarnation) {
		return nil, rejected(RejectDeviceReplaced, "the device was replaced after this change was approved")
	}
	return &frozenUnit{sql.NullInt64{Int64: h.request.DeviceIncarnation, Valid: true}, h.request.UnitGeneration}, nil
}

// accept records the command's receipt in the command's own transaction. A nil handoff is every
// other command.
func (h *bulkCommandHandoff) accept(tx *gorm.DB, token string) error {
	if h == nil {
		return nil
	}
	return h.record(tx, BulkCommandDecision{CommandToken: token})
}

func (h *bulkCommandHandoff) record(tx *gorm.DB, decision BulkCommandDecision) error {
	if err := h.api.bulkCommandLife(tx, h.request.BulkCommandOperation); err != nil {
		return err
	}
	tenant, _ := core.TenantFromContext(tx.Statement.Context)
	row := &bulkCommandReceipt{
		TenantId: tenant, SourceInstance: h.request.SourceInstance, OperationID: h.request.OperationID,
		LineID: h.request.LineID, RequestDigest: h.request.digest(), DeviceToken: h.request.DeviceToken,
		BulkCommandDecision: decision, CreatedAt: time.Now(),
	}
	made := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	if made.Error == nil && made.RowsAffected == 0 {
		return errBulkCommandDecided
	}
	if made.Error != nil || h.request.ValidUntil.IsZero() {
		return made.Error
	}
	// Read after the insert, which can wait for another handoff of the same line.
	now, err := rdb.WallNow(tx, time.Now)
	if err == nil && !now.Before(h.request.ValidUntil) {
		err = errBulkCommandLate
	}
	return err
}

// bulkCommandLife refuses a handoff approved in a tenant that has since been purged, and holds the
// purge fence so that the answer is still true at commit.
func (api *Api) bulkCommandLife(tx *gorm.DB, op BulkCommandOperation) error {
	tenant, _ := core.TenantFromContext(tx.Statement.Context)
	if err := controljournal.LockCaptureFence(tx); err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	inc, err := controljournal.EvidenceIncarnation(tx, tenant, now)
	if err != nil {
		return err
	}
	if !inc.Known || !inc.Epoch.Equal(op.TenantEpoch) {
		return rdb.ErrTenantPurged
	}
	return nil
}

func (op BulkCommandOperation) validate(ctx context.Context, api *Api) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	if api.RDB.Microservice == nil || op.SourceInstance != api.RDB.Microservice.InstanceId ||
		core.ValidateToken(op.SourceInstance) != nil || op.OperationID <= 0 {
		return ErrBulkCommandInvalid
	}
	return nil
}

func (r BulkCommandRequest) validate(ctx context.Context, api *Api) error {
	if err := r.BulkCommandOperation.validate(ctx, api); err != nil {
		return err
	}
	if r.LineID <= 0 || core.ValidateToken(r.ChangeToken) != nil || core.ValidateToken(r.DeviceToken) != nil ||
		r.DeviceIncarnation <= 0 || r.UnitGeneration.Int64 < 0 || r.Approver == "" || r.Command == "" ||
		r.TTL <= 0 || r.TTL > MaxBulkCommandTTL {
		return ErrBulkCommandInvalid
	}
	return nil
}

// digest covers what is sent and to which device, so a key can never answer for another command. The
// approver is left out: a change handed over to a second person still owns the lines of the first.
func (r BulkCommandRequest) digest() string {
	r.TenantEpoch = time.Time{} // compared with this store's own record of the tenant instead
	r.Approver = ""
	r.ValidUntil = time.Time{} // a later permission sends the same command
	body, _ := json.Marshal(r) // strings, numbers and a duration: it cannot fail
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (api *Api) bulkCommandReceiptOf(ctx context.Context, r BulkCommandRequest) (*BulkCommandDecision, error) {
	var found *BulkCommandDecision
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := api.bulkCommandLife(tx, r.BulkCommandOperation); err != nil {
			return err
		}
		var rows []bulkCommandReceipt
		if err := tx.Where("source_instance = ? AND operation_id = ? AND line_id = ?",
			r.SourceInstance, r.OperationID, r.LineID).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
			return err
		}
		if rows[0].RequestDigest != r.digest() {
			return ErrBulkCommandConflict
		}
		found = &rows[0].BulkCommandDecision
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return found, err
}

// DecideBulkCommand decides one line of a bulk change, once: nil means nothing is decided, which a
// lookup answers, and a send that came after its ValidUntil. The command goes through CreateCommand as the approver's own:
// the same validation, maintenance window, control claims, unit gate and undelivered-command limit
// answer as if that person had sent it to this device alone. A repeat returns the first decision and
// never sends a second command.
func (api *Api) DecideBulkCommand(ctx context.Context, r BulkCommandRequest, action BulkCommandAction) (*BulkCommandDecision, error) {
	if err := r.validate(ctx, api); err != nil {
		return nil, err
	}
	found, err := api.bulkCommandReceiptOf(ctx, r)
	if err != nil || found != nil || action == BulkCommandLookup {
		return found, err
	}
	if action != BulkCommandSend {
		r.ValidUntil = time.Time{}
	} else if r.ValidUntil.IsZero() {
		return nil, ErrBulkCommandInvalid
	}
	handoff := &bulkCommandHandoff{api: api, request: r}
	var refusal *EnqueueRejected
	switch action {
	case BulkCommandWithdraw:
		refusal = rejected(RejectChangeAborted, "the bulk change was aborted before this command was sent")
	case BulkCommandSend:
		var created *Command
		if created, err = api.sendBulkCommand(ctx, handoff); err == nil {
			return &BulkCommandDecision{CommandToken: created.Token}, nil
		}
		errors.As(err, &refusal)
	default:
		return nil, ErrBulkCommandInvalid
	}
	if refusal != nil {
		decision := &BulkCommandDecision{RefusalCode: string(refusal.Code), RefusalDetail: refusal.Reason}
		if err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error { return handoff.record(tx, *decision) }); err == nil {
			return decision, nil
		}
	}
	if errors.Is(err, errBulkCommandDecided) || errors.Is(err, errBulkCommandLate) {
		late := errors.Is(err, errBulkCommandLate)
		if found, readErr := api.bulkCommandReceiptOf(ctx, r); readErr != nil || found != nil || late {
			return found, readErr
		}
	}
	return nil, fmt.Errorf("the bulk command is not decided: %w", err)
}

func (api *Api) sendBulkCommand(ctx context.Context, handoff *bulkCommandHandoff) (*Command, error) {
	r := handoff.request
	tenant, _ := core.TenantFromContext(ctx)
	person := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: r.Approver, Tenant: tenant})
	metadata, err := json.Marshal(map[string]string{"bulkChange": r.ChangeToken})
	if err != nil {
		return nil, err
	}
	expires, note := time.Now().Add(r.TTL).UTC().Format(time.RFC3339), string(metadata)
	return api.CreateCommand(person, &CommandCreateRequest{
		Token: uuid.NewString(), DeviceToken: r.DeviceToken, Name: r.Command, Payload: r.Payload,
		ExpiresAt: &expires, Metadata: &note, handoff: handoff,
	})
}

// BulkCommandOutcomes reports what became of the named lines of one bulk change. A line with no
// receipt is left out: it was never handed over, or its tenant's data is gone.
func (api *Api) BulkCommandOutcomes(ctx context.Context, op BulkCommandOperation, lines []int64) ([]BulkCommandOutcome, error) {
	if err := op.validate(ctx, api); err != nil {
		return nil, err
	}
	if len(lines) > rdb.MaxLookupKeys {
		return nil, ErrBulkCommandInvalid
	}
	var out []BulkCommandOutcome
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := api.bulkCommandLife(tx, op); err != nil {
			return err
		}
		var receipts []bulkCommandReceipt
		if err := tx.Where("source_instance = ? AND operation_id = ? AND line_id IN ?", op.SourceInstance, op.OperationID, lines).
			Order("line_id").Find(&receipts).Error; err != nil || len(receipts) == 0 {
			return err
		}
		tokens := make([]string, 0, len(receipts))
		for _, r := range receipts {
			if r.CommandToken != "" {
				tokens = append(tokens, r.CommandToken)
			}
		}
		var commands []Command
		if len(tokens) != 0 {
			if err := rdb.FindByKeys(tx.Unscoped(), &commands, "token", tokens); err != nil {
				return err
			}
		}
		byToken := make(map[string]*Command, len(commands))
		for i := range commands {
			byToken[commands[i].Token] = &commands[i]
		}
		for _, r := range receipts {
			out = append(out, bulkCommandOutcome(r, byToken[r.CommandToken]))
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return out, err
}

// bulkCommandOutcome orders what can be known: still in flight, finished but unknown, finished and
// known. A late answer therefore replaces an unknown outcome and nothing replaces a known one.
func bulkCommandOutcome(r bulkCommandReceipt, c *Command) BulkCommandOutcome {
	out := BulkCommandOutcome{LineID: r.LineID, BulkCommandDecision: r.BulkCommandDecision, Version: 1}
	switch {
	case r.RefusalCode != "":
		out.Version = 3
	case c == nil:
		// The command's own row is gone, so nothing will ever say what it did.
		out.Outcome, out.Version = string(OutcomeUnknown), 2
	default:
		out.Status, out.Detail = c.Status, ledger.TruncateDetail(c.Error.String)
		if !CommandStatus(c.Status).Terminal() {
			return out
		}
		out.Outcome, out.Version = c.Outcome.String, 3
		if !CommandOutcome(out.Outcome).Valid() || out.Outcome == string(OutcomeUnknown) {
			out.Outcome, out.Version = string(OutcomeUnknown), 2
		}
	}
	return out
}
