// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-user-management/identity"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
)

var oidcPaths = []string{identity.OpenIDPath, identity.OAuthJwksPath, identity.AuthorizePath, identity.TokenPath, identity.UserinfoPath}

type routeTarget struct {
	name, section, kind, service string
	gvr                          schema.GroupVersionResource
	origin                       *url.URL
}

func (r *providerRollout) route(i int) *unstructured.Unstructured {
	return r.routes[i].object(r.p.Namespace)
}

func (t routeTarget) object(ns string) *unstructured.Unstructured {
	rule := map[string]any{"backendRefs": []any{map[string]any{"name": t.service, "port": int64(9443)}}}
	if t.name == issuerRoute {
		var matches []any
		for _, path := range oidcPaths {
			matches = append(matches, map[string]any{"path": map[string]any{"type": "Exact", "value": path}})
		}
		rule["matches"] = matches
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": t.gvr.GroupVersion().String(), "kind": t.kind,
		"metadata": map[string]any{"name": t.name, "namespace": ns},
		"spec":     map[string]any{"hostnames": []any{t.origin.Hostname()}, "parentRefs": []any{map[string]any{"name": providerGateway, "sectionName": t.section}}, "rules": []any{rule}},
	}}
}

// Compare the complete spec, allowing only Gateway API defaults.
func (r *providerRollout) matchesRoute(obj *unstructured.Unstructured, i int) bool {
	return r.routes[i].matches(obj, r.p.Namespace)
}

func (t routeTarget) matches(obj *unstructured.Unstructured, ns string) bool {
	want := t.object(ns)
	if obj == nil || obj.GetName() != want.GetName() || obj.GetNamespace() != want.GetNamespace() || obj.GroupVersionKind() != want.GroupVersionKind() {
		return false
	}
	spec, _, _ := unstructured.NestedMap(obj.Object, "spec")
	strip := func(refs any, defaults map[string]any) {
		list, _ := refs.([]any)
		for _, item := range list {
			ref, _ := item.(map[string]any)
			for k, d := range defaults {
				if ref[k] == d {
					delete(ref, k)
				}
			}
		}
	}
	strip(spec["parentRefs"], map[string]any{"group": gatewayGVR.Group, "kind": "Gateway", "namespace": ns})
	rules, _ := spec["rules"].([]any)
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		strip(rule["backendRefs"], map[string]any{"group": "", "kind": "Service", "namespace": ns, "weight": int64(1)})
	}
	return reflect.DeepEqual(spec, want.Object["spec"])
}

type gatewayProof struct {
	uid, controller string
	generation      int64
	addresses       []string
}

