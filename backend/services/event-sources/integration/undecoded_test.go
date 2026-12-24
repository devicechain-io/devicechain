// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type undecodedTestBackend struct {
	Backend
	record func(bearer, sample string) error
}

func (b undecodedTestBackend) RecordUndecoded(_ context.Context, _, _, bearer string, _ int, sample string) error {
	return b.record(bearer, sample)
}

func TestUndecodedReplacementDoesNotInheritSample(t *testing.T) {
	for _, tc := range []struct {
		name      string
		during    bool
		rejectOld bool
	}{
		{name: "after_flush"},
		{name: "during_successful_flush", during: true},
		{name: "during_rejected_flush", during: true, rejectOld: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const oldBearer, newBearer = "original-bearer", "replacement-bearer"
				activeBearer := oldBearer
				resume := make(chan struct{})
				var replacementSamples []string
				u := NewUndecoded(undecodedTestBackend{record: func(bearer, sample string) error {
					if tc.during && bearer == oldBearer {
						<-resume
						if !tc.rejectOld {
							// Device Management had accepted the original write before the
							// deletion, but the recorder hadn't received its reply.
							return nil
						}
					}
					if bearer != activeBearer {
						return errors.New("integration authentication failed")
					}
					if bearer == newBearer {
						replacementSamples = append(replacementSamples, sample)
					}
					return nil
				}}, time.Minute, nil, nil)

				u.Note("acme", "uplinks", oldBearer, "01")
				synctest.Wait()
				if tc.during {
					u.Note("acme", "uplinks", oldBearer, "02")
				}
				// Delete and recreate the same slug, issuing a fresh bearer.
				activeBearer = newBearer
				u.Note("acme", "uplinks", newBearer, "")
				close(resume)
				synctest.Wait()

				u.Close(t.Context())
				if len(replacementSamples) != 1 || replacementSamples[0] != "" {
					t.Fatalf("replacement flush samples = %q, want one empty sample", replacementSamples)
				}
			})
		})
	}
}

func TestUndecodedConsumesOnlyTheFlushedSample(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newClock()
		resume := make(chan struct{})
		var samples []string
		u := NewUndecoded(undecodedTestBackend{record: func(_, sample string) error {
			samples = append(samples, sample)
			if len(samples) == 1 {
				<-resume
				return errors.New("temporary write failure")
			}
			if len(samples) == 2 {
				<-resume
			}
			return nil
		}}, time.Minute, c.now, nil)

		u.Note("acme", "uplinks", "bearer", "01")
		synctest.Wait()
		close(resume)
		synctest.Wait()
		c.advance(time.Minute)

		// Keep the failed sample for retry. A newer identical sample arriving during the
		// retry still belongs to the next batch.
		resume = make(chan struct{})
		go u.flushDue()
		synctest.Wait()
		u.Note("acme", "uplinks", "bearer", "01")
		close(resume)
		synctest.Wait()
		c.advance(time.Minute)
		u.flushDue()

		u.Note("acme", "uplinks", "bearer", "")
		u.Close(t.Context())
		want := []string{"01", "01", "01", ""}
		if !slices.Equal(samples, want) {
			t.Fatalf("flush samples = %q, want %q", samples, want)
		}
	})
}
