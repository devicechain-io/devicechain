// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A token named twice is asked once: the owner is not sent a repeat, and the one answer is not
// counted as two.
func TestUnitBatchAsksForEachTokenOnce(t *testing.T) {
	var asked [][]string
	dm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Variables struct {
				DeviceTokens []string `json:"deviceTokens"`
			} `json:"variables"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		asked = append(asked, req.Variables.DeviceTokens)
		_, _ = w.Write([]byte(`{"data":{"validateCommandUnits":[{"deviceToken":"a","allowed":false,"code":"X","reason":"no","unit":{"tenant":"acme","deviceId":"17","generation":"0","anchors":[]}},{"deviceToken":"b","allowed":true,"unit":{"tenant":"acme","deviceId":"17","generation":"0","anchors":[]}}]}}`))
	}))
	defer dm.Close()
	refusals, units, err := NewEnqueueValidator(newSvcClient(t), dm.URL).ValidateUnitEnqueueBatch(batchCtx(), []string{"a", "b", "a", "b", "a"}, "reboot", nil)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"a", "b"}}, asked)
	require.Len(t, refusals, 1)
	require.Len(t, units, 2, "a refused device keeps its resolved unit: a campaign judges it by that identity")
}

// A refusal that arrives without a reason still carries one, in the single and the batch path.
func TestUnitRefusalWithoutAReasonKeepsTheFallback(t *testing.T) {
	dm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"validateCommandUnits":[{"deviceToken":"dev","allowed":false,"code":"X","reason":"","unit":{"tenant":"acme","deviceId":"17","generation":"0","anchors":[]}}]}}`))
	}))
	defer dm.Close()
	v := NewEnqueueValidator(newSvcClient(t), dm.URL)
	_, err := v.ValidateUnitEnqueue(batchCtx(), "dev", "reboot", nil)
	var rejected *model.EnqueueRejected
	require.ErrorAs(t, err, &rejected)
	assert.Equal(t, "command is not valid for this device", rejected.Reason)
	refusals, _, batchErr := v.ValidateUnitEnqueueBatch(batchCtx(), []string{"dev"}, "reboot", nil)
	require.NoError(t, batchErr)
	require.Len(t, refusals, 1)
	assert.Equal(t, "command is not valid for this device", refusals[0].Reason)
}
