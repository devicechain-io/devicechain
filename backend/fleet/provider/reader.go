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

// ReadEnrolled runs read between two reads of the cluster's enrollment. It reports true only when
// the enrollment is the same object at the same resourceVersion on both sides, so that what read
// saw is known to come from the cluster enrolled as that object. If it moved, all of it is
// retried; if it keeps moving, the latest enrollment is returned with false. A failed read
// returns the enrollment read before it, and an unreadable enrollment returns nil.
func ReadEnrolled(ctx context.Context, reader client.Reader, read func() error) (*dcv1beta1.ExecutorEnrollment, bool) {
	var enrollment *dcv1beta1.ExecutorEnrollment
	for range readAttempts {
		before := &dcv1beta1.ExecutorEnrollment{}
		if err := reader.Get(ctx, client.ObjectKey{Name: "cluster"}, before); err != nil {
			return nil, false
		}
		if err := read(); err != nil {
			return before, false
		}
		after := &dcv1beta1.ExecutorEnrollment{}
		if err := reader.Get(ctx, client.ObjectKey{Name: "cluster"}, after); err != nil {
			return nil, false
		}
		if before.UID == after.UID && before.ResourceVersion != "" && before.ResourceVersion == after.ResourceVersion {
			return after, true
		}
		enrollment = after
	}
	return enrollment, false
}

// VerifiedRead is ReadEnrolled for a reader of anything else on the cluster: it returns the
// enrollment's UID if read ran under it and it is verified, and otherwise an empty one.
func VerifiedRead(ctx context.Context, reader client.Reader, read func() error) string {
	enrollment, held := ReadEnrolled(ctx, reader, read)
	if uid, verified := enrollmentIdentity(enrollment); held && verified {
		return uid
	}
	return ""
}

// ReadCluster reads a cluster's enrollment and its Instances for one observation. Instances that
// cannot be listed, or that were not listed under one unmoved enrollment, are left out: Observe
// records that as a disconnected observation rather than stamping Instances with an enrollment
// they were not listed under.
func ReadCluster(ctx context.Context, reader client.Reader) (*dcv1beta1.ExecutorEnrollment, *dcv1beta1.InstanceList) {
	var instances *dcv1beta1.InstanceList
	enrollment, held := ReadEnrolled(ctx, reader, func() error {
		instances = &dcv1beta1.InstanceList{}
		return reader.List(ctx, instances)
	})
	if !held {
		return enrollment, nil
	}
	return enrollment, instances
}
