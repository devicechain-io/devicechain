// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/userclient"
)

// The fixture is the v1 golden vector (core/bulkevidence/golden_test.go), copied here so this
// module reads nothing outside itself: tenant "tenant-a", change "change-1", issuer
// "instance-1", signed with the RFC 8032 test key that trust-v1.json publishes.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// evidenceServer is an instance over real TLS: the GraphQL metadata at
// /api/device-management/graphql and the download beside it, each programmable.
type evidenceServer struct {
	srv       *httptest.Server
	meta      func(w http.ResponseWriter)
	download  func(w http.ResponseWriter, r *http.Request)
	downloads atomic.Int32
	// sessionTimeout is the per-call timeout the fake session's clients carry, as the real
	// session's 10-second one does.
	sessionTimeout time.Duration
}

func readyMeta(w http.ResponseWriter) {
	_, _ = io.WriteString(w, `{"data":{"bulkChangeEvidenceExport":{"ready":true,"formatVersions":[1],`+
		`"downloadRoute":"/api/device-management/bulk-change-evidence?token=change-1","code":null}}}`)
}

func newEvidenceServer(t *testing.T, body []byte) *evidenceServer {
	t.Helper()
	s := &evidenceServer{meta: readyMeta, sessionTimeout: 10 * time.Second}
	s.download = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/device-management/graphql", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		s.meta(w)
	})
	mux.HandleFunc("/api/device-management/bulk-change-evidence", func(w http.ResponseWriter, r *http.Request) {
		s.downloads.Add(1)
		if r.URL.Query().Get("token") != "change-1" || r.Header.Get("Authorization") != "Bearer tenant-token" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.download(w, r)
	})
	s.srv = httptest.NewTLSServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

// evidenceClient is the tenant session as the export uses it: a GraphQL query and a pinned
// HTTP client carrying the bearer and the session's per-call timeout.
type evidenceClient struct {
	s       *evidenceServer
	probe   bool
	queries int
	// download, when set, answers the download in place of the server.
	download http.RoundTripper
}

func (c *evidenceClient) Query(ctx context.Context, endpoint, query string, vars map[string]any, out any) error {
	c.queries++
	httpc := c.HTTPClient(endpoint)
	resp, err := httpc.Post(endpoint, "application/json", strings.NewReader(`{}`))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var envelope struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return err
	}
	if len(envelope.Errors) > 0 {
		return &userclient.GraphQLError{Messages: []string{envelope.Errors[0].Message}}
	}
	return json.Unmarshal(envelope.Data, out)
}

func (c *evidenceClient) ServesType(context.Context, string, string) (bool, error) {
	return c.probe, nil
}

type bearer struct{ base http.RoundTripper }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer tenant-token")
	return b.base.RoundTrip(r)
}

func (c *evidenceClient) HTTPClient(string) *http.Client {
	if c.download != nil {
		return &http.Client{Timeout: c.s.sessionTimeout, Transport: routed{c.download, bearer{c.s.srv.Client().Transport}}}
	}
	return &http.Client{Timeout: c.s.sessionTimeout, Transport: bearer{c.s.srv.Client().Transport}}
}

// routed sends the download to one transport and everything else to another.
type routed struct{ download, rest http.RoundTripper }

func (r routed) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "/bulk-change-evidence") {
		return r.download.RoundTrip(req)
	}
	return r.rest.RoundTrip(req)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (s *evidenceServer) api() (API, *evidenceClient) {
	c := &evidenceClient{s: s}
	return API{Client: c, Endpoint: s.srv.URL + "/api/device-management/graphql"}, c
}

