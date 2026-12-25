// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/jackc/pgx/v5"
)

func isFenceLogin(area string) bool {
	return area == rolloutfence.OperatorLoginKey || area == rolloutfence.RegistrarLoginKey
}

// relationalProvisioningNeed includes the logins used by dcctl, the trusted fence
// control path and tenant deletion. Area Deployment sizing and Helm values omit these logins.
func relationalProvisioningNeed(st *State) (connectionNeed, error) {
	need, err := instanceConnectionNeed(st)
	if err != nil {
		return connectionNeed{}, err
	}
	need.Areas = append(need.Areas,
		areaLimit{Area: rolloutfence.OperatorLoginKey, Limit: 2},
		areaLimit{Area: rolloutfence.RegistrarLoginKey, Limit: 1},
		areaLimit{Area: tenantPurgeLogin, Limit: tenantPurgeConnections},
	)
	for _, key := range stagedWriterKeys {
		need.Areas = append(need.Areas, areaLimit{Area: key, Limit: 0})
	}
	return need, nil
}

// Indirected so provisioning tests can use their disposable PostgreSQL server.
var fenceProvisionerSession = withProvisionerSessionOn
var installFenceSchema = rolloutfence.Install

func (s pgxSession) Begin(ctx context.Context) (pgx.Tx, error) {
	return s.conn.Begin(ctx)
}

// installRolloutFence creates the fence's NOLOGIN owner, its private schema,
// tables and SECURITY DEFINER routines. Only a raise runs it
// (activateRolloutFence), under the operation lease, which also covers the
// temporary CONNECT grant: install and upgrade provision the fence's logins and
// nothing in the instance database, since a Pod of an earlier release refuses
// what it cannot account for.
func installRolloutFence(ctx context.Context, st *State, rdb ClusterRdb) error {
	confirm := lockFence(st, "installing the rollout fence")
	return fenceProvisionerSession(ctx, st, rdb, "postgres", func(q instanceDBQuerier) error {
		unlock, err := lockLoginChanges(ctx, q, confirm)
		if err != nil {
			return err
		}
		defer unlock()
		if err := ensureFenceOwner(ctx, fencedLoginSession{q, confirm}, st.Instance); err != nil {
			return err
		}
		if err := inInstanceDatabase(ctx, st, rdb, q, confirm, func(tx pgx.Tx) error {
			return installFenceSchema(ctx, tx, st.Instance)
		}); err != nil {
			return fmt.Errorf("installing the rollout fence for %q: %w", st.Instance, err)
		}
		return nil
	})
}

// inInstanceDatabase runs one provisioner transaction in the instance's database. q is the session
// on "postgres" that holds the login lock. The transaction commits only while confirm holds.
func inInstanceDatabase(ctx context.Context, st *State, rdb ClusterRdb, q instanceDBQuerier,
	confirm func(context.Context) error, fn func(pgx.Tx) error,
) (err error) {
	ident := pgx.Identifier{st.Instance}.Sanitize()
	provisioner := pgx.Identifier{rdbProvisionerUsername}.Sanitize()
	// Keep the granting session and lock until CONNECT is taken back. A
	// successor cannot grant it in the meantime. Only this compensating
	// revoke may run after Lease loss, never a new provisioner session.
	revoke := "REVOKE CONNECT ON DATABASE " + ident + " FROM " + provisioner
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropTakeBackTimeout)
		defer cancel()
		if rerr := fenceConnect(cleanup, q, st.Instance, ident, revoke, false); rerr != nil {
			err = errors.Join(err, fmt.Errorf("temporary CONNECT may remain, verify as database owner and run %s: %w", revoke, rerr))
		}
	}()
	if err := fenceConnect(ctx, fencedLoginSession{q, confirm}, st.Instance, ident, "GRANT CONNECT ON DATABASE "+ident+" TO "+provisioner, true); err != nil {
		return err
	}
	return fenceProvisionerSession(ctx, st, rdb, st.Instance, func(iq instanceDBQuerier) error {
		session, ok := iq.(interface {
			Begin(context.Context) (pgx.Tx, error)
		})
		if !ok {
			return errors.New("a provisioner transaction requires a PostgreSQL session")
		}
		return pgx.BeginFunc(ctx, session, func(tx pgx.Tx) error {
			if err := fn(tx); err != nil {
				return err
			}
			return confirm(ctx)
		})
	})
}

func fenceConnect(ctx context.Context, q instanceDBQuerier, instance, ident, statement string, want bool) error {
	if err := asInstanceLogin(ctx, q, ident, instance, statement); err != nil {
		return err
	}
	var connected bool
	if err := q.QueryRow(ctx, provisionerConnectSQL, rdbProvisionerUsername, instance).Scan(&connected); err != nil {
		return fmt.Errorf("checking the provisioner's CONNECT grant: %w", err)
	}
	if connected != want {
		return fmt.Errorf("provisioner CONNECT on %q is %t, want %t", instance, connected, want)
	}
	return nil
}

func ensureFenceOwner(ctx context.Context, q instanceDBQuerier, instance string) error {
	role := areaRoleName(instance, rolloutfence.OwnerRoleKey)
	ident := pgx.Identifier{role}.Sanitize()
	db := pgx.Identifier{instance}.Sanitize()
	have, found, err := readInstanceLogin(ctx, q, role)
	if err != nil {
		return err
	}
	if found {
		if err := have.refuseIfNotDcctlsAreaLogin(role); err != nil {
			return err
		}
		if err := refuseAreaLoginGrants(ctx, q, role, instance, false); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, "ALTER ROLE "+ident+" NOLOGIN PASSWORD NULL"); err != nil {
			return fmt.Errorf("disabling authentication for the rollout fence owner: %w", err)
		}
	} else {
		if _, err := q.Exec(ctx, "CREATE ROLE "+ident+" NOLOGIN NOINHERIT PASSWORD NULL"); err != nil {
			return fmt.Errorf("creating the rollout fence owner: %w", err)
		}
	}
	if err := asInstanceLogin(ctx, q, db, instance, "GRANT CREATE ON DATABASE "+db+" TO "+ident); err != nil {
		return err
	}
	return asInstanceLogin(ctx, q, db, instance, "REVOKE CONNECT ON DATABASE "+db+" FROM "+ident)
}
