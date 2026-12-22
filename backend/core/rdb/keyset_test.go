// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type keysetRow struct {
	TenantScoped
	ID   uint `gorm:"primaryKey"`
	Rank int
	Kind string
}

func (keysetRow) DefaultOrder() string { return "keyset_rows.rank DESC, keyset_rows.id DESC" }

type keysetKey struct {
	Rank int  `json:"rank"`
	ID   uint `json:"id"`
}

func keysetFixture(t *testing.T) (*RdbManager, context.Context) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterTenantScoping(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&keysetRow{}); err != nil {
		t.Fatal(err)
	}
	mgr := &RdbManager{Database: db}
	ctx := core.WithTenant(context.Background(), "a")
	// Ranks tie in pairs; the ID breaks every tie.
	for i := 1; i <= 5; i++ {
		if err := mgr.DB(ctx).Create(&keysetRow{Rank: i / 2, Kind: "x"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	return mgr, ctx
}

func keysetRead(ctx context.Context, mgr *RdbManager, feed string, filters any, after string) ([]keysetRow, SearchResultsPagination, *string, error) {
	return FindKeysetPage(ctx, mgr, &keysetRow{}, func(db *gorm.DB) *gorm.DB { return db },
		KeysetPage{After: after, Feed: feed, Filters: filters, PageSize: 2},
		func(r keysetRow) keysetKey { return keysetKey{r.Rank, r.ID} },
		func(db *gorm.DB, k keysetKey) *gorm.DB {
			return db.Where("(keyset_rows.rank, keyset_rows.id) < (?, ?)", k.Rank, k.ID)
		})
}

// Every page of a walk, tied ranks included, is disjoint from the others; every
// nonempty page names its last row; only the lookahead decides hasMore.
func TestKeysetWalkNamesEveryNonemptyPage(t *testing.T) {
	mgr, ctx := keysetFixture(t)
	seen := map[uint]bool{}
	after := ""
	for i := 0; ; i++ {
		rows, pag, end, err := keysetRead(ctx, mgr, "f", "x", after)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > 0 && end == nil {
			t.Fatalf("page %d has rows and no end cursor", i)
		}
		for _, r := range rows {
			if seen[r.ID] {
				t.Fatalf("row %d repeated", r.ID)
			}
			seen[r.ID] = true
		}
		if pag.HasMore == nil || !*pag.HasMore {
			if i != 2 || len(seen) != 5 {
				t.Fatalf("walk ended on page %d with %d rows", i, len(seen))
			}
			return
		}
		after = *end
	}
}

func TestKeysetCursorIsBoundToTenantFeedAndFilters(t *testing.T) {
	mgr, ctx := keysetFixture(t)
	_, _, end, err := keysetRead(ctx, mgr, "f", "x", "")
	if err != nil || end == nil {
		t.Fatalf("first page: %v", err)
	}
	for name, c := range map[string]struct {
		ctx     context.Context
		feed    string
		filters any
	}{
		"tenant":  {core.WithTenant(ctx, "b"), "f", "x"},
		"feed":    {ctx, "g", "x"},
		"filters": {ctx, "f", "y"},
	} {
		if _, _, _, err := keysetRead(c.ctx, mgr, c.feed, c.filters, *end); err == nil {
			t.Fatalf("a cursor under another %s was accepted", name)
		}
	}
	if _, _, _, err := keysetRead(ctx, mgr, "f", "x", *end); err != nil {
		t.Fatalf("the same binding was refused: %v", err)
	}
}