// destination holds a previous file, so every failure can be shown to leave it untouched.
func destination(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "evidence.dcevidence")
	if err := os.WriteFile(out, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertUntouched(t *testing.T, out string) {
	t.Helper()
	raw, err := os.ReadFile(out)
	if err != nil || string(raw) != "previous" {
		t.Fatalf("a failed export changed the destination: %q, %v", raw, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(out))
	if len(entries) != 1 {
		t.Fatalf("a failed export left staging files: %v", entries)
	}
}

// The positive control: a real signed file over real TLS is published byte for byte, and
// the published file verifies offline against the fixture's trust.
func TestExportEvidencePublishesTheCompleteFile(t *testing.T) {
	body := fixture(t, "evidence-v1.dcevidence")
	s := newEvidenceServer(t, body)
	api, _ := s.api()
	out := destination(t)
	if err := api.ExportEvidence(context.Background(), "tenant-a", "change-1", out); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	if !bytes.Equal(got, body) {
		t.Fatal("the published file differs from the served one")
	}
	trust := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(trust, fixture(t, "trust-v1.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyEvidence(out, trust, bulkevidence.Expected{IssuerID: "instance-1", TenantID: "tenant-a", ChangeToken: "change-1"}); err != nil {
		t.Fatalf("the published file does not verify: %v", err)
	}
}

// A capture can take longer than the session's per-call timeout before the first header; the
// download has a budget of its own.
func TestTheDownloadIsNotBoundByTheSessionTimeout(t *testing.T) {
	body := fixture(t, "evidence-v1.dcevidence")
	s := newEvidenceServer(t, body)
	s.sessionTimeout = 300 * time.Millisecond
	inner := s.download
	s.download = func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Second)
		inner(w, r)
	}
	api, _ := s.api()
	out := destination(t)
	if err := api.ExportEvidence(context.Background(), "tenant-a", "change-1", out); err != nil {
		t.Fatalf("a download slower than the session timeout failed: %v", err)
	}
}

func TestExportEvidenceFailuresLeaveTheDestinationUntouched(t *testing.T) {
	body := fixture(t, "evidence-v1.dcevidence")
	for name, tc := range map[string]struct {
		setup func(*evidenceServer)
		ctx   func() (context.Context, context.CancelFunc)
		want  string
		// noDownload says the client must refuse before requesting the file.
		noDownload bool
	}{
		"truncated body": {setup: func(s *evidenceServer) {
			s.download = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				_, _ = w.Write(body[:len(body)-40])
				panic(http.ErrAbortHandler)
			}
		}, want: "incomplete"},
		"no length": {setup: func(s *evidenceServer) {
			s.download = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write(body)
				w.(http.Flusher).Flush()
			}
		}, want: "length"},
		"cut before the trailer": {setup: func(s *evidenceServer) {
			cut := body[:bytes.LastIndex(body[:len(body)-1], []byte("\n"))+1]
			s.download = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(cut)))
				_, _ = w.Write(cut)
			}
		}, want: "framing"},
		"trailing byte": {setup: func(s *evidenceServer) {
			extra := append(append([]byte(nil), body...), 'x')
			s.download = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(extra)))
				_, _ = w.Write(extra)
			}
		}, want: "framing"},
		"compressed": {setup: func(s *evidenceServer) {
			s.download = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(body)
			}
		}, want: "unexpected evidence response"},
		"redirect": {setup: func(s *evidenceServer) {
			s.download = func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "https://elsewhere.example/evidence", http.StatusFound)
			}
		}, want: "HTTP 302"},
		"route mismatch": {setup: func(s *evidenceServer) {
			s.meta = func(w http.ResponseWriter) {
				_, _ = io.WriteString(w, `{"data":{"bulkChangeEvidenceExport":{"ready":true,"formatVersions":[1],`+
					`"downloadRoute":"https://elsewhere.example/steal?token=change-1","code":null}}}`)
			}
		}, want: "unexpected download route", noDownload: true},
		"not ready": {setup: func(s *evidenceServer) {
			s.meta = func(w http.ResponseWriter) {
				_, _ = io.WriteString(w, `{"data":{"bulkChangeEvidenceExport":{"ready":false,"formatVersions":[1],"downloadRoute":null,"code":"EVIDENCE_NOT_READY"}}}`)
			}
		}, want: "EVIDENCE_NOT_READY", noDownload: true},
		"absent": {setup: func(s *evidenceServer) {
			s.meta = func(w http.ResponseWriter) {
				_, _ = io.WriteString(w, `{"data":{"bulkChangeEvidenceExport":null}}`)
			}
		}, want: "EVIDENCE_NOT_FOUND", noDownload: true},
		"unknown format": {setup: func(s *evidenceServer) {
			s.meta = func(w http.ResponseWriter) {
				_, _ = io.WriteString(w, `{"data":{"bulkChangeEvidenceExport":{"ready":true,"formatVersions":[2],`+
					`"downloadRoute":"/api/device-management/bulk-change-evidence?token=change-1","code":null}}}`)
			}
		}, want: "format v1", noDownload: true},
		"refused with a code": {setup: func(s *evidenceServer) {
			s.download = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "EVIDENCE_PURGED", http.StatusGone) }
		}, want: "EVIDENCE_PURGED"},
		"an older replica answered the download": {setup: func(s *evidenceServer) {
			s.download = func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
		}, want: "still upgrading; retry"},
		"an older replica answered the metadata": {setup: func(s *evidenceServer) {
			s.meta = func(w http.ResponseWriter) {
				_, _ = io.WriteString(w, `{"errors":[{"message":"Cannot query field \"bulkChangeEvidenceExport\" on type \"Query\"."}]}`)
			}
		}, want: "retry", noDownload: true},
		"slow transfer": {setup: func(s *evidenceServer) {
			s.download = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				_, _ = w.Write(body[:100])
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}
		}, ctx: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 500*time.Millisecond)
		}, want: "incomplete"},
		"cancelled": {setup: func(s *evidenceServer) {
			s.download = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				_, _ = w.Write(body[:100])
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}
		}, ctx: func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(200*time.Millisecond, cancel)
			return ctx, cancel
		}, want: "incomplete"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newEvidenceServer(t, body)
			tc.setup(s)
			api, _ := s.api()
			ctx, cancel := context.Background(), context.CancelFunc(func() {})
			if tc.ctx != nil {
				ctx, cancel = tc.ctx()
			}
			defer cancel()
			out := destination(t)
			err := api.ExportEvidence(ctx, "tenant-a", "change-1", out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one naming %q", err, tc.want)
			}
			assertUntouched(t, out)
			if tc.noDownload && s.downloads.Load() != 0 {
				t.Fatal("the client requested the file after a refusal it could already see")
			}
		})
	}
}

