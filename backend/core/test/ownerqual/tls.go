// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture && integration

package ownerqual

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// WireOwner uses the same API for the placement mirror and every RPC.
func WireOwner(t *testing.T, op *j.OwnerOperation, api j.OwnerAPI) *j.OwnerTransport {
	t.Helper()
	boot := op.Boot
	boot.ImageDigest = fmt.Sprintf("sha256:%064x", 1)
	boot.PodName, boot.PodUID = "owner", "owner-uid"
	owner := New(t, boot)
	op.Boot = owner.Boot
	return j.NewOwnerTransport(owner.OwnerProcess, api)
}

// TLSCase crosses the test process boundary before the first handshake.
type TLSCase struct {
	Operation                            j.OwnerOperation
	Registry                             []j.ShadowBoot
	Address, Delayed, Other, Unavailable string
}

// CheckTLS exercises the same signed exchange against either model.
func CheckTLS(t *testing.T, op j.OwnerOperation, tr *j.OwnerTransport, db *gorm.DB, registry ...j.ShadowBoot) {
	t.Helper()
	table := partition.NewTable(1)
	srv := tr.OwnerServerForTest(t, table)
	handler := srv.Handler
	version := func() string {
		var xmin string
		if err := db.Model(&j.DeliveryHold{}).Select("xmin::text").Where("tenant_id = ?", op.TenantId).Take(&xmin).Error; err != nil {
			t.Errorf("committed hold: %v", err)
		}
		return xmin
	}
	committed := make(chan string, 1)
	var lost atomic.Bool
	var denied atomic.Int32
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/delivery") && lost.CompareAndSwap(false, true) {
			// Interrupt only the answer, after the real handler committed.
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, r)
			if out.Code != http.StatusOK {
				t.Errorf("hold failed before answer loss: %d", out.Code)
			}
			committed <- version()
			panic(http.ErrAbortHandler)
		}
		// Verify server refusal independently: wire verification can reject the
		// same invalid input even if a handler incorrectly signed a success.
		observed := &responseStatus{ResponseWriter: w}
		handler.ServeHTTP(observed, r)
		if observed.code == http.StatusForbidden || observed.code == http.StatusConflict {
			denied.Add(1)
		}
	})
	address := listen(t, srv)
	late := tr.OwnerServerForTest(t, table)
	late.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, r)
		if out.Code != http.StatusOK {
			t.Errorf("delayed response: %d", out.Code)
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			w.Header().Set("Content-Type", out.Header().Get("Content-Type"))
			_, _ = w.Write(out.Body.Bytes())
		}
	})
	delayed := listen(t, late)
	// A different process key presents this boot's authentic endorsement.
	swapped := tr.OwnerServerForTest(t, table)
	cert, err := swapped.TLSConfig.GetCertificate(nil)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)
	leaf.ExtraExtensions = leaf.Extensions
	pub, key, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	leaf.PublicKey = pub
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, key)
	require.NoError(t, err)
	swapped.TLSConfig.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
	}
	swapped.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("TLS disclosed the request to the wrong key")
		handler.ServeHTTP(w, r)
	})
	other := listen(t, swapped)
	// A draining transport refuses new work through the ordinary 503 path.
	draining := tr.DrainingServerForTest(t)
	unavailable := listen(t, draining)
	op.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(2 * time.Minute)
	input, err := json.Marshal(TLSCase{op, registry, address, delayed, other, unavailable})
	require.NoError(t, err)
	// Require the child pass by name too. A renamed or skipped driver fails both witnesses.
	cmd := exec.CommandContext(t.Context(), "go", "test", "-tags=integration,claimsfixture", "-count=1", "-v",
		"./internal/claimreadiness/testdata/ownerwire", "-args", string(input))
	cmd.Dir = "../../user-management"
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, string(out), "--- PASS: TestOwnerTLS (", "%s", out)
	_, err = tr.Released(core.WithTenant(t.Context(), op.TenantId))
	require.NoError(t, err, "renewal missing on owner")
	require.EqualValues(t, 7, denied.Load(), "owner must refuse four hostile challenges and three invalid operations")
	require.Len(t, committed, 1, "no committed hold before retry")
	require.Equal(t, <-committed, version(), "retry rewrote the committed hold")
	for _, row := range []any{&j.ActivationStage{}, &j.DeliveryHold{}} {
		var n int64
		require.NoError(t, db.Model(row).Where("tenant_id = ?", op.TenantId).Count(&n).Error)
		require.EqualValues(t, 1, n, "%T", row)
	}
}

func listen(t *testing.T, srv *http.Server) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(j.LimitOwnerConnections(l), "", "") }()
	t.Cleanup(func() { _ = srv.Close(); require.ErrorIs(t, <-done, http.ErrServerClosed) })
	return l.Addr().String()
}

type responseStatus struct {
	http.ResponseWriter
	code int
}

func (w *responseStatus) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}
