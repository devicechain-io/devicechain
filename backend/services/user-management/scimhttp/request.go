// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/scim"
	"github.com/google/uuid"
)

func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	if r.ContentLength > limit {
		return nil, scim.ErrTooLarge
	}
	if len(r.Header.Values("Content-Encoding")) != 0 || len(r.Header.Values("Content-Type")) != 1 {
		return nil, scim.ErrMedia
	}
	typ, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/scim+json" && typ != "application/json" {
		return nil, scim.ErrMedia
	}
	for k, v := range params {
		if k != "charset" || !strings.EqualFold(v, "utf-8") {
			return nil, scim.ErrMedia
		}
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var over *http.MaxBytesError
		if errors.As(err, &over) {
			return nil, scim.ErrTooLarge
		}
		return nil, scim.ErrSyntax
	}
	return data, nil
}

func (rt route) resourceRequest(w http.ResponseWriter, r *http.Request, s session) error {
	var match string
	var err error
	if rt.id != "" && r.Method != "GET" {
		if values := r.Header.Values("If-Match"); len(values) > 0 {
			if len(values) != 1 || values[0] == "" {
				return scim.ErrSyntax
			}
			if match, err = scim.ReadIfMatch(values[0]); err != nil {
				return err
			}
		}
	}
	var body []byte
	if r.Method != "GET" && r.Method != "DELETE" {
		limit := int64(identity.MaxSmallBodyBytes)
		if rt.resource == "Groups" {
			limit = scim.MaxGroupBody
		}
		if body, err = readBody(w, r, limit); err != nil {
			return err
		}
	}
	if rt.resource == "Groups" {
		return s.group(w, r, rt.id, match, body)
	}
	return s.user(w, r, rt.id, match, body)
}

// query is what the address asks for: attributes on every request, the rest on a list.
type query struct {
	projection   scim.Projection
	filter       iam.ScimFilter
	start, count int
}

func readQuery(r *http.Request, kind string, list bool) (query, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return query{}, scim.ErrValue
	}
	p, err := scim.ReadProjection(kind, q)
	if err != nil {
		return query{}, err
	}
	out := query{projection: p, start: 1, count: 100}
	for key, values := range q {
		if len(values) != 1 {
			return query{}, scim.ErrValue
		}
		if key == "attributes" || key == "excludedAttributes" {
			continue
		}
		if !list {
			return query{}, scim.ErrValue
		}
		switch key {
		case "filter":
			terms, err := scim.ReadFilter(kind, values[0])
			if err != nil {
				return query{}, err
			}
			for _, term := range terms {
				out.filter = append(out.filter, iam.ScimPredicate{Attribute: term.Field, Value: term.Value})
			}
		case "startIndex", "count":
			n, err := strconv.Atoi(values[0])
			if err != nil {
				return query{}, scim.ErrValue
			}
			if key == "startIndex" {
				out.start = n
			} else {
				out.count = n
			}
		default:
			return query{}, scim.ErrValue
		}
	}
	out.start, out.count = scim.Page(out.start, out.count)
	return out, nil
}

const errMethod = scim.Error("method")

// logFailure logs what kind of error it was and never its text, which can hold a person's data. The
// caller gets the id the line is found by.
func logFailure(w http.ResponseWriter, err error) {
	for next := errors.Unwrap(err); next != nil; next = errors.Unwrap(err) {
		err = next
	}
	id := uuid.NewString()
	w.Header().Set("X-Request-Id", id)
	slog.Error("SCIM request failed", "request_id", id, "error_type", fmt.Sprintf("%T", err))
}

func writeError(w http.ResponseWriter, err error, conditional bool) {
	if errors.Is(err, ErrDenied) {
		// The same answer as every other refusal of a bearer.
		w.Header().Del("Content-Type")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var kind scim.Error
	errors.As(err, &kind)
	doc := scim.WriteError(kind)
	switch {
	case errors.Is(err, errMethod):
		doc["status"], doc["detail"] = "405", "Method not allowed."
	case errors.Is(err, ErrVersion) && conditional:
		doc = scim.WriteError(scim.ErrPrecondition)
	case errors.Is(err, ErrVersion):
		doc["status"], doc["detail"] = "409", "Resource changed."
	case kind == scim.ErrThrottled:
		w.Header().Set("Retry-After", "1")
	case doc["status"] == "500":
		logFailure(w, err)
	case doc["status"] == "503":
		logFailure(w, err)
		w.Header().Set("Retry-After", "5")
	}
	status, _ := strconv.Atoi(doc["status"].(string))
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(doc)
}