func (r *providerRollout) gateway(ctx context.Context) (gatewayProof, error) {
	var proof gatewayProof
	gw, err := r.c.dyn.Resource(gatewayGVR).Namespace(r.p.Namespace).Get(ctx, providerGateway, metav1.GetOptions{})
	if err != nil || gw.GetDeletionTimestamp() != nil || gw.GetUID() == "" || gw.GetGeneration() < 1 {
		return proof, refuse(err, errors.New("fleet-login-gateway absent or terminating"))
	}
	proof.uid, proof.generation = string(gw.GetUID()), gw.GetGeneration()
	// Read both listeners before judging any status. One that is not
	// programmed must not hide one that was changed.
	var waiting firstFailure
	conds, _, _ := unstructured.NestedSlice(gw.Object, "status", "conditions")
	if !conditionCurrentTrue(conds, "Programmed", proof.generation) {
		waiting.note(errors.New("fleet-login-gateway Programmed false or stale"))
	}
	class, _, _ := unstructured.NestedString(gw.Object, "spec", "gatewayClassName")
	gc, err := r.c.dyn.Resource(gatewayClassGVR).Get(ctx, class, metav1.GetOptions{})
	if err != nil || gc.GetDeletionTimestamp() != nil {
		return proof, refuse(err, errors.New("GatewayClass unavailable"))
	}
	proof.controller, _, _ = unstructured.NestedString(gc.Object, "spec", "controllerName")
	if proof.controller == "" {
		return proof, errors.New("GatewayClass controllerName missing")
	}
	ns, err := r.c.typed.CoreV1().Namespaces().Get(ctx, r.p.Namespace, metav1.GetOptions{})
	if err != nil {
		return proof, errTarget
	}
	specs, _, _ := unstructured.NestedSlice(gw.Object, "spec", "listeners")
	statuses, _, _ := unstructured.NestedSlice(gw.Object, "status", "listeners")
	for i, t := range r.routes {
		protocol, mode := "HTTPS", "Terminate"
		if i == 1 {
			protocol, mode = "TLS", "Passthrough"
		}
		ok := false
		for _, entry := range specs {
			l, _ := entry.(map[string]any)
			if l["name"] != t.section {
				continue
			}
			tlsMode, _, _ := unstructured.NestedString(l, "tls", "mode")
			if l["hostname"] != t.origin.Hostname() || !fleetListenerMatchesOrigin(l, t.origin) {
				return proof, contradicts(fmt.Errorf("%s listener hostname or port mismatch", t.section))
			}
			if i == 0 {
				refs, _, _ := unstructured.NestedSlice(l, "tls", "certificateRefs")
				if len(refs) != 1 || !localGatewayRef(refs[0], "", "Secret", "fleet-identity-tls", r.p.Namespace) {
					return proof, contradicts(errors.New("fleet-issuer listener requires only the local fleet-identity-tls Secret"))
				}
			}
			ok = l["protocol"] == protocol && tlsMode == mode && listenerAllows(l, ns, t.kind)
		}
		if !ok {
			return proof, contradicts(fmt.Errorf("%s listener TLS mode or route admission refused", t.section))
		}
		ok = false
		for _, entry := range statuses {
			l, _ := entry.(map[string]any)
			if l["name"] != t.section {
				continue
			}
			conds, _, _ = unstructured.NestedSlice(l, "conditions")
			for _, condition := range []string{"Accepted", "ResolvedRefs", "Programmed"} {
				if !conditionCurrentTrue(conds, condition, proof.generation) {
					waiting.note(fmt.Errorf("%s listener %s false or stale", t.section, condition))
				}
			}
			kinds, _, _ := unstructured.NestedSlice(l, "supportedKinds")
			ok = slices.ContainsFunc(kinds, func(v any) bool { return routeKind(v, t.kind) })
		}
		if !ok {
			waiting.note(fmt.Errorf("%s listener missing %s support", t.section, t.kind))
		}
	}
	if waiting.err != nil {
		return proof, waiting.err
	}
	addresses, _, _ := unstructured.NestedSlice(gw.Object, "status", "addresses")
	for _, entry := range addresses {
		a, _ := entry.(map[string]any)
		host, _ := a["value"].(string)
		if a["type"] == "Hostname" && host != "" && len(validation.IsDNS1123Subdomain(host)) == 0 {
			ips, err := net.DefaultResolver.LookupHost(ctx, host)
			if err != nil || len(ips) == 0 {
				return proof, errors.New("Gateway address resolution failed")
			}
			proof.addresses = append(proof.addresses, ips...)
		} else if (a["type"] == nil || a["type"] == "IPAddress") && net.ParseIP(host) != nil {
			proof.addresses = append(proof.addresses, host)
		} else {
			return proof, errors.New("unsupported Gateway address")
		}
	}
	if len(proof.addresses) == 0 {
		return proof, errors.New("Gateway has no advertised addresses")
	}
	slices.Sort(proof.addresses)
	return proof, nil
}

// Only omitted fields get API defaults. Explicitly empty group means core.
func localGatewayRef(value any, group, kind, name, namespace string) bool {
	ref, _ := value.(map[string]any)
	for key, want := range map[string]string{"group": group, "kind": kind, "namespace": namespace} {
		if got, ok := ref[key]; ok && got != want {
			return false
		}
	}
	return ref["name"] == name
}

