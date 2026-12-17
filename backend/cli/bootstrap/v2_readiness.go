// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/fatih/color"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/workqueue"
)

// Include bridge release candidates. Only build stamps count, never --version.
func (o UpgradeOptions) checkV2Readiness() bool {
	if o.areaChangeRequested() || isV2Build(o.DcctlVersion) {
		return false
	}
	for _, version := range []string{DefaultImageVersion, o.DcctlVersion} {
		if v, ok := releaseCore(version); ok && v[0] == 1 && v[1] == 18 {
			return true
		}
	}
	return false
}

// warnV2Readiness runs before the lock and rollout, while the old replicas
// still have their counters. No finding or failed observation is an upgrade error.
func warnV2Readiness(ctx context.Context, typed kubernetes.Interface, crd *apiextensionsv1.CustomResourceDefinition, st *State) {
	warn := func(message string) {
		out(ctx).println(color.YellowString("  warning: v2.0 readiness: %s", message))
	}
	choice := frontEndChoice{Controller: st.IngressController, Legacy: st.LegacyIngress}
	if message := nginxNotice(choice, st.gatewayClassAvailable, true); message != "" {
		warn(message)
	}
	if message := storageReadiness(ctx, typed, crd, st.KubeContext); message != "" {
		warn(message)
	}
	observed, complete := unscopedClientCredentials(ctx, typed, st.Instance)
	if observed {
		warn("user-management has observed client_credentials requests with a resource but no scope. " +
			"v2.0 will reject these requests by default with invalid_scope. Update affected clients to request an explicit scope, " +
			"or omit resource when an unbound token is required.")
	}
	if !complete {
		warn("could not check all user-management replicas for unscoped client_credentials requests. " +
			"Check the OAuth counter in your monitoring system before upgrading to v2.0.")
	}
}

func storageReadiness(ctx context.Context, typed kubernetes.Interface, crd *apiextensionsv1.CustomResourceDefinition, kubeContext string) string {
	const unavailable = "could not verify Instance storage migration evidence. Check access to the operator namespace and the storage checkpoint before upgrading to v2.0."
	ns, err := operator.Namespace()
	if err != nil {
		return unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	storage := instanceStorageVersion(crd)
	_, err = checkInstanceStorageProof(ctx, typed, ns, crd, storage)
	var invalid invalidStorageCheckpoint
	switch {
	case err == nil:
		return ""
	case storage == "v1beta1":
		return fmt.Sprintf("the Instance CRD still stores v1beta1. Run the v1.18 `dcctl install` to switch storage to v1, "+
			"then run `dcctl instances rewrite-storage --kube-context %s` before upgrading to v2.0.", kubeContext)
	case errors.Is(err, errStorageNotV1):
		return fmt.Sprintf("Instance storage migration is incomplete. Run `dcctl instances rewrite-storage --kube-context %s` "+
			"to finish the migration before upgrading to v2.0.", kubeContext)
	case errors.As(err, &invalid):
		return fmt.Sprintf("Instance storage reports v1, but the completed rewrite or fresh-install record could not be verified. "+
			"Check the storage checkpoint and follow the recovery guidance from `dcctl instances rewrite-storage --kube-context %s` before upgrading to v2.0.", kubeContext)
	default:
		return unavailable
	}
}

// Each replica has its own counter. A failed scrape cannot erase a positive
// sample elsewhere, and even a complete observation cannot rule out past use.
func unscopedClientCredentials(ctx context.Context, typed kubernetes.Interface, instance string) (observed, complete bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ns := InstanceNamespace(instance)
	pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel + "=user-management"})
	if err != nil {
		return false, false
	}
	var names []string
	for i := range pods.Items {
		if !fenceTerminalPod(&pods.Items[i]) {
			names = append(names, pods.Items[i].Name)
		}
	}
	// Positions not reached before the deadline count as incomplete too.
	results := make([]struct{ positive, checked bool }, len(names))
	workqueue.ParallelizeUntil(ctx, 4, len(names), func(i int) {
		raw, err := userManagementMetrics(ctx, typed, ns, names[i])
		if err == nil {
			results[i].positive, results[i].checked = unscopedSample(raw)
		}
	})
	complete = len(names) > 0
	for _, result := range results {
		observed = observed || result.positive
		complete = complete && result.checked
	}
	return observed, complete
}

var userManagementMetrics = func(ctx context.Context, typed kubernetes.Interface, ns, pod string) ([]byte, error) {
	body, err := typed.CoreV1().Pods(ns).ProxyGet("http", pod, "8083", "/metrics", nil).Stream(ctx)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return readMetricsLimited(body)
}

// maxMetricsBytes bounds one replica's scrape; the 5 s deadline alone does not bound memory.
const maxMetricsBytes = 8 << 20

var errMetricsTooLarge = errors.New("metrics response exceeds the size limit")

// readMetricsLimited reads at most maxMetricsBytes; an oversize body is an error, so the
// observation counts as incomplete.
func readMetricsLimited(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxMetricsBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxMetricsBytes {
		return nil, errMetricsTooLarge
	}
	return raw, nil
}

func unscopedSample(raw []byte) (positive, checked bool) {
	const counter = "devicechain_usermanagement_oauth_unscoped_client_credentials_total"
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(raw))
	// The parser returns the families it read before an error: a positive sample ahead of
	// malformed data still counts, but the observation is then incomplete.
	checked = err == nil
	for _, sample := range families[counter].GetMetric() {
		for _, label := range sample.GetLabel() {
			if label.GetName() == "verdict" && label.GetValue() == string(auth.VerdictWouldReject) &&
				(sample.GetCounter().GetValue() > 0 || sample.GetUntyped().GetValue() > 0) {
				return true, checked
			}
		}
	}
	return false, checked
}
