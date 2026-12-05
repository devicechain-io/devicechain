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
	return area == rolloutfence.OwnerLoginKey || area == rolloutfence.OperatorLoginKey
}

// relationalProvisioningNeed includes the logins used by dcctl and the trusted
// fence control path. Area Deployment sizing and Helm values omit these logins.
func relationalProvisioningNeed(st *State) (connectionNeed, error) {
	need, err := instanceConnectionNeed(st)
	if err != nil {
		return connectionNeed{}, err
	}
	need.Areas = append(need.Areas,
		areaLimit{Area: rolloutfence.OwnerLoginKey, Limit: 1},
		areaLimit{Area: rolloutfence.OperatorLoginKey, Limit: 1},
	)
	return need, nil
}

// Indirected so provisioning tests can use their disposable PostgreSQL server.
var fenceProvisionerSession = withProvisionerSessionOn

// installRolloutFence runs after the two logins have been provisioned and before
// the release reaches the instance. The operation lease covers the database
// connection grant and the transaction that moves the slice 1 tables.
func installRolloutFence(ctx context.Context, st *State, rdb ClusterRdb) (err error) {
	ident := pgx.Identifier{st.Instance}.Sanitize()
	provisioner := pgx.Identifier{rdbProvisionerUsername}.Sanitize()

	connect := func(ctx context.Context, statement string, want bool) error {
		return fenceProvisionerSession(ctx, st.KubeContext, rdb, "postgres", func(q instanceDBQuerier) error {
			if err := asInstanceLogin(ctx, q, ident, st.Instance, statement); err != nil {
				return err
			}
			var connected bool
			if err := q.QueryRow(ctx, provisionerConnectSQL, rdbProvisionerUsername, st.Instance).Scan(&connected); err != nil {
				return fmt.Errorf("checking the rollout fence provisioner's CONNECT grant: %w", err)
			}
			if connected != want {
				return fmt.Errorf("rollout fence provisioner CONNECT on %q is %t, want %t", st.Instance, connected, want)
			}
			return nil
		})
	}
	// Separate sessions keep provisioning within the cluster provisioner's
	// existing connection budget, even with other instances bootstrapping.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropTakeBackTimeout)
		defer cancel()
		err = errors.Join(err, connect(cleanup, "REVOKE CONNECT ON DATABASE "+ident+" FROM "+provisioner, false))
	}()
	if err := connect(ctx, "GRANT CONNECT ON DATABASE "+ident+" TO "+provisioner, true); err != nil {
		return err
	}
	return fenceProvisionerSession(ctx, st.KubeContext, rdb, st.Instance, func(q instanceDBQuerier) error {
		session, ok := q.(pgxSession)
		if !ok {
			return errors.New("installing the rollout fence requires a PostgreSQL session")
		}
		err := pgx.BeginFunc(ctx, session.conn, func(tx pgx.Tx) error {
			return rolloutfence.Install(ctx, tx, st.Instance)
		})
		if err != nil {
			return fmt.Errorf("installing the rollout fence for %q: %w", st.Instance, err)
		}
		return nil
	})
}
