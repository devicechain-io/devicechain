// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package download is the artifact download endpoint: GET /updates/download/{artifact}?cap=…,
// the one HTTP surface a device reaches to fetch the bytes of an update.
//
// A device is not authenticated by anything this handler can check synchronously (there is no
// device-credential seam outside device-management), so the request carries a CAPABILITY instead:
// a signed, expiring grant the platform minted over the device's already-authenticated MQTT
// session, naming one artifact for one device under one assignment. It is not the tenant's
// credential and it opens nothing else.
//
// The order of the handler is the design, and every refusal happens before the first byte of the
// artifact is read:
//
//  1. Take a download slot. Unauthenticated work is bounded before any of it is done.
//  2. Verify the capability's signature, then its expiry and its binding to the artifact in the
//     path. A forged, mangled, wrong-tenant or wrong-artifact capability is one answer (403).
//  3. Admit one stream per (tenant, device, assignment), limiting a tenant to half the slots
//     (minimum one) only while another tenant holds a slot, then check that the database
//     still agrees: the assignment is the device's current one, its
//     attempt is live and not being cancelled, the artifact is the assignment's own and still
//     available (403 / 410).
//  4. Open the object for exactly the requested window. Recheck authorization and expiry before
//     sending headers. The artifact is never buffered: the body is copied in small chunks with a
//     write deadline re-armed on each, so a stalled client costs one slot for one idle period and
//     no memory.
//
// Range requests are honoured with a single `bytes=` range (206), which is what lets a device
// that lost its connection at 40% continue from where it was. The ETag is the artifact's digest, so
// If-Range makes a resume after the artifact changed (it cannot, artifacts are immutable) fall
// back to the whole object rather than splice two versions.
package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// Path is the route pattern the handler is registered under. A GET pattern also serves HEAD.
const Path = "GET /updates/download/{artifact}"

const (
	// idleTimeout is how long a write may stall before the download is abandoned. It is re-armed
	// on every chunk, so a slow but moving download is never cut by it and a stalled one is.
	idleTimeout = 30 * time.Second
	chunkSize   = 32 << 10
	// maxEmptyReads is how many consecutive empty, error-free reads end a download.
	maxEmptyReads = 8
)

// Refusal and outcome labels of the download metrics: a closed vocabulary.
const (
	ResultServed       = "served"
	ResultAborted      = "aborted"
	ResultCapMalformed = "capability_malformed"
	ResultCapInvalid   = "capability_invalid"
	ResultCapExpired   = "capability_expired"
	ResultStale        = "stale"
	ResultDisabled     = "device_disabled"
	ResultGone         = "gone"
	ResultBadRange     = "range_not_satisfiable"
	ResultBusy         = "busy"
	ResultError        = "error"
)

const expiredCapabilityMessage = "download capability expired; request a new one"

// Results lists every label value, so each series exists at zero from startup.
var Results = []string{ResultServed, ResultAborted, ResultCapMalformed, ResultCapInvalid, ResultCapExpired,
	ResultStale, ResultDisabled, ResultGone, ResultBadRange, ResultBusy, ResultError}

// Metrics are the download endpoint's instruments. Nil-safe.
type Metrics struct {
	Requests *prometheus.CounterVec
	Bytes    prometheus.Counter
}

func (m *Metrics) result(r string) {
	if m != nil && m.Requests != nil {
		m.Requests.WithLabelValues(r).Inc()
	}
}

func (m *Metrics) sent(n int64) {
	if m != nil && m.Bytes != nil && n > 0 {
		m.Bytes.Add(float64(n))
	}
}

// Handler serves the artifact download endpoint.
type Handler struct {
	api     *model.Api
	metrics *Metrics
	// idle is the per-write stall allowance; a field so a test can shorten it.
	idle time.Duration
	// window is the whole-download allowance for a response of a given length; a field so a test
	// can shorten it. A client that takes a byte every few seconds never trips the idle deadline,
	// so without a ceiling on the whole transfer it would hold a download slot for as long as it
	// liked. The default is the upload endpoint own window, so the two endpoints agree on the
	// slowest rate they tolerate.
	window func(length int64) time.Duration
	// slots bounds the downloads this process serves at once: one token per request in flight.
	slots   chan struct{}
	mu      sync.Mutex
	tenants map[string]int
	streams map[streamKey]int
}

