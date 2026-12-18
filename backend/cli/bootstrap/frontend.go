// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/fatih/color"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const (
	frontEndGateway = "gateway"
	frontEndAuto    = "auto"

	// traefikGatewayClass is the GatewayClass the cluster root registers (OpenTofu
	// gateway_class) and the chart's ingress.gateway.className default names.
	traefikGatewayClass = "traefik"
	// instanceGatewayName is the Gateway the chart renders in every instance namespace.
	instanceGatewayName = "devicechain"
)

var gatewayGVR = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}
var httpRouteGVR = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}
var gatewayClassGVR = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses"}

// AnnotationIngressController holds the front-end choice written by earlier dcctl releases.
const AnnotationIngressController = "core.devicechain.io/ingress-controller"

// ValidateFrontEnd validates the optional --ingress-controller value.
func ValidateFrontEnd(v string) error {
	if v == "" || v == frontEndGateway || v == frontEndAuto {
		return nil
	}
	return fmt.Errorf("--ingress-controller %q is unsupported; use --ingress-controller gateway (Traefik and the Gateway API)", v)
}

const gatewayMigration = "Use v1.18 dcctl to move traffic to the Traefik Gateway, verify it serves the host, and remove the legacy Ingress objects before upgrading to v2.0."

func applyIngressControllerChoice(st *State, inst *dcv1beta1.Instance, opts UpgradeOptions) error {
	if err := ValidateFrontEnd(opts.IngressController); err != nil {
		return err
	}
	if recorded := inst.Annotations[AnnotationIngressController]; recorded != "" && recorded != frontEndGateway {
		return fmt.Errorf("instance %q has an unsupported front end %q recorded in %s. %s",
			st.Instance, recorded, AnnotationIngressController, gatewayMigration)
	}
	return nil
}

type frontEndFacts struct {
	GatewayClass          bool
	InstanceHasIngress    bool
	InstanceGatewaySecret string
}

var readFrontEndFacts = func(ctx context.Context, kubeContext, instance string) (frontEndFacts, error) {
	dyn, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return frontEndFacts{}, fmt.Errorf("connecting to the cluster to check the instance Gateway: %w", err)
	}
	ingresses, err := typed.NetworkingV1().Ingresses(InstanceNamespace(instance)).List(ctx, metav1.ListOptions{})
	if err != nil {
		return frontEndFacts{}, fmt.Errorf("checking the instance for legacy Ingress objects: %w", err)
	}
	for _, ingress := range ingresses.Items {
		switch ingress.Name {
		case "devicechain-api", "devicechain-integrations", "devicechain-wellknown", "devicechain-web",
			"devicechain-update-upload", "devicechain-update-download":
			return frontEndFacts{InstanceHasIngress: true}, nil
		}
	}
	gc, err := getGatewayAPIObject(ctx, dyn, gatewayClassGVR, "", traefikGatewayClass)
	if err != nil {
		return frontEndFacts{}, fmt.Errorf("looking for GatewayClass %s: %w", traefikGatewayClass, err)
	}
	gw, err := getGatewayAPIObject(ctx, dyn, gatewayGVR, InstanceNamespace(instance), instanceGatewayName)
	if err != nil {
		return frontEndFacts{}, fmt.Errorf("looking for this instance's Gateway: %w", err)
	}
	facts := frontEndFacts{GatewayClass: gc != nil}
	if gw != nil {
		facts.InstanceGatewaySecret = gatewayListenerSecret(gw.Object)
	}
	return facts, nil
}

// getGatewayAPIObject is a Get that treats an absent CRD as an absent object (nil).
func getGatewayAPIObject(ctx context.Context, dyn dynamic.Interface, gvr schema.GroupVersionResource,
	namespace, name string) (*unstructured.Unstructured, error) {
	var obj *unstructured.Unstructured
	var err error
	if namespace == "" {
		obj, err = dyn.Resource(gvr).Get(ctx, name, metav1.GetOptions{})
	} else {
		obj, err = dyn.Resource(gvr).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	}
	switch {
	case err == nil:
		return obj, nil
	case apierrors.IsNotFound(err), meta.IsNoMatchError(err):
		return nil, nil
	default:
		return nil, err
	}
}

