// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package purge

import (
	"fmt"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// Environment variables the chart projects the purge's own database login into, from a Secret
// only user-management's Deployment names (dci-<instance>-rdb-tenant-purge). The chart refuses
// an extraEnv entry with the DC_RDB_ prefix, so nothing can replace them.
const (
	EnvLoginUser     = "DC_RDB_PURGE_USER"
	EnvLoginPassword = "DC_RDB_PURGE_PASSWORD"

	// LoginKey names the login: <instance>_tenant-purge, or _pg_tenant-purge for instance pg. dcctl creates it under the same key.
	LoginKey = "tenant-purge"
)

// OpenLogin opens the relational store as the purge's own login. The coordinator is the only
// holder of the result. A missing or foreign login is refused, never replaced by db's own.
func OpenLogin(db *rdb.RdbManager, getenv func(string) string) (*rdb.RdbManager, error) {
	want := config.LoginRoleName(db.Microservice.InstanceId, LoginKey)
	user, password := getenv(EnvLoginUser), getenv(EnvLoginPassword)
	if user == "" || password == "" {
		return nil, fmt.Errorf("tenant deletion signs in to the relational store as its own login (%s), and it has "+
			"none: %s or %s is empty. Run `dcctl upgrade`, which creates the login and its Secret dci-%s-rdb-%s. "+
			"Refusing to start rather than erase tenants as the instance's login",
			want, EnvLoginUser, EnvLoginPassword, db.Microservice.InstanceId, LoginKey)
	}
	if user != want {
		return nil, fmt.Errorf("tenant deletion was given the database login %q, which is not its own (%s): the "+
			"Secret named here belongs to another instance or another area. Refusing to start", user, want)
	}
	return db.SignedInAs(user, password)
}