// A body that ends cleanly short of its declared length is incomplete, whatever the transport
// below says about it: the length is checked, not assumed.
func TestAnEvidenceBodyShorterThanItsLengthIsIncomplete(t *testing.T) {
	body := fixture(t, "evidence-v1.dcevidence")
	s := newEvidenceServer(t, body)
	api, c := s.api()
	c.download = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Request: r, ContentLength: int64(len(body) + 10),
			Header: http.Header{"Content-Type": {"application/octet-stream"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	out := destination(t)
	if err := api.ExportEvidence(context.Background(), "tenant-a", "change-1", out); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("a short body = %v", err)
	}
	assertUntouched(t, out)
}

// The file must name the tenant and change the caller asked for: a complete, well-signed file
// for another tenant or change is not published.
func TestExportEvidenceRefusesAFileForAnotherTenantOrChange(t *testing.T) {
	body := fixture(t, "evidence-v1.dcevidence")
	s := newEvidenceServer(t, body)
	api, _ := s.api()
	out := destination(t)
	if err := api.ExportEvidence(context.Background(), "tenant-b", "change-1", out); err == nil {
		t.Fatal("a file for tenant-a was published as tenant-b's")
	}
	assertUntouched(t, out)
}

// Plain HTTP is refused before anything is asked of the instance.
func TestExportEvidenceRequiresHTTPS(t *testing.T) {
	s := newEvidenceServer(t, nil)
	api, c := s.api()
	api.Endpoint = strings.Replace(api.Endpoint, "https://", "http://", 1)
	out := destination(t)
	if err := api.ExportEvidence(context.Background(), "tenant-a", "change-1", out); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("plain HTTP = %v", err)
	}
	if c.queries != 0 || s.downloads.Load() != 0 {
		t.Fatal("a plain-HTTP export reached the instance")
	}
	assertUntouched(t, out)
	for _, endpoint := range []string{"http://h/api/device-management/graphql", "https://u:p@h/api/device-management/graphql", "h/graphql", ""} {
		if RequireHTTPS(endpoint) == nil {
			t.Errorf("RequireHTTPS(%q) accepted", endpoint)
		}
	}
	if err := RequireHTTPS("https://h/api/device-management/graphql"); err != nil {
		t.Fatal(err)
	}
}

