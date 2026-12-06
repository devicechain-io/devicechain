// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
)

const evidenceType = "BulkChangeEvidenceExport"
const evidenceQuery = `query($token: String!) {
  bulkChangeEvidenceExport(token: $token) { ready formatVersions downloadRoute code }
}`

type evidenceHTTPClient interface {
	HTTPClient(allowedHost string) *http.Client
}

// ExportEvidence stages the response privately and publishes it only after
// checking the complete framing and the requested tenant and token.
func (a API) ExportEvidence(ctx context.Context, tenant, token, out string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var data struct {
		Metadata *struct {
			Ready          bool
			FormatVersions []int64
			DownloadRoute  string
			Code           string
		} `json:"bulkChangeEvidenceExport"`
	}
	if err := a.queryServed(ctx, evidenceType, "bulk-change evidence export", evidenceQuery, map[string]any{"token": token}, &data); err != nil {
		return err
	}
	if data.Metadata == nil {
		return errors.New("EVIDENCE_NOT_FOUND")
	}
	if !data.Metadata.Ready {
		return fmt.Errorf("evidence export refused (%s)", data.Metadata.Code)
	}
	if !slices.Contains(data.Metadata.FormatVersions, int64(bulkevidence.Version)) {
		return errors.New("this instance does not serve evidence format v1")
	}
	query := url.Values{"token": {token}}
	// The server advertises the canonical public route. Construct the request
	// from our configured endpoint, never from a server-supplied authority.
	if data.Metadata.DownloadRoute != "/api/device-management/bulk-change-evidence?"+query.Encode() {
		return errors.New("invalid evidence download route")
	}
	response, err := a.getEvidence(ctx, "/bulk-change-evidence", query, "application/octet-stream")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return publishEvidence(out, func(f *os.File) error {
		if err := copyEvidenceResponse(f, response, bulkevidence.MaxFileSize); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return bulkevidence.CheckFraming(f, tenant, token)
	})
}

// ExportEvidenceTrust writes the instance's public trust bundle for offline use.
func (a API) ExportEvidenceTrust(ctx context.Context, out string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := a.getEvidence(ctx, "/bulk-change-evidence/trust", nil, "application/json")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return publishEvidence(out, func(f *os.File) error {
		if err := copyEvidenceResponse(f, response, bulkevidence.MaxRecordSize+1); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		_, err := bulkevidence.ParseTrust(f)
		return err
	})
}

func (a API) getEvidence(ctx context.Context, path string, query url.Values, media string) (*http.Response, error) {
	client, ok := a.Client.(evidenceHTTPClient)
	if !ok {
		return nil, errors.New("evidence requires an authenticated tenant session")
	}
	endpoint, err := url.Parse(a.Endpoint)
	if err != nil || endpoint.Host == "" || endpoint.User != nil || !strings.HasSuffix(endpoint.Path, "/graphql") ||
		(endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return nil, errors.New("invalid device-management endpoint")
	}
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/graphql") + path
	endpoint.RawPath, endpoint.RawQuery, endpoint.Fragment = "", query.Encode(), ""
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", media)
	request.Header.Set("Accept-Encoding", "identity")
	httpc := client.HTTPClient(a.Endpoint)
	httpc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := httpc.Do(request)
	if err != nil {
		return nil, err
	}
	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode == http.StatusOK && contentType == media {
		return response, nil
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 128))
	switch code := strings.TrimSpace(string(raw)); code {
	case "EVIDENCE_NOT_FOUND", "EVIDENCE_NOT_READY", "EVIDENCE_PURGED", "EVIDENCE_TOO_LARGE", "EVIDENCE_UNAVAILABLE", "EVIDENCE_BUSY":
		return nil, errors.New(code)
	}
	if response.StatusCode == http.StatusNotFound {
		return nil, errors.New("this replica does not serve bulk-change evidence; retry during an upgrade")
	}
	return nil, fmt.Errorf("unexpected evidence response (HTTP %d, content type %q)", response.StatusCode, contentType)
}

func copyEvidenceResponse(dst io.Writer, response *http.Response, limit int64) error {
	if response.ContentLength <= 0 || response.ContentLength > limit {
		return errors.New("missing or invalid evidence content length")
	}
	n, err := io.Copy(dst, io.LimitReader(response.Body, response.ContentLength+1))
	if err != nil {
		return err
	}
	if n != response.ContentLength {
		return errors.New("incomplete evidence transfer")
	}
	return nil
}

func publishEvidence(out string, write func(*os.File) error) error {
	if strings.TrimSpace(out) == "" {
		return errors.New("--out is required")
	}
	f, err := os.CreateTemp(filepath.Dir(out), ".dc-evidence-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := write(f); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), out)
}

// VerifyEvidence opens local files only. Every output field comes from the
// successfully verified bundle.
func VerifyEvidence(file, trustFile string, expected bulkevidence.Expected) (bulkevidence.Result, error) {
	if trustFile == "" || expected.IssuerID == "" || expected.TenantID == "" {
		return bulkevidence.Result{}, errors.New("--trust, --issuer and --tenant are required")
	}
	t, err := os.Open(trustFile)
	if err != nil {
		return bulkevidence.Result{}, err
	}
	defer t.Close()
	trust, err := bulkevidence.ParseTrust(t)
	if err != nil {
		return bulkevidence.Result{}, err
	}
	f, err := os.Open(file)
	if err != nil {
		return bulkevidence.Result{}, err
	}
	defer f.Close()
	return bulkevidence.Verify(f, trust, expected)
}
