// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package scimhttp serves the authenticated SCIM endpoint.
package scimhttp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/scim"
)

// Service returns the authenticated directory. Resource operations must repeat
// authorization inside their snapshot or write transaction after upload.
// Return wrapped scim.Error values for known failures and ErrDenied on revocation.
// ErrDenied alone answers "not found"; an outage must never be returned as one.
type Service interface {
	Authenticate(ctx context.Context, raw string) (uint, error)
}

var (
	ErrDenied  = errors.New("admission refused")
	ErrVersion = errors.New("version changed")
)

const (
	prefix                  = "/scim/v2/"
	sourceRate, sourceBurst = 20, 40
	globalRate, globalBurst = 100, 200
	readRate, readBurst     = 30, 60
	writeRate, writeBurst   = 10, 20
	maxKeys                 = 10000
)

type handler struct {
	service                       Service
	base                          string
	trusted                       []netip.Prefix
	source, global, reads, writes *sourcelimit.Limiter
}

// New takes the public service URL including any ingress prefix, e.g.
// https://example.org/api/user-management. A nil service disables all routes.
func New(service Service, publicBase string, trusted []netip.Prefix) http.Handler {
	return identity.RequestDeadlines(newHandler(service, publicBase, trusted))
}

func newHandler(service Service, publicBase string, trusted []netip.Prefix, opts ...sourcelimit.Option) *handler {
	bucket := func(rate, burst, keys int) *sourcelimit.Limiter {
		return sourcelimit.Must(sourcelimit.Limits{Every: time.Second / time.Duration(rate), Burst: burst, MaxKeys: keys}, opts...)
	}
	return &handler{
		service: service, base: strings.TrimRight(publicBase, "/") + prefix, trusted: trusted,
		source: bucket(sourceRate, sourceBurst, maxKeys), global: bucket(globalRate, globalBurst, 1),
		reads: bucket(readRate, readBurst, maxKeys), writes: bucket(writeRate, writeBurst, maxKeys),
	}
}

type route struct {
	directory, resource, id, allow string
}

func parseRoute(u *url.URL) (route, bool) {
	rest, ok := strings.CutPrefix(u.EscapedPath(), prefix)
	directory, tail, _ := strings.Cut(rest, "/")
	n, err := strconv.ParseUint(directory, 10, strconv.IntSize)
	if !ok || err != nil || n == 0 || directory[0] == '0' || strings.Contains(rest, "//") || strings.Contains(strings.ToLower(tail), "%2f") {
		return route{}, false
	}
	tail, err = url.PathUnescape(strings.TrimSuffix(tail, "/"))
	if err != nil || path.Clean("/"+tail) != "/"+tail || strings.ContainsRune(tail, 0) || strings.ContainsRune(tail, '\\') {
		return route{}, false
	}
	resource, id, item := strings.Cut(tail, "/")
	if strings.Contains(id, "/") || item && id == "" {
		return route{}, false
	}
	rt := route{directory, resource, id, "GET"}
	switch resource {
	case "Users", "Groups":
		switch id {
		case ".search":
			rt.allow = "POST"
		case "":
			rt.allow = "GET, POST"
		default:
			rt.allow = "GET, PUT, PATCH, DELETE"
		}
	case "Schemas", "schemas", "ResourceTypes":
	case "", "Me", "ServiceProviderConfig", "Bulk", ".search":
		if item {
			return route{}, false
		}
		if resource == "Bulk" || resource == ".search" {
			rt.allow = "POST"
		}
	default:
		return route{}, false
	}
	return rt, true
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rt, ok := parseRoute(r.URL)
	raw, bearer := auth.BearerToken(r.Header)
	_, shaped := iam.ScimTokenDirectory(raw)
	if !ok || h.service == nil || !bearer || len(r.Header.Values("Authorization")) != 1 ||
		!shaped || !strings.HasPrefix(raw, rt.directory+".") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	// Decided before any lookup, so it says nothing about a directory. Never "not found": a
	// provider could take that for "the person is gone", and any caller can fill these buckets.
	if !h.source.Allow(sourcelimit.SourceKey(graphql.TrustedSourceAddr(r, h.trusted))) || !h.global.Allow("") {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	admitted, err := h.service.Authenticate(r.Context(), raw)
	if err != nil && !errors.Is(err, ErrDenied) {
		// Nothing was decided. "Not found" could make a provider drop its people.
		logFailure(w, err)
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if err != nil || strconv.FormatUint(uint64(admitted), 10) != rt.directory {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/scim+json")
	limit := h.writes
	if r.Method == "GET" {
		limit = h.reads
	}
	if !limit.Allow(rt.directory) {
		writeError(w, scim.ErrThrottled, false)
		return
	}
	if !slices.Contains(strings.Split(rt.allow, ", "), r.Method) {
		w.Header().Set("Allow", rt.allow)
		writeError(w, errMethod, false)
		return
	}
	// Without a store, session.StoreService stays nil and the stored resources answer 501.
	s := session{raw: raw, directory: admitted, base: h.base + rt.directory}
	if store, ok := h.service.(*StoreService); ok {
		s.StoreService = store
	}
	if err := rt.dispatch(w, r, s); err != nil {
		writeError(w, err, r.Header.Get("If-Match") != "")
	}
}

func (rt route) dispatch(w http.ResponseWriter, r *http.Request, s session) error {
	base := s.base
	switch rt.resource {
	case "ServiceProviderConfig":
		return document(w, scim.ServiceProviderConfig(), base+"/ServiceProviderConfig")
	case "Schemas", "schemas":
		return discovery(w, scim.Schemas(), rt.id, base+"/Schemas")
	case "ResourceTypes":
		return discovery(w, scim.ResourceTypes(), rt.id, base+"/ResourceTypes")
	case "Users", "Groups":
		if rt.id != ".search" {
			s.base += "/" + rt.resource
			return rt.resourceRequest(w, r, s)
		}
	}
	return scim.ErrUnsupported
}

// The wire lists and their entries share the same private object type.
func discovery[T ~map[string]any](w http.ResponseWriter, list T, id, base string) error {
	for _, entry := range list["Resources"].([]T) {
		name := entry["id"].(string)
		location := base + "/" + url.PathEscape(name)
		if id == name {
			return document(w, entry, location)
		}
		entry["meta"] = map[string]string{"location": location}
	}
	if id != "" {
		return scim.ErrNotFound
	}
	return encode(w, list)
}

func document(w http.ResponseWriter, doc map[string]any, location string) error {
	doc["meta"] = map[string]string{"location": location}
	w.Header().Set("Location", location)
	return encode(w, doc)
}

// Discovery documents have no stored revision. Include absolute links in
// their representation tag. User and Group versions come from wire meta.
func encode(w http.ResponseWriter, doc map[string]any) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
	_, _ = w.Write(data)
	return nil
}