func TestEvidenceOutputPublishesOnlyAfterCompleteTransfer(t *testing.T) {
	out := destination(t)
	if err := publishEvidence(out, func(f *os.File) error {
		if _, err := f.WriteString("partial"); err != nil {
			return err
		}
		return errors.New("transfer interrupted")
	}); err == nil {
		t.Fatal("partial transfer succeeded")
	}
	assertUntouched(t, out)
	if err := publishEvidence(out, func(f *os.File) error {
		_, err := f.WriteString("completed")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(out); err != nil || string(data) != "completed" {
		t.Fatalf("completed output not published: %q, %v", data, err)
	}
}

type fakeAdmin struct {
	data map[string]any
	err  error
	urls []string
}

func (a *fakeAdmin) Query(_ context.Context, url, _ string, _ map[string]any, out any) error {
	a.urls = append(a.urls, url)
	if a.err != nil {
		return a.err
	}
	raw, _ := json.Marshal(a.data)
	return json.Unmarshal(raw, out)
}

func TestTheOperatorCommandsUseTheAdminPlane(t *testing.T) {
	trustDoc := string(fixture(t, "trust-v1.json"))
	admin := &fakeAdmin{data: map[string]any{"bulkChangeEvidenceTrust": map[string]any{"issuerId": "instance-1", "document": trustDoc}}}
	url, err := AdminEndpoint("https://dc.example/api/device-management/graphql")
	if err != nil || url != "https://dc.example/api/device-management/admin/graphql" {
		t.Fatalf("admin endpoint = %q, %v", url, err)
	}
	if _, err := AdminEndpoint("http://dc.example/api/device-management/graphql"); err == nil {
		t.Fatal("a plain-HTTP admin endpoint was accepted")
	}
	out := destination(t)
	issuer, err := ExportEvidenceTrust(context.Background(), admin, url, out)
	if err != nil || issuer != "instance-1" {
		t.Fatalf("trust = %q, %v", issuer, err)
	}
	if got, _ := os.ReadFile(out); string(got) != trustDoc {
		t.Fatal("the trust document was not written byte for byte")
	}

	// A document naming another issuer, or one that is not trust, is never written.
	for name, doc := range map[string]string{
		"other issuer": strings.Replace(trustDoc, "instance-1", "instance-2", 1),
		"not trust":    `{"issuerId":"instance-1"}`,
	} {
		admin.data = map[string]any{"bulkChangeEvidenceTrust": map[string]any{"issuerId": "instance-1", "document": doc}}
		out := destination(t)
		if _, err := ExportEvidenceTrust(context.Background(), admin, url, out); err == nil {
			t.Errorf("%s: trust written", name)
		}
		assertUntouched(t, out)
	}

	admin.data = map[string]any{"initializeBulkChangeEvidenceIssuer": "instance-1"}
	if issuer, err := InitializeEvidenceIssuer(context.Background(), admin, url); err != nil || issuer != "instance-1" {
		t.Fatalf("initialize = %q, %v", issuer, err)
	}
	// An older replica has no admin plane: a retryable upgrade, not a failure to explain.
	admin.err = &userclient.StatusError{StatusCode: http.StatusNotFound}
	if _, err := InitializeEvidenceIssuer(context.Background(), admin, url); err == nil || !strings.Contains(err.Error(), "retry") {
		t.Fatalf("an older replica's 404 = %v", err)
	}
	for _, u := range admin.urls {
		if u != url {
			t.Fatalf("an operator call went to %q", u)
		}
	}
}

// The metadata's code and download route are the server's words: an export refusal names
// a code only when it is one the export serves, and never repeats the route, so a server
// that reflects the request into either cannot put it on the terminal.
func TestEvidenceMetadataRefusalsDoNotRepeatServerText(t *testing.T) {
	const marker = "SYNTHETIC_REFLECTED_BEARER"
	for name, meta := range map[string]string{
		"code":  `{"data":{"bulkChangeEvidenceExport":{"ready":false,"formatVersions":[1],"downloadRoute":null,"code":"` + marker + `"}}}`,
		"route": `{"data":{"bulkChangeEvidenceExport":{"ready":true,"formatVersions":[1],"downloadRoute":"/x?` + marker + `","code":null}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newEvidenceServer(t, nil)
			s.meta = func(w http.ResponseWriter) { _, _ = io.WriteString(w, meta) }
			api, _ := s.api()
			err := api.ExportEvidence(context.Background(), "tenant-a", "change-1", destination(t))
			if err == nil || strings.Contains(err.Error(), marker) {
				t.Fatalf("expected a refusal without the server's text, got %v", err)
			}
		})
	}
}
