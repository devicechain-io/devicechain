// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam_test

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"gorm.io/gorm"
)

// Only the full-scale hash-every-value negative control may outlive the product budget.
// Five minutes bounds each run while allowing it to read and hash the whole dense target.
func hashEveryValueSeam(full bool) *intentseam.Seam {
	if full {
		return intentseam.NewWithBudgets(intentseam.BusyWait, map[string]time.Duration{intentseam.OpDigest: 5 * time.Minute}, 0)
	}
	return intentseam.New()
}

func hashEveryValueIsSlower(normal, hashAll time.Duration) bool {
	return float64(hashAll) > 1.25*float64(normal)
}

// Exercise the actual operation deadline without waiting for it or needing PostgreSQL.
func TestHashEveryValueBudget(t *testing.T) {
	for _, c := range []struct {
		name string
		seam *intentseam.Seam
		want time.Duration
	}{
		{"product", intentseam.New(), 20 * time.Second},
		{"small control", hashEveryValueSeam(false), 20 * time.Second},
		{"full control", hashEveryValueSeam(true), 5 * time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			start := time.Now()
			err := c.seam.Run(context.Background(), db, intentseam.OpDigest, func(tx *gorm.DB) (bool, error) {
				deadline, ok := tx.Statement.Context.Deadline()
				if !ok || deadline.Before(start.Add(c.want)) || deadline.After(time.Now().Add(c.want)) {
					t.Errorf("digest deadline %v; want a %s budget", deadline, c.want)
				}
				return false, nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHashEveryValueRatio(t *testing.T) {
	for _, c := range []struct {
		hashAll time.Duration
		want    bool
	}{
		{100 * time.Millisecond, false},
		{124 * time.Millisecond, false},
		{125 * time.Millisecond, false},
		{126 * time.Millisecond, true},
		{30 * time.Second, true}, // a completed control beyond the product's deadline
	} {
		if got := hashEveryValueIsSlower(100*time.Millisecond, c.hashAll); got != c.want {
			t.Errorf("control %s against 100ms: slower = %v; want %v", c.hashAll, got, c.want)
		}
	}
}
