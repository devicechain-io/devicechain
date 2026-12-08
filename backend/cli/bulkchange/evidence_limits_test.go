// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
)

// The download's own budget is what the operator documentation states. It must outlast the
// server's two-minute request budget, so a download the server still serves is never cut
// off by the client first.
func TestTheDownloadBudgetIsPinned(t *testing.T) {
	if DownloadBudget != 180*time.Second {
		t.Fatalf("DownloadBudget = %s, want 3m0s", DownloadBudget)
	}
}

// zeros reads n zero bytes without holding them.
type zeros struct{ n int64 }

func (z *zeros) Read(p []byte) (int, error) {
	if z.n <= 0 {
		return 0, io.EOF
	}
	k := min(int64(len(p)), z.n)
	clear(p[:k])
	z.n -= k
	return int(k), nil
}

func (z *zeros) Close() error { return nil }

// dcctl accepts a file of exactly the format's ceiling and refuses a response that declares
// one byte more before reading any of it.
func TestTheDownloadAcceptsTheFileCeilingAndNoMore(t *testing.T) {
	at := &http.Response{ContentLength: bulkevidence.MaxFileSize, Body: &zeros{bulkevidence.MaxFileSize}}
	if err := copyEvidenceResponse(io.Discard, at, bulkevidence.MaxFileSize); err != nil {
		t.Fatalf("a file at the ceiling was refused: %v", err)
	}
	over := &zeros{bulkevidence.MaxFileSize + 1}
	resp := &http.Response{ContentLength: bulkevidence.MaxFileSize + 1, Body: over}
	if err := copyEvidenceResponse(io.Discard, resp, bulkevidence.MaxFileSize); err == nil {
		t.Fatal("a response one byte over the ceiling was accepted")
	}
	if over.n != bulkevidence.MaxFileSize+1 {
		t.Fatal("an over-ceiling response was read before it was refused")
	}
}