type streamKey struct {
	tenant, device, assignment string
}

// admit counts only verified identities. Entries live only while requests are in flight,
// so neither capability renewal nor a succession of tenants grows retained state.
func (h *Handler) admit(c model.Capability) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := streamKey{c.Tenant, c.DeviceToken, c.AssignmentID}
	share := max(1, cap(h.slots)/2)
	// A lone tenant may use all slots. Once another tenant holds a slot,
	// refuse further over-share admissions until that tenant leaves.
	otherTenant := len(h.tenants) > 1 || (len(h.tenants) == 1 && h.tenants[c.Tenant] == 0)
	if h.streams[key] >= 1 || (h.tenants[c.Tenant] >= share && otherTenant) {
		return false
	}
	h.streams[key]++
	h.tenants[c.Tenant]++
	return true
}

func (h *Handler) release(c model.Capability) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := streamKey{c.Tenant, c.DeviceToken, c.AssignmentID}
	delete(h.streams, key)
	h.tenants[c.Tenant]--
	if h.tenants[c.Tenant] == 0 {
		delete(h.tenants, c.Tenant)
	}
}

// New builds the handler. maxConcurrent bounds the downloads this process streams at once (it must
// be positive: an unbounded handler is the thing the bound exists to prevent).
func New(api *model.Api, maxConcurrent int, metrics *Metrics) *Handler {
	if maxConcurrent <= 0 {
		panic("download.New: maxConcurrent must be positive")
	}
	return &Handler{api: api, metrics: metrics, idle: idleTimeout, window: model.UploadWindow,
		slots: make(chan struct{}, maxConcurrent), tenants: make(map[string]int), streams: make(map[streamKey]int)}
}

