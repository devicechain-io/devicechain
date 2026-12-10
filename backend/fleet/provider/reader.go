// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// readAttempts bounds how often one poll re-reads a cluster whose enrollment moves under it.
const readAttempts = 2

// ReadCluster reads a cluster's enrollment and its Instances for one observation. The two
// are separate API reads, so the enrollment is read again after the list: only when it is
// the same object at the same resourceVersion on both sides are the Instances known to have
// been listed under it. If it moved, the read is retried; if it keeps moving, the poll
// returns the latest enrollment and no Instances, which Observe records as a disconnected
// observation rather than stamping Instances with an enrollment they were not listed under.
// An enrollment that cannot be read returns nothing; Instances that cannot be listed return
// the enrollment alone.
func ReadCluster(ctx context.Context, reader client.Reader) (*dcv1beta1.ExecutorEnrollment, *dcv1beta1.InstanceList) {
	var enrollment *dcv1beta1.ExecutorEnrollment
	for range readAttempts {
		before := &dcv1beta1.ExecutorEnrollment{}
		if err := reader.Get(ctx, client.ObjectKey{Name: "cluster"}, before); err != nil {
			return nil, nil
		}
		instances := &dcv1beta1.InstanceList{}
		if err := reader.List(ctx, instances); err != nil {
			return before, nil
		}
		after := &dcv1beta1.ExecutorEnrollment{}
		if err := reader.Get(ctx, client.ObjectKey{Name: "cluster"}, after); err != nil {
			return nil, nil
		}
		if before.UID == after.UID && before.ResourceVersion != "" && before.ResourceVersion == after.ResourceVersion {
			return after, instances
		}
		enrollment = after
	}
	return enrollment, nil
}
