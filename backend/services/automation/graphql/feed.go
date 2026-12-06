// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/devicechain-io/dc-automation/model"
	gql "github.com/graph-gophers/graphql-go"
)

type intentEventStart string

func (intentEventStart) ImplementsGraphQLType(name string) bool { return name == "IntentEventStart" }

func (s *intentEventStart) UnmarshalGraphQL(input any) error {
	value, ok := input.(string)
	if !ok || (value != "HISTORY" && value != "TAIL") {
		return fmt.Errorf("invalid intent event start")
	}
	*s = intentEventStart(value)
	return nil
}

func (r *SchemaResolver) IntentEvents(ctx context.Context, args struct {
	Token string
	After *string
	First int32
	Start *intentEventStart
}) (*intentEventPageResolver, error) {
	api, err := r.intentReader(ctx)
	if err != nil {
		return nil, err
	}
	if r.FeedCursors == nil {
		return nil, &RefusalError{Code: CodeDependencyUnavailable, Msg: "intent event cursors are not configured on this pod"}
	}
	if args.Start != nil && args.After != nil {
		return nil, fmt.Errorf("start and after cannot be combined")
	}
	var after string
	if args.After != nil {
		after = *args.After
		if after == "" {
			return nil, &RefusalError{Code: "INVALID_CURSOR", Msg: model.ErrInvalidFeedCursor.Error()}
		}
	}
	tail := args.Start != nil && *args.Start == "TAIL"
	cursors, err := r.FeedCursors()
	if err != nil {
		return nil, &RefusalError{Code: CodeDependencyUnavailable, Msg: "the intent event cursor keyring is unavailable on this pod"}
	}
	page, err := api.ReadIntentFeed(ctx, cursors, args.Token, after, tail, int(args.First))
	switch {
	case errors.Is(err, model.ErrInvalidFeedCursor):
		return nil, &RefusalError{Code: "INVALID_CURSOR", Msg: err.Error()}
	case errors.Is(err, model.ErrExpiredFeedCursor):
		return nil, &RefusalError{Code: "CURSOR_EXPIRED", Msg: err.Error()}
	case err != nil:
		return nil, err
	}
	return &intentEventPageResolver{page}, nil
}

type intentEventPageResolver struct{ page *model.FeedPage }

func (r *intentEventPageResolver) Edges() []*intentEventEdgeResolver {
	out := make([]*intentEventEdgeResolver, 0, len(r.page.Edges))
	for _, edge := range r.page.Edges {
		out = append(out, &intentEventEdgeResolver{edge})
	}
	return out
}

func (r *intentEventPageResolver) NextCursor() string { return r.page.NextCursor }
func (r *intentEventPageResolver) HasMore() bool      { return r.page.HasMore }
func (r *intentEventPageResolver) CoverageFrom() string {
	return rfc3339(r.page.CoverageFrom)
}
func (r *intentEventPageResolver) ExpiresAt() string { return rfc3339(r.page.ExpiresAt) }
func (r *intentEventPageResolver) Snapshot() *intentWatchSnapshotResolver {
	if r.page.Snapshot == nil {
		return nil
	}
	return &intentWatchSnapshotResolver{r.page.Snapshot}
}

type intentEventEdgeResolver struct{ edge model.FeedEdge }

func (r *intentEventEdgeResolver) Cursor() string { return r.edge.Cursor }
func (r *intentEventEdgeResolver) Event() *intentJournalEventResolver {
	return &intentJournalEventResolver{r.edge.Event}
}

type intentJournalEventResolver struct{ event model.JournalEvent }

func (r *intentJournalEventResolver) ID() gql.ID      { return gql.ID(r.event.ID) }
func (r *intentJournalEventResolver) Token() string   { return r.event.Token }
func (r *intentJournalEventResolver) Kind() string    { return r.event.Kind }
func (r *intentJournalEventResolver) At() string      { return rfc3339(r.event.At) }
func (r *intentJournalEventResolver) Epoch() string   { return strconv.FormatInt(r.event.Epoch, 10) }
func (r *intentJournalEventResolver) Version() *int32 { return r.event.Version }
func (r *intentJournalEventResolver) Code() *string   { return feedCode(r.event.Code) }
func (r *intentJournalEventResolver) StatusChange() *intentJournalStatusChangeResolver {
	if r.event.StatusChange == nil {
		return nil
	}
	return &intentJournalStatusChangeResolver{r.event.StatusChange}
}

type intentJournalStatusChangeResolver struct{ change *model.JournalStatusChange }

func (r *intentJournalStatusChangeResolver) State() *string { return feedCode(string(r.change.State)) }
func (r *intentJournalStatusChangeResolver) Code() *string  { return feedCode(r.change.Code) }
func (r *intentJournalStatusChangeResolver) Cleared() bool  { return r.change.Cleared }

type intentWatchSnapshotResolver struct{ snapshot *model.FeedSnapshot }

func (r *intentWatchSnapshotResolver) Lifecycle() string { return r.snapshot.Lifecycle }
func (r *intentWatchSnapshotResolver) Epoch() string {
	return strconv.FormatInt(r.snapshot.Epoch, 10)
}
func (r *intentWatchSnapshotResolver) Status() *intentWatchStatusResolver {
	if r.snapshot.Status == nil {
		return nil
	}
	return &intentWatchStatusResolver{r.snapshot.Status}
}

type intentWatchStatusResolver struct{ status *model.ServedStatus }

func (r *intentWatchStatusResolver) State() string { return string(r.status.State) }
func (r *intentWatchStatusResolver) Code() *string { return feedCode(r.status.Code) }
func (r *intentWatchStatusResolver) EvaluatedAt() string {
	return rfc3339(r.status.EvaluatedAt)
}

func feedCode(code string) *string {
	if code == "" {
		return nil
	}
	return &code
}
