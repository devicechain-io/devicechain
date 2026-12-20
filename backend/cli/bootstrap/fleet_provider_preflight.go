// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const providerPolicyAttestation = "devicechain.io/network-policy-enforced"

type providerInstallCluster struct {
	typed  kubernetes.Interface
	dyn    dynamic.Interface
	disco  discovery.DiscoveryInterface
	config *rest.Config
}

func connectProviderInstall(kubeContext string) (providerInstallCluster, error) {
	cfg, err := RestConfig(kubeContext)
	if err != nil || cfg.Insecure || !strings.HasPrefix(cfg.Host, "https://") {
		return providerInstallCluster{}, errTarget
	}
	cfg.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper { return enrollmentKubeTransport{rt} })
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return providerInstallCluster{}, errTarget
	}
	k, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return providerInstallCluster{}, errTarget
	}
	return providerInstallCluster{k, dyn, k.Discovery(), cfg}, nil
}

func (c providerInstallCluster) problems(ctx context.Context, p providerPlan, namespace string, namespaceOK bool, console *url.URL) []error {
	return c.preflight(ctx, p, namespace, namespaceOK, console, true)
}

func (c providerInstallCluster) preflight(ctx context.Context, p providerPlan, namespace string, namespaceOK bool, console *url.URL, checkGateway bool) []error {
	var problems []error
	var uid string
	var ns *corev1.Namespace
	if c.typed != nil {
		system, err := c.typed.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
		if err == nil {
			uid = string(system.UID)
		}
		if namespaceOK {
			target, err := c.typed.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
			if err == nil && target.DeletionTimestamp == nil && !instanceOwned(namespace, target.Labels) && target.Status.Phase == corev1.NamespaceActive {
				ns = target
			}
		}
	}
	if uid == "" || p.ClusterUID != "" && uid != p.ClusterUID {
		problems = append(problems, errors.New("cluster UID: select and read the intended management cluster and verify its kube-system UID against the plan"))
	}
	if ns == nil {
		problems = append(problems, errors.New("management namespace: use an existing active observer namespace and allow dcctl to read it"))
	}
	// Discovery proves the API exists. The namespace annotation records an
	// operator's independent enforcement test of the CNI in this namespace.
	if ns == nil || ns.Annotations[providerPolicyAttestation] != "true" ||
		!c.serves("networking.k8s.io/v1", "networkpolicies", "NetworkPolicy") {
		problems = append(problems, errors.New("NetworkPolicy enforcement: use a CNI that enforces NetworkPolicy, verify enforcement in the target namespace, then have the cluster administrator annotate it devicechain.io/network-policy-enforced=true"))
	}
	if !c.hasProviderStorage(ctx) {
		problems = append(problems, errors.New("broker storage: make exactly one usable default StorageClass available for the 2 GiB identity broker volume and let dcctl list StorageClasses"))
	}
	if checkGateway && !c.hasProviderGateway(ctx, namespace, ns, console) {
		problems = append(problems, errors.New("Gateway: configure fleet-login-gateway in the release namespace with a programmed fleet-console TLS passthrough listener for the console host and port that admits gateway.networking.k8s.io/v1 TLSRoute"))
	}
	if !c.ownsObserver(ctx, namespace) {
		problems = append(problems, errors.New("observer ownership: install the observer with dcctl fleet-manager install in the selected namespace or repair its FleetManager ownership record before retrying"))
	}
	return problems
}

func (c providerInstallCluster) serves(version, resource, kind string) bool {
	if c.disco == nil {
		return false
	}
	list, err := c.disco.ServerResourcesForGroupVersion(version)
	return err == nil && slices.ContainsFunc(list.APIResources, func(r metav1.APIResource) bool {
		return r.Name == resource && r.Kind == kind && r.Namespaced
	})
}

func (c providerInstallCluster) hasProviderStorage(ctx context.Context) bool {
	if c.typed == nil {
		return false
	}
	classes, err := c.typed.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil || classes.Continue != "" {
		return false
	}
	defaults := 0
	for _, class := range classes.Items {
		if class.Annotations["storageclass.kubernetes.io/is-default-class"] != "true" &&
			class.Annotations["storageclass.beta.kubernetes.io/is-default-class"] != "true" {
			continue
		}
		if class.DeletionTimestamp != nil || class.Provisioner == "" || class.Provisioner == "kubernetes.io/no-provisioner" {
			return false
		}
		defaults++
	}
	return defaults == 1
}

