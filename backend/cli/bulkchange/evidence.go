// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"context"
	"encoding/json"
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
	"github.com/devicechain-io/dc-microservice/userclient"
)

const (
	evidenceType  = "BulkChangeEvidenceExport"
	evidenceQuery = `query($token: String!) {
  bulkChangeEvidenceExport(token: $token) { ready formatVersions downloadRoute code }
}`
	// evidencePath is the download, relative to device-management's endpoint base.
	evidencePath = "/bulk-change-evidence"
	// DownloadBudget bounds the download request alone, headers and body: the server may
	// take up to 30 seconds to capture and sign before it sends a header, and bounds its own
	// request at two minutes. Sign-in and the metadata query keep the session's own deadline.
	DownloadBudget = 3 * time.Minute
)

// The stable refusal codes the download answers with, as its whole plain-text body.
var evidenceCodes = []string{"EVIDENCE_NOT_FOUND", "EVIDENCE_NOT_READY", "EVIDENCE_PURGED",
	"EVIDENCE_TOO_LARGE", "EVIDENCE_UNAVAILABLE", "EVIDENCE_BUSY"}

type evidenceHTTPClient interface {
	HTTPClient(allowedHost string) *http.Client
}

// RequireHTTPS refuses an endpoint that is not https. Evidence and trust travel only over
// TLS: a signed file is integrity-protected, but its contents (approved values, named people)
// are not public, and trust fetched in the clear is not trust. Call it before anything signs in.
func RequireHTTPS(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("invalid instance endpoint %q", endpoint)
	}
	if u.Scheme != "https" {
		return errors.New("bulk-change evidence is served over HTTPS only: pass --tls (or name an instance declared with TLS)")
	}
	return nil
}

// ExportEvidence asks the instance whether the change can be exported, downloads it from the
// configured instance, checks it is complete and names the expected tenant and change, and only
// then publishes it at out. A failure leaves out exactly as it was.
func (a API) ExportEvidence(ctx context.Context, tenant, token, out string) error {
	if strings.TrimSpace(out) == "" {
		return errors.New("--out is required")
	}
	if err := RequireHTTPS(a.Endpoint); err != nil {
		return err
	}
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
		return errors.New("EVIDENCE_NOT_FOUND: no bulk change with that token in this tenant")
	}
	if !data.Metadata.Ready {
		// The code is the server's: name it only when it is one the export serves.
		if slices.Contains(evidenceCodes, data.Metadata.Code) {
			return fmt.Errorf("%s: this bulk change cannot be exported now", data.Metadata.Code)
		}
		return errors.New("this bulk change cannot be exported now")
	}
	if !slices.Contains(data.Metadata.FormatVersions, int64(bulkevidence.Version)) {
		return fmt.Errorf("this instance does not write evidence format v%d", bulkevidence.Version)
	}
	query := url.Values{"token": {token}}
	// The route is checked, never followed: the request is built from the configured
	// endpoint, so a server cannot send this client, or its token, anywhere else.
	if data.Metadata.DownloadRoute != "/api/device-management"+evidencePath+"?"+query.Encode() {
		// Not repeated: the route is the server's text.
		return errors.New("the instance advertised an unexpected download route")
	}
	ctx, cancel := context.WithTimeout(ctx, DownloadBudget)
	defer cancel()
	response, err := a.getEvidence(ctx, evidencePath, query)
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

func (a API) getEvidence(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	client, ok := a.Client.(evidenceHTTPClient)
	if !ok {
		return nil, errors.New("evidence export needs an authenticated tenant session")
	}
	if err := RequireHTTPS(a.Endpoint); err != nil {
		return nil, err
	}
	endpoint, err := url.Parse(a.Endpoint)
	if err != nil || !strings.HasSuffix(endpoint.Path, "/graphql") {
		return nil, fmt.Errorf("invalid device-management endpoint %q", a.Endpoint)
	}
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/graphql") + path
	endpoint.RawPath, endpoint.RawQuery, endpoint.Fragment = "", query.Encode(), ""
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/octet-stream")
	request.Header.Set("Accept-Encoding", "identity")
	httpc := client.HTTPClient(a.Endpoint)
	// The download's own budget is the context's; the session's per-call timeout is for
	// sign-in and GraphQL round trips and would cut a legitimate capture off.
	httpc.Timeout = 0
	httpc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := httpc.Do(request)
	if err != nil {
		return nil, userclient.RedactHTTPError(err)
	}
	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	encoding := response.Header.Get("Content-Encoding")
	if response.StatusCode == http.StatusOK && contentType == "application/octet-stream" && (encoding == "" || encoding == "identity") {
		return response, nil
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 256))
	body := strings.TrimSpace(string(raw))
	if slices.Contains(evidenceCodes, body) {
		return nil, fmt.Errorf("%s: the download was refused", body)
	}
	switch response.StatusCode {
	case http.StatusNotFound:
		// The metadata came from a replica that serves evidence; this one does not.
		return nil, errors.New("still upgrading; retry (the replica that answered does not serve bulk-change evidence yet)")
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("the download was refused (HTTP %d): this needs device:read and fleet:export-evidence", response.StatusCode)
	}
	return nil, fmt.Errorf("unexpected evidence response (HTTP %d, content type %q)", response.StatusCode, contentType)
}

