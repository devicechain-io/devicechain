// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

const ao4StoreDown = "claim store down"

func ao4Evidence(t *testing.T, api *Api, state string) *fakeEvidence {
	t.Helper()
	reader := watchEvidence(t, api, state)
	if state == ao4StoreDown {
		reader.answer = func(evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{}, errors.New("claim store query failed")
		}
	}
	return reader
}

func requireAO4Evidence(t *testing.T, rows []Command, state string) {
	t.Helper()
	for i := range rows {
		if state == ao4StoreDown {
			requireNoEvidence(t, &rows[i])
		} else {
			requireEvidence(t, &rows[i], state, 7)
		}
	}
}

// These entry points derive distinct writer, effect kind and evidence path
// values before reaching the single or batch insert. Compare what each writes,
// including the business result returned through the existing API.
func TestAO4EnqueueEntryPointsAreInert(t *testing.T) {
	type scenario struct {
		name, path string
		setup      func(*testing.T) (*Api, func() ([]Command, any))
	}
	for _, tc := range []scenario{
		{"single command", evidencePathSingle, func(t *testing.T) (*Api, func() ([]Command, any)) {
			api := newTestApi(t)
			ctx := core.WithTenant(context.Background(), "A")
			return api, func() ([]Command, any) {
				cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{
					Token: "one", DeviceToken: "d", Name: "reboot", Payload: ptr(`{"delay":5}`),
				})
				require.NoError(t, err)
				return []Command{*commandRow(t, api, ctx, cmd.Token)}, comparable(*cmd)
			}
		}},
		{"REACT send-command", evidencePathSingle, func(t *testing.T) (*Api, func() ([]Command, any)) {
			api := newTestApi(t)
			ctx := as(core.WithTenant(context.Background(), "A"), serviceSubjectClaims())
			return api, func() ([]Command, any) {
				req := &CommandCreateRequest{Token: "react-cmd", DeviceToken: "d", Name: "reboot",
					Payload: ptr(`{"delay":5}`), Cause: ruleCause()}
				created, err := api.CreateCommand(ctx, req)
				require.NoError(t, err)
				replay, err := api.CreateCommand(ctx, req)
				require.NoError(t, err)
				require.Equal(t, created.ID, replay.ID)
				return []Command{*commandRow(t, api, ctx, created.Token)}, comparable(*replay)
			}
		}},
		{"batch", evidencePathBatch, func(t *testing.T) (*Api, func() ([]Command, any)) {
			api := newBatchTestApi(t)
			ctx := core.WithTenant(context.Background(), "A")
			return api, func() ([]Command, any) {
				req := batchRequest("batch", deviceTokens(2))
				req.Payload = ptr(`{"delay":5}`)
				batch, err := api.CreateCommandBatch(ctx, req)
				require.NoError(t, err)
				require.Equal(t, 2, batch.Accepted)
				require.Nil(t, batch.Refusals)
				var rows []Command
				for _, row := range commandsOf(t, api, ctx, batch.Token) {
					rows = append(rows, *row)
				}
				return rows, []int{batch.Accepted, batch.Resolved}
			}
		}},
		{"batch retry", evidencePathRetry, func(t *testing.T) (*Api, func() ([]Command, any)) {
			f := newRetryFixture(t)
			return f.api, func() ([]Command, any) {
				_, rejected := f.retry("invalid", false, true, "pump-0001", "pump-0002", "pump-0004")
				require.Error(t, rejected)
				batch, err := f.retry("retry", false, true, "pump-0001", "pump-0002")
				require.NoError(t, err)
				require.Equal(t, 2, batch.Accepted)
				require.Nil(t, batch.Refusals)
				var rows []Command
				for _, c := range commandsOf(t, f.api, f.ctx, batch.Token) {
					rows = append(rows, *c)
				}
				return rows, []any{batch.Accepted, batch.Resolved, rejected.Error()}
			}
		}},
		{"campaign fire", evidencePathCampaign, func(t *testing.T) (*Api, func() ([]Command, any)) {
			api := newCampaignTestApi(t)
			api.ServiceWriter = "service:command-delivery"
			api.GroupTargetResolver = &pagingResolver{members: []string{"a", "b"}}
			person := as(tenantCtx(), personClaims())
			_, err := api.CreateCampaign(person, cronRequest("nightly", "0 20 * * *"))
			require.NoError(t, err)
			return api, func() ([]Command, any) {
				tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
				tick(t, api, at("2026-06-22T00:00:30Z"), "fire")
				var rows []Command
				require.NoError(t, api.RDB.DB(tenantCtx()).Order("id").Find(&rows).Error)
				require.Len(t, rows, 2)
				var states []string
				require.NoError(t, api.RDB.DB(tenantCtx()).Model(&CampaignElement{}).Order("id").Pluck("status", &states).Error)
				require.Contains(t, states, string(ElementDispatched))
				return rows, states
			}
		}},
		{"campaign retry", evidencePathRetry, func(t *testing.T) (*Api, func() ([]Command, any)) {
			api := newCampaignTestApi(t)
			ctx := tenantCtx()
			api.GroupTargetResolver = &pagingResolver{members: []string{"d"}}
			_, err := api.CreateCampaign(ctx, cronRequest("nightly", "0 20 * * *"))
			require.NoError(t, err)
			tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
			tick(t, api, at("2026-06-22T00:00:30Z"), "fire")
			cycles, err := api.CampaignCycles(ctx, "nightly", 5)
			require.NoError(t, err)
			require.Len(t, cycles, 2)
			key := cycles[len(cycles)-1].CycleKey
			require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("device_token = ?", "d").Updates(
				map[string]any{"status": CommandFailed.String(), "outcome": OutcomeRejected.String()}).Error)
			return api, func() ([]Command, any) {
				result, err := api.RetryCampaignFailed(ctx, "nightly", key, false)
				require.NoError(t, err)
				require.Equal(t, 1, result.Retried)
				require.Len(t, result.Batches, 1)
				var rows []Command
				require.NoError(t, api.RDB.DB(ctx).Where("status = ?", CommandQueued.String()).Order("id").Find(&rows).Error)
				require.Len(t, rows, 1)
				return rows, []int{result.Retried, result.Held}
			}
		}},
		{"MCP proposal execution", evidencePathProposal, func(t *testing.T) (*Api, func() ([]Command, any)) {
			r := newCommandRig(t)
			req := commandReq("one")
			req.Payload = ptr(`{"delay":5}`)
			p := r.propose(t, req).Proposal
			return r.api, func() ([]Command, any) {
				done, err := r.approve(p)
				require.NoError(t, err)
				require.Equal(t, "EXECUTED", done.State)
				rows := r.commands(t)
				require.Len(t, rows, 1)
				require.Equal(t, p.EffectToken, rows[0].Token)
				require.Equal(t, p.Token, rows[0].ProposalToken.String)
				rows[0].Token, rows[0].ProposalToken.String = "<effect>", "<proposal>"
				return rows, done.State
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(t *testing.T, state string) []any {
				api, effect := tc.setup(t)
				reader := ao4Evidence(t, api, state)
				metrics := observableEvidenceMetrics()
				api.ControlEvidenceMetrics = metrics
				rows, result := effect()
				require.NotEmpty(t, rows)
				require.Len(t, reader.asked(), 1)
				requireAO4Evidence(t, rows, state)
				label := evidenceRecorded
				if state == ao4StoreDown {
					label = evidenceUnavailable
				}
				require.Equal(t, float64(len(rows)), counterValue(t, metrics.devices, tc.path, label))
				for i := range rows {
					require.Equal(t, CommandQueued.String(), rows[i].Status)
					rows[i] = comparable(rows[i])
				}
				return []any{result, rows}
			}
			baseline := run(t, string(control.OutcomeAdmitted))
			for _, state := range []string{control.CodeControlHold, ao4StoreDown} {
				t.Run(state, func(t *testing.T) { require.Equal(t, baseline, run(t, state)) })
			}
		})
	}
}