// Register mounts the handler on mux.
func Register(mux *http.ServeMux, api *model.Api, maxConcurrent int, metrics *Metrics) {
	mux.Handle(Path, New(api, maxConcurrent, metrics))
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 1. Admission, before anything is looked up.
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		w.Header().Set("Retry-After", "5")
		h.refuse(w, http.StatusServiceUnavailable, ResultBusy, "too many downloads are in progress; retry shortly")
		return
	}

	artifactToken := r.PathValue("artifact")
	caps := r.URL.Query()["cap"]
	if core.ValidateToken(artifactToken) != nil || len(caps) != 1 {
		h.refuse(w, http.StatusForbidden, ResultCapMalformed, "download refused")
		return
	}

	// 2. The capability.
	c, err := h.api.VerifyCapability(r.Context(), caps[0], artifactToken)
	switch {
	case err == nil:
	case errors.Is(err, model.ErrCapabilityExpired):
		h.refuse(w, http.StatusForbidden, ResultCapExpired, expiredCapabilityMessage)
		return
	case errors.Is(err, model.ErrCapabilityMalformed):
		h.refuse(w, http.StatusForbidden, ResultCapMalformed, "download refused")
		return
	case errors.Is(err, model.ErrCapabilityInvalid):
		h.refuse(w, http.StatusForbidden, ResultCapInvalid, "download refused")
		return
	default:
		log.Error().Err(err).Msg("verifying a download capability failed")
		h.refuse(w, http.StatusInternalServerError, ResultError, "internal error")
		return
	}

	// Verified identities get one stream per (tenant, device, assignment). The tenant share
	// applies only while another tenant holds a slot. Renewed capabilities share the key.
	if !h.admit(*c) {
		w.Header().Set("Retry-After", "5")
		h.refuse(w, http.StatusServiceUnavailable, ResultBusy, "too many downloads are in progress; retry shortly")
		return
	}
	defer h.release(*c)

	// 3. The state it refers to.
	ctx := core.WithTenant(r.Context(), c.Tenant)
	admission, err := h.api.PrepareDownload(ctx)
	if err != nil {
		h.refuse(w, http.StatusForbidden, ResultStale, "download refused")
		return
	}
	var hardDeadline time.Time
	if admission != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cj.IssuerDownloadWindow)
		defer cancel()
		hardDeadline, _ = ctx.Deadline()
	}
	target := h.resolveDownload(w, ctx, c)
	if target == nil {
		return
	}
	if h.api.Blobs == nil {
		h.refuse(w, http.StatusServiceUnavailable, ResultError, "object store not configured")
		return
	}

	// 4. Serve.
	size := target.Artifact.SizeBytes
	etag := `"` + target.Artifact.Digest + `"`
	start, length, partial, rangeErr := resolveRange(r, size, etag)
	if rangeErr != nil {
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		h.refuse(w, http.StatusRequestedRangeNotSatisfiable, ResultBadRange, rangeErr.Error())
		return
	}
	ref, err := blob.ParseRef(target.Ref)
	if err != nil {
		log.Error().Err(err).Str("artifact", artifactToken).Msg("an available artifact has an unreadable object reference")
		h.refuse(w, http.StatusInternalServerError, ResultError, "internal error")
		return
	}
	body, info, err := h.api.Blobs.OpenRange(ctx, ref, start, length)
	if err != nil {
		if errors.Is(err, blob.ErrNotFound) {
			log.Error().Str("artifact", artifactToken).Msg("an available artifact's object is missing from the store")
		} else if !errors.Is(err, blob.ErrRangeNotSatisfiable) {
			log.Error().Err(err).Str("artifact", artifactToken).Msg("opening an artifact object failed")
		}
		status, result := http.StatusInternalServerError, ResultError
		if errors.Is(err, blob.ErrRangeNotSatisfiable) {
			w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
			status, result = http.StatusRequestedRangeNotSatisfiable, ResultBadRange
		}
		h.refuse(w, status, result, "the content could not be read")
		return
	}
	var finish func()
	defer func() {
		body.Close()
		if finish != nil {
			finish()
		}
	}()
	if info.Size != size {
		log.Error().Str("artifact", artifactToken).Int64("stored", info.Size).Int64("declared", size).
			Msg("an available artifact's stored size disagrees with its declared size")
		h.refuse(w, http.StatusInternalServerError, ResultError, "internal error")
		return
	}

	// Opening the object can block. Read current authorization again, then check expiry after
	// the lookups so a grant that expires during either wait cannot start a response.
	current := h.resolveDownload(w, ctx, c)
	if current == nil {
		return
	}
	if current.Artifact.ID != target.Artifact.ID || current.Ref != target.Ref {
		h.refuse(w, http.StatusForbidden, ResultStale, "download refused")
		return
	}
	if admission != nil {
		finish, err = admission.Begin(ctx)
		if err != nil {
			h.refuse(w, http.StatusForbidden, ResultStale, "download refused")
			return
		}
	}
	if h.api.CapabilityExpired(c.Expires) {
		h.refuse(w, http.StatusForbidden, ResultCapExpired, expiredCapabilityMessage)
		return
	}
	if admission != nil {
		rc := http.NewResponseController(w)
		if ctx.Err() != nil || downloadWindowEnded(hardDeadline) || rc.SetWriteDeadline(hardDeadline) != nil {
			h.refuse(w, http.StatusServiceUnavailable, ResultError, "download unavailable")
			return
		}
		// Flush any bytes buffered by net/http before settling the ticket.
		defer func() {
			if downloadWindowEnded(hardDeadline) {
				_ = rc.SetWriteDeadline(time.Now())
				return
			}
			// A flushed response is complete: the hard deadline must not outlive it on a kept-alive
			// connection that serves the next request.
			if rc.Flush() == nil {
				_ = rc.SetWriteDeadline(time.Time{})
			}
		}()
	}

	hdr := w.Header()
	setInertHeaders(hdr)
	hdr.Set("Accept-Ranges", "bytes")
	hdr.Set("ETag", etag)
	// The bytes are always served as an opaque attachment, whatever media type the artifact was
	// declared with: this endpoint shares an origin with the console, so a body a browser would
	// render must never be offered to one as a page. The declared type is catalogue metadata; it
	// travels in a header of its own, never as the Content-Type.
	hdr.Set("Content-Type", downloadContentType)
	hdr.Set("Content-Disposition", `attachment; filename="`+attachmentName(artifactToken, target.Artifact.Version)+`"`)
	hdr.Set(MediaTypeHeader, servedMediaType(target.Artifact.MediaType))
	hdr.Set("Content-Length", strconv.FormatInt(length, 10))
	status := http.StatusOK
	if partial {
		status = http.StatusPartialContent
		hdr.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, size))
	}
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		h.metrics.result(ResultServed)
		return
	}
	sent := h.stream(w, body, length, hardDeadline)
	h.metrics.sent(sent)
	if sent == length {
		h.metrics.result(ResultServed)
	} else {
		h.metrics.result(ResultAborted)
	}
}

