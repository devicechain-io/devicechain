// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/rs/zerolog/log"
)

// shortAccessTokenAuthentications counts authentications by an ACCESS_TOKEN shorter than
// credential.MinAccessTokenBytes. A write that chooses a new token can no longer set one, so
// every count is a token stored before the floor existed or one a device already carried when
// its factory credentials were imported. It keeps working; the count and the warning are there
// so an operator finds and rotates it. Not labelled by tenant or device: the warning names them.
var shortAccessTokenAuthentications = promauto.NewCounter(prometheus.CounterOpts{
	Name: "device_credential_short_access_token_authentications_total",
	Help: "Device authentications by an access token shorter than the minimum a credential may be set to; rotate these credentials.",
})

// accessTokenBelowFloor reports whether a presented access token is shorter than the floor a
// write holds a new one to. It is only a length test: it is not what refuses a write.
func accessTokenBelowFloor(token string) bool {
	return len(token) < credential.MinAccessTokenBytes
}

// noteShortAccessToken counts and warns about an access token that authenticated although
// it is below the floor. It never logs the token, only where the credential lives.
func noteShortAccessToken(cred *DeviceCredential, token string) {
	if !accessTokenBelowFloor(token) {
		return
	}
	shortAccessTokenAuthentications.Inc()
	log.Warn().
		Str("tenant", cred.TenantId).
		Uint("credential", cred.ID).
		Int("tokenBytes", len(token)).
		Int("minimumBytes", credential.MinAccessTokenBytes).
		Msg("A device authenticated with an access token shorter than the minimum; rotate this credential")
}