// The issuer listener terminates TLS. Require the customer's independent
// trust policy for the second hop before attaching an HTTPRoute.
func (r *providerRollout) backendTLS(ctx context.Context, g gatewayProof) error {
	refusal := errors.New("fleet-issuer BackendTLSPolicy must verify the identity Service with the issuer hostname and --builtin-ca")
	policies, err := r.c.dyn.Resource(gatewayGVR.GroupVersion().WithResource("backendtlspolicies")).Namespace(r.p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || policies.GetContinue() != "" {
		return refusal
	}
	found, accepted := false, true
	for _, obj := range policies.Items {
		refs, _, _ := unstructured.NestedSlice(obj.Object, "spec", "targetRefs")
		for _, v := range refs {
			ref, _ := v.(map[string]any)
			if ref["name"] != identityService || ref["kind"] != "Service" {
				continue
			}
			if found || ref["group"] != "" || ref["sectionName"] != nil || obj.GetDeletionTimestamp() != nil || obj.GetGeneration() < 1 {
				return contradicts(refusal)
			}
			found = true
			validation, _, _ := unstructured.NestedMap(obj.Object, "spec", "validation")
			ca, _, _ := unstructured.NestedSlice(validation, "caCertificateRefs")
			if len(ca) != 1 || len(validation) != 2 || validation["hostname"] != r.routes[0].origin.Hostname() {
				return contradicts(refusal)
			}
			cert, _ := ca[0].(map[string]any)
			name, _ := cert["name"].(string)
			if cert["kind"] != "ConfigMap" || cert["group"] != "" || name == "" {
				return contradicts(refusal)
			}
			cm, err := r.c.typed.CoreV1().ConfigMaps(r.p.Namespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil || cm.Immutable == nil || !*cm.Immutable || cm.UID == "" || cm.ResourceVersion == "" || cm.DeletionTimestamp != nil || !bytes.Equal([]byte(cm.Data["ca.crt"]), r.trust["builtin.crt"]) {
				return refuse(err, refusal)
			}
			version := name + "/" + string(cm.UID) + "/" + cm.ResourceVersion
			if r.policyCA != "" && r.policyCA != version {
				if strings.HasPrefix(r.policyCA, name+"/"+string(cm.UID)+"/") {
					return refusal // the same immutable CA with edited metadata
				}
				return contradicts(refusal)
			}
			r.policyCA, r.policyHistory = version, cm.Annotations[publishedVersion]
			attached := false
			ancestors, _, _ := unstructured.NestedSlice(obj.Object, "status", "ancestors")
			for _, a := range ancestors {
				parent, _ := a.(map[string]any)
				conds, _, _ := unstructured.NestedSlice(parent, "conditions")
				ref, _, _ := unstructured.NestedMap(parent, "ancestorRef")
				if !localGatewayRef(ref, gatewayGVR.Group, "Gateway", providerGateway, r.p.Namespace) ||
					ref["sectionName"] != nil && ref["sectionName"] != r.routes[0].section ||
					ref["port"] != nil && !fleetListenerMatchesOrigin(ref, r.routes[0].origin) {
					continue
				}
				if parent["controllerName"] == g.controller && conditionCurrentTrue(conds, "Accepted", obj.GetGeneration()) {
					attached = true
				}
			}
			// Go on, because a second policy would be a contradiction.
			accepted = accepted && attached
		}
	}
	if !found {
		return contradicts(refusal)
	}
	if !accepted {
		return refusal
	}
	return nil
}

func (r *providerRollout) accepted(obj *unstructured.Unstructured, i int, g gatewayProof) error {
	t := r.routes[i]
	parents, _, _ := unstructured.NestedSlice(obj.Object, "status", "parents")
	gw := new(unstructured.Unstructured)
	gw.SetName(providerGateway)
	gw.SetNamespace(r.p.Namespace)
	if len(parents) != 1 {
		return fmt.Errorf("%s missing or ambiguous Gateway parent", t.name)
	}
	for _, item := range parents {
		p, _ := item.(map[string]any)
		section, _, _ := unstructured.NestedString(p, "parentRef", "sectionName")
		if section != t.section || p["controllerName"] != g.controller || !routeParentIsGateway(p, r.p.Namespace, gw) {
			continue
		}
		conds, _, _ := unstructured.NestedSlice(p, "conditions")
		for _, kind := range []string{"Accepted", "ResolvedRefs"} {
			if obj.GetGeneration() < 1 || !conditionCurrentTrue(conds, kind, obj.GetGeneration()) {
				return fmt.Errorf("%s %s false or stale", t.name, kind)
			}
		}
		return nil
	}
	return fmt.Errorf("%s missing expected Gateway parent, listener or controller", t.name)
}

func (r *providerRollout) routeOwner(obj *unstructured.Unstructured, i int) bool {
	return obj != nil && r.record.Operation != "" && obj.GetAnnotations()[operationKey] == r.record.Operation && r.owned(obj) && obj.GetAnnotations()[attemptKey] == fmt.Sprint(r.last.Version) && r.matchesRoute(obj, i) && (r.record.UID[i] == "" || r.record.UID[i] == obj.GetUID())
}

func overlaps(pattern, host string) bool {
	return pattern == "" || pattern == host || strings.HasPrefix(pattern, "*.") && strings.HasSuffix(host, pattern[1:])
}

func (r *providerRollout) exposure(ctx context.Context, open int) error {
	return r.exposureOf(ctx, open, false)
}

// With absentOK, any of the first open routes may already be gone: the
// operator may have closed traffic before a compromised rotation. A route
// that is present must still be the one this install owns.
func (r *providerRollout) exposureOf(ctx context.Context, open int, absentOK bool) error {
	services, err := r.c.typed.CoreV1().Services(r.p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || services.Continue != "" {
		return errors.New("Service exposure inventory incomplete")
	}
	for i := range services.Items {
		svc := &services.Items[i]
		// The provider namespace is dedicated. A second external Service
		// can select an injected label or bypass selectors with manual endpoints.
		if svc.Spec.Type == v1.ServiceTypeLoadBalancer || svc.Spec.Type == v1.ServiceTypeNodePort || len(svc.Spec.ExternalIPs) != 0 || len(svc.Status.LoadBalancer.Ingress) != 0 {
			return contradicts(fmt.Errorf("direct Service exposure through %s", svc.Name))
		}
		for _, target := range []string{providerService, identityService, brokerService} {
			if svc.Name != target && svc.Spec.Selector["app.kubernetes.io/name"] != target {
				continue
			}
			if svc.Name != target || !r.owned(svc) || svc.Spec.Type != v1.ServiceTypeClusterIP || len(svc.Spec.ExternalIPs) != 0 || svc.Spec.ExternalName != "" || len(svc.Status.LoadBalancer.Ingress) != 0 || svc.Spec.PublishNotReadyAddresses || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].NodePort != 0 || len(svc.Spec.Selector) != 1 || svc.Spec.Selector["app.kubernetes.io/name"] != target {
				return contradicts(fmt.Errorf("alternate or foreign Service %s exposes %s", svc.Name, target))
			}
		}
	}
	if err := r.serviceAliases(ctx, services.Items); err != nil {
		return err
	}
	ings, err := r.c.typed.NetworkingV1().Ingresses("").List(ctx, metav1.ListOptions{})
	if err != nil || ings.Continue != "" {
		return errors.New("Ingress exposure inventory incomplete")
	}
	for _, ing := range ings.Items {
		if ing.Namespace == r.p.Namespace && ing.Spec.DefaultBackend != nil {
			return contradicts(fmt.Errorf("alternate Ingress %s", ing.Name))
		}
		for _, rule := range ing.Spec.Rules {
			for _, t := range r.routes {
				if overlaps(rule.Host, t.origin.Hostname()) {
					return contradicts(fmt.Errorf("overlapping Ingress %s", ing.Name))
				}
				if ing.Namespace == r.p.Namespace && rule.HTTP != nil {
					for _, path := range rule.HTTP.Paths {
						if path.Backend.Service != nil && path.Backend.Service.Name == t.service {
							return contradicts(fmt.Errorf("alternate Ingress %s", ing.Name))
						}
					}
				}
			}
		}
	}
	seen := [2]bool{}
	gw := new(unstructured.Unstructured)
	gw.SetName(providerGateway)
	gw.SetNamespace(r.p.Namespace)
	for _, gvr := range []schema.GroupVersionResource{httpRouteGVR, tlsRouteGVR, gatewayGVR.GroupVersion().WithResource("grpcroutes"), {Group: gatewayGVR.Group, Version: "v1alpha2", Resource: "tcproutes"}} {
		routes, err := r.c.dyn.Resource(gvr).List(ctx, metav1.ListOptions{})
		if apierrors.IsNotFound(err) && gvr != tlsRouteGVR && gvr != httpRouteGVR {
			continue
		}
		if err != nil || routes.GetContinue() != "" {
			return fmt.Errorf("%s exposure inventory incomplete", gvr.Resource)
		}
		for j := range routes.Items {
			obj := &routes.Items[j]
			hosts, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "hostnames")
			for i, t := range r.routes {
				if gvr == t.gvr && obj.GetName() == t.name && obj.GetNamespace() == r.p.Namespace {
					if i >= open || !r.routeOwner(obj, i) {
						return contradicts(fmt.Errorf("foreign or unexpected route %s", t.name))
					}
					seen[i] = true
					continue
				}
				for _, h := range hosts {
					if overlaps(h, t.origin.Hostname()) {
						return contradicts(fmt.Errorf("overlapping route %s", obj.GetName()))
					}
				}
				parents, _, _ := unstructured.NestedSlice(obj.Object, "spec", "parentRefs")
				for _, v := range parents {
					parent, _ := v.(map[string]any)
					// Another namespace can have a Gateway of the same name.
					if len(hosts) == 0 && routeParentIsGateway(map[string]any{"parentRef": parent}, obj.GetNamespace(), gw) {
						return contradicts(fmt.Errorf("wildcard route %s", obj.GetName()))
					}
				}
				rules, _, _ := unstructured.NestedSlice(obj.Object, "spec", "rules")
				for _, v := range rules {
					rule, _ := v.(map[string]any)
					refs, _, _ := unstructured.NestedSlice(rule, "backendRefs")
					for _, item := range refs {
						ref, _ := item.(map[string]any)
						ns, _ := ref["namespace"].(string)
						if ns == "" {
							ns = obj.GetNamespace()
						}
						if ns == r.p.Namespace && (ref["name"] == t.service || ref["name"] == brokerService) {
							return contradicts(fmt.Errorf("alternate backend route %s", obj.GetName()))
						}
					}
				}
			}
		}
	}
	for i := 0; i < open; i++ {
		if !seen[i] && !absentOK && !(r.uninstalling() && r.fence.lifecycle.state.Operation.Phase == "withdrawing") {
			return contradicts(fmt.Errorf("missing route %s", r.routes[i].name))
		}
	}
	return nil
}

// Look for an otherwise innocuous ClusterIP alias that a different route
// could reach. Check both selected pods and manually supplied slice addresses.
func (r *providerRollout) serviceAliases(ctx context.Context, services []v1.Service) error {
	k, ns := r.c.typed, r.p.Namespace
	pods, err := k.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil || pods.Continue != "" {
		return errors.New("provider pod exposure inventory incomplete")
	}
	ips := map[string]string{}
	for _, pod := range pods.Items {
		name := pod.Labels["app.kubernetes.io/name"]
		if name != providerService && name != identityService && name != brokerService {
			continue
		}
		if pod.Status.PodIP != "" {
			ips[pod.Status.PodIP] = name
		}
		for _, svc := range services {
			if svc.Name != name && len(svc.Spec.Selector) > 0 && labels.SelectorFromSet(svc.Spec.Selector).Matches(labels.Set(pod.Labels)) {
				return contradicts(fmt.Errorf("alternate Service %s selects %s", svc.Name, name))
			}
		}
	}
	endpoints, err := k.DiscoveryV1().EndpointSlices(ns).List(ctx, metav1.ListOptions{})
	if err != nil || endpoints.Continue != "" {
		return errors.New("EndpointSlice exposure inventory incomplete")
	}
	for _, s := range endpoints.Items {
		for _, ep := range s.Endpoints {
			for _, address := range ep.Addresses {
				if target := ips[address]; target != "" && s.Labels["kubernetes.io/service-name"] != target {
					return contradicts(fmt.Errorf("alternate EndpointSlice %s exposes %s", s.Name, target))
				}
			}
		}
	}
	return nil
}