// gatewayListenerSecret is the certificate Secret a Gateway's https listener names.
func gatewayListenerSecret(obj map[string]interface{}) string {
	listeners, _, _ := unstructured.NestedSlice(obj, "spec", "listeners")
	for _, l := range listeners {
		lm, ok := l.(map[string]interface{})
		if !ok || lm["name"] != "https" {
			continue
		}
		refs, _, _ := unstructured.NestedSlice(lm, "tls", "certificateRefs")
		for _, r := range refs {
			if rm, ok := r.(map[string]interface{}); ok {
				if n, ok := rm["name"].(string); ok {
					return n
				}
			}
		}
	}
	return ""
}

// settleFrontEnd refuses an incomplete cutover and keeps the live Gateway's TLS Secret.
func settleFrontEnd(ctx context.Context, st *State) error {
	facts, err := readFrontEndFacts(ctx, st.KubeContext, st.Instance)
	if err != nil {
		if !st.DryRun {
			return err
		}
		out(ctx).println(color.YellowString("  warning: could not check the cluster's Gateway (%v); this rehearsal assumes Traefik is available.", err))
		facts.GatewayClass = true
	}
	if facts.InstanceHasIngress {
		return fmt.Errorf("instance %q still has legacy Ingress objects. %s", st.Instance, gatewayMigration)
	}
	if !facts.GatewayClass {
		return fmt.Errorf("this cluster has no GatewayClass %s. Run dcctl install to install Traefik and the Gateway API", traefikGatewayClass)
	}
	st.GatewayTLSSecret = ""
	if facts.InstanceGatewaySecret != defaultTLSSecret {
		st.GatewayTLSSecret = facts.InstanceGatewaySecret
	}
	out(ctx).printf("  front end        gateway (Traefik)\n")
	return checkNginxOnlyOverlay(out(ctx), st)
}

const defaultTLSSecret = "devicechain-tls"

// nginxOnlyOverlayKeys are the tunable values that only mean something to the Ingress objects.
var nginxOnlyOverlayKeys = [][]string{
	{"ingress", "uploadMaxBodySize"},
	{"ingress", "className"},
	{"ingress", "annotations"},
}

func effectiveOverlay(st *State) map[string]interface{} {
	if len(st.ValuesOverlay) == 0 {
		return st.ValuesOverlay
	}
	overlay := deepCopyValues(st.ValuesOverlay)
	for _, path := range nginxOnlyOverlayKeys {
		deletePath(overlay, path)
	}
	return overlay
}

// checkNginxOnlyOverlay says what the retirement does to this run's overlay, before anything
// is written. A value the operator just typed is REFUSED, not dropped: they would otherwise
// believe the edge enforces it. One the instance already recorded is dropped with a warning,
// because the operator did not just choose it.
func checkNginxOnlyOverlay(c console, st *State) error {
	if len(st.ValuesOverlay) == 0 {
		return nil
	}
	var kept, fresh []string
	for _, path := range nginxOnlyOverlayKeys {
		v, ok := lookupPath(st.ValuesOverlay, path)
		if !ok {
			continue
		}
		key := strings.Join(path, ".")
		if rv, was := lookupPath(st.ValuesOverlayRecorded, path); was && fmt.Sprint(rv) == fmt.Sprint(v) {
			kept = append(kept, key)
		} else {
			fresh = append(fresh, key)
		}
	}
	if len(fresh) > 0 {
		return fmt.Errorf("the values overlay sets %s, which only the Ingress front end reads, and this instance "+
			"is served by the Gateway: use ingress.gateway.className and ingress.gateway.annotations for the Gateway, or "+
			"functionalAreas.update-management.config.updates.maxArtifactBytes to limit artifacts",
			strings.Join(fresh, ", "))
	}
	if len(kept) > 0 {
		c.println(color.YellowString("  warning: the overlay recorded on this instance sets %s; the Gateway front end has "+
			"no use for it. Remove the obsolete keys from your values overlay.",
			strings.Join(kept, ", ")))
	}
	return nil
}

