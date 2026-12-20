// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// A configuration revision's digest covers the exact bytes of its document, and those
// bytes are what a device receives. SQLite stores whatever it is given; Postgres re-renders
// a json/jsonb value on read (whitespace after separators, its own key order), so only a
// real server can show that the document comes back byte-for-byte.
//
// Run the same way as the other integration tests in this package:
//
//	docker run -d --name dc-it -e POSTGRES_PASSWORD=postgres -P postgres:16
//	DC_IT_PGPORT=$(docker port dc-it 5432/tcp | head -n1 | sed 's/.*://') \
//	  go test -tags integration -count=1 ./model/... -run 'OnPostgres' -v
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
)

func TestPostgresConfigurationMintControlAdmission(t *testing.T) {
	for _, path := range []string{"sync", "repair"} {
		t.Run(path, func(t *testing.T) {
			api := NewApi(newPostgresRdbManager(t))
			tenant := fmt.Sprintf("cfgclaims%d", time.Now().UnixNano())
			ctx := attributeTestTenant(tenant)
			exerciseConfigurationMintControl(t, api, ctx, path, tenant, func() {
				activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
				installHoldFake(api)
			})
		})
	}
}

// The database refuses an unmarked revision in an enforced tenant, so a restore or a copy
// that changes no attribute must pass admission to mint at all.
func TestPostgresRestoreAndCopyAdmission(t *testing.T) {
	for _, tc := range restoreCopyCases {
		t.Run(tc.name, func(t *testing.T) {
			tenant := fmt.Sprintf("cfgrestore%d", time.Now().UnixNano())
			exerciseRestoreCopy(t, NewApi(newPostgresRdbManager(t)), attributeTestTenant(tenant), tenant, tc)
		})
	}
}

// The database sees only that a writer passed admission, not for which keys, so the check
// that a write sends no other held key is the writer's own.
func TestClaimsV20DMWriteDoesNotSendAnotherHeldKey(t *testing.T) {
	for _, path := range heldKeyPaths {
		t.Run(path, func(t *testing.T) {
			tenant := fmt.Sprintf("heldkey%d", time.Now().UnixNano())
			exerciseHeldKeyMint(t, NewApi(newPostgresRdbManager(t)), attributeTestTenant(tenant), tenant, path)
		})
	}
}

// A document read back from Postgres still hashes to its digest, and is still the exact
// canonical text: sorted keys, no whitespace, nested JSON canonicalized.
func TestConfigurationDocumentReadsBackByteForByteOnPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	ctx := attributeTestTenant(fmt.Sprintf("cfg%d", time.Now().UnixNano()))
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{
		{Key: "zeta", ValueType: "STRING"},
		{Key: "alpha", ValueType: "JSON"},
		{Key: "rate", ValueType: "DOUBLE"},
	})
	setConfigAttr(t, api, ctx, AttributeScopeShared, "zeta", AttributeValueString, "last")
	setConfigAttr(t, api, ctx, AttributeScopeShared, "alpha", AttributeValueJson, `{ "b": [1.0, 2], "a": {"y": "z"} }`)
	setConfigAttr(t, api, ctx, AttributeScopeShared, "rate", AttributeValueDouble, "2.50")

	const want = `{"alpha":{"a":{"y":"z"},"b":[1,2]},"rate":2.5,"zeta":"last"}`
	check := func(where string, rev *DeviceConfigurationRevision) {
		t.Helper()
		if rev == nil {
			t.Fatalf("%s: no revision", where)
		}
		if rev.Document != want {
			t.Fatalf("%s: document read back as %q, want %q", where, rev.Document, want)
		}
		sum := sha256.Sum256([]byte(rev.Document))
		if got := "sha256:" + hex.EncodeToString(sum[:]); got != rev.Digest {
			t.Fatalf("%s: sha256(document) = %s, stored digest %s", where, got, rev.Digest)
		}
	}
	check("deviceConfiguration", readConfig(t, api, ctx).Desired)
	page, err := api.DeviceConfigurationRevisions(ctx, "dev", rdb.Pagination{PageNumber: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Results) != 3 {
		t.Fatalf("want 3 revisions, got %d", len(page.Results))
	}
	check("deviceConfigurationRevisions", &page.Results[0])
	if readConfig(t, api, ctx).Stale {
		t.Fatal("a document read back from Postgres reads stale against its own recomputation")
	}
}