// resolveDownload resolves a verified capability or writes the corresponding refusal.
func (h *Handler) resolveDownload(w http.ResponseWriter, ctx context.Context, c *model.Capability) *model.DownloadTarget {
	target, err := h.api.ResolveDownload(ctx, c)
	switch {
	case err == nil:
		return target
	case errors.Is(err, model.ErrDownloadStale):
		h.refuse(w, http.StatusForbidden, ResultStale, "download refused")
	case errors.Is(err, model.ErrDownloadDisabled):
		// A disabled device sees the same answer as for a stale grant.
		h.refuse(w, http.StatusForbidden, ResultDisabled, "download refused")
	case errors.Is(err, model.ErrDownloadGone):
		h.refuse(w, http.StatusGone, ResultGone, "the artifact is no longer available")
	default:
		log.Error().Err(err).Str("artifact", c.ArtifactTok).Msg("resolving a download failed")
		h.refuse(w, http.StatusInternalServerError, ResultError, "internal error")
	}
	return nil
}

// refuse answers a refusal with a short plain-text body and counts it. Nothing of the artifact has
// been read by the time it is called.
func (h *Handler) refuse(w http.ResponseWriter, status int, result, msg string) {
	h.metrics.result(result)
	setInertHeaders(w.Header())
	http.Error(w, msg, status)
}

const (
	// downloadContentType is the only Content-Type a download is ever served with.
	downloadContentType = "application/octet-stream"
	// MediaTypeHeader carries the artifact's declared media type, for a client that wants it.
	MediaTypeHeader = "X-DeviceChain-Artifact-Media-Type"
	// contentSecurityPolicy forbids a browser from running or loading anything from a response
	// of this endpoint, should it ever be shown one in place of saving it.
	contentSecurityPolicy = "sandbox; default-src 'none'"
	// maxAttachmentName bounds the suggested filename.
	maxAttachmentName = 128
)

// setInertHeaders sets the headers every response of this endpoint carries, refusals included: no
// caching, no sniffing, and a policy under which nothing in the body can run.
func setInertHeaders(hdr http.Header) {
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Content-Security-Policy", contentSecurityPolicy)
}

// attachmentName derives the suggested filename of a download from the artifact token (already
// held to the token grammar) and its version. The version is tenant text, so every byte outside
// [A-Za-z0-9._-] becomes '_': the result can carry no quote, separator, path or control character,
// and is plain ASCII. A name that would start with a dot is prefixed, so it is never hidden or
// relative; trailing dots are dropped, since Windows strips them on save and a name made only of
// them would otherwise collapse; and a name whose stem is a reserved Windows device name (CON,
// NUL, COM1 and the rest, with or without an extension) has its stem suffixed with '_', so it
// saves as a file rather than naming a device.
func attachmentName(token, version string) string {
	var b strings.Builder
	write := func(s string) {
		for i := 0; i < len(s) && b.Len() < maxAttachmentName; i++ {
			c := s[i]
			switch {
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
				b.WriteByte(c)
			default:
				b.WriteByte('_')
			}
		}
	}
	write(token)
	if version != "" && version != token {
		if b.Len() > 0 {
			write("-")
		}
		write(version)
	}
	name := b.String()
	if name == "" || name[0] == '.' {
		name = "artifact" + name
	}
	if stem, rest, dotted := strings.Cut(name, "."); reservedDeviceName(stem) {
		name = stem + "_"
		if dotted {
			name += "." + rest
		}
	}
	if len(name) > maxAttachmentName {
		name = name[:maxAttachmentName]
	}
	// The name starts with a byte other than '.', so trimming can never empty it.
	return strings.TrimRight(name, ". ")
}

// reservedDeviceName reports whether stem names a Windows device, case-insensitively. COM0 and
// LPT0 are included: current Windows releases reserve them too.
func reservedDeviceName(stem string) bool {
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) == 4 && stem[3] >= '0' && stem[3] <= '9' {
		switch strings.ToUpper(stem[:3]) {
		case "COM", "LPT":
			return true
		}
	}
	return false
}

// servedMediaType is the value of the media-type header for a stored declared type. Declaration
// admits only printable ASCII, but an artifact declared before that rule may hold any other text;
// such a type is answered as application/octet-stream rather than refusing the download or
// putting bytes outside the header grammar on the wire.
func servedMediaType(mt string) string {
	if mt == "" || !model.IsPrintableASCII(mt) {
		return downloadContentType
	}
	return mt
}

