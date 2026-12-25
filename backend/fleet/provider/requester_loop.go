// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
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
// and must not keep a later one from being sent. One change that cannot be advanced does not stop
// the others; their errors are joined for the caller's log. A change that waits for its cluster is not an error.
func (d *Delivery) Run(ctx context.Context) error {
	db := d.store.db.WithContext(ctx)
	if err := db.Exec("UPDATE provider_clusters SET delivery_at = ? WHERE project_id = ? AND id = ?",
		rdb.WallNowExpr(db, time.Now), d.project, d.cluster).Error; err != nil {
		return err
	}
	r := requester{store: deliveryStore{d.store}, cluster: d.cluster, api: d.api, maxAge: d.maxAge, now: time.Now}
	var failed []error
	for after := ""; ctx.Err() == nil; {
		ids, err := d.inFlight(ctx, after)
		if err != nil {
			return errors.Join(append(failed, err)...)
		}
		for _, id := range ids {
			if ctx.Err() != nil {
				break
			}
			if err := r.Reconcile(ctx, d.project, id); err != nil && !errors.Is(err, opjournal.ErrStale) && !errors.Is(err, ErrStaleBinding) {
				failed = append(failed, err)
			}
		}
		if len(ids) < d.batch {
			break
		}
		after = ids[len(ids)-1]
	}
	return errors.Join(failed...)
}

// inFlight reads the next batch of sent or sendable changes, in id order.
func (d *Delivery) inFlight(ctx context.Context, after string) (ids []string, err error) {
	err = d.store.inProject(ctx, d.project, func(tx *gorm.DB) error {
		return tx.Raw(`SELECT o.id FROM provider_instance_operations o
		LEFT JOIN provider_instance_operation_deliveries d ON d.operation_id = o.id
		WHERE o.project_id = ? AND o.cluster_id = ? AND o.state = ? AND coalesce(d.quarantine, '') = '' AND o.id > ?
		ORDER BY o.id LIMIT ?`, d.project, d.cluster, string(opjournal.StateDispatched), after, d.batch).
			Scan(&ids).Error
	})
	return ids, err
}
