// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// KeysetPage describes a first page (empty After) or a continuation in one feed.
// Filters is the caller's normalized filter set (everything that selects rows,
// nothing that pages them); a cursor is refused under any other set.
type KeysetPage struct {
	After        string
	Feed         string
	Filters      any
	PageSize     int32
	IncludeTotal bool
}

type keysetCursor[K any] struct {
	Version int    `json:"version"`
	Tenant  string `json:"tenant"`
	Feed    string `json:"feed"`
	Filters string `json:"filters"`
	Key     K      `json:"key"`
}

var errInvalidKeysetCursor = errors.New("invalid after cursor")

// FindKeysetPage reads one forward page in the model's DefaultOrder.
// key and seek must use the same unique tuple, with a strict comparison in seek.
// The boundary is a saved position, so it can be used after its row moves or is
// removed. Cursors carry no authority: the count and page both use DB(ctx) with
// the current filters and scope. Positions are relative to the returned page.
func FindKeysetPage[T, K any](ctx context.Context, manager *RdbManager, mdl Sortable,
	filters func(*gorm.DB) *gorm.DB, page KeysetPage, key func(T) K, seek func(*gorm.DB, K) *gorm.DB,
) ([]T, SearchResultsPagination, *string, error) {
	pag := SearchResultsPagination{TotalRecordsAbsent: !page.IncludeTotal}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, pag, nil, errors.New("keyset paging requires a tenant")
	}
	digest, err := filterDigest(page.Filters)
	if err != nil {
		return nil, pag, nil, err
	}
	cursor := keysetCursor[K]{Version: 1, Tenant: tenant, Feed: page.Feed, Filters: digest}
	if page.After != "" {
		decoded, err := decodeKeysetCursor(page.After, cursor)
		if err != nil {
			return nil, pag, nil, err
		}
		cursor = decoded
	}

	base := manager.DB(ctx)
	var db *gorm.DB
	if page.IncludeTotal {
		var total int64
		db, total = manager.countAndOrder(base, mdl, filters)
		pag.TotalRecords = clampTotal(total)
	} else {
		db = manager.orderedDataQuery(base, mdl, filters)
	}
	if page.After != "" {
		db = seek(db, cursor.Key)
	}
	size := int((Pagination{PageSize: page.PageSize}).EffectivePageSize())
	rows := make([]T, 0)
	if err := db.Limit(size + 1).Find(&rows).Error; err != nil {
		return nil, pag, nil, err
	}
	rows, window := TrimPage(rows, PageWindow{PageStart: 1, size: size})
	pag.PageStart, pag.PageEnd, pag.HasMore = window.PageStart, window.PageEnd, &window.HasMore
	// The end cursor names the last row of EVERY nonempty page, as on the events
	// read; HasMore, not the cursor, says whether to continue.
	if len(rows) == 0 {
		return rows, pag, nil, nil
	}
	cursor.Key = key(rows[len(rows)-1])
	raw, err := json.Marshal(cursor)
	if err != nil {
		return nil, pag, nil, err
	}
	next := base64.RawURLEncoding.EncodeToString(raw)
	return rows, pag, &next, nil
}

func decodeKeysetCursor[K any](after string, expected keysetCursor[K]) (keysetCursor[K], error) {
	var decoded keysetCursor[K]
	if len(after) > 2048 {
		return decoded, errInvalidKeysetCursor
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(after)
	if err != nil || json.Unmarshal(raw, &decoded) != nil {
		return decoded, errInvalidKeysetCursor
	}
	if decoded.Version != expected.Version || decoded.Tenant != expected.Tenant || decoded.Feed != expected.Feed ||
		decoded.Filters != expected.Filters {
		return decoded, errInvalidKeysetCursor
	}
	canonical, err := json.Marshal(decoded)
	if err != nil || !bytes.Equal(raw, canonical) || base64.RawURLEncoding.EncodeToString(raw) != after {
		return decoded, errInvalidKeysetCursor
	}
	return decoded, nil
}

// filterDigest is a stable fingerprint of the normalized filters, so the cursor
// stays small however many filters a read has.
func filterDigest(filters any) (string, error) {
	raw, err := json.Marshal(filters)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16]), nil
}
