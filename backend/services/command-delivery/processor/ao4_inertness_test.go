// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

type ao4SweepAPI struct{ *model.Api }

// The production advisory lock needs Postgres. Exercise the complete sweep
// body with the real SQLite command store and a won lock.
func (ao4SweepAPI) TrySweepLock(_ context.Context, pass func() error) (bool, error) {
	return true, pass()
}

type ao4DispatchReader struct {
	result string
	calls  int
}

func (r *ao4DispatchReader) ReadControlEvidence(_ context.Context, devices []string, _ string, _ model.ControlEffect) (model.ControlEvidenceAnswer, error) {
	r.calls++
	if r.result == "" {
		return model.ControlEvidenceAnswer{}, errors.New("claim store unreachable")
	}
	answer := model.ControlEvidenceAnswer{Evidence: make(map[string]model.ControlEvidence)}
	for _, device := range devices {
		answer.Evidence[device] = model.ControlEvidence{WouldRefuse: r.result, Generation: 7}
	}
	return answer, nil
}

func TestAO4PushDispatchIsInert(t *testing.T) {
	for _, path := range []string{"sweep", "nudge", "resume"} {
		t.Run(path, func(t *testing.T) {
			type published struct {
				device, key, body string
				headers           map[string]string
			}
			run := func(t *testing.T, outcome string) []published {
				api := realApi(t)
				ctx := core.WithTenant(context.Background(), "acme")
				reader := &ao4DispatchReader{result: outcome}
				api.ControlEvidence = reader
				tokens := []string{"first", "second"}
				if path == "nudge" {
					tokens = tokens[:1]
				}
				for _, token := range tokens {
					payload := `{"step":"` + token + `"}`
					cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: token, DeviceToken: "d", Name: "reboot", Payload: &payload})
					require.NoError(t, err)
					require.Equal(t, outcome != "", cmd.ControlWouldRefuse.Valid)
					require.Equal(t, outcome, cmd.ControlWouldRefuse.String)
					if path == "resume" {
						held, err := api.HoldCommand(ctx, cmd.ID)
						require.NoError(t, err)
						require.True(t, held)
					}
				}
				require.Equal(t, len(tokens), reader.calls)
				writer := &recordingWriter{}
				proc := procWith(ao4SweepAPI{api}, writer)
				switch path {
				case "sweep":
					require.NoError(t, proc.sweepLocked(ctx))
				case "nudge":
					proc.DrainDevice(ctx, "acme", "d")
				case "resume":
					require.NoError(t, proc.ResumeDevice(ctx, "acme", "d"))
				}
				require.Equal(t, len(tokens), reader.calls, "dispatch consulted the claim store")
				require.Len(t, writer.messages, len(tokens))
				var out []published
				for i, msg := range writer.messages {
					var env deliveryEnvelope
					require.NoError(t, json.Unmarshal(msg.Value, &env))
					require.Equal(t, tokens[i], env.Token)
					require.Equal(t, "d", env.DeviceToken)
					require.NotEmpty(t, env.DispatchNonce)
					rows, err := api.CommandsByToken(ctx, []string{env.Token})
					require.NoError(t, err)
					require.Len(t, rows, 1)
					require.Equal(t, model.CommandSent.String(), rows[0].Status)
					require.Equal(t, env.DispatchNonce, rows[0].DispatchNonce.String)
					env.DispatchNonce = "<nonce>"
					body, err := json.Marshal(env)
					require.NoError(t, err)
					out = append(out, published{writer.devices[i], string(msg.Key), string(body), msg.Headers})
				}
				return out
			}
			baseline := run(t, string(control.OutcomeAdmitted))
			for _, mode := range []struct{ name, result string }{{"held", control.CodeControlHold}, {"store down", ""}} {
				t.Run(mode.name, func(t *testing.T) { require.Equal(t, baseline, run(t, mode.result)) })
			}
		})
	}
}