// copyEvidenceResponse copies exactly the declared length and fails on anything else: a
// missing or oversized length, a short body, or a byte past it.
func copyEvidenceResponse(dst io.Writer, response *http.Response, limit int64) error {
	if response.ContentLength <= 0 || response.ContentLength > limit {
		return errors.New("the evidence response has no usable length")
	}
	n, err := io.Copy(dst, io.LimitReader(response.Body, response.ContentLength+1))
	if err != nil {
		return fmt.Errorf("incomplete evidence transfer: %w", err)
	}
	if n != response.ContentLength {
		return fmt.Errorf("incomplete evidence transfer: %d of %d bytes", n, response.ContentLength)
	}
	return nil
}

// publishEvidence stages next to out, and renames over it only once write succeeded and the
// file is synced. Any failure removes the staged file and leaves out untouched.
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

// AdminQuerier is the operator's identity-token session.
type AdminQuerier interface {
	Query(ctx context.Context, adminBaseURL, query string, variables map[string]any, out any) error
}

// AdminEndpoint is device-management's admin plane, beside its data-plane endpoint.
func AdminEndpoint(endpoint string) (string, error) {
	if err := RequireHTTPS(endpoint); err != nil {
		return "", err
	}
	u, err := url.Parse(endpoint)
	if err != nil || !strings.HasSuffix(u.Path, "/graphql") {
		return "", fmt.Errorf("invalid device-management endpoint %q", endpoint)
	}
	u.Path = strings.TrimSuffix(u.Path, "/graphql") + "/admin/graphql"
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	return u.String(), nil
}

// operatorError explains an admin plane an older replica does not serve.
func operatorError(err error) error {
	var status *userclient.StatusError
	if errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
		return errors.New("still upgrading; retry (the replica that answered has no evidence operator API yet)")
	}
	return err
}

// InitializeEvidenceIssuer creates the instance's evidence issuer, or returns the existing one.
func InitializeEvidenceIssuer(ctx context.Context, admin AdminQuerier, adminURL string) (string, error) {
	var out struct {
		Issuer string `json:"initializeBulkChangeEvidenceIssuer"`
	}
	if err := admin.Query(ctx, adminURL, `mutation { initializeBulkChangeEvidenceIssuer }`, nil, &out); err != nil {
		return "", operatorError(err)
	}
	if out.Issuer == "" {
		return "", errors.New("the instance returned no issuer")
	}
	return out.Issuer, nil
}

// ExportEvidenceTrust writes the instance's public trust document to out, exactly as served,
// once it parses as trust for the issuer the instance named. It returns that issuer.
func ExportEvidenceTrust(ctx context.Context, admin AdminQuerier, adminURL, out string) (string, error) {
	var data struct {
		Trust *struct {
			IssuerID string `json:"issuerId"`
			Document string `json:"document"`
		} `json:"bulkChangeEvidenceTrust"`
	}
	if err := admin.Query(ctx, adminURL, `{ bulkChangeEvidenceTrust { issuerId document } }`, nil, &data); err != nil {
		return "", operatorError(err)
	}
	if data.Trust == nil || data.Trust.IssuerID == "" {
		return "", errors.New("the instance returned no trust document")
	}
	var named struct {
		IssuerID string `json:"issuerId"`
	}
	if err := json.Unmarshal([]byte(data.Trust.Document), &named); err != nil || named.IssuerID != data.Trust.IssuerID {
		return "", errors.New("the trust document does not name the issuer the instance reported")
	}
	if _, err := bulkevidence.ParseTrust(strings.NewReader(data.Trust.Document)); err != nil {
		return "", fmt.Errorf("the instance's trust document is not valid trust: %w", err)
	}
	return data.Trust.IssuerID, publishEvidence(out, func(f *os.File) error {
		_, err := io.WriteString(f, data.Trust.Document)
		return err
	})
}

// VerifyEvidence opens local files only. Every output field comes from the successfully
// verified file.
func VerifyEvidence(file, trustFile string, expected bulkevidence.Expected) (bulkevidence.Result, error) {
	if trustFile == "" || strings.TrimSpace(expected.IssuerID) == "" || strings.TrimSpace(expected.TenantID) == "" {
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
