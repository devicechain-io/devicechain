// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
)

const watchQuery = `query DCCTLWatchIntent($token: String!, $after: String, $start: IntentEventStart) {
 intentEvents(token: $token, after: $after, start: $start) {
  edges { cursor event { id token kind at epoch version code statusChange { state code cleared } } }
  nextCursor hasMore coverageFrom expiresAt
  snapshot { lifecycle epoch status { state code evaluatedAt } }
 }
}`

const watchInterval = 2 * time.Second
const watchRequestTimeout = 10 * time.Second

type WatchEvent struct {
	ID           string             `json:"id"`
	Token        string             `json:"token"`
	Kind         string             `json:"kind"`
	At           string             `json:"at"`
	Epoch        string             `json:"epoch"`
	Version      *int32             `json:"version"`
	Code         *string            `json:"code"`
	StatusChange *WatchStatusChange `json:"statusChange"`
}

type WatchStatusChange struct {
	State   *string `json:"state"`
	Code    *string `json:"code"`
	Cleared bool    `json:"cleared"`
}

type WatchStatus struct {
	State       string  `json:"state"`
	Code        *string `json:"code"`
	EvaluatedAt string  `json:"evaluatedAt"`
}

type WatchSnapshot struct {
	Lifecycle string       `json:"lifecycle"`
	Epoch     string       `json:"epoch"`
	Status    *WatchStatus `json:"status"`
}

type WatchEdge struct {
	Cursor string     `json:"cursor"`
	Event  WatchEvent `json:"event"`
}

type WatchPage struct {
	Edges        []WatchEdge    `json:"edges"`
	NextCursor   string         `json:"nextCursor"`
	HasMore      bool           `json:"hasMore"`
	CoverageFrom string         `json:"coverageFrom"`
	ExpiresAt    string         `json:"expiresAt"`
	Snapshot     *WatchSnapshot `json:"snapshot"`
}

type watchResponse struct {
	Page *WatchPage `json:"intentEvents"`
}

type WatchRecord struct {
	Type         string         `json:"type"`
	Cursor       string         `json:"cursor,omitempty"`
	Snapshot     *WatchSnapshot `json:"snapshot,omitempty"`
	Event        *WatchEvent    `json:"event,omitempty"`
	CoverageFrom string         `json:"coverageFrom,omitempty"`
	ExpiresAt    string         `json:"expiresAt,omitempty"`
}

type watchOutputError struct{ error }

func (e watchOutputError) Unwrap() error { return e.error }

// Watch polls using the tenant session until cancelled or a terminal error occurs.
func (a *API) Watch(ctx context.Context, token, after, format string, stdout, stderr io.Writer) error {
	return a.watch(ctx, token, after, watchWriter(stdout, format), stderr, waitForWatch, func(delay time.Duration) time.Duration {
		return delay - time.Duration(rand.Int64N(int64(delay/4)+1))
	})
}

func watchVariables(token, after string) map[string]any {
	if after == "" {
		return map[string]any{"token": token, "start": "TAIL"}
	}
	return map[string]any{"token": token, "after": after}
}

func (a *API) probeWatch(ctx context.Context, token, after string) (Support, error) {
	request, cancel := context.WithTimeout(ctx, watchRequestTimeout)
	defer cancel()
	return a.Client.Probe(request, a.Endpoint, watchQuery, watchVariables(token, after))
}

func (a *API) discoverWatch(ctx context.Context, token, after string,
	wait func(context.Context, time.Duration) error, diag io.Writer) error {
	var lastErr error
	for attempt := range 3 {
		support, err := a.probeWatch(ctx, token, after)
		if err == nil && support == Supported {
			return nil
		}
		if err != nil && !watchRetryable(err) {
			return refusal(err)
		}
		lastErr = err
		if attempt < 2 {
			delay := max(time.Duration(1<<attempt)*watchInterval, watchRetryAfter(err, time.Now()))
			fmt.Fprintf(diag, "Checking intent event feed availability again in %s\n", delay)
			if err := wait(ctx, delay); err != nil {
				return err
			}
		}
	}
	if lastErr != nil {
		return fmt.Errorf("could not discover the intent event feed: %w", lastErr)
	}
	return errors.New("this instance does not yet serve the intent event feed; retry after upgrading automation")
}

