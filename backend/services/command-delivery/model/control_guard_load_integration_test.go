// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Lock order on the command tables for a tenant without an activation record,
// which is every tenant while enforcement is off:
//
//  1. the batch admission lock (per tenant, batch enqueue only);
//  2. the command_batches row (insert, cancel's stamp, a release's FOR SHARE);
//  3. command rows: new ones with their unique index entries, or claimed ones;
//  4. the owner fence, shared. The guard asks for it after the rows of a batch or
//     command insert are in, and on each update to SENT;
//  5. the usage stripe row, from the usage trigger. Each connection has its own,
//     so two writers never meet on it.
//
// A batch enqueue repeats 3 to 5 for its children while it holds 1, 2 and 4.
//
// The fence waits. An activation step takes its exclusive side as its first
// lock, then locks only activation, policy and verdict rows, which no writer
// here holds while it waits for the fence. So a step never waits for a writer
// behind it. New writers queue behind a waiting step, and the step waits for
// the writers ahead of it; those finish unless they need a row of a queued one.
// Only a batch takes new locks after the fence: its children, whose tokens come
// from its own new batch row. Cancel and expiry take no fence.
//
// A verdict write is a separate transaction. It takes one device lock, then
// that one verdict row, and locks no command row. No command write takes a
// device lock, so no statement ever holds two of them.
//
// The storm runs every one of those writers at once, with activation steps in
// between, and reads the server's own deadlock counter. The planted case makes
// a mistake the order rules out, and the same counter must then move.
func TestClaimsV20CDShadowWritersDoNotDeadlock(t *testing.T) {
	for name, plant := range map[string]string{
		"clean": "",
		"device lock inside a command update": `CREATE FUNCTION "command-delivery".plant() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_TABLE_NAME = 'commands' THEN
  PERFORM pg_sleep(0.005);
  PERFORM pg_advisory_xact_lock(hashtext(NEW.tenant_id), hashtext(NEW.device_token));
 ELSE
  PERFORM pg_sleep(0.005);
  PERFORM 1 FROM "command-delivery".commands WHERE id = NEW.command_id FOR UPDATE;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER zz_plant BEFORE UPDATE ON "command-delivery".commands FOR EACH ROW EXECUTE FUNCTION "command-delivery".plant();
CREATE TRIGGER zz_plant BEFORE INSERT ON "command-delivery".command_control_verdicts FOR EACH ROW EXECUTE FUNCTION "command-delivery".plant()`,
	} {
		t.Run(name, func(t *testing.T) {
			api := newPostgresApiOn(t, "dcclaimsorder"+fmt.Sprint(time.Now().UnixNano()))
			db := api.RDB.DB(core.WithSystemContext(t.Context()))
			if plant != "" {
				require.NoError(t, db.Exec(plant).Error)
			}
			deadlocks, errs := shadowWriterStorm(t, api)
			if plant != "" {
				require.Positive(t, deadlocks, "the storm must be able to see a deadlock")
				return
			}
			require.Zero(t, deadlocks)
			require.Empty(t, errs)
		})
	}
}

