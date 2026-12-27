// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devicechain-io/dc-fleet/opjournal"
)

// deliveryBatch bounds one read of the changes in flight. An instance has at most one.
const deliveryBatch = 100

// Delivery sends one cluster's approved changes and follows them to their end. It runs beside
// that cluster's observer, in the process that holds its kubeconfig. Several replicas may run it:
// a change is reserved in the database before it is sent, so it is sent once.
type Delivery struct {
	store            *PostgresStore
	project, cluster string
	api              requesterClient
	maxAge           time.Duration
	batch            int
	after            string // the last change this process took up; empty at the start of the queue
}

// NewDelivery builds the only client here that can write to a cluster. Its credential needs
// create and get on InstanceOperations, and get on the enrollment and Instances: the
// dc-executor-requester role. Requests are read back uncached.
func NewDelivery(store *PostgresStore, project, cluster, kubeconfig string, scheme *runtime.Scheme, maxAge time.Duration) (*Delivery, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return nil, errors.New("loading a provider cluster kubeconfig failed")
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, errors.New("creating a provider cluster requester failed")
	}
	return &Delivery{store: store, project: project, cluster: cluster, api: c, maxAge: maxAge, batch: deliveryBatch}, nil
}

// Run makes one pass over every change in flight: some stay so for as long as their cluster takes,
// and must not keep a later one from being sent. A pass that ctx ends is continued by the next. One change that cannot be advanced does not stop
// the others; their errors are joined for the caller's log. A change that waits for its cluster is not an error.
func (d *Delivery) Run(ctx context.Context) error {
	if err := d.announce(ctx); err != nil {
		return err
	}
	r := requester{store: deliveryStore{d.store}, cluster: d.cluster, api: d.api, maxAge: d.maxAge, now: time.Now}
	var failed []error
	for ctx.Err() == nil {
		ids, err := d.inFlight(ctx)
		if err != nil {
			return errors.Join(append(failed, err)...)
		}
		for _, id := range ids {
			if ctx.Err() != nil {
				return errors.Join(failed...)
			}
			d.after = id
			if err := r.Reconcile(ctx, d.project, id); err != nil && !errors.Is(err, opjournal.ErrStale) && !errors.Is(err, ErrStaleBinding) {
				failed = append(failed, err)
			}
		}
		if len(ids) < d.batch {
			d.after = ""
			break
		}
	}
	return errors.Join(failed...)
}

// announce records that this cluster's changes are being delivered, which preflight reads. It is
// not so where row security hides the project's changes from this login.
func (d *Delivery) announce(ctx context.Context) error {
	return d.store.inProject(ctx, d.project, func(tx *gorm.DB) error {
		var readable bool
		if err := tx.Raw(`SELECT NOT row_security_active('provider_instance_operations') OR EXISTS (
			SELECT FROM provider_adoption_keys WHERE project_id = ? AND key_hash = pg_catalog.sha256(pg_catalog.convert_to(
			NULLIF(pg_catalog.current_setting('devicechain.adoption_key', true), ''), 'UTF8')))`, d.project).Scan(&readable).Error; err != nil {
			return err
		}
		if !readable {
			return fmt.Errorf("DC_PROVIDER_ADOPTION_KEYS holds no valid key for project %q, so its changes cannot be read or sent", d.project)
		}
		return tx.Exec("UPDATE provider_clusters SET delivery_at = ? WHERE project_id = ? AND id = ?",
			rdb.WallNowExpr(tx, time.Now), d.project, d.cluster).Error
	})
}

// inFlight reads the next batch of sent or sendable changes, in id order.
func (d *Delivery) inFlight(ctx context.Context) (ids []string, err error) {
	err = d.store.inProject(ctx, d.project, func(tx *gorm.DB) error {
		return tx.Raw(`SELECT o.id FROM provider_instance_operations o
		LEFT JOIN provider_instance_operation_deliveries d ON d.operation_id = o.id
		WHERE o.project_id = ? AND o.cluster_id = ? AND o.state = ? AND coalesce(d.quarantine, '') = '' AND o.id > ?
		ORDER BY o.id LIMIT ?`, d.project, d.cluster, string(opjournal.StateDispatched), d.after, d.batch).
			Scan(&ids).Error
	})
	return ids, err
}
