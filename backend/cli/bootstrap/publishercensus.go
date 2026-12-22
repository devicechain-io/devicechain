// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/natsauth"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// With the census on, a new command-delivery pod does not start until user-management has
// verified the node it runs on. The node's UID is in a TokenReview from this release on.
const censusKubeMajor, censusKubeMinor = 1, 30

// precheckPublisherCensus refuses the census on a cluster that cannot support it, before
// anything is written. Found later, it would be a rollout whose new command-delivery pods
// exit at startup one after another.
func precheckPublisherCensus(ctx context.Context, st *State) error {
	if !publisherCensusOn(st) {
		return nil
	}
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to check its version for claimReadinessCensus.enabled: %w", err)
	}
	return precheckPublisherCensusWith(ctx, typed, st)
}

// precheckPublisherCensusWith is precheckPublisherCensus against a given client.
func precheckPublisherCensusWith(ctx context.Context, typed kubernetes.Interface, st *State) error {
	values := authoringValues(st)
	on := censusEnabled(values)
	wasOn := st.livePublisherCensus || censusEnabled(st.ValuesOverlayRecorded) || censusEnabled(st.deployedReleaseValues)
	if !appliesInfrastructure(st) {
		// A failed run can roll the broker before Helm or the overlay records
		// the change. Check for the old shared grants as well as the new login.
		if on || wasOn || st.ValuesOverlayUnreadable {
			return errSkipCensus
		}
		ns := InstanceNamespace(st.Instance)
		cm, err := typed.CoreV1().ConfigMaps(ns).Get(ctx, natsStatefulSetName+"-config", metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			// A running broker keeps its last configuration after ConfigMap loss.
			pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				return fmt.Errorf("checking for brokers without configuration before --skip-infrastructure: %w", err)
			}
			for _, pod := range pods.Items {
				if brokerPodNameRe.MatchString(pod.Name) {
					return fmt.Errorf("missing configuration for %s: %w", pod.Name, errSkipCensus)
				}
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("checking publisher grants before --skip-infrastructure: %w", err)
		}
		for _, config := range cm.Data {
			if strings.Contains(config, natsauth.ObserverUser) || strings.Contains(config, ".LEAFZ") ||
				strings.Contains(config, ".GATEWAYZ") || strings.Contains(config, ".ROUTEZ") {
				return errSkipCensus
			}
		}
	}
	if on {
		if err := checkCensusCluster(typed, st.Instance); err != nil {
			return err
		}
	}
	owners := censusOwnersEnabled(values)
	wasOwners := st.livePublisherOwners || censusOwnersEnabled(st.deployedReleaseValues) || censusOwnersEnabled(st.ValuesOverlayRecorded)
	if owners || wasOwners {
		if err := checkLeaseRole(ctx, typed, st.Instance, !owners); err != nil {
			return err
		}
	}
	if owners {
		secret, err := typed.CoreV1().Secrets(InstanceNamespace(st.Instance)).Get(ctx, calloutSecretName(st.Instance), metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("reading publisher observer credential: %w", err)
		}
		if err == nil {
			st.observerPassword = string(secret.Data[calloutSecretKeyObserver])
			st.observerHash = string(secret.Data[calloutSecretKeyObserverHash])
		}
	}
	return nil
}

var errSkipCensus = errors.New("cannot reconcile publisher census grants with --skip-infrastructure. Retry without --skip-infrastructure so the broker is updated")

func checkCensusCluster(typed kubernetes.Interface, instance string) error {
	if instance == "" {
		return fmt.Errorf("cannot check claimReadinessCensus.enabled without an instance id")
	}
	v, err := typed.Discovery().ServerVersion()
	if err != nil {
		return fmt.Errorf("reading the Kubernetes version for claimReadinessCensus.enabled: %w", err)
	}
	// Managed clusters report a minor version such as "29+".
	major, majorErr := strconv.Atoi(v.Major)
	minor, minorErr := strconv.Atoi(strings.TrimSuffix(v.Minor, "+"))
	if majorErr != nil || minorErr != nil || major < censusKubeMajor || (major == censusKubeMajor && minor < censusKubeMinor) {
		return fmt.Errorf("claimReadinessCensus.enabled is true, and it needs Kubernetes %d.%d or newer: this cluster reports %q. "+
			"New command-delivery pods could not start here, so nothing has been changed. "+
			"Upgrade the cluster first",
			censusKubeMajor, censusKubeMinor, v.GitVersion)
	}
	return nil
}

// Match devicechain.claimReadinessReleaseName, which gates owner-enrolment.yaml.
func censusOwnersEnabled(values map[string]any) bool {
	raw, _ := lookupPath(values, claimReadinessReleaseValue)
	catalogue, _ := raw.(string)
	return censusEnabled(values) && catalogue != ""
}

// Helm must read and create or patch both resources. Kubernetes also
// requires the permissions being delegated, or explicit escalate and bind.
func checkLeaseRole(ctx context.Context, typed kubernetes.Interface, instance string, removing bool) error {
	const ns, group = "kube-node-lease", "rbac.authorization.k8s.io"
	name := "dc-" + instance + "-owner-review-" + InstanceNamespace(instance)
	var checks []executorAccessRequirement
	verbs := []string{"get", "create", "patch"}
	if removing {
		verbs = []string{"get", "delete"}
	}
	for _, resource := range []string{"roles", "rolebindings"} {
		for _, verb := range verbs {
			target := name
			if verb == "create" {
				target = ""
			}
			r := executorResourceReview(verb, group, resource, ns, target)
			checks = append(checks, executorAccessRequirement{Description: r.description(), Alternatives: [][]executorReview{{r}}})
		}
	}
	if !removing {
		get := executorResourceReview("get", "coordination.k8s.io", "leases", ns, "")
		for _, verb := range []string{"escalate", "bind"} {
			r := executorResourceReview(verb, group, "roles", ns, name)
			checks = append(checks, executorAccessRequirement{Description: r.description(), Alternatives: [][]executorReview{{r}, {get}}})
		}
	}
	if err := reviewAccessRequirements(ctx, typed, checks); err != nil {
		return fmt.Errorf("checking publisher census Role and RoleBinding in %s: %w", ns, err)
	}
	return nil
}

func publisherCensusOn(st *State) bool {
	return censusEnabled(authoringValues(st))
}

func censusEnabled(values map[string]any) bool {
	enabled, _ := lookupPath(values, splitPath("claimReadinessCensus.enabled"))
	return enabled == true
}
