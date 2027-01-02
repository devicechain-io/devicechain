// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/devicechain-io/dc-update-management/sbom"
	"github.com/stretchr/testify/require"
)

const inventory = " \n" + `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"name":"example","version":"1","purl":"pkg:generic/example@1"},{"name":"sample"}]}` + "\n"

func partsEnv(t *testing.T) *feedFixture {
	e := feedEnv(t)
	e.declare("a", "sample", []byte("image"))
	status(t, e.put(e.writer("a"), "sample", strings.NewReader("image")), 200)
	return e
}

func (e *feedFixture) attach(expected string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("PUT", "/updates/artifacts/sample/sbom?expectedRevision="+expected, strings.NewReader(inventory))
	r.Header.Set("Authorization", "Bearer "+e.token("a", auth.ArtifactRead, auth.ArtifactWrite))
	return e.sendFeed(r)
}

func (e *feedFixture) readParts(tenant, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Authorization", "Bearer "+e.token(tenant, auth.ArtifactRead))
	return e.sendFeed(r)
}

func TestPartsExactHistory(t *testing.T) {
	e := partsEnv(t)
	first := e.attach("")
	require.Equal(t, 201, first.Code, first.Body.String())
	id := strings.Trim(first.Header().Get("ETag"), `"`)
	_, err := e.api.RetireArtifact(ctxFor("a"), "sample")
	require.NoError(t, err)
	second := e.attach(id)
	require.Equal(t, 201, second.Code, second.Body.String())
	require.NotEqual(t, first.Header().Get("Location"), second.Header().Get("Location"))
	got := e.readParts("a", first.Header().Get("Location"))
	require.Equal(t, 200, got.Code)
	require.Equal(t, inventory, got.Body.String())
	db := e.api.RDB.DB(ctxFor("a"))
	var rev model.SBOMRevision
	require.NoError(t, db.Where("revision = ?", id).First(&rev).Error)
	require.Equal(t, digestOf([]byte(inventory)), rev.Digest)
	require.Contains(t, rev.BlobRef, "/a/sbom/")
	require.Equal(t, 2, rev.ComponentCount)
	require.Equal(t, 1, rev.IdentifiedCount)
	var rows []model.SBOMComponent
	require.NoError(t, db.Where("revision = ?", id).Order("ordinal").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, "pkg:generic/example@1", *rows[0].PackageURL)
	require.NotEmpty(t, rows[1].UnmatchedReason)
	n, err := e.store.DeleteTenant(ctxFor("a"), "a")
	require.NoError(t, err)
	require.EqualValues(t, 3, n)
}

func TestPartsOtherTenantRevision(t *testing.T) {
	e := partsEnv(t)
	w := e.attach("")
	require.Equal(t, 201, w.Code, w.Body.String())
	require.Equal(t, 404, e.readParts("b", w.Header().Get("Location")).Code)
}

func TestPartsSwitchOff(t *testing.T) {
	e := partsEnv(t)
	w := e.attach("")
	require.Equal(t, 201, w.Code, w.Body.String())
	e.api.SBOMPreview.Enabled = false
	require.Equal(t, 403, e.readParts("a", w.Header().Get("Location")).Code)
	require.Equal(t, 403, e.attach("").Code)
}

func TestPartsAdmissionBeforeRead(t *testing.T) {
	e := partsEnv(t)
	r := httptest.NewRequest("PUT", "/updates/artifacts/sample/sbom?expectedRevision=", panicBody{t})
	r.Header.Set("Authorization", "Bearer "+e.token("a", auth.ArtifactRead))
	require.Equal(t, 403, e.sendFeed(r).Code)
	r.Header.Set("Authorization", "Bearer "+e.token("a", auth.ArtifactRead, auth.ArtifactWrite))
	r.ContentLength = sbom.MaxPartsBytes + 1
	require.Equal(t, 413, e.sendFeed(r).Code)
}
