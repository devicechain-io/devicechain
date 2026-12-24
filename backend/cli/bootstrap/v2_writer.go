// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"k8s.io/client-go/dynamic"
)

// The pause runs migrations as the instance login. Use the
// credentials already read by hydrateUpgradeState, without provisioning.
var bridgePrimary = withInstancePrimary

var checkBridgeIsolation = func(ctx context.Context, dyn dynamic.Interface, st *State) error {
	if st.Install == nil || st.Credentials == nil || st.Credentials.RDBInstancePassword == "" {
		return errors.New("missing instance database credentials for device-management isolation check")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return bridgePrimary(ctx, st.KubeContext, dyn, st.Install.Outputs.Rdb, st.Instance, st.Instance,
		st.Credentials.RDBInstancePassword, func(db *sql.DB) error {
			return controljournal.CheckWriterIsolation(func(query string) *sql.Row { return db.QueryRowContext(ctx, query) })
		})
}