func lookupPath(m map[string]interface{}, path []string) (interface{}, bool) {
	var cur interface{} = m
	for _, seg := range path {
		mm, ok := cur.(map[string]interface{})
		if !ok {
			return nil, false
		}
		if cur, ok = mm[seg]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func deletePath(m map[string]interface{}, path []string) {
	for _, seg := range path[:len(path)-1] {
		next, ok := m[seg].(map[string]interface{})
		if !ok {
			return
		}
		m = next
	}
	delete(m, path[len(path)-1])
}

// The --aws-nlb values.
const (
	awsNLBTraefik = "traefik"
	awsNLBAll     = "all"
	awsNLBNone    = "none"
)

// ValidateAWSNLB refuses a value --aws-nlb does not take. Empty is "keep what is there".
func ValidateAWSNLB(v string) error {
	switch v {
	case "", awsNLBTraefik, awsNLBAll, awsNLBNone:
		return nil
	}

	return fmt.Errorf("--aws-nlb %q: use traefik, all or none (or omit it to preserve the Traefik Service)", v)
}

const traefikNamespace = "traefik"

// awsNLBOnService is whether the root's controller Service carries the NLB annotation, and
// whether such a Service (a LoadBalancer) exists at all.
func awsNLBOnService(ctx context.Context, typed kubernetes.Interface, ns, selector string) (annotated, exists bool, err error) {
	svcs, err := typed.CoreV1().Services(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return false, false, fmt.Errorf("listing the Services in %s: %w", ns, err)
	}
	for _, s := range svcs.Items {
		if s.Spec.Type != corev1.ServiceTypeLoadBalancer {
			continue
		}
		exists = true
		if s.Annotations[awsLoadBalancerTypeAnnotation] == "nlb" {
			annotated = true
		}
	}
	return annotated, exists, nil
}

// awsNLBPlan preserves the live Service's setting when --aws-nlb is omitted.
func awsNLBPlan(ctx context.Context, typed kubernetes.Interface, mode string) (vars, warnings []string, err error) {
	if err := ValidateAWSNLB(mode); err != nil {
		return nil, nil, err
	}
	have, exists, err := awsNLBOnService(ctx, typed, traefikNamespace,
		"app.kubernetes.io/name=traefik,app.kubernetes.io/instance=traefik-"+traefikNamespace)
	if err != nil {
		return nil, nil, err
	}
	want := have
	switch mode {
	case awsNLBTraefik, awsNLBAll:
		want = true
	case awsNLBNone:
		want = false
	}
	if want {
		vars = append(vars, "traefik_aws_nlb=true")
	}
	if exists && want != have {
		warnings = append(warnings, "--aws-nlb changes the Traefik Service: AWS replaces the load balancer. Repoint DNS to its new hostname afterwards")
	}
	return vars, warnings, nil
}

// awsLoadBalancerTypeAnnotation is what makes EKS provision a Network Load Balancer.
const awsLoadBalancerTypeAnnotation = "service.beta.kubernetes.io/aws-load-balancer-type"

// settleClusterFrontEnd preserves the live Traefik Service settings across installs.
func settleClusterFrontEnd(ctx context.Context, st *State, typed kubernetes.Interface) error {
	if typed == nil {
		return nil // a first-install rehearsal
	}
	nlb, nlbWarnings, err := awsNLBPlan(ctx, typed, st.AWSNLB)
	if err != nil {
		return err
	}
	var dyn dynamic.Interface
	if d, _, _, derr := kubeClients(st.KubeContext); derr == nil {
		dyn = d
	}
	mqttVars, mqttWarnings, err := mqttGatewayPlan(ctx, typed, dyn, st.MQTTGateway)
	if err != nil {
		return err
	}
	st.ClusterFrontEndVars = append(nlb, mqttVars...)
	if looksLocal(st.KubeContext) {
		st.ClusterFrontEndVars = append(st.ClusterFrontEndVars, "traefik_use_host_port=true")
	}
	for _, w := range append(nlbWarnings, mqttWarnings...) {
		out(ctx).println(color.YellowString("  warning: %s", w))
	}
	return nil
}

var certificateGVR = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}

// gatewayCertTimeout bounds the wait for the Gateway's Certificate. Variables, so a test need not wait.
var (
	gatewayCertTimeout = 5 * time.Minute
	gatewayCertPoll    = 3 * time.Second
)

// gatewayCertificateSecret is the ONE predicate for "a cert-manager Certificate is expected for
// this Gateway": its https listener names a Secret AND the Gateway asks cert-manager to fill it
// (an Issuer or ClusterIssuer annotation, or the ACME shorthand). It returns that Secret, or ""
// when nothing is expected (no TLS, or a Secret the operator supplies). Read off the Gateway
// itself, so it is what is deployed, not a second reading of the flags. The wait after an
// upgrade and the drop/remove checks both ask it.
func gatewayCertificateSecret(g *unstructured.Unstructured) string {
	secret := gatewayListenerSecret(g.Object)
	ann := g.GetAnnotations()
	if secret != "" && (ann["cert-manager.io/issuer"] != "" || ann["cert-manager.io/cluster-issuer"] != "" ||
		ann["kubernetes.io/tls-acme"] == "true") {
		return secret
	}
	return ""
}

// gatewaySecretOf is the Secret the Gateway's listener names for this run.
func gatewaySecretOf(st *State) string {
	if st.GatewayTLSSecret != "" {
		return st.GatewayTLSSecret
	}
	return defaultTLSSecret
}

// gatewayCertificateState looks through an instance namespace's Certificates for the one issuing
// into secret, and says whether it is the Gateway's and Ready.
//
// 🔴 "A CERTIFICATE EXISTS FOR THAT SECRET" IS NOT ENOUGH. cert-manager's Gateway support refuses a
// Certificate it does not control and does not come back to it, so a Certificate left over from an
// Ingress (or made by hand) under the Gateway's Secret name leaves the Gateway with no certificate
// of its own, silently, while something named right sits in the namespace. It has to be controlled
// BY THE GATEWAY, and Ready.
func gatewayCertificateState(certs []unstructured.Unstructured, secret string) (ready bool, why string) {
	for i := range certs {
		c := &certs[i]
		if got, _, _ := unstructured.NestedString(c.Object, "spec", "secretName"); got != secret {
			continue
		}
		owned := false
		for _, o := range c.GetOwnerReferences() {
			if o.Kind == "Gateway" && o.Name == instanceGatewayName && o.Controller != nil && *o.Controller {
				owned = true
			}
		}
		if !owned {
			return false, fmt.Sprintf("Certificate %s issues into Secret %s but is not controlled by the Gateway %s, "+
				"and cert-manager will not adopt it. Delete it (kubectl -n %s delete certificate %s) so the Gateway's own is created",
				c.GetName(), secret, instanceGatewayName, c.GetNamespace(), c.GetName())
		}
		conds, _, _ := unstructured.NestedSlice(c.Object, "status", "conditions")
		for _, cond := range conds {
			if cm, ok := cond.(map[string]interface{}); ok && cm["type"] == "Ready" {
				if cm["status"] == "True" {
					return true, ""
				}
				return false, fmt.Sprintf("Certificate %s is not Ready: %v", c.GetName(), cm["message"])
			}
		}
		return false, fmt.Sprintf("Certificate %s has not reported Ready yet", c.GetName())
	}
	return false, fmt.Sprintf("no Certificate issues into Secret %s: cert-manager has not created the Gateway's (is its Gateway "+
		"support on? `kubectl -n cert-manager logs deploy/cert-manager` says)", secret)
}

// waitForGatewayCertificate waits for a usable certificate on the live Gateway.
func waitForGatewayCertificate(ctx context.Context, dyn dynamic.Interface, st *State) error {
	ns := InstanceNamespace(st.Instance)
	g, err := getGatewayAPIObject(ctx, dyn, gatewayGVR, ns, instanceGatewayName)
	if err != nil {
		return out(ctx).fail("reading the instance's Gateway", err)
	}
	if g == nil {
		return nil
	}
	secret := gatewayCertificateSecret(g)
	if secret == "" {
		return nil
	}
	out(ctx).doing("waiting for the Gateway's certificate")
	deadline := time.Now().Add(gatewayCertTimeout)
	for {
		list, err := dyn.Resource(certificateGVR).Namespace(ns).List(ctx, metav1.ListOptions{})
		var why string
		switch {
		case err != nil && (apierrors.IsNotFound(err) || meta.IsNoMatchError(err)):
			why = "cert-manager's Certificate API is not installed on this cluster"
		case err != nil:
			return out(ctx).fail("waiting for the Gateway's certificate", err)
		default:
			var ready bool
			if ready, why = gatewayCertificateState(list.Items, secret); ready {
				var ierr error
				if ready, why, ierr = gatewayCertificateIssued(ctx, dyn, g, secret); ierr != nil {
					return out(ctx).fail("waiting for the Gateway's certificate", ierr)
				}
			}
			if ready {
				out(ctx).done()
				return nil
			}
		}
		if time.Now().After(deadline) {
			return out(ctx).fail("waiting for the Gateway's certificate", fmt.Errorf("%s. The instance's services are up, but its "+
				"Gateway has no certificate, so https answers with the controller's default one until it does; "+
				"re-run the upgrade once it is fixed", why))
		}
		select {
		case <-ctx.Done():
			return out(ctx).fail("waiting for the Gateway's certificate", ctx.Err())
		case <-time.After(gatewayCertPoll):
		}
	}
}

// gatewayCertVerdict is what one instance's Gateway says about its own certificate.
type gatewayCertVerdict struct {
	Namespace string
	// Gateway is whether the instance has a Gateway at all.
	Gateway bool
	// Expected is whether cert-manager is to issue its certificate (the Gateway carries an issuer
	// annotation). A Gateway with a Secret the operator supplies has nothing to wait for.
	Expected bool
	Ready    bool
	Why      string
}

// gatewayCertificatesFrom reads the observed Gateway certificates.
func gatewayCertificatesFrom(ctx context.Context, dyn dynamic.Interface, instance string) ([]gatewayCertVerdict, error) {
	var gws []unstructured.Unstructured
	if instance != "" {
		obj, err := getGatewayAPIObject(ctx, dyn, gatewayGVR, InstanceNamespace(instance), instanceGatewayName)
		if err != nil {
			return nil, fmt.Errorf("looking for this instance's Gateway: %w", err)
		}
		if obj == nil {
			return []gatewayCertVerdict{{Namespace: InstanceNamespace(instance)}}, nil
		}
		gws = append(gws, *obj)
	} else {
		list, err := dyn.Resource(gatewayGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		switch {
		case err == nil:
			for _, g := range list.Items {
				if g.GetName() == instanceGatewayName {
					gws = append(gws, g)
				}
			}
		case apierrors.IsNotFound(err), meta.IsNoMatchError(err):
		default:
			return nil, fmt.Errorf("listing Gateways: %w", err)
		}
	}
	var out []gatewayCertVerdict
	for i := range gws {
		g := &gws[i]
		v := gatewayCertVerdict{Namespace: g.GetNamespace(), Gateway: true}
		secret := gatewayCertificateSecret(g)
		v.Expected = secret != ""
		if v.Expected {
			certs, err := dyn.Resource(certificateGVR).Namespace(v.Namespace).List(ctx, metav1.ListOptions{})
			switch {
			case err == nil:
				v.Ready, v.Why = gatewayCertificateState(certs.Items, secret)
				if v.Ready {
					var ierr error
					if v.Ready, v.Why, ierr = gatewayCertificateIssued(ctx, dyn, g, secret); ierr != nil {
						return nil, ierr
					}
				}
			case apierrors.IsNotFound(err), meta.IsNoMatchError(err):
				v.Why = "cert-manager's Certificate API is not installed on this cluster"
			default:
				return nil, fmt.Errorf("listing Certificates in %s: %w", v.Namespace, err)
			}
		}
		out = append(out, v)
	}
	return out, nil
}
