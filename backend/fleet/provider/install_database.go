// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
)

// InstallDatabase is a dedicated provider database. Marker excludes "pending:".
// The database owner is named for the database, the runtime role for its area.
type InstallDatabase struct {
	Host, Database, Marker         string
	Port                           uint16
	OwnerPassword, RuntimePassword string `json:"-"`
}

// InstallDatabases is secret input. Only DatabaseReport is suitable for output.
type InstallDatabases struct {
	Identity, Fleet InstallDatabase
	CA              []byte
}

func (InstallDatabase) Format(s fmt.State, _ rune)  { _, _ = s.Write([]byte("[provider database]")) }
func (InstallDatabases) Format(s fmt.State, _ rune) { _, _ = s.Write([]byte("[provider databases]")) }

type MarkerStage int

const (
	Pending  MarkerStage = iota // both empty, before bootstrap intent
	Resuming                    // only after authenticating the original intent
	Prepared                    // both markers consumed
)

type DatabaseReport struct {
	State    string
	Problems []string
	// UnsafeLoggingSetting names a setting selected by the adoption guard.
	UnsafeLoggingSetting string
	// IsolationBroken is set only when the database answered and the answer
	// shows that the adoption tables are not isolated: row security is off, a
	// policy is not the pinned one, or the runtime login sees rows it must
	// not. A failed read leaves it false.
	IsolationBroken bool
}

func (r *DatabaseReport) check(ok bool, problem string) {
	if !ok {
		r.Problems = append(r.Problems, problem)
	}
}

// isolation is check for a condition read from the database. Only an answer
// marks the isolation as broken.
func (r *DatabaseReport) isolation(err error, ok bool, problem string) {
	r.check(err == nil && ok, problem)
	r.IsolationBroken = r.IsolationBroken || err == nil && !ok
}

// VerifyDatabases inspects all four logins even when another fails. Never
// propagate a driver error, server diagnostic, marker or connection argument.
func (d InstallDatabases) VerifyDatabases(ctx context.Context, stage MarkerStage) DatabaseReport {
	return d.run(ctx, stage, nil)
}

type adoptionCheck struct {
	grants       []rdb.Grant
	project, key string
	activate     bool
	offline      func(context.Context) bool
}

func (d InstallDatabases) run(ctx context.Context, stage MarkerStage, adoption *adoptionCheck) (r DatabaseReport) {
	r.State = "checking databases"
	r.check(d.Identity.Database != d.Fleet.Database, "identity and fleet require different databases")
	roots := x509.NewCertPool()
	trusted := roots.AppendCertsFromPEM(d.CA)
	r.check(trusted, "invalid database CA")
	seen := make(map[string]bool)
	for _, target := range []struct {
		area string
		db   InstallDatabase
	}{{"user-management", d.Identity}, {"fleet", d.Fleet}} {
		area, db := target.area, target.db
		valid := db.Database != "" && db.Marker != "" && db.Host != "" && !strings.ContainsAny(db.Host, "/\\,") && db.Port != 0
		r.check(valid, area+" invalid database target")
		var owner, runtime *pgx.Conn
		for i, pass := range []string{db.OwnerPassword, db.RuntimePassword} {
			label, login := area+" owner ", db.Database
			if i == 1 {
				label, login = area+" runtime ", rdb.AreaRoleName(db.Database, area)
			}
			r.check(len(pass) >= 16, label+"password missing or short")
			r.check(!seen[pass], label+"password reused")
			seen[pass] = true
			if !valid || !trusted || len(pass) < 16 {
				continue
			}
			conn, err := db.connect(ctx, roots, login, pass)
			if err != nil {
				r.check(false, label+"verified TLS connection or authentication failed")
				continue
			}
			defer conn.Close(context.Background())
			if i == 0 {
				owner = conn
				// Serialize installers before opening their runtime sessions. Checks
				// share the lock: an activation refuses their sessions, and they
				// would report its probes. This private owner connection releases
				// the lock even on a lost reply.
				if area == "fleet" {
					lock := "SELECT pg_advisory_lock_shared($1)"
					if adoption != nil && adoption.activate {
						lock = "SELECT pg_advisory_lock($1)"
					}
					_, err = owner.Exec(ctx, lock, rdb.AdvisoryLockKey("fleet.provider.adoption.activation"))
					r.check(err == nil, "fleet activation lock unavailable")
				}
			} else {
				runtime = conn
			}
			r.inspect(ctx, conn, db, login, label, i == 0, stage)
			if adoption == nil && stage != Prepared && i == 1 {
				waitForSessions(ctx, conn, conn) // a previous check's own may still be closing
				r.check(onlyRuntimeSession(ctx, conn, conn), area+" competing runtime session")
			}
			if adoption == nil && stage == Resuming && area == "fleet" && i == 0 {
				var exists, done bool
				err := conn.QueryRow(ctx, "SELECT to_regclass('fleet.provider_bootstraps') IS NOT NULL").Scan(&exists)
				if err == nil && exists {
					err = conn.QueryRow(ctx, "SELECT EXISTS (SELECT FROM fleet.provider_bootstraps)").Scan(&done)
				}
				r.check(err == nil && !done, "cannot resume completed or unreadable provider bootstrap")
			}
		}
		if area == "fleet" && adoption != nil && len(r.Problems) == 0 {
			adoption.run(ctx, owner, runtime, &r)
		}
	}
	if adoption == nil && len(r.Problems) == 0 {
		r.State = "databases verified"
	}
	return
}