func (a *API) watch(ctx context.Context, token, after string, write func(WatchRecord) error, diag io.Writer,
	wait func(context.Context, time.Duration) error, jitter func(time.Duration) time.Duration) error {
	if err := a.discoverWatch(ctx, token, after, wait, diag); err != nil {
		return err
	}
	idle, failure, ready := watchInterval, watchInterval, 0
	diagnosed := false
	for ctx.Err() == nil {
		page, err := a.pollWatch(ctx, token, &after, write)
		var delay time.Duration
		switch {
		case err != nil:
			var output watchOutputError
			if errors.As(err, &output) {
				return fmt.Errorf("writing intent watch output: %w", err)
			}
			rolling := mismatch(err, a.Endpoint)
			if !rolling && !watchRetryable(err) {
				return refusal(err)
			}
			if rolling && !diagnosed {
				_, probeErr := a.probeWatch(ctx, token, after)
				if probeErr != nil && !watchRetryable(probeErr) {
					return refusal(probeErr)
				}
				diagnosed = true
			}
			delay = max(jitter(failure), watchRetryAfter(err, time.Now()))
			failure = min(failure*2, 30*time.Second)
			idle, ready = watchInterval, 0
			fmt.Fprintf(diag, "Intent feed poll failed; retrying in %s: %v\n", delay, err)
		case page.HasMore:
			idle, failure, diagnosed = watchInterval, watchInterval, false
			ready++
			if ready < 5 {
				continue
			}
			ready, delay = 0, watchInterval
		default:
			ready, failure, diagnosed = 0, watchInterval, false
			if len(page.Edges) > 0 {
				idle = watchInterval
			}
			delay = jitter(idle)
			idle = min(idle*2, 15*time.Second)
		}
		if err := wait(ctx, delay); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (a *API) pollWatch(ctx context.Context, token string, after *string, write func(WatchRecord) error) (*WatchPage, error) {
	request, cancel := context.WithTimeout(ctx, watchRequestTimeout)
	var response watchResponse
	err := a.Client.Query(request, a.Endpoint, watchQuery, watchVariables(token, *after), &response)
	cancel()
	if err != nil {
		return nil, err
	}
	page := response.Page
	if page == nil || page.NextCursor == "" || (page.HasMore && len(page.Edges) == 0) {
		return nil, errors.New("automation returned an incomplete intent event page")
	}
	if *after == "" && page.Snapshot == nil {
		return nil, errors.New("automation returned no snapshot for the intent watch")
	}
	if page.Snapshot != nil {
		if err := write(WatchRecord{Type: "snapshot", Snapshot: page.Snapshot}); err != nil {
			return nil, watchOutputError{err}
		}
	}
	for _, edge := range page.Edges {
		if edge.Cursor == "" || edge.Event.ID == "" {
			return nil, errors.New("automation returned an incomplete intent event")
		}
		if err := write(WatchRecord{Type: "event", Cursor: edge.Cursor, Event: &edge.Event}); err != nil {
			return nil, watchOutputError{err}
		}
		*after = edge.Cursor
	}
	if err := write(WatchRecord{
		Type: "checkpoint", Cursor: page.NextCursor, CoverageFrom: page.CoverageFrom, ExpiresAt: page.ExpiresAt,
	}); err != nil {
		return nil, watchOutputError{err}
	}
	*after = page.NextCursor
	return page, nil
}

func watchRetryable(err error) bool {
	var status *userclient.StatusError
	if errors.As(err, &status) {
		switch status.StatusCode {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
	}
	var network net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout())
}

func watchRetryAfter(err error, now time.Time) time.Duration {
	var status *userclient.StatusError
	if !errors.As(err, &status) || status.RetryAfter == "" {
		return 0
	}
	if seconds, err := strconv.ParseUint(status.RetryAfter, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(status.RetryAfter); err == nil {
		return max(0, at.Sub(now))
	}
	return 0
}

func waitForWatch(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func watchWriter(w io.Writer, format string) func(WatchRecord) error {
	return func(record WatchRecord) error {
		var line string
		if format == "json" {
			data, err := json.Marshal(record)
			if err != nil {
				return err
			}
			line = string(data)
		} else {
			switch record.Type {
			case "snapshot":
				line = fmt.Sprintf("SNAPSHOT\t%s\t%s", record.Snapshot.Epoch, record.Snapshot.Lifecycle)
				if st := record.Snapshot.Status; st != nil {
					line += fmt.Sprintf("\t%s\t%s\t%s", st.State, watchCode(st.Code), st.EvaluatedAt)
				}
			case "event":
				e := record.Event
				line = fmt.Sprintf("%s\t%s\t%s\t%s\t%s", e.At, e.Epoch, e.ID, e.Kind, watchCode(e.Code))
				if change := e.StatusChange; change != nil {
					if change.Cleared {
						line += "\tCLEARED"
					} else {
						line += "\t" + watchCode(change.State) + "\t" + watchCode(change.Code)
					}
				}
			case "checkpoint":
				line = "CHECKPOINT\t" + record.Cursor
			}
		}
		n, err := io.WriteString(w, line+"\n")
		if err == nil && n != len(line)+1 {
			return io.ErrShortWrite
		}
		return err
	}
}

func watchCode(code *string) string {
	if code == nil {
		return ""
	}
	return *code
}