func TestAO4TransportDrainConfirmAndPullAreInert(t *testing.T) {
	for _, path := range []string{"drain and confirm", "pull and reclaim"} {
		t.Run(path, func(t *testing.T) {
			run := func(t *testing.T, state, atDispatch string) []Command {
				api, ctx := pullApi(t)
				if path == "drain and confirm" {
					api.PullChannels = nil
				}
				ao4Evidence(t, api, state)
				for _, name := range []string{"first", "second"} {
					created, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: name, DeviceToken: "d", Name: "reboot",
						Payload: ptr(`{"step":"` + name + `"}`)})
					require.NoError(t, err)
					requireAO4Evidence(t, []Command{*commandRow(t, api, ctx, name)}, state)
					if path == "drain and confirm" {
						held, err := api.HoldCommand(ctx, created.ID)
						require.NoError(t, err)
						require.True(t, held)
					}
				}
				// A newly placed hold or a newly failing store must also be inert for
				// rows already queued with a different observation.
				reader := ao4Evidence(t, api, atDispatch)
				var sent []Command
				if path == "drain and confirm" {
					drain, err := api.DrainableCommands(ctx, "d", 2)
					require.NoError(t, err)
					require.Len(t, drain, 2)
					for _, c := range drain {
						nonce, won, err := api.MarkSentByToken(ctx, c.Token)
						require.NoError(t, err)
						require.True(t, won)
						confirmed, won, err := api.ConfirmDispatch(ctx, c.Token, nonce)
						require.NoError(t, err)
						require.True(t, won)
						require.NotEmpty(t, confirmed)
						require.NotEqual(t, nonce, confirmed)
						_, again, err := api.ConfirmDispatch(ctx, c.Token, nonce)
						require.NoError(t, err)
						require.False(t, again)
						sent = append(sent, *commandRow(t, api, ctx, c.Token))
					}
				} else {
					for attempt := 1; attempt <= 2; attempt++ {
						pulled, err := api.PullCommands(ctx, "d", 2)
						require.NoError(t, err)
						require.Len(t, pulled, 2)
						for _, p := range pulled {
							require.Equal(t, attempt, p.Attempt)
							require.NotEmpty(t, p.Command.DispatchNonce.String)
							sent = append(sent, *p.Command)
							ageSent(t, api, ctx, p.Command.Token, 2*PullAckWait)
						}
					}
				}
				require.Empty(t, reader.asked(), "dispatch must complete without waiting for claim reads")
				requireAO4Evidence(t, sent, state)
				for i := range sent {
					require.Equal(t, []string{"first", "second"}[i%2], sent[i].Token)
					require.Equal(t, CommandSent.String(), sent[i].Status)
					sent[i] = comparable(sent[i])
				}
				return sent
			}
			admitted := string(control.OutcomeAdmitted)
			baseline := run(t, admitted, admitted)
			for _, state := range []string{control.CodeControlHold, ao4StoreDown} {
				t.Run(state, func(t *testing.T) {
					require.Equal(t, baseline, run(t, state, state))
					require.Equal(t, baseline, run(t, admitted, state))
				})
			}
		})
	}
}
