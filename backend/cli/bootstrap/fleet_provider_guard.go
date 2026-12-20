// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	typed "k8s.io/client-go/kubernetes/typed/core/v1"
)

// Helm 3 uninstall has no RunWithContext. Carry cancellation through to
// its storage and resource clients, including calls using Background.
type observerTransport struct {
	http.RoundTripper
	ctx context.Context
}
type observerBody struct {
	io.ReadCloser
	done func()
}

func (b observerBody) Close() error { defer b.done(); return b.ReadCloser.Close() }
func (t observerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(req.Context())
	stop := context.AfterFunc(t.ctx, cancel)
	done := func() { stop(); cancel() }
	resp, err := t.RoundTripper.RoundTrip(req.WithContext(ctx))
	if err != nil {
		done()
		return nil, err
	}
	resp.Body = observerBody{resp.Body, done}
	return resp, nil
}

func instanceOwned(name string, labels map[string]string) bool {
	_, claimed := labels[instanceNamespaceLabel]
	return claimed || strings.HasPrefix(name, instanceNamespacePrefix)
}

func (c dynamicFleetCluster) checkNamespace(ctx context.Context, ns string) error {
	obj, err := c.dyn.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}).Get(ctx, ns, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil || obj.GetDeletionTimestamp() != nil || instanceOwned(ns, obj.GetLabels()) {
		return fmt.Errorf("cannot install in instance-owned or unavailable namespace %q", ns)
	}
	return nil
}

// Verify the whole observer manifest against our embedded chart. Never
// render a chart supplied by the cluster. v1.18 has the same observer.
func observerRelease(rel *release.Release, ns string) bool {
	if rel == nil || rel.Name != FleetManagerReleaseName || rel.Namespace != ns || rel.Version < 1 || rel.Info == nil || rel.Chart == nil || rel.Chart.Metadata == nil || rel.Chart.Metadata.Name != FleetManagerReleaseName || len(rel.Hooks) != 0 {
		return false
	}
	tag := rel.Chart.Metadata.AppVersion
	if _, ok := parseRelease(tag); !ok || rel.Chart.Metadata.Version != strings.TrimPrefix(tag, "v") {
		return false
	}
	actual, err := manifestObjects(rel.Manifest)
	if err != nil {
		return false
	}
	dep := actual["Deployment/devicechain-fleet-manager"]
	if dep == nil {
		return false
	}
	containers, _, _ := unstructured.NestedSlice(dep.Object, "spec", "template", "spec", "containers")
	if len(containers) != 1 {
		return false
	}
	container, _ := containers[0].(map[string]any)
	image, _ := container["image"].(string)
	registry, digest, ok := strings.Cut(image, "/operator:"+tag)
	if !ok || registry == "" || digest != "" && (!strings.HasPrefix(digest, "@") || !imageDigestRE.MatchString(digest[1:])) {
		return false
	}
	ch, err := fleetChart(tag)
	if err != nil {
		return false
	}
	files, err := renderProviderInstallPhase(ch, providerPlan{Namespace: ns}, providerImages{operator: fleetImage{Registry: registry, Tag: tag, Digest: strings.TrimPrefix(digest, "@")}}, providerObserverPhase)
	if err != nil {
		return false
	}
	var manifest strings.Builder
	for _, data := range files {
		if strings.TrimSpace(data) != "" {
			fmt.Fprintf(&manifest, "---\n%s\n", data)
		}
	}
	expected, err := manifestObjects(manifest.String())
	return err == nil && reflect.DeepEqual(actual, expected)
}

func (c dynamicFleetCluster) providerOperation(ctx context.Context, ns string) (providerOperation, error) {
	obj, err := c.dyn.Resource(v1.SchemeGroupVersion.WithResource("configmaps")).Namespace(ns).Get(ctx, lifecycleName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return providerOperation{}, nil
	}
	var cm v1.ConfigMap
	var l providerLifecycle
	if err != nil || runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &cm) != nil || l.decode(&cm) != nil || l.state.Namespace != ns {
		return providerOperation{}, errReceipt
	}
	return l.state.Operation, nil
}

