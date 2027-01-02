// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package diagnostics

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"gorm.io/gorm"
)

// RegisterOffers installs only the device POST. Bound unauthenticated work by
// source and authenticated attempts by device, independently of accepted files.
func (s Storage) RegisterOffers(mux *http.ServeMux, instance string) {
	if !s.API.DiagnosticsPreview.CrashFiles {
		return
	}
	sources := sourcelimit.Must(sourcelimit.Limits{Burst: 32, Every: time.Second, MaxKeys: 4096})
	devices := sourcelimit.Must(sourcelimit.Limits{Burst: 8, Every: 30 * time.Second, MaxKeys: 4096})
	mux.HandleFunc("POST /"+instance+"/{tenant}/devices/{device}/diagnostics/offers", func(w http.ResponseWriter, r *http.Request) {
		if !s.API.DiagnosticsPreview.CrashFiles {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		tenant, device := r.PathValue("tenant"), r.PathValue("device")
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !sources.Allow(sourcelimit.SourceKey(host)) {
			http.Error(w, "rate_limited", http.StatusTooManyRequests)
			return
		}
		bearer, ok := crashBearer(r.Header)
		if !ok || core.ValidateToken(tenant) != nil || core.ValidateToken(device) != nil || r.URL.RawQuery != "" {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		ctx := core.WithTenant(r.Context(), tenant)
		var pin model.DiagnosticIdentity
		err := s.API.AdmitCrash(ctx, tenant, device, bearer, nil, func(_ *gorm.DB, id model.DiagnosticIdentity) error {
			pin = id
			return nil
		})
		if err != nil {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		if !devices.Allow(fmt.Sprintf("%s/%d", tenant, pin.DeviceID)) {
			http.Error(w, "rate_limited", http.StatusTooManyRequests)
			return
		}
		if !s.canReserve() {
			http.Error(w, "storage_unavailable", http.StatusServiceUnavailable)
			return
		}
		body := http.MaxBytesReader(w, r.Body, 4<<10)
		offer, err := decodeOffer(body)
		if err != nil {
			http.Error(w, "invalid_offer", http.StatusBadRequest)
			return
		}
		reply, err := s.API.OfferCrash(ctx, device, bearer, pin, offer, s.newAttempt(tenant, pin.CredentialID), s.Keys)
		switch {
		case errors.Is(err, model.ErrInvalidOffer):
			http.Error(w, "invalid_offer", http.StatusBadRequest)
		case errors.Is(err, model.ErrDiagnosticStale):
			http.Error(w, "offer_conflict", http.StatusConflict)
		case errors.Is(err, model.ErrDiagnosticLimit):
			http.Error(w, "quota_full", http.StatusTooManyRequests)
		case err != nil:
			http.Error(w, "refused", http.StatusUnauthorized)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(reply)
		}
	})
}

// Exact keys only. Decoding straight into a struct accepts case aliases
// and silently replaces the first value of a repeated field.
func decodeOffer(body io.Reader) (model.CrashOffer, error) {
	var o model.CrashOffer
	d := json.NewDecoder(body)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return o, model.ErrInvalidOffer
	}
	fields := map[string]any{"id": &o.ID, "kind": &o.Kind, "sizeBytes": &o.SizeBytes, "sha256": &o.SHA256}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return o, model.ErrInvalidOffer
		}
		delete(fields, key)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(fields) != 0 {
		return o, model.ErrInvalidOffer
	}
	if _, err := d.Token(); err != io.EOF {
		return o, model.ErrInvalidOffer
	}
	return o, nil
}
