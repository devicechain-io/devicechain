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

// CollectCluster reads the usage reports of every instance on one enrolled cluster with the
// enrollment's own read-only client. One instance's failure does not stop the others.
func (s *Store) CollectCluster(ctx context.Context, project, cluster string, reader client.Reader) error {
	sources, err := s.Sources(ctx, project, cluster)
	if err != nil {
		return err
	}
	var failures []error
	for _, source := range sources {
		instanceCtx, cancel := context.WithTimeout(ctx, instanceTimeout)
		err := s.collectInstance(instanceCtx, source, reader)
		cancel()
		// The next pass lists the sources of the enrollment that is current then.
		if err != nil && !errors.Is(err, errEnrollmentChanged) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *Store) collectInstance(ctx context.Context, source Source, reader client.Reader) error {
	reports, problem := readReports(ctx, source.InstanceName, reader)
	// The read may have used up the deadline. What it found is still worth recording.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), instanceTimeout)
	defer cancel()
	if err := s.Register(ctx, source); err != nil {
		return err
	}
	for _, report := range reports {
		if err := s.Apply(ctx, source, report); err != nil {
			return err
		}
	}
	return s.Checked(ctx, source, problem)
}

// readReports reads every slot. It returns what it could read together with the first reason
// that something is missing.
func readReports(ctx context.Context, instance string, reader client.Reader) ([]usagereport.Report, Problem) {
	var reports []usagereport.Report
	problem := ProblemNone
	for slot := range usagereport.Slots {
		var object corev1.ConfigMap
		err := reader.Get(ctx, client.ObjectKey{
			Namespace: dcv1beta1.InstanceNamespace(instance), Name: usagereport.ConfigMapName(instance, slot),
		}, &object)
		switch {
		case apierrors.IsNotFound(err):
			return reports, ProblemOff
		case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
			return reports, ProblemDenied
		case err != nil:
			return reports, ProblemUnreachable
		}
		raw := object.BinaryData[usagereport.Key]
		if len(raw) == 0 {
			continue // not published yet
		}
		report, err := usagereport.Decode(raw, instance, slot)
		if err != nil {
			problem = ProblemDamaged
			continue
		}
		reports = append(reports, report)
	}
	return reports, problem
}
