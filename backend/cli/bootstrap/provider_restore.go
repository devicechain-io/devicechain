// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/secrets"
)

var errBackupPair = errors.New("provider restore needs two isolated backups with the same recovery point, realm and original escrow")

// The DBA stamps both schemas while all writers are stopped, using a new
// random 128-bit ID for each coordinated backup. A realm or a bootstrap
// receipt alone is shared by every backup ever taken of that installation.
func backupPair(realm, identity, fleet, previous string) (string, error) {
	prefix := "dcctl-backup-v1:" + realm + ":"
	id, ok := strings.CutPrefix(identity, prefix)
	raw, err := hex.DecodeString(id)
	if !ok || identity != fleet || err != nil || len(raw) != 16 || id != hex.EncodeToString(raw) || id == strings.Repeat("0", 32) || previous != "" && previous != id {
		return "", errBackupPair
	}
	return id, nil
}

// Authenticate the actual restored databases before acquiring the Lease,
// then repeat under the fence before recording anything. The existing
// identity restore verifies sealed material before calling Fleet. Returning
// a sentinel at that boundary rolls back without entering either writer.
func (r *providerRun) checkRestore(ctx context.Context, s *providerReceipt) error {
	if r.o.Operation != "restore" {
		return nil
	}
	pair, err := restoredPair(ctx, s, r.um, r.fleet)
	if err != nil {
		return err
	}
	key, fp, err := providerEscrow(r.o.Escrow, r.o.PassphraseFile, s.Realm, false)
	if err != nil || fp != s.EscrowFingerprint {
		return errBackupPair
	}
	store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: key}, r.um.db)
	if err != nil {
		return errBackupPair
	}
	accounts, grants := r.operators(store, fp)
	if _, err = grants.Completed(ctx); err != nil {
		return errBackupPair
	}
	hash, err := providerAdoption(r.inputs["adoption-keys.json"], r.p.Project)
	if err != nil {
		return errBackupPair
	}
	var valid, quarantined, rotated bool
	// A different request must never take over a committed quarantine, even
	// when the identity transaction has not committed yet.
	err = r.fleet.db.WithContext(ctx).Raw(`SELECT
(SELECT count(*) FROM provider_projects)=1 AND EXISTS(SELECT FROM provider_projects WHERE id=?)
AND (SELECT count(*) FROM provider_adoption_keys)=1 AND EXISTS(SELECT FROM provider_adoption_keys WHERE project_id=? AND key_hash=?)
AND NOT EXISTS(SELECT FROM provider_grant_actions WHERE (request=? OR (operation='restore' AND subject=?))
AND (request,operation,subject,project_id,incarnation,issuer) IS DISTINCT FROM (?, 'restore', ?, ?, ?, ?)),
EXISTS(SELECT FROM provider_grant_actions WHERE request=?)`, r.p.Project, r.p.Project, hash, r.o.Request, s.Cluster, r.o.Request, s.Cluster, r.p.Project, s.Realm, r.p.Issuer, r.o.Request).Row().Scan(&valid, &quarantined)
	if err != nil || !valid {
		return errBackupPair
	}
	err = r.um.db.WithContext(ctx).Raw(`SELECT cluster=?,
NOT EXISTS(SELECT FROM provider_actions WHERE request=? AND (operation<>'restore' OR principal<>? OR cluster<>?))
FROM provider_realms WHERE id='builtin' AND binding=? AND fingerprint=?`, s.Cluster, r.o.Request, s.Cluster, s.Cluster, s.Realm, fp).Row().Scan(&rotated, &valid)
	if err != nil || !valid || rotated && !quarantined || r.s.offline.lifecycle.state.Operation.Phase == completedPhase && !rotated {
		return errBackupPair
	}
	checked := errors.New("provider backup verified")
	if accounts.Restore(ctx, r.o.Request, func() error { return checked }) != checked {
		return errBackupPair
	}
	s.BackupPair = pair
	return nil
}

// Both databases still carry the pair the restore recorded.
func restoredPair(ctx context.Context, s *providerReceipt, um, fleet *providerConnection) (string, error) {
	var markers [2]string
	for i, d := range []*providerConnection{um, fleet} {
		if d.verify(ctx) != nil || d.db.WithContext(ctx).Raw(`SELECT obj_description(oid, 'pg_namespace')
FROM pg_namespace WHERE nspname = ? AND pg_get_userbyid(nspowner) = current_user`, d.area).Row().Scan(&markers[i]) != nil {
			return "", errBackupPair
		}
	}
	return backupPair(s.Realm, markers[0], markers[1], s.BackupPair)
}

// Every install in a restored lineage: the one that publishes the restore
// under its own request, and each later reattachment. Origin stays the
// restore request throughout.
func (s providerReceipt) restoredInstall() bool {
	return s.BackupPair != "" && s.Operation.Kind == "install"
}

// Before staging and again before publication, including on resume, both
// databases must still be the restored pair and Fleet must still hold the
// restore that quarantined its external grants. A Fleet database reverted
// to its snapshot at the same endpoint, even between an uninstall and a
// reattachment, would bring those grants back.
func (r *providerRollout) checkRestored(ctx context.Context, um, fleet *providerConnection) error {
	s := r.fence.lifecycle.state
	if !s.restoredInstall() {
		return nil
	}
	if pair, err := restoredPair(ctx, &s, um, fleet); err != nil || pair != s.BackupPair {
		return errBackupPair
	}
	grants := provider.GrantOperator{DB: fleet.db, Project: r.p.Project, Binding: r.p.binding()}
	if grants.Restored(ctx, s.Origin, s.Cluster) != nil {
		return errBackupPair
	}
	return nil
}

func (r *providerRun) restoreIntent(ctx context.Context, fp string) error {
	_, err := r.s.ensure(ctx, "fleet-provider-intent", map[string][]byte{"fingerprint": []byte(fp), "target": []byte(r.p.digest())}, "key-seed")
	if err != nil {
		return err
	}
	return r.s.authenticate(ctx, fp)
}