func (d InstallDatabase) connect(ctx context.Context, roots *x509.CertPool, login, pass string) (*pgx.Conn, error) {
	// No interpolated DSN, environment-supplied startup options, system trust
	// pool or plaintext retry. Require actual password authentication (no trust).
	cfg, err := pgx.ParseConfig("sslmode=disable require_auth=scram-sha-256,md5,password")
	if err != nil {
		return nil, err
	}
	cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.Password = d.Host, d.Port, d.Database, login, pass
	cfg.Fallbacks = nil
	cfg.ConnectTimeout = 5 * time.Second
	cfg.TLSConfig = &tls.Config{RootCAs: roots, ServerName: d.Host, MinVersion: tls.VersionTLS12}
	// Built-in debug logging prints the constants of a plan. Off from the
	// start, it cannot refuse or expose a later bind on this connection.
	cfg.RuntimeParams = map[string]string{"search_path": "pg_catalog",
		"debug_print_parse": "off", "debug_print_rewritten": "off", "debug_print_plan": "off"}
	return pgx.ConnectConfig(ctx, cfg)
}

func (r *DatabaseReport) inspect(ctx context.Context, c *pgx.Conn, d InstallDatabase, login, label string, owner bool, stage MarkerStage) {
	var version int
	var name, user, marker string
	var same, owns, super, bypass, createRole, createDB, replicate, member, create, objects bool
	err := c.QueryRow(ctx, `SELECT current_setting('server_version_num')::int/10000,
 current_database(), session_user, current_user=session_user,
 coalesce(shobj_description(d.oid,'pg_database'),''), d.datdba=r.oid,
 r.rolsuper,r.rolbypassrls,r.rolcreaterole,r.rolcreatedb,r.rolreplication,
 EXISTS(SELECT FROM pg_roles x WHERE x.oid<>r.oid AND x.rolname<>'pg_database_owner'
        AND pg_has_role(r.oid,x.oid,'MEMBER')),
 has_database_privilege(d.oid,'CREATE,TEMP'),
 EXISTS(SELECT FROM pg_shdepend WHERE refclassid='pg_authid'::regclass AND refobjid=r.oid AND deptype='o')
 FROM pg_database d JOIN pg_roles r ON r.rolname=session_user WHERE d.datname=current_database()`).Scan(
		&version, &name, &user, &same, &marker, &owns, &super, &bypass, &createRole, &createDB, &replicate, &member, &create, &objects)
	if err != nil {
		r.check(false, label+"catalog unavailable")
		return
	}
	r.check(supportedProviderPostgres(version), label+"unsupported PostgreSQL version")
	r.check(name == d.Database, label+"wrong database")
	r.check(same && user == login, label+"wrong login")
	r.check(owns == owner, label+"wrong database ownership")
	r.check(!super, label+"SUPERUSER")
	r.check(!bypass, label+"BYPASSRLS")
	r.check(!createRole, label+"CREATEROLE")
	r.check(!createDB, label+"CREATEDB")
	r.check(!replicate, label+"REPLICATION")
	r.check(!member, label+"unexpected role membership")
	r.check(owner || !create, label+"CREATE or TEMP privilege")
	r.check(owner || !objects, label+"owns objects")
	pending := marker == "pending:"+d.Marker
	r.check(pending && (stage == Pending || stage == Resuming) || marker == d.Marker && (stage == Prepared || stage == Resuming), label+"wrong database marker")
	if pending {
		var empty bool
		err = c.QueryRow(ctx, `SELECT NOT EXISTS (SELECT FROM pg_namespace WHERE nspname !~ '^pg_' AND nspname NOT IN ('public','information_schema'))
  AND NOT EXISTS (SELECT FROM pg_class WHERE relnamespace='public'::regnamespace)
  AND NOT EXISTS (SELECT FROM pg_proc WHERE pronamespace='public'::regnamespace)
  AND NOT EXISTS (SELECT FROM pg_type WHERE typnamespace='public'::regnamespace)
  AND NOT EXISTS (SELECT FROM pg_largeobject_metadata)`).Scan(&empty)
		// An unanswered question is not a finding about the database.
		r.check(err == nil, label+"pending database emptiness not determined")
		r.check(err != nil || empty, label+"pending database not empty")
	}
}

func supportedProviderPostgres(major int) bool { return major == 16 || major == 17 }
