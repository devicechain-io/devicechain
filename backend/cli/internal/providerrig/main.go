// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Private helper for hack/provider-console-rig.sh, and hack/cells-rig.sh for migrate.
// No driver errors or credential arguments. The TOTP subcommand writes only to the private PTY driver.
package main

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-fleet/schema"
	cred "github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/providerdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func read(name string) string {
	raw, err := os.ReadFile(name)
	if err != nil || len(raw) == 0 {
		os.Exit(2)
	}
	return strings.TrimSpace(string(raw))
}

func main() {
	mode := os.Args[1]
	if mode == "totp" {
		seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(read("seed"))
		if err != nil || len(seed) != cred.TOTPSeedBytes {
			os.Exit(2)
		}
		_, _ = os.Stdout.WriteString(cred.GenerateTOTP(seed, time.Now()))
		return
	}
	// The fleet chain on a standalone database, whose DSN file names the schema.
	if mode == "migrate" {
		db, err := gorm.Open(postgres.Open(read("dsn")), &gorm.Config{})
		if err != nil || db.AutoMigrate(&rdb.AuditEvent{}) != nil || gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate() != nil {
			os.Exit(1)
		}
		return
	}
	var plan struct {
		Identity, Fleet provider.InstallDatabase
		Issuer          string
	}
	if (mode != "clean" && mode != "control") || json.Unmarshal([]byte(read(mode+".json")), &plan) != nil {
		os.Exit(2)
	}
	target := func(dir string, db provider.InstallDatabase, marker string) provider.InstallDatabase {
		path := "db-" + dir + "/" + db.Database
		db.OwnerPassword, db.RuntimePassword = read(path+".owner"), read(path+".runtime")
		db.Marker = marker
		return db
	}
	d := provider.InstallDatabases{
		Identity: target("clean", plan.Identity, providerdb.Marker(plan.Issuer)),
		Fleet:    target(mode, plan.Fleet, "devicechain-provider-fleet:v1:"+read(mode+".realm")),
		CA:       []byte(read("db-clean/ca.crt") + "\n" + read("db-"+mode+"/ca.crt")),
	}
	r := d.VerifyDatabases(context.Background(), provider.Pending)
	if json.NewEncoder(os.Stdout).Encode(append([]string{}, r.Problems...)) != nil {
		os.Exit(2)
	}
	if len(r.Problems) != 0 {
		os.Exit(1)
	}
	if r.State != "databases verified" {
		os.Exit(2)
	}
}
