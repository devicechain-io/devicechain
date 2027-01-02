// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/auditstream"
)

const ContextAuditStreamKey = gqlcore.ContextKey("audit-stream")

type streamDisabled struct{}

func (streamDisabled) Error() string { return "audit stream preview is disabled" }
func (streamDisabled) Extensions() map[string]any {
	return map[string]any{"code": "AUDIT_STREAM_DISABLED"}
}

type streamStatus struct{ s auditstream.Status }
type streamInterval struct{ i auditstream.Interval }

func (r *streamStatus) Destination() *string           { return optional(r.s.URL) }
func (r *streamStatus) Addresses() []string            { return nonNil(r.s.Addresses) }
func (r *streamStatus) IncludeActors() bool            { return r.s.IncludeActors }
func (r *streamStatus) Revision() string               { return strconv.FormatInt(r.s.Revision, 10) }
func (r *streamStatus) Generation() string             { return strconv.FormatInt(r.s.Generation, 10) }
func (r *streamStatus) Incarnation() string            { return r.s.Incarnation }
func (r *streamStatus) State() string                  { return r.s.State }
func (r *streamStatus) PendingCount() string           { return strconv.FormatInt(r.s.Pending, 10) }
func (r *streamStatus) OldestPendingSeconds() *float64 { return r.s.OldestSeconds }
func (r *streamStatus) AcceptedAt() *string            { return rfc3339(r.s.AcceptedAt) }
func (r *streamStatus) LastFailure() *string           { return r.s.LastFailure }
func (r *streamStatus) RetryAt() *string               { return rfc3339(r.s.RetryAt) }
func (r *streamInterval) StartedAt() string            { return r.i.StartedAt }
func (r *streamInterval) StoppedAt() *string           { return r.i.StoppedAt }
func (r *streamStatus) TestedRevision() *string {
	if r.s.TestedRevision == nil {
		return nil
	}
	return optional(strconv.FormatInt(*r.s.TestedRevision, 10))
}

func (r *streamStatus) Coverage() []*streamInterval {
	out := make([]*streamInterval, len(r.s.Coverage))
	for i, interval := range r.s.Coverage {
		out[i] = &streamInterval{interval}
	}
	return out
}

var staleStream = rdb.NewStaleWriteError("audit stream")

// Only a prepared instance supplies the manager. Enter system scope for this
// instance-wide journal only after both token and live role checks succeed.
func runStream[T any](r *AdminResolver, ctx context.Context, version *string, apply func(auditstream.Manager, context.Context, int64) (T, error)) (T, error) {
	var zero T
	m, ok := ctx.Value(ContextAuditStreamKey).(auditstream.Manager)
	if !ok {
		return zero, streamDisabled{}
	}
	required := auth.SettingsRead
	if version != nil {
		required = auth.SettingsWrite
	}
	if _, err := controlOperator(ctx, required); err != nil {
		return zero, err
	}
	if live, err := r.sso(ctx).CallerIsSuperuser(ctx); err != nil || !live {
		return zero, auth.ErrForbidden
	}
	var n int64
	if version != nil {
		v, err := strconv.ParseInt(*version, 10, 64)
		if err != nil || v < 0 {
			return zero, staleStream
		}
		n = v
	}
	result, err := apply(m, core.WithSystemContext(ctx), n)
	if errors.Is(err, auditstream.ErrStale) {
		return zero, staleStream
	}
	if err != nil {
		return zero, errors.New("audit stream operation unconfirmed")
	}
	return result, nil
}

func (r *AdminResolver) AuditStream(ctx context.Context) (*streamStatus, error) {
	return runStream(r, ctx, nil, func(m auditstream.Manager, ctx context.Context, _ int64) (*streamStatus, error) {
		s, err := m.Status(ctx)
		return &streamStatus{s}, err
	})
}

func (r *AdminResolver) SetAuditStreamDestination(ctx context.Context, args struct {
	Revision, Destination string
	Addresses             []string
	IncludeActors         bool
}) (string, error) {
	return runStream(r, ctx, &args.Revision, func(m auditstream.Manager, ctx context.Context, n int64) (string, error) {
		return m.Bind(ctx, n, auditstream.Destination{URL: args.Destination, Addresses: args.Addresses, IncludeActors: args.IncludeActors})
	})
}

type streamRevision struct{ Revision string }
type streamConfirmation struct{ Generation, Confirmation string }

func (r *AdminResolver) RotateAuditStreamKey(ctx context.Context, args streamRevision) (string, error) {
	return runStream(r, ctx, &args.Revision, auditstream.Manager.Rotate)
}

func (r *AdminResolver) streamControl(ctx context.Context, expected string, apply func(auditstream.Manager, context.Context, int64) error) (bool, error) {
	return runStream(r, ctx, &expected, func(m auditstream.Manager, ctx context.Context, n int64) (bool, error) {
		err := apply(m, ctx, n)
		return err == nil, err
	})
}

func (r *AdminResolver) RevokePreviousAuditStreamKey(ctx context.Context, args streamRevision) (bool, error) {
	return r.streamControl(ctx, args.Revision, auditstream.Manager.RevokePrevious)
}

func (r *AdminResolver) TestAuditStream(ctx context.Context, args streamRevision) (bool, error) {
	return r.streamControl(ctx, args.Revision, auditstream.Manager.Test)
}

func (r *AdminResolver) StartAuditStream(ctx context.Context, args streamRevision) (bool, error) {
	return r.streamControl(ctx, args.Revision, auditstream.Manager.Start)
}

func (r *AdminResolver) ResumeAuditStream(ctx context.Context, args streamRevision) (bool, error) {
	return r.streamControl(ctx, args.Revision, auditstream.Manager.Resume)
}

func (r *AdminResolver) PauseAuditStream(ctx context.Context, args struct{ Generation string }) (bool, error) {
	return r.streamControl(ctx, args.Generation, auditstream.Manager.PauseAt)
}

func (r *AdminResolver) DiscardAuditStream(ctx context.Context, args streamConfirmation) (bool, error) {
	return r.streamControl(ctx, args.Generation, func(m auditstream.Manager, ctx context.Context, n int64) error {
		return m.Discard(ctx, n, args.Confirmation)
	})
}

func (r *AdminResolver) RestoreAuditStream(ctx context.Context, args streamConfirmation) (bool, error) {
	return r.streamControl(ctx, args.Generation, func(m auditstream.Manager, ctx context.Context, n int64) error {
		return m.ResetIncarnation(ctx, n, args.Confirmation)
	})
}