func shadowWriterStorm(t *testing.T, base *Api) (int64, []string) {
	t.Helper()
	const tenant, devices, rounds = "shadow", 24, 60
	ctx, cancel := context.WithTimeout(machineryCtx(core.WithTenant(t.Context(), tenant)), 2*time.Minute)
	defer cancel()
	sys := core.WithSystemContext(ctx)
	db := base.RDB.DB(sys)
	replicas := []*Api{base, batchLockReplica(t, base)}
	for _, api := range replicas {
		api.DefaultHeldCommandCeiling = 1 << 20
		api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
		t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	}
	key := dispatchTenantEpoch{tenant: tenant, known: true, placement: base.RDB.EvidencePlacementOf(ctx)}
	now := time.Now().UTC()
	floor := commandControlFloor{TenantId: tenant, PlacementEpoch: key.placement.Generation, Presence: "PRESENT",
		Generation: 1, ObservedAt: now, SyncedAt: &now}
	require.NoError(t, db.Create(&floor).Error)
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies (tenant_id,requested,effective,revision)
		VALUES (?,'INHERIT','SHADOW',1)`, tenant).Error)
	errStepDone := errors.New("roll the activation step back")

	// Every single-command path draws from the same few live rows, so they meet.
	pick := func() (Command, error) {
		var cmds []Command
		err := db.Where("tenant_id = ? AND status IN ?", tenant, claimableStatusStrings()).Order("id DESC").Limit(6).Find(&cmds).Error
		if err != nil || len(cmds) == 0 {
			return Command{}, err
		}
		return cmds[rand.N(len(cmds))], nil
	}
	soon := now.Add(time.Hour).Format(time.RFC3339)
	enqueue := func(api *Api, expires bool) (bool, error) {
		tokens := deviceTokens(devices)
		rand.Shuffle(len(tokens), func(i, j int) { tokens[i], tokens[j] = tokens[j], tokens[i] })
		req := batchRequest(uuid.NewString(), tokens)
		if expires {
			req.ExpiresAt = &soon
		}
		_, err := api.CreateCommandBatch(ctx, req)
		return err == nil, err
	}
	for range 4 {
		_, err := enqueue(base, true)
		require.NoError(t, err)
	}
	paths := map[string]func(*Api) (bool, error){
		"batch insert": func(api *Api) (bool, error) {
			time.Sleep(15 * time.Millisecond) // spread over the storm, so every path finds work
			return enqueue(api, rand.N(2) == 0)
		},
		"direct insert": func(api *Api) (bool, error) {
			_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: uuid.NewString(), DeviceToken: deviceTokens(devices)[rand.N(devices)], Name: "reboot"})
			return err == nil, err
		},
		"claim": func(api *Api) (bool, error) {
			cmd, err := pick()
			if err != nil || cmd.ID == 0 {
				return false, err
			}
			_, won, err := api.MarkSent(ctx, cmd.ID)
			return won, err
		},
		"verdict": func(api *Api) (bool, error) {
			cmd, err := pick()
			if err != nil || cmd.ID == 0 {
				return false, err
			}
			// The writer reports a lost race as false, so the counter judges it.
			read := time.Now().UTC()
			effect := dispatchControlEffect(cmd)
			return api.saveDispatchVerdict(ctx, key, cmd, floor, commandControlVerdict{TenantId: tenant, PlacementEpoch: floor.PlacementEpoch,
				CommandId: cmd.ID, Token: cmd.Token, CreatedAt: cmd.CreatedAt, Status: cmd.Status, DispatchNonce: cmd.DispatchNonce,
				Device: cmd.DeviceToken, Point: cmd.Name, Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
				Generation: 1, ReadAt: read, RefreshAfter: read.Add(time.Minute), Decision: control.Decision{}}), nil
		},
		"cancel batch": func(api *Api) (bool, error) {
			time.Sleep(20 * time.Millisecond)
			var batch CommandBatch
			if err := db.Where("tenant_id = ? AND cancelled_at IS NULL", tenant).Order("id").Limit(1).Find(&batch).Error; err != nil || batch.ID == 0 {
				return false, err
			}
			out, err := api.CancelCommandBatch(ctx, &batch)
			return err == nil && out.Cancelled > 0, err
		},
		"cancel one": func(api *Api) (bool, error) {
			cmd, err := pick()
			if err != nil || cmd.ID == 0 {
				return false, err
			}
			_, err = api.CancelCommand(ctx, cmd.Token)
			return err == nil, err
		},
		"activation step": func(api *Api) (bool, error) {
			time.Sleep(5 * time.Millisecond)
			// Every lock PREPARE and COMMIT take, in their order, then a rollback
			// so that the tenant stays in SHADOW for the other writers.
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error; err != nil {
					return err
				}
				if err := tx.Exec(`SELECT 1 FROM control_admission_policies WHERE tenant_id = ? FOR UPDATE`, tenant).Error; err != nil {
					return err
				}
				if err := tx.Exec(`INSERT INTO control_activation_stages VALUES (?,17,3)`, tenant).Error; err != nil {
					return err
				}
				if err := tx.Exec(`INSERT INTO control_activation_identities
					VALUES (?,1,0,0,0,17,3,'request','ENFORCE',sha256('binding'),'PREPARED',now(),NULL,NULL)`, tenant).Error; err != nil {
					return err
				}
				if err := tx.Exec(`UPDATE control_admission_policies SET revision = revision + 1 WHERE tenant_id = ?`, tenant).Error; err != nil {
					return err
				}
				if err := tx.Exec(`DELETE FROM command_control_verdicts WHERE tenant_id = ?`, tenant).Error; err != nil {
					return err
				}
				return errStepDone
			})
			if errors.Is(err, errStepDone) {
				return true, nil
			}
			return false, err
		},
		"expiry": func(api *Api) (bool, error) {
			time.Sleep(15 * time.Millisecond)
			n, _, err := api.ExpireStale(sys, time.Now().Add(2*time.Hour))
			return n > 0, err
		},
	}
	count := func() (n int64) {
		// Statistics are published when a session goes idle.
		time.Sleep(1200 * time.Millisecond)
		require.NoError(t, db.Raw("SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()").Scan(&n).Error)
		return n
	}
	before := count()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []string
	done := map[string]*atomic.Int64{}
	for name := range paths {
		done[name] = new(atomic.Int64)
	}
	for name, run := range paths {
		for _, api := range replicas {
			wg.Go(func() {
				for range rounds {
					ok, err := run(api)
					if err != nil {
						mu.Lock()
						errs = append(errs, name+": "+err.Error())
						mu.Unlock()
					}
					if ok {
						done[name].Add(1)
					}
				}
			})
		}
	}
	wg.Wait()
	for name, n := range done {
		t.Logf("%s: %d of %d", name, n.Load(), rounds*len(replicas))
		require.Positive(t, n.Load(), "%s never succeeded, so the storm did not exercise it", name)
	}
	return count() - before, errs
}

// BenchmarkClaimsV20CDShadowGuard prices the successor guard for a tenant with
// no activation record. "before" is the schema up to the owner migration, the
// previous release's guard; "after" is the whole chain. The two sides take
// turns, so a busy machine slows both, and the medians are compared. A statement
// runs in a transaction that rolls back, so every sample sees the same data; the
// batch call commits, equally on both sides. Run it with -benchtime 1x.
func BenchmarkClaimsV20CDShadowGuard(b *testing.B) {
	const seed = `INSERT INTO "command-delivery".commands (tenant_id,token,name,status,device_token,created_at,origin_class)
 SELECT 't'||(n%50),'c'||n,'reboot','QUEUED','pump-'||(n%2000),now(),'MANUAL' FROM generate_series(1,100000) n;
INSERT INTO "command-delivery".control_admission_policies (tenant_id,requested,effective,revision)
 SELECT 't'||n,'INHERIT','SHADOW',1 FROM generate_series(0,49) n;
ANALYZE`
	ops := []struct{ name, sql string }{
		{"insert-1", `INSERT INTO "command-delivery".commands (tenant_id,token,name,status,device_token,created_at,origin_class)
 VALUES ('t7','new','reboot','QUEUED','pump-7',now(),'MANUAL')`},
		{"insert-1000", `INSERT INTO "command-delivery".commands (tenant_id,token,name,status,device_token,created_at,origin_class)
 SELECT 't7','new'||n,'reboot','QUEUED','pump-'||n,now(),'MANUAL' FROM generate_series(1,1000) n`},
		{"sent", `UPDATE "command-delivery".commands SET status='SENT',sent_time=now(),dispatch_nonce='n' WHERE tenant_id='t7' AND token='c57'`},
		{"verdict", `INSERT INTO "command-delivery".command_control_verdicts
 (tenant_id,placement_epoch,incarnation,command_id,token,created_at,status,device,point,generation,coverage_epoch,source_epoch,read_at,refresh_after,decision)
 SELECT tenant_id,0,0,id,token,created_at,status,device_token,name,1,0,0,now(),now(),'{}' FROM "command-delivery".commands WHERE tenant_id='t7' AND token='c57'`},
	}
	const repeats = 15
	sides := []string{"before", "after"}
	dbs, apis := map[string]*gorm.DB{}, map[string]*Api{}
	for _, side := range sides {
		end := len(Migrations)
		if side == "before" {
			end = bridgeMigrations(b)
		}
		api := postgresApiThrough(b, fmt.Sprintf("dcclaimsbench%s%d", side, time.Now().UnixNano()), end)
		api.DefaultHeldCommandCeiling = 1 << 20
		dbs[side], apis[side] = api.RDB.Database.WithContext(core.WithSystemContext(context.Background())), api
		require.NoError(b, dbs[side].Exec(seed).Error)
	}
	compare := func(name string, run func(side string) time.Duration) {
		took := map[string][]time.Duration{}
		for i := range repeats + 1 {
			for j := range sides {
				side := sides[(i+j)%2]
				if d := run(side); i > 0 { // the first round warms the caches
					took[side] = append(took[side], d)
				}
			}
		}
		for _, side := range sides {
			slices.Sort(took[side])
		}
		before, after := took["before"], took["after"]
		const q1, mid, q3 = repeats / 4, repeats / 2, repeats - 1 - repeats/4
		b.Logf("%-12s before %v [quartiles %v, %v] after %v [quartiles %v, %v] change %+.1f%%", name, before[mid], before[q1], before[q3],
			after[mid], after[q1], after[q3], 100*(float64(after[mid])/float64(before[mid])-1))
	}
	for _, op := range ops {
		rounds := 200
		if op.name == "insert-1000" {
			rounds = 10
		}
		compare(op.name, func(side string) (took time.Duration) {
			require.NoError(b, dbs[side].Connection(func(conn *gorm.DB) error {
				start := time.Now()
				for range rounds {
					tx := conn.Begin(&sql.TxOptions{})
					res := tx.Exec(op.sql)
					if res.Error != nil || res.RowsAffected == 0 {
						b.Fatalf("%s: %d rows, %v", op.name, res.RowsAffected, res.Error)
					}
					if err := tx.Rollback().Error; err != nil {
						return err
					}
				}
				took = time.Since(start) / time.Duration(rounds)
				return nil
			}))
			return took
		})
	}
	ctx := machineryCtx(core.WithTenant(b.Context(), "t7"))
	compare("batch call", func(side string) time.Duration {
		start := time.Now()
		_, err := apis[side].CreateCommandBatch(ctx, batchRequest(uuid.NewString(), deviceTokens(1000)))
		require.NoError(b, err)
		return time.Since(start)
	})
	// The guard's four probes, as the trigger runs them: every table by its key.
	probes, _, ok := strings.Cut(ownerCheckV20[strings.Index(ownerCheckV20, "NOT EXISTS"):], ";")
	require.True(b, ok)
	var plan []string
	require.NoError(b, dbs["after"].Transaction(func(tx *gorm.DB) error {
		// Three of the tables are empty in SHADOW, where a scan costs nothing
		// and the planner prefers it. Ask for the access path each one has.
		if err := tx.Exec("SET LOCAL enable_seqscan = off").Error; err != nil {
			return err
		}
		return tx.Raw("EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) SELECT " + strings.ReplaceAll(probes, "owner_tenant", "'t7'")).Scan(&plan).Error
	}))
	text := strings.Join(plan, "\n")
	b.Log("\n" + text)
	require.NotContains(b, text, "Seq Scan")
	for _, table := range []string{"identities", "releases", "stages", "policies"} {
		require.Regexp(b, "Index.* on control_(activation|admission)_"+table, text)
	}
}
