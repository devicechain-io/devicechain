// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/devicechain-io/dcctl/backup"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The writer must publish the complete ledger in the already configured
// off-cluster event store backup bucket, before acknowledging a purge or
// releasing a token. A missing ledger is never evidence of an empty one.
type purgeDenyLedger struct {
	Version  int               `json:"version"`
	Instance string            `json:"instance"`
	Since    time.Time         `json:"since"`
	Through  time.Time         `json:"through"`
	Records  []purgeDenyRecord `json:"records"`
}

type purgeDenyRecord struct {
	Instance string `json:"instance"`
	Tenant   string `json:"tenant"`
	// Incarnation is the relational registry id and UTC creation time.
	Incarnation string    `json:"incarnation"`
	Epoch       time.Time `json:"purge_epoch"`
	RecordedAt  time.Time `json:"recorded_at"`
}

func checkPurgeDenials(instance string, cut backup.CheckpointCut, ledger purgeDenyLedger, catalog map[string]string) error {
	if ledger.Version != 1 || ledger.Instance != instance || ledger.Since.IsZero() ||
		ledger.Since.After(cut.At) || ledger.Through.Before(cut.At) || ledger.Records == nil || catalog == nil {
		return fmt.Errorf("off-cluster purge evidence missing for checkpoint %s", cut.ID)
	}
	for _, deny := range ledger.Records {
		if deny.Instance != instance || deny.Tenant == "" || deny.Incarnation == "" ||
			deny.Epoch.IsZero() || deny.RecordedAt.Before(deny.Epoch) || deny.RecordedAt.After(ledger.Through) {
			return fmt.Errorf("invalid off-cluster purge evidence for checkpoint %s", cut.ID)
		}
		if deny.Epoch.After(cut.At) {
			return fmt.Errorf("purge after checkpoint %s for tenant %q", cut.ID, deny.Tenant)
		}
		if restored, found := catalog[deny.Tenant]; found {
			if restored != deny.Incarnation {
				return fmt.Errorf("tenant incarnation conflicts with checkpoint %s for tenant %q", cut.ID, deny.Tenant)
			}
			return fmt.Errorf("tenant %q still present at checkpoint %s requires a broker purge proof", deny.Tenant, cut.ID)
		}
	}
	return nil
}

func (d checkpointDatabases) verifyPurgeEvidence(ctx context.Context, cut backup.CheckpointCut) error {
	cluster, err := d.dyn.Resource(clusterGVR).Namespace(InstanceNamespace(d.instance)).Get(ctx, TsdbClusterName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	_, archive, err := d.recoverySource(ctx, cluster)
	if err != nil {
		return err
	}
	// Use a stable instance key, independent of Barman's rotating serverName.
	r, err := archive.object(ctx, "dc-stream-recovery/"+d.instance+"/purge-deny-v1.json")
	if err != nil {
		return fmt.Errorf("off-cluster purge evidence missing for checkpoint %s: %w", cut.ID, err)
	}
	defer r.Close()
	const maxLedger = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(r, maxLedger+1))
	if err != nil {
		return err
	}
	var ledger purgeDenyLedger
	if len(raw) > maxLedger || json.Unmarshal(raw, &ledger) != nil {
		return fmt.Errorf("invalid off-cluster purge evidence for checkpoint %s", cut.ID)
	}
	rdb := d.record.Outputs.Rdb
	cluster, err = d.dyn.Resource(clusterGVR).Namespace(rdb.Namespace).Get(ctx, rdb.ClusterName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	data, err := d.primarySQL(ctx, cluster, d.instance,
		`SELECT coalesce(json_object_agg(token, id::text || ':' ||
		  to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')), '{}'::json)
		  FROM "user-management".iam_tenants`)
	if err != nil {
		return err
	}
	var catalog map[string]string
	if err := json.Unmarshal([]byte(data), &catalog); err != nil {
		return err
	}
	return checkPurgeDenials(d.instance, cut, ledger, catalog)
}
