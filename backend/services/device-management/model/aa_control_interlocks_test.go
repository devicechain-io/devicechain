// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func installInterlock(api *Api, device string) *control.Observation {
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3}
	obs := &control.Observation{Policy: stamp, Device: device, Fact: "idle", At: time.Now()}
	api.interlocks = func(*gorm.DB, string, string) (control.Interlock, *control.Observation, error) {
		return control.Interlock{Version: 1, Policy: stamp,
			Require: &control.Precondition{Fact: "idle", Want: true, MaxAge: time.Minute}}, obs, nil
	}
	return obs
}

func TestFleetInterlockBeforeEffect(t *testing.T) {
	e := claimsPost(t)
	obs := installInterlock(e.api, e.dev.Token)
	obs.At = time.Now().Add(-time.Hour)
	require.Equal(t, FleetPostRetry, e.post(t).Outcome)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
	obs.At = time.Now()
	require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: string(control.ReasonPreconditionFailed)}, e.post(t))
	require.False(t, e.reload(t).PostedRevision.Valid)
	_, found := attrOf(t, e)
	require.False(t, found)
}

func TestFleetInterlockAllowsFreshFact(t *testing.T) {
	e := claimsPost(t)
	installInterlock(e.api, e.dev.Token).Value = true
	require.Equal(t, FleetPosted, e.post(t).Outcome)
}
