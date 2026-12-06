// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The OLD POD of TestTheFeedServesAPreviousReleasesWriterDuringTheRoll (feed_roll_integration_test.go).
//
// This file is not compiled in this tree: it lives under testdata. The roll test copies it into a
// git worktree of the PREVIOUS release's automation/model package and runs it there, so every write
// below is made by that release's code, as that release's serving pod would make it: the runtime
// role, verify-only, against a database the NEW release's migration job has already migrated. It
// uses only the package's own test helpers, which is what lets one file speak to both trees.
//
// It takes its whole job from the environment, so the roll test stays the one place that decides
// what happens. DC_ROLL_OPS is a comma-separated list, run in order:
//
//	create            create the intent DC_ROLL_TOKEN in tenant acme
//	publish           publish its draft
//	suspend, resume, retire
//	eval:K=C+K=C      claim one evaluation and complete it with these journal events (kind=code)
package model

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func TestRollWriterProbe(t *testing.T) {
	env := func(k string) string {
		v := os.Getenv(k)
		require.NotEmpty(t, v, "the roll test must set %s", k)
		return v
	}
	port, err := strconv.Atoi(env("DC_ROLL_PGPORT"))
	require.NoError(t, err)
	f := &pgFixture{t: t, host: env("DC_ROLL_PGHOST"), port: port, instance: env("DC_ROLL_INSTANCE"), role: env("DC_ROLL_ROLE")}
	api := NewApi(f.serve(), newStoreSeam())
	ctx := tenantCtx(tenantA)
	token := env("DC_ROLL_TOKEN")
	for _, op := range strings.Split(env("DC_ROLL_OPS"), ",") {
		name, arg, _ := strings.Cut(op, ":")
		switch name {
		case "create":
			create(t, api, tenantA, token, spec{})
		case "publish":
			in, err := api.IntentByToken(ctx, token)
			require.NoError(t, err)
			mustPublish(t, api, tenantA, in)
		case "suspend":
			_, err := api.Suspend(ctx, token, nil, person)
			require.NoError(t, err)
		case "resume":
			_, err := api.Resume(ctx, token, person)
			require.NoError(t, err)
		case "retire":
			_, err := api.Retire(ctx, token, person)
			require.NoError(t, err)
		case "eval":
			in, err := api.IntentByToken(ctx, token)
			require.NoError(t, err)
			done := outcome(intent.OutcomeDependencyFailure)
			for _, ev := range strings.Split(arg, "+") {
				kind, code, ok := strings.Cut(ev, "=")
				require.True(t, ok, "event %q is not kind=code", ev)
				done.Events = append(done.Events, CompletionEvent{Kind: kind, Code: code})
			}
			res, err := api.CompleteEvaluation(ctx, mustAcquire(t, api, tenantA, int64(in.ID)), done)
			require.NoError(t, err)
			require.False(t, res.EpochMoved, "the old pod's evaluation must land in the current epoch")
		default:
			t.Fatalf("unknown roll op %q", op)
		}
		t.Logf("roll writer: %s done", op)
	}
}
