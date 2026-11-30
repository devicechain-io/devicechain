// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"testing"
	"time"

	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/model"
)

// A released checkpoint can hold a latch the alarm fold never applied (a v1.9 raise stamped at the
// instant of the fall before it). The engine recovers it on restore by emitting the raise again,
// past the fall; that detection exists only in the engine's output buffer, so it must reach the
// publisher by the processor's ordinary path, on the single engine and on concurrent shards, or
// the recovery changes the engine and never the alarm. The healthy checkpoint (its raise already
// past the fall) is the control: nothing is owed, nothing is published.
func TestRestoredLatchRecoveryIsPublished(t *testing.T) {
	ctx := context.Background()
	fall := testBase.Add(2 * time.Second)
	for _, k := range []int{1, 4} {
		for _, c := range []struct {
			name  string
			raise time.Time
			want  int
		}{
			{"released-latch-at-the-fall", fall, 1},
			{"healthy-latch-past-the-fall", fall.Add(time.Microsecond), 0},
		} {
			t.Run(fmt.Sprintf("k=%d/%s", k, c.name), func(t *testing.T) {
				clock := detectcore.NewManualClock(testBase)
				w := &captureWriter{}
				rp := absenceProcessorK(t, k, clock, w)
				payload := fmt.Sprintf(`{"watermark":%q,"lastSeq":3,"raised":[{"rule":"acme/dead","series":"d1","at":%q}],"fell":[{"rule":"acme/dead","series":"d1","at":%q,"recordedFrontier":%q}]}`,
					fall.Format(time.RFC3339Nano), c.raise.Format(time.RFC3339Nano), fall.Format(time.RFC3339Nano), fall.Format(time.RFC3339Nano))
				if err := rp.Store.Save(ctx, &model.DetectSnapshot{PartitionId: "singleton", StreamSeq: 3, Watermark: fall, Payload: []byte(payload)}); err != nil {
					t.Fatal(err)
				}
				if err := rp.restore(ctx); err != nil {
					t.Fatalf("restore: %v", err)
				}
				rp.handle(measuredMsg(t, 4, "acme", "d2", "p@1", "temperature", "20", &fakeAck{}))
				rp.checkpoint(ctx)
				if w.writes != c.want {
					t.Fatalf("published %d detections, want %d", w.writes, c.want)
				}
			})
		}
	}
}