// stream copies exactly length bytes from body to w, re-arming the write deadline on every chunk. It
// returns how many bytes it wrote. A short body (an object truncated under us) ends the response
// early, which net/http turns into a closed connection, because Content-Length was promised: the
// client sees a failed transfer, never a silently short artifact.
func (h *Handler) stream(w http.ResponseWriter, body io.Reader, length int64, hardDeadline time.Time) int64 {
	rc := http.NewResponseController(w)
	buf := make([]byte, chunkSize)
	var sent int64
	idle := 0
	deadline := time.Now().Add(h.window(length))
	if !hardDeadline.IsZero() && hardDeadline.Before(deadline) {
		deadline = hardDeadline
	}
	for sent < length {
		now := time.Now()
		if !now.Before(deadline) {
			log.Warn().Int64("sent", sent).Int64("length", length).Msg("an artifact download ran past its window and was cut")
			return sent
		}
		wd := now.Add(h.idle)
		if wd.After(deadline) {
			wd = deadline
		}
		_ = rc.SetWriteDeadline(wd)
		n := int64(len(buf))
		if rem := length - sent; rem < n {
			n = rem
		}
		got, err := body.Read(buf[:n])
		if !hardDeadline.IsZero() && downloadWindowEnded(hardDeadline) {
			return sent
		}
		if got > 0 {
			idle = 0
			wrote, werr := w.Write(buf[:got])
			sent += int64(wrote)
			if werr != nil {
				return sent
			}
		} else if idle++; idle > maxEmptyReads {
			// A reader that keeps returning nothing without an error would loop for ever.
			return sent
		}
		if err != nil {
			if err != io.EOF {
				log.Warn().Err(err).Int64("sent", sent).Int64("length", length).Msg("reading an artifact object failed mid-download")
			}
			break
		}
	}
	if hardDeadline.IsZero() {
		_ = rc.SetWriteDeadline(time.Time{})
	}
	return sent
}

func downloadWindowEnded(deadline time.Time) bool {
	now := time.Now()
	return !now.Before(deadline) || !now.Round(0).Before(deadline.Round(0))
}

// errUnsatisfiable is a range the artifact cannot serve.
var errUnsatisfiable = errors.New("the requested range cannot be satisfied")

// resolveRange decides which window of an object of the given size to serve. No Range header (or
// an If-Range that does not match the ETag, or a range unit this server does not know) is the whole
// object. Exactly one `bytes=` range is honoured; several, a malformed one, or one that starts at
// or past the end is unsatisfiable.
func resolveRange(r *http.Request, size int64, etag string) (start, length int64, partial bool, err error) {
	whole := func() (int64, int64, bool, error) { return 0, size, false, nil }
	spec := r.Header.Get("Range")
	if spec == "" {
		return whole()
	}
	if ir := r.Header.Get("If-Range"); ir != "" && ir != etag {
		return whole()
	}
	unit, rest, ok := strings.Cut(spec, "=")
	if !ok || !strings.EqualFold(strings.TrimSpace(unit), "bytes") {
		return whole()
	}
	rest = strings.TrimSpace(rest)
	if rest == "" || strings.Contains(rest, ",") {
		return 0, 0, false, errUnsatisfiable
	}
	first, last, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, 0, false, errUnsatisfiable
	}
	first, last = strings.TrimSpace(first), strings.TrimSpace(last)
	switch {
	case first == "":
		// A suffix: the last n bytes.
		n, perr := strconv.ParseInt(last, 10, 64)
		if perr != nil || n <= 0 || size == 0 {
			return 0, 0, false, errUnsatisfiable
		}
		if n > size {
			n = size
		}
		return size - n, n, true, nil
	default:
		s, perr := strconv.ParseInt(first, 10, 64)
		if perr != nil || s < 0 || s >= size {
			return 0, 0, false, errUnsatisfiable
		}
		e := size - 1
		if last != "" {
			v, perr := strconv.ParseInt(last, 10, 64)
			if perr != nil || v < s {
				return 0, 0, false, errUnsatisfiable
			}
			if v < e {
				e = v
			}
		}
		return s, e - s + 1, true, nil
	}
}