var errHelmProvider = errors.New("Helm-managed provider without a dcctl receipt. Keep using helm upgrade with your provider values file. See https://docs.devicechain.io/deployment/fleet-manager#rerun")

func providerStamped(rel *release.Release) bool {
	return rel.Info != nil && strings.HasPrefix(rel.Info.Description, "dcctl-provider/")
}

// Check before asking for dcctl-only installation inputs. A failed upgrade
// may be newer than the deployed Helm-managed provider.
func checkProviderHistory(ctx context.Context, api typed.SecretInterface) error {
	history, err := storage.Init(driver.NewSecrets(&revisionSecrets{SecretInterface: api, work: ctx})).History(FleetManagerReleaseName)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return nil
	}
	if err != nil {
		return errRevision
	}
	for _, rel := range history {
		if fleetProviderEnabled(rel) && !providerStamped(rel) {
			return errHelmProvider
		}
	}
	return nil
}

// Helm can upgrade from a deployed predecessor of a failed revision.
// Uninstall purges history, so retain every validated revision for dispatch.
type observerSnapshot struct {
	latest    *release.Release
	revisions map[int]*release.Release
}

func readObserver(ctx context.Context, cluster fleetClusterState, cfg *action.Configuration, ns string, dryRun bool) (observerSnapshot, providerOperation, error) {
	var snapshot observerSnapshot
	var op providerOperation
	history, err := cfg.Releases.History(FleetManagerReleaseName)
	if err != nil && !errors.Is(err, driver.ErrReleaseNotFound) {
		return snapshot, op, errors.New("cannot verify devicechain-fleet Helm history")
	}
	// A first, client-only dry run needs no access to namespace ConfigMaps.
	if !dryRun || len(history) > 0 {
		op, err = cluster.providerOperation(ctx, ns)
		if err != nil {
			return snapshot, op, err
		}
		if op.Phase != "" {
			if op.Phase != completedPhase {
				return snapshot, op, op.conflict()
			}
			if !dryRun {
				return snapshot, op, errors.New("provider state retained. Use dcctl fleet-manager provider commands and keep the observer in place")
			}
		}
	}
	snapshot.revisions = make(map[int]*release.Release, len(history))
	for _, rel := range history {
		snapshot.revisions[rel.Version] = rel
		if snapshot.latest == nil || snapshot.latest.Version < rel.Version {
			snapshot.latest = rel
		}
	}
	return snapshot, op, nil
}

func guardObserver(ctx context.Context, cluster fleetClusterState, cfg *action.Configuration, ns, verb string, dryRun bool) (observerSnapshot, error) {
	snapshot, op, err := readObserver(ctx, cluster, cfg, ns, dryRun)
	if err != nil {
		return snapshot, err
	}
	advice := "There is no provider " + verb + " command for unverified releases. Leave the release in place"
	for _, rel := range snapshot.revisions {
		stamped := providerStamped(rel)
		if fleetProviderEnabled(rel) || stamped {
			if op.Phase == "" && !stamped {
				return snapshot, fmt.Errorf("observer %s would drop enabled fleet provider values at revision %d. %w", verb, rel.Version, errHelmProvider)
			}
			return snapshot, fmt.Errorf("observer %s would drop enabled fleet provider values at revision %d. %s", verb, rel.Version, advice)
		}
	}
	for _, rel := range snapshot.revisions {
		if rel.Info != nil && rel.Info.Status.IsPending() {
			return snapshot, fmt.Errorf("devicechain-fleet revision %d is %s", rel.Version, rel.Info.Status)
		}
		if !observerRelease(rel, ns) {
			return snapshot, fmt.Errorf("cannot verify devicechain-fleet observer chart at revision %d. %s", rel.Version, advice)
		}
	}
	return snapshot, nil
}

// A concurrent writer can still win between this read and Helm's own read.
func recheckObserver(ctx context.Context, cluster fleetClusterState, cfg *action.Configuration, ns string, expected observerSnapshot, dryRun bool) error {
	now, _, err := readObserver(ctx, cluster, cfg, ns, dryRun)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(now, expected) {
		return errors.New("devicechain-fleet release changed before Helm operation")
	}
	return nil
}