func (c providerInstallCluster) ownsObserver(ctx context.Context, namespace string) bool {
	if c.dyn == nil {
		return false
	}
	fm, err := (dynamicFleetCluster{c.dyn}).fleetManager(ctx)
	return err == nil && fm.Present && fm.SpecNamespace == namespace && requireOwnFleetManager(fm, namespace) == nil
}

func (c providerInstallCluster) hasProviderGateway(ctx context.Context, namespace string, ns *corev1.Namespace, console *url.URL) bool {
	if c.dyn == nil || !validProviderNamespace(namespace) || !c.serves(gatewayGVR.GroupVersion().String(), tlsRouteGVR.Resource, "TLSRoute") {
		return false
	}
	gw, err := c.dyn.Resource(gatewayGVR).Namespace(namespace).Get(ctx, "fleet-login-gateway", metav1.GetOptions{})
	if err != nil || gw.GetDeletionTimestamp() != nil {
		return false
	}
	conditions, _, _ := unstructured.NestedSlice(gw.Object, "status", "conditions")
	if !conditionCurrentTrue(conditions, "Programmed", gw.GetGeneration()) {
		return false
	}
	listeners, _, _ := unstructured.NestedSlice(gw.Object, "spec", "listeners")
	statuses, _, _ := unstructured.NestedSlice(gw.Object, "status", "listeners")
	return slices.ContainsFunc(listeners, func(item interface{}) bool {
		spec, _ := item.(map[string]interface{})
		mode, _, _ := unstructured.NestedString(spec, "tls", "mode")
		return spec["name"] == "fleet-console" && spec["protocol"] == "TLS" && mode == "Passthrough" &&
			fleetListenerMatchesOrigin(spec, console) && fleetListenerAllowsRoute(spec, ns)
	}) && slices.ContainsFunc(statuses, func(item interface{}) bool {
		status, _ := item.(map[string]interface{})
		conds, _, _ := unstructured.NestedSlice(status, "conditions")
		kinds, _, _ := unstructured.NestedSlice(status, "supportedKinds")
		return status["name"] == "fleet-console" && conditionCurrentTrue(conds, "Accepted", gw.GetGeneration()) &&
			conditionCurrentTrue(conds, "Programmed", gw.GetGeneration()) &&
			conditionCurrentTrue(conds, "ResolvedRefs", gw.GetGeneration()) && slices.ContainsFunc(kinds, isTLSRouteKind)
	})
}

func fleetListenerMatchesOrigin(listener map[string]interface{}, console *url.URL) bool {
	if console == nil {
		// Check the Gateway independently when the public plan cannot supply a host.
		return true
	}
	port := int64(443)
	if console.Port() != "" {
		port, _ = strconv.ParseInt(console.Port(), 10, 64)
	}
	hostname, _, _ := unstructured.NestedString(listener, "hostname")
	host := console.Hostname()
	return listener["port"] == port && (hostname == "" || hostname == host ||
		strings.HasPrefix(hostname, "*.") && strings.HasSuffix(host, hostname[1:]))
}

func fleetListenerAllowsRoute(listener map[string]interface{}, ns *corev1.Namespace) bool {
	return listenerAllows(listener, ns, "TLSRoute")
}

func listenerAllows(listener map[string]any, ns *corev1.Namespace, want string) bool {
	kinds, _, _ := unstructured.NestedSlice(listener, "allowedRoutes", "kinds")
	if len(kinds) != 0 && !slices.ContainsFunc(kinds, func(v any) bool { return routeKind(v, want) }) {
		return false
	}
	from, _, _ := unstructured.NestedString(listener, "allowedRoutes", "namespaces", "from")
	switch from {
	case "", "Same", "All":
		return true
	case "Selector":
		if ns == nil {
			return false
		}
		raw, found, err := unstructured.NestedMap(listener, "allowedRoutes", "namespaces", "selector")
		var selector metav1.LabelSelector
		if err != nil || !found || runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &selector) != nil {
			return false
		}
		matcher, err := metav1.LabelSelectorAsSelector(&selector)
		return err == nil && matcher.Matches(labels.Set(ns.Labels))
	default:
		return false
	}
}

func isTLSRouteKind(item interface{}) bool {
	return routeKind(item, "TLSRoute")
}
func routeKind(item any, want string) bool {
	kind, _ := item.(map[string]interface{})
	return kind["kind"] == want && (kind["group"] == nil || kind["group"] == tlsRouteGVR.Group)
}
