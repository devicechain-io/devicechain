// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"errors"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/usagereport"
)

const (
	// CollectInterval is short against the hour in which an instance publishes.
	CollectInterval = 10 * time.Minute
	// instanceTimeout keeps one slow instance from holding up the others on its cluster.
	instanceTimeout = 2 * time.Minute
)

// EnrolledRead runs read while the cluster's live enrollment stays in place and returns that
// enrollment's UID, or an empty one if it moved, is not verified or could not be read.
type EnrolledRead func(ctx context.Context, reader client.Reader, read func() error) string

// CollectCluster reads the usage reports of every instance on one enrolled cluster with the
// enrollment's own read-only client. One instance's failure does not stop the others.
func (s *Store) CollectCluster(ctx context.Context, project, cluster string, reader client.Reader, enrolled EnrolledRead) error {
	sources, err := s.Sources(ctx, project, cluster)
	if err != nil {
		return err
	}
	var failures []error
	for _, source := range sources {
		instanceCtx, cancel := context.WithTimeout(ctx, 2*instanceTimeout)
		err := s.collectInstance(instanceCtx, source, reader, enrolled)
		cancel()
		// The next pass lists the sources of the enrollment that is current then.
		if err != nil && !errors.Is(err, errEnrollmentChanged) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// collectInstance stores each report before it reads the next, so only one is in memory. A slot
// that is missing or refused does not hold back the others.
func (s *Store) collectInstance(ctx context.Context, source Source, reader client.Reader, enrolled EnrolledRead) error {
	if err := s.Register(ctx, source); err != nil {
		return err
	}
	// What was read is still worth recording after the reads have used up their time.
	readCtx, cancel := context.WithTimeout(ctx, instanceTimeout)
	defer cancel()
	missing, damaged := 0, 0
	for slot := range usagereport.Slots {
		raw, err := readSlot(readCtx, source, slot, reader, enrolled)
		switch {
		case errors.Is(err, errEnrollmentChanged):
			return err
		case apierrors.IsNotFound(err):
			missing++
			continue
		case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
			return s.Checked(ctx, source, ProblemDenied)
		case err != nil:
			return s.Checked(ctx, source, ProblemUnreachable)
		case len(raw) == 0:
			continue // not published yet
		}
		report, err := usagereport.Decode(raw, source.InstanceName, slot)
		if err != nil {
			damaged++
			continue
		}
		if err := s.Apply(ctx, source, report); errors.Is(err, errRefused) {
			damaged++
		} else if err != nil {
			return err
		}
	}
	switch {
	case missing == usagereport.Slots:
		return s.Checked(ctx, source, ProblemOff)
	case missing+damaged > 0:
		return s.Checked(ctx, source, ProblemDamaged)
	}
	return s.Checked(ctx, source, ProblemNone)
}

// readSlot reads one ConfigMap under the enrollment the source was listed under. The credential
// can start to reach another cluster at any time, and only the live enrollment tells.
func readSlot(ctx context.Context, source Source, slot int, reader client.Reader, enrolled EnrolledRead) ([]byte, error) {
	var object corev1.ConfigMap
	var readErr error
	uid := enrolled(ctx, reader, func() error {
		object = corev1.ConfigMap{}
		readErr = reader.Get(ctx, client.ObjectKey{
			Namespace: dcv1beta1.InstanceNamespace(source.InstanceName), Name: usagereport.ConfigMapName(source.InstanceName, slot),
		}, &object)
		return nil // an answer of "not found" has to come from the enrolled cluster too
	})
	switch uid {
	case source.EnrollmentUID:
		return object.BinaryData[usagereport.Key], readErr
	case "":
		return nil, errNotVerified
	}
	return nil, errEnrollmentChanged
}
