// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package diagnostics

import (
	"net/http"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"gorm.io/gorm"
)

// AdmitCrash takes the tenant and device from the route and proof only
// from the header. A refusal must precede reading any of the upload.
func AdmitCrash(api *model.Api, r *http.Request, tenant, device string, expected *model.DiagnosticIdentity,
	accept func(*gorm.DB, model.DiagnosticIdentity) error) error {
	bearer, ok := crashBearer(r.Header)
	if !ok || api == nil {
		return auth.ErrForbidden
	}
	return api.AdmitCrash(r.Context(), tenant, device, bearer, expected, accept)
}

func crashBearer(h http.Header) (string, bool) {
	if len(h.Values("Authorization")) != 1 {
		return "", false
	}
	return auth.BearerToken(h)
}
