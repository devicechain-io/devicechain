// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

// The front end an instance is served by: the Gateway API objects Traefik serves
// (ingress.controller: gateway), or the Ingress objects ingress-nginx serves (nginx).
//
// 🔴 TWO QUESTIONS, AND THEY HAVE DIFFERENT OWNERS.
//
//   - WHICH CONTROLLERS THE CLUSTER RUNS is a cluster fact, settled by `dcctl install`
//     (planClusterFrontEnd): a cluster with no ingress-nginx gets Traefik alone; one that
//     has it gets Traefik BESIDE it, and loses it only on the operator's say-so, behind a
//     refusal while any Ingress still names its class.
//   - WHICH FRONT END AN INSTANCE RENDERS is an instance fact, settled by bootstrap and
//     upgrade (chooseFrontEnd): the chart renders a Gateway and its HTTPRoutes and nothing
//     else. An instance that still has Ingress objects is refused until its cutover is
//     finished (ErrCutoverUnfinished), because the upgrade would delete them.
//
// Both read the cluster rather than a recorded choice. A record is a second copy of the
// answer that disagrees with the cluster the day someone removes a controller by hand;
// what is on the cluster is what is serving.

import (
	"context"
	"errors"
	"fmt"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/client-go/tools/clientcmd"
	"net"
	"net/url"
	"sigs.k8s.io/yaml"
	"slices"
	"sort"
	"strings"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/fatih/color"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const (
	frontEndNginx   = "nginx"
	frontEndGateway = "gateway"

	// nginxIngressClass and nginxIngressController are what the cluster root installs:
	// OpenTofu's ingress_class default, and the controller string the IngressClass carries.
	nginxIngressClass      = "nginx"
	nginxIngressController = "k8s.io/ingress-nginx"
	// defaultIngressClassAnnotation marks the IngressClass an Ingress with no class falls to.
	defaultIngressClassAnnotation = "ingressclass.kubernetes.io/is-default-class"
	legacyIngressClassAnnotation  = "kubernetes.io/ingress.class"

	// traefikGatewayClass is the GatewayClass the cluster root registers (OpenTofu
	// gateway_class) and the chart's ingress.gateway.className default names.
	traefikGatewayClass = "traefik"
	// instanceGatewayName is the Gateway the chart renders in every instance namespace.
	instanceGatewayName = "devicechain"
)

var gatewayGVR = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}
var httpRouteGVR = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}
var tlsRouteGVR = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "tlsroutes"}
var gatewayClassGVR = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses"}

// ValidFrontEnds are the values --ingress-controller accepts. "nginx" is not among them: the
// chart no longer renders the Ingress objects it chose.
var ValidFrontEnds = []string{frontEndGateway}

// frontEndAuto is the --ingress-controller value that drops a recorded choice and returns the
// instance to being decided from the cluster.
const frontEndAuto = "auto"

// AnnotationIngressController is the declaration annotation holding the operator's front-end
// choice (nginx or gateway). Absent means "decide from the cluster". It is an INSTANCE fact, like
// the values overlay and the trusted proxies, because dcctl re-derives everything it renders on
// every run: a choice that lived only in a flag would be undone by the next plain upgrade, which
// is exactly when a rollback to the Ingress objects most needs to stay rolled back.
const AnnotationIngressController = "core.devicechain.io/ingress-controller"

// ValidateFrontEnd refuses a value --ingress-controller does not know. Empty is "not given".
func ValidateFrontEnd(v string) error {
	if v == "" || v == frontEndGateway || v == frontEndAuto {
		return nil
	}
	if v == frontEndNginx {
		return errors.New("--ingress-controller nginx was removed in v2.0: the chart no longer renders Ingress objects " +
			"for ingress-nginx. Use --ingress-controller gateway (or auto), which serves the instance through Traefik " +
			"and the Gateway API. An instance still served by ingress-nginx must finish its cutover first: " + cutoverStepsV118)
	}
	return fmt.Errorf("--ingress-controller %q: must be %s or %s (or omitted, to keep what the instance records, "+
		"else decide from the cluster)", v, strings.Join(ValidFrontEnds, " or "), frontEndAuto)
}

// applyIngressControllerChoice settles the front-end override of an upgrade: the flag when it is
// given (auto clears), else the one the declaration records.
func applyIngressControllerChoice(st *State, inst *dcv1beta1.Instance, opts UpgradeOptions) error {
	recorded := inst.Annotations[AnnotationIngressController]
	if err := ValidateFrontEnd(opts.IngressController); err != nil {
		return err
	}
	// An explicit valid choice replaces whatever is recorded, a value this release does not know
	// included: that is the way out the refusal below names.
	if recorded != "" && recorded != frontEndNginx && recorded != frontEndGateway && opts.IngressController == "" {
		return fmt.Errorf("the front-end choice recorded on instance %q (annotation %s) is %q, which this release does "+
			"not know. Replace it with --ingress-controller gateway|auto. Nothing has been changed",
			st.Instance, AnnotationIngressController, recorded)
	}
	want := recorded
	switch opts.IngressController {
	case "":
		// A recorded nginx is a fact about a front end this release cannot render, not a decision
		// to keep: the live Ingress objects decide (chooseFrontEnd refuses while the instance
		// still has any), and once none is left the stale record is cleared.
		if recorded == frontEndNginx {
			want = ""
		}
	case frontEndAuto:
		want = ""
	default:
		want = opts.IngressController
	}
	st.IngressControllerRecorded = recorded
	st.IngressControllerOverride = want
	st.IngressControllerChange = want != recorded
	st.DropLegacyIngress = opts.DropLegacyIngress
	return nil
}

// clusterFrontEnd is what the cluster runs, read once.
type clusterFrontEnd struct {
	// GatewayClass is whether the Traefik GatewayClass exists.
	GatewayClass bool
	// NginxClass is whether an IngressClass served by ingress-nginx exists.
	NginxClass bool
	// ForeignNginx: an ingress-nginx is on the cluster and dcctl did not install it (no Helm release
	// of its own in ingress-nginx's namespace). It is the operator's: left exactly as it is, never
	// planned for, never removed. The zero value is dcctl's own, as every cluster that ran this
	// install before this field existed.
	ForeignNginx bool
	// NginxIngresses are the Ingress objects ingress-nginx serves ("namespace/name"),
	// without the one object this root owns, Grafana's, which moves with the controller.
	NginxIngresses []string
	// NginxSnippetIngresses includes every served Ingress, including cluster-owned and ACME
	// solver objects, with one "namespace/name (annotation-key)" entry per snippet annotation.
	NginxSnippetIngresses []string
}

// frontEndFacts adds what this instance already has.
type frontEndFacts struct {
	clusterFrontEnd
	// InstanceHasIngress: the instance's namespace holds an Ingress ingress-nginx serves.
	InstanceHasIngress bool
	// InstanceHasGateway: the instance's namespace holds the chart's Gateway.
	InstanceHasGateway bool
	// InstanceGatewaySecret is the certificate Secret that Gateway's https listener names, empty
	// when there is no Gateway or it names none. The Gateway keeps its own name for good.
	InstanceGatewaySecret string
	// InstanceIngressAddresses are the addresses the instance's own Ingress objects report in
	// their status, and InstanceGatewayAddresses the ones its Gateway reports: where DNS has to
	// point for the host to be served by each. Hostnames are kept as reported.
	InstanceIngressAddresses []string
	InstanceGatewayAddresses []string
}

// frontEndChoice is what an instance renders.
type frontEndChoice struct {
	Controller string
	// NodePortOnly: the Gateway is answered on Traefik's NodePort only, because ingress-nginx still
	// holds the host ports a local cluster publishes. No URL on those ports reaches it.
	NodePortOnly bool
	// Why is one sentence, printed.
	Why string
}

// cutoverStepsV118 are the steps that finish a cutover to the Gateway. They run on a v1.18 dcctl:
// this release's chart has no Ingress objects to serve the host while they are left undone.
const cutoverStepsV118 = "with a v1.18 dcctl run `dcctl install` (adds Traefik) and `dcctl upgrade --ingress-controller auto`, " +
	"check the host through the Gateway, move DNS to Traefik, then run `dcctl upgrade --drop-legacy-ingress`; then upgrade to v2.0"

// ErrCutoverUnfinished is the refusal to apply the chart to an instance whose Gateway cutover is
// not finished. The chart of this release renders no Ingress objects, so applying it would delete
// the ones still serving the host. Raised before anything is rendered or written.
type ErrCutoverUnfinished struct {
	Instance string
	Reason   string
}

func (e *ErrCutoverUnfinished) Error() string {
	return fmt.Sprintf("instance %q is still served by ingress-nginx (%s), and this release no longer renders Ingress objects: "+
		"applying it would stop the host answering. Finish the cutover first, %s. Nothing has been changed",
		e.Instance, e.Reason, cutoverStepsV118)
}

// chooseFrontEnd decides an instance's front end. Pure, so every row of the table is a test.
//
// override is --ingress-controller (or the recorded choice); drop is --drop-legacy-ingress.
//
//	override nginx                          -> refused: the chart has no Ingress objects.
//	no GatewayClass on the cluster          -> refused: `dcctl install` has not run.
//	the instance still has Ingress objects  -> refused unless the instance already has its
//	                                           Gateway AND drop is given: dropping them is
//	                                           the one thing this release can finish, and
//	                                           the caller checks the Gateway's certificate.
//	otherwise                               -> gateway.
func chooseFrontEnd(f frontEndFacts, local bool, override string, drop bool, instance string) (frontEndChoice, error) {
	// FAIL CLOSED. A choice nothing can serve renders green and answers nowhere.
	if !f.GatewayClass && !f.NginxClass {
		return frontEndChoice{}, errors.New("this cluster has no ingress controller: no GatewayClass " + traefikGatewayClass +
			" and no IngressClass served by ingress-nginx. Run `dcctl install` to install one; nothing has been changed")
	}
	if override == frontEndNginx {
		return frontEndChoice{}, &ErrCutoverUnfinished{Instance: instance, Reason: "its front end is recorded as nginx"}
	}
	if !f.GatewayClass {
		if f.InstanceHasGateway {
			// Traefik went missing under a Gateway: do not guess another front end.
			return frontEndChoice{}, errors.New("this instance is served by a Gateway, and the cluster has no GatewayClass " +
				traefikGatewayClass + " any more (Traefik was removed, or is not yet installed here). Run `dcctl install` to restore " +
				"it. Nothing has been changed")
		}
		if f.InstanceHasIngress {
			return frontEndChoice{}, &ErrCutoverUnfinished{Instance: instance, Reason: "the cluster has no Gateway API controller yet"}
		}
		return frontEndChoice{}, errors.New("this cluster has no Gateway API controller (no GatewayClass " + traefikGatewayClass +
			"), and this release serves instances only through one. Run `dcctl install` first; nothing has been changed")
	}
	if f.InstanceHasIngress {
		if !f.InstanceHasGateway {
			return frontEndChoice{}, &ErrCutoverUnfinished{Instance: instance, Reason: "it has no Gateway yet"}
		}
		if !drop {
			return frontEndChoice{}, &ErrCutoverUnfinished{Instance: instance,
				Reason: "its Ingress objects still serve the host beside the Gateway; `dcctl upgrade --drop-legacy-ingress` drops them once DNS points at Traefik"}
		}
		return frontEndChoice{Controller: frontEndGateway,
			Why: "the Ingress objects are dropped (--drop-legacy-ingress); the instance is served by the Gateway alone"}, nil
	}
	if f.NginxClass && local && !f.InstanceHasGateway {
		return frontEndChoice{Controller: frontEndGateway, NodePortOnly: true,
			Why: "a new instance; this cluster's node ports 80/443 are still held by an ingress-nginx, so the Gateway answers on Traefik's NodePort " +
				"until they are free (for DeviceChain's own, `dcctl install --remove-legacy-ingress` hands them over; one you installed is yours to move)"}, nil
	}
	return frontEndChoice{Controller: frontEndGateway, Why: "the cluster's controller is Traefik"}, nil
}

// ingressServedByNginx reports whether ingress-nginx serves ing: it names the class, the
// legacy class annotation, or names none while the nginx class is the cluster default.
func ingressServedByNginx(ing networkingv1.Ingress, nginxClasses map[string]bool, nginxIsDefault bool) bool {
	// EITHER field counts. An Ingress names its class in spec or in the legacy annotation, and a
	// controller serves an Ingress if either says it is its own; reading one and ignoring the
	// other would let the removal pass over an Ingress that is still being served.
	named := false
	if c := ing.Spec.IngressClassName; c != nil {
		named = true
		if nginxClasses[*c] {
			return true
		}
	}
	if c, ok := ing.Annotations[legacyIngressClassAnnotation]; ok {
		named = true
		if nginxClasses[c] {
			return true
		}
	}
	return !named && nginxIsDefault
}

// isClusterOwnedIngress is the Ingress the cluster root renders for Grafana, which is
// switched to Traefik in the same apply that removes ingress-nginx and so must not count
// against the removal. Only while this root manages monitoring, and only the one its own
// release created: anyone else's Ingress in that namespace still blocks the removal.
func isClusterOwnedIngress(ing networkingv1.Ingress, monitoringManaged bool) bool {
	return monitoringManaged && ing.Namespace == monitoringNamespace &&
		ing.Labels["app.kubernetes.io/name"] == "grafana" &&
		ing.Labels["app.kubernetes.io/instance"] == monitoringReleaseName
}

// monitoringReleaseName is the Helm release the cluster root names the monitoring stack (the
// module's default; the root does not override it).
const monitoringReleaseName = "kube-prometheus-stack"

// instanceGatewayFact is what is read off an instance's Gateway.
type instanceGatewayFact struct {
	Secret    string
	Addresses []string
}

// acmeSolverLabel is the label cert-manager puts on the Ingress it creates for an HTTP-01 challenge.
const acmeSolverLabel = "acme.cert-manager.io/http01-solver"

// isACMESolverIngress is whether ing is a cert-manager HTTP-01 solver Ingress.
func isACMESolverIngress(ing networkingv1.Ingress) bool {
	return ing.Labels[acmeSolverLabel] == "true"
}

// ownedByInstanceRelease is whether ing was created by the Helm release of instance, in the
// instance's namespace: the Ingress objects an upgrade to a chart that renders none would delete.
// Helm stamps every object it creates with the release's name and namespace, so this reads
// the object, not its class, its controller or its namespace alone.
func ownedByInstanceRelease(ing networkingv1.Ingress, instance string) bool {
	if instance == "" || ing.Namespace != InstanceNamespace(instance) {
		return false
	}
	if ing.Annotations["meta.helm.sh/release-namespace"] != helmReleaseNamespace {
		return false
	}
	return ing.Annotations["meta.helm.sh/release-name"] == helmReleaseNameFor(instance)
}

// frontEndFactsFrom is readFrontEndFacts' decision, with no cluster in it.
func frontEndFactsFrom(classes []networkingv1.IngressClass, ings []networkingv1.Ingress,
	gatewayClass bool, gw *instanceGatewayFact, instance string, monitoringManaged bool) frontEndFacts {
	nginxClasses := map[string]bool{}
	nginxIsDefault := false
	for _, c := range classes {
		if c.Spec.Controller == nginxIngressController {
			nginxClasses[c.Name] = true
			if c.Annotations[defaultIngressClassAnnotation] == "true" {
				nginxIsDefault = true
			}
		}
	}
	f := frontEndFacts{InstanceHasGateway: gw != nil}
	if gw != nil {
		f.InstanceGatewaySecret = gw.Secret
		f.InstanceGatewayAddresses = gw.Addresses
	}
	f.GatewayClass = gatewayClass
	f.NginxClass = len(nginxClasses) > 0
	for _, ing := range ings {
		// What the instance's upgrade will delete is what its own Helm release created, whatever
		// class names it and whatever controller serves it: this is not the class-based question
		// below, which is about the controller's removal.
		if ownedByInstanceRelease(ing, instance) {
			f.InstanceHasIngress = true
			for _, lb := range ing.Status.LoadBalancer.Ingress {
				for _, a := range []string{lb.IP, lb.Hostname} {
					if a != "" && !slices.Contains(f.InstanceIngressAddresses, a) {
						f.InstanceIngressAddresses = append(f.InstanceIngressAddresses, a)
					}
				}
			}
		}
		if !ingressServedByNginx(ing, nginxClasses, nginxIsDefault) {
			continue
		}
		for key := range ing.Annotations {
			if strings.HasSuffix(key, "-snippet") {
				f.NginxSnippetIngresses = append(f.NginxSnippetIngresses, ing.Namespace+"/"+ing.Name+" ("+key+")")
			}
		}
		if isACMESolverIngress(ing) {
			// cert-manager's HTTP-01 solver Ingress lives for the length of one challenge and is not
			// the instance's: counting it would keep the instance looking unfinished after a drop and
			// block the controller's removal until the challenge is cleaned up.
			continue
		}
		if !isClusterOwnedIngress(ing, monitoringManaged) {
			f.NginxIngresses = append(f.NginxIngresses, ing.Namespace+"/"+ing.Name)
		}
	}
	sort.Strings(f.NginxIngresses)
	sort.Strings(f.NginxSnippetIngresses)
	return f
}

// checkInstallCutover keeps the v1.18 operator available while an instance still
// needs it to add a Gateway. Once both fronts exist, v2 can check and finish the drop.
func checkInstallCutover(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, cfg *action.Configuration, kubeContext, instance string) error {
	ns := InstanceNamespace(instance)
	gw, err := getGatewayAPIObject(ctx, dyn, gatewayGVR, ns, instanceGatewayName)
	if err != nil {
		return fmt.Errorf("checking the Gateway for instance %q: %w", instance, err)
	}
	if gw != nil && gw.GetDeletionTimestamp() == nil {
		return nil
	}
	live, err := typed.NetworkingV1().Ingresses(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing Ingresses in %s: %w", ns, err)
	}
	if len(live.Items) == 0 {
		return nil
	}
	rel, err := upgradeBaseRelease(cfg, kubeContext, helmReleaseNameFor(instance))
	if err != nil {
		return fmt.Errorf("checking the deployed release for instance %q: %w", instance, err)
	}
	if rel == nil {
		return fmt.Errorf("the release for instance %q disappeared while checking v2 operator entry", instance)
	}
	facts := frontEndFactsFrom(nil, live.Items, false, nil, instance, false)
	markManifestIngresses(&facts, live.Items, ingressNamesInManifest(rel.Manifest, ns))
	if facts.InstanceHasIngress {
		return &ErrCutoverUnfinished{Instance: instance, Reason: "it has no Gateway yet"}
	}
	return nil
}

// readFrontEndFacts reads what the cluster runs and what the instance has. Indirected, like
// the other cluster reads, so the settle step can be driven without a cluster.
//
// A Gateway API CRD that is not installed is "no GatewayClass", "no Gateway": that is the
// state of every cluster `dcctl install` of this release has not reached.
var readFrontEndFacts = func(ctx context.Context, kubeContext, instance string) (frontEndFacts, error) {
	dyn, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return frontEndFacts{}, fmt.Errorf("connecting to the cluster to see which ingress controllers it runs: %w", err)
	}
	classes, ings, err := listIngressObjects(ctx, typed)
	if err != nil {
		return frontEndFacts{}, err
	}
	gcObj, err := getGatewayAPIObject(ctx, dyn, gatewayClassGVR, "", traefikGatewayClass)
	if err != nil {
		return frontEndFacts{}, fmt.Errorf("looking for GatewayClass %s: %w", traefikGatewayClass, err)
	}
	var gw *instanceGatewayFact
	if instance != "" {
		obj, err := getGatewayAPIObject(ctx, dyn, gatewayGVR, InstanceNamespace(instance), instanceGatewayName)
		if err != nil {
			return frontEndFacts{}, fmt.Errorf("looking for this instance's Gateway: %w", err)
		}
		if obj != nil {
			addrs, _, _ := unstructured.NestedSlice(obj.Object, "status", "addresses")
			gw = &instanceGatewayFact{Secret: gatewayListenerSecret(obj.Object)}
			for _, a := range addrs {
				if am, ok := a.(map[string]interface{}); ok {
					if v, ok := am["value"].(string); ok && v != "" {
						gw.Addresses = append(gw.Addresses, v)
					}
				}
			}
		}
	}
	f := frontEndFactsFrom(classes, ings, gcObj != nil, gw, instance, true)
	if instance != "" {
		// Helm deletes what the DEPLOYED manifest names, not what carries the ownership annotations,
		// so an Ingress it names counts even when the annotations were edited or removed.
		named, err := deployedIngressNames(ctx, kubeContext, instance)
		if err != nil {
			return frontEndFacts{}, err
		}
		markManifestIngresses(&f, ings, named)
	}
	return f, nil
}

// deployedIngressNames are the Ingress objects ("namespace/name") the instance's deployed Helm
// release names in its manifest; none when it has no release yet. Indirected like the cluster reads.
var deployedIngressNames = func(ctx context.Context, kubeContext, instance string) ([]string, error) {
	cfg, err := helmActionConfig(kubeContext)
	if err != nil {
		return nil, fmt.Errorf("reading the instance's deployed release: %w", err)
	}
	rel, err := upgradeBaseRelease(cfg, kubeContext, helmReleaseNameFor(instance))
	if err != nil {
		return nil, fmt.Errorf("reading the instance's deployed release: %w", err)
	}
	if rel == nil {
		return nil, nil
	}
	return ingressNamesInManifest(rel.Manifest, InstanceNamespace(instance)), nil
}

// upgradeBaseRelease is the revision Helm upgrades FROM, and so the one whose manifest it prunes against:
// the latest revision when it is deployed, else the last deployed one, else (nothing deployed, the
// latest failed or superseded) the latest. A pending latest revision is refused, as Helm refuses it, with the step that clears it.
// nil when the release does not exist. It follows action.Upgrade's own selection, because the latest
// revision alone is a failed one after an upgrade that did not finish and can omit a route that the
// deployed revision still tracks.
func upgradeBaseRelease(cfg *action.Configuration, kubeContext, name string) (*release.Release, error) {
	last, err := cfg.Releases.Last(name)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// This read comes before the upgrade's own check of the release, so it names the recovery step too.
	if err := refusePendingRevision(kubeContext, name, last, rerunPendingCommand); err != nil {
		return nil, err
	}
	if last.Info.Status == release.StatusDeployed {
		return last, nil
	}
	cur, err := cfg.Releases.Deployed(name)
	if err != nil {
		if errors.Is(err, driver.ErrNoDeployedReleases) &&
			(last.Info.Status == release.StatusFailed || last.Info.Status == release.StatusSuperseded) {
			return last, nil
		}
		return nil, err
	}
	return cur, nil
}

// deployedChartRouteNames are the HTTPRoute names the instance's deployed Helm release (the revision Helm
// upgrades from) names in its manifest: the routes that are the chart's, as opposed to an operator's own.
// Indirected like the cluster reads.
var deployedChartRouteNames = func(ctx context.Context, kubeContext, instance string) ([]string, error) {
	cfg, err := helmActionConfig(kubeContext)
	if err != nil {
		return nil, fmt.Errorf("reading the instance's deployed release: %w", err)
	}
	rel, err := upgradeBaseRelease(cfg, kubeContext, helmReleaseNameFor(instance))
	if err != nil {
		return nil, fmt.Errorf("reading the instance's deployed release: %w", err)
	}
	if rel == nil {
		return []string{}, nil
	}
	return namesInManifest(rel.Manifest, "HTTPRoute"), nil
}

// namesInManifest lists the objects of one kind a rendered manifest names, sorted.
func namesInManifest(manifest, kind string) []string {
	names := []string{}
	for _, doc := range strings.Split(manifest, "\n---") {
		var o struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		if yaml.Unmarshal([]byte(doc), &o) == nil && o.Kind == kind && o.Metadata.Name != "" {
			names = append(names, o.Metadata.Name)
		}
	}
	sort.Strings(names)
	return names
}

// ingressNamesInManifest lists the Ingress objects a rendered manifest names, as "namespace/name"
// (defaultNamespace for one that names none), sorted.
func ingressNamesInManifest(manifest, defaultNamespace string) []string {
	var names []string
	for _, doc := range strings.Split(manifest, "\n---") {
		var o struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		}
		if yaml.Unmarshal([]byte(doc), &o) != nil || o.Kind != "Ingress" || o.Metadata.Name == "" {
			continue
		}
		ns := o.Metadata.Namespace
		if ns == "" {
			ns = defaultNamespace
		}
		names = append(names, ns+"/"+o.Metadata.Name)
	}
	sort.Strings(names)
	return names
}

// markManifestIngresses counts every live Ingress the deployed manifest names as the instance's.
func markManifestIngresses(f *frontEndFacts, live []networkingv1.Ingress, named []string) {
	for _, ing := range live {
		if !slices.Contains(named, ing.Namespace+"/"+ing.Name) {
			continue
		}
		f.InstanceHasIngress = true
		for _, lb := range ing.Status.LoadBalancer.Ingress {
			for _, a := range []string{lb.IP, lb.Hostname} {
				if a != "" && !slices.Contains(f.InstanceIngressAddresses, a) {
					f.InstanceIngressAddresses = append(f.InstanceIngressAddresses, a)
				}
			}
		}
	}
}

// listIngressObjects reads every IngressClass and Ingress on the cluster.
func listIngressObjects(ctx context.Context, typed kubernetes.Interface) ([]networkingv1.IngressClass, []networkingv1.Ingress, error) {
	classes, err := typed.NetworkingV1().IngressClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("listing IngressClasses: %w", err)
	}
	ings, err := typed.NetworkingV1().Ingresses(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("listing Ingresses: %w", err)
	}
	return classes.Items, ings.Items, nil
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

// settleFrontEnd decides the front end this run renders and records it on the State. A run
// that cannot read the cluster stops, except a rehearsal, which assumes a cluster with
// Traefik alone and says so.
//
// Called after the values overlay is settled, because retiring the nginx-only overlay
// keys depends on the answer.
func settleFrontEnd(ctx context.Context, st *State) error {
	facts, err := readFrontEndFacts(ctx, st.KubeContext, st.Instance)
	if err != nil {
		if !st.DryRun {
			return err
		}
		out(ctx).println(color.YellowString("  warning: could not read the cluster's ingress controllers (%v); "+
			"this rehearsal assumes Traefik alone.", err))
		facts = frontEndFacts{clusterFrontEnd: clusterFrontEnd{GatewayClass: true}}
	}
	choice, err := chooseFrontEnd(facts, clusterIsLocal(st.KubeContext), st.IngressControllerOverride, st.DropLegacyIngress, st.Instance)
	if err != nil {
		return err
	}
	if st.DropLegacyIngress && facts.InstanceHasIngress {
		if err := refuseDropWithoutGatewayCertificate(ctx, st); err != nil {
			return err
		}
		// Only now may the chart delete the Ingress objects: its own guard refuses without this.
		st.LegacyRoutesChecked = true
		if !exposureCertainlyLocal(st.KubeContext, facts) {
			if w := dnsHandoffWarning(ctx, targetGatewayHost(st), facts, resolveHost); w != "" {
				out(ctx).println(color.YellowString("  warning: %s", w))
			}
		}
	}
	st.IngressController = choice.Controller
	st.GatewayNodePortOnly = choice.NodePortOnly
	st.GatewayTLSSecret = ""
	if choice.Controller == frontEndGateway {
		st.GatewayTLSSecret = gatewaySecretFor(facts)
	}
	why := choice.Why
	if st.IngressControllerOverride != "" {
		why += "; recorded on the instance, so a later upgrade keeps it until --ingress-controller auto"
	}
	out(ctx).printf("  front end        %s (%s)\n", choice.Controller, why)
	return checkNginxOnlyOverlay(out(ctx), st)
}

// resolveHost is the DNS read of the handoff warning. Indirected so a test needs no network.
var resolveHost = func(ctx context.Context, host string) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, host)
}

// dnsHandoffWarning is what to say, before the Ingress objects are deleted, when DNS may still
// send the host to the controller that serves them: "" when the host resolves to the Gateway's
// address alone. It is a warning and never a refusal: DNS is read from here, which may not be
// where the clients are, so the operator is told what was seen and decides.
func dnsHandoffWarning(ctx context.Context, host string, f frontEndFacts, lookup func(context.Context, string) ([]string, error)) string {
	if host == "" {
		return ""
	}
	// One short deadline for every lookup together: a resolver that hangs must not hold the upgrade.
	ctx, cancel := context.WithTimeout(ctx, dnsDeadline)
	defer cancel()
	var unresolved []string
	expand := func(addrs []string) map[string]bool {
		set := map[string]bool{}
		for _, a := range addrs {
			if net.ParseIP(a) != nil {
				set[a] = true
				continue
			}
			ips, err := lookup(ctx, a)
			if err != nil || len(ips) == 0 {
				unresolved = append(unresolved, a)
				continue
			}
			for _, ip := range ips {
				set[ip] = true
			}
		}
		return set
	}
	now, err := lookup(ctx, host)
	if err != nil || len(now) == 0 {
		return fmt.Sprintf("DNS for %s cannot be checked from here (%v). Dropping the Ingress objects stops ingress-nginx serving "+
			"it, so be sure DNS already points at Traefik.", host, err)
	}
	gw, ing := expand(f.InstanceGatewayAddresses), expand(f.InstanceIngressAddresses)
	var toIngress bool
	var strangers []string
	for _, ip := range now {
		toIngress = toIngress || ing[ip]
		if !gw[ip] {
			strangers = append(strangers, ip)
		}
	}
	switch {
	case toIngress:
		return fmt.Sprintf("%s still resolves to %s, an address of the ingress-nginx that serves it today. Dropping the Ingress objects "+
			"stops it answering for clients that resolve it there; move DNS to Traefik first (the Gateway reports %s).",
			host, strings.Join(now, ", "), strings.Join(f.InstanceGatewayAddresses, ", "))
	case len(unresolved) > 0:
		return fmt.Sprintf("this run cannot confirm where DNS for %s points: %s did not resolve within %s. "+
			"Dropping the Ingress objects stops ingress-nginx serving it, so check before you continue.",
			host, strings.Join(unresolved, ", "), dnsDeadline)
	case len(strangers) > 0 || len(gw) == 0:
		return fmt.Sprintf("this run cannot confirm that DNS for %s points at Traefik: it resolves to %s, and the Gateway reports %s. "+
			"Dropping the Ingress objects stops ingress-nginx serving it, so check before you continue.",
			host, strings.Join(now, ", "), strings.Join(f.InstanceGatewayAddresses, ", "))
	case len(f.InstanceIngressAddresses) == 0:
		return fmt.Sprintf("the instance's Ingress objects report no address, so this run cannot tell which controller DNS for %s points at "+
			"(it resolves to %s). Dropping the Ingress objects stops ingress-nginx serving it, so check before you continue.",
			host, strings.Join(now, ", "))
	}
	return ""
}

// dnsDeadline bounds all the lookups of the handoff warning together.
var dnsDeadline = 5 * time.Second

// kubeServerOf is the API server address of a kube context ("" when it cannot be read).
// Indirected so a test needs no kubeconfig.
var kubeServerOf = func(kubeContext string) string {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: kubeContext}).ClientConfig()
	if err != nil {
		return ""
	}
	return cfg.Host
}

// clusterIsLocal is whether the cluster is one this machine's own ports reach: it has a
// local-cluster context name AND its API server is on the loopback. A remote cluster with kind in
// its context name is not local, and neither does the name alone make one.
func clusterIsLocal(kubeContext string) bool {
	if !looksLocal(kubeContext) {
		return false
	}
	u, err := url.Parse(kubeServerOf(kubeContext))
	if err != nil || u.Hostname() == "" {
		return false
	}
	h := u.Hostname()
	if h == "localhost" || h == "host.docker.internal" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// exposureCertainlyLocal permits skipping DNS only when this is a local context with a
// loopback API endpoint and every serving front end reports loopback addresses.
func exposureCertainlyLocal(kubeContext string, f frontEndFacts) bool {
	if !clusterIsLocal(kubeContext) ||
		len(f.InstanceGatewayAddresses)+len(f.InstanceIngressAddresses) == 0 ||
		(f.InstanceHasGateway && len(f.InstanceGatewayAddresses) == 0) ||
		(f.InstanceHasIngress && len(f.InstanceIngressAddresses) == 0) {
		return false
	}
	for _, list := range [][]string{f.InstanceGatewayAddresses, f.InstanceIngressAddresses} {
		for _, a := range list {
			if ip := net.ParseIP(a); ip == nil || !ip.IsLoopback() {
				return false
			}
		}
	}
	return true
}

// refuseDropWithoutGatewayCertificate is the precondition of --drop-legacy-ingress: dropping the
// Ingress objects makes the Gateway the only thing serving the host, so the Gateway's
// certificate must already be Ready and controlled by the Gateway. Settled before anything is
// rendered or written, so a refusal changes nothing.
//
// A rehearsal that cannot read the cluster says so and carries on, like the rest of the settle.
func refuseDropWithoutGatewayCertificate(ctx context.Context, st *State) error {
	chartRoutes, err := deployedChartRouteNames(ctx, st.KubeContext, st.Instance)
	if err != nil {
		if !st.DryRun {
			return err
		}
		out(ctx).println(color.YellowString("  warning: could not read the deployed release's routes (%v); this rehearsal cannot compare them.", err))
	}
	vs, err := readGatewayCertificates(ctx, st.KubeContext, st.Instance, chartRoutes)
	if err != nil {
		if st.DryRun {
			out(ctx).println(color.YellowString("  warning: could not read the Gateway's certificate (%v); "+
				"this rehearsal cannot check --drop-legacy-ingress against it.", err))
			return nil
		}
		return err
	}
	if err := refuseAChangeOfServingGateway(st, vs, chartRoutes); err != nil {
		return err
	}
	var notServing []string
	for _, v := range vs {
		if v.Gateway && v.NotServing != "" {
			notServing = append(notServing, fmt.Sprintf("%s: %s", v.Namespace, v.NotServing))
		}
	}
	class := targetGatewayClass(st)
	if why, cerr := readGatewayClass(ctx, st.KubeContext, class); cerr != nil {
		if !st.DryRun {
			return cerr
		}
		out(ctx).println(color.YellowString("  warning: could not read GatewayClass %s (%v); this rehearsal cannot check it.", class, cerr))
	} else if why != "" {
		notServing = append(notServing, why+" (the class this upgrade will apply)")
	}
	if len(notServing) > 0 {
		return fmt.Errorf("--drop-legacy-ingress stops rendering the Ingress objects that serve this instance's host, but its Gateway "+
			"would not serve it:\n  %s\nWait for the controller to program the Gateway and accept the routes, or fix the class, "+
			"then run it again. Nothing has been changed", strings.Join(notServing, "\n  "))
	}
	var supplied []string
	for _, v := range vs {
		if v.Gateway && v.SuppliedMissing {
			supplied = append(supplied, fmt.Sprintf("%s: %s", v.Namespace, v.SuppliedWhy))
		}
	}
	if len(supplied) > 0 {
		return fmt.Errorf("--drop-legacy-ingress stops rendering the Ingress objects that serve this instance's host, but its Gateway "+
			"names an https Secret that cannot serve it, so the host would stop answering over https:\n  %s\n"+
			"Create the Secret (type kubernetes.io/tls, with tls.crt and tls.key) or set ingress.gateway.tlsSecretName to one that exists, "+
			"then run it again. Nothing has been changed", strings.Join(supplied, "\n  "))
	}
	return refuseUnlessGatewayCertificatesReady(vs, true,
		"--drop-legacy-ingress stops rendering the Ingress objects that serve this instance's host, but its Gateway "+
			"has no usable certificate (Ready, and issued as configured), so the host would stop answering over https (or present a certificate clients cannot trust)",
		"Move DNS to the new controller so the certificate can be issued, wait for `kubectl -n "+
			InstanceNamespace(st.Instance)+" get certificate` to show it Ready, and if the reason above names the Secret's issuer, delete that Secret so cert-manager issues it again, then run it again.")
}

// targetGatewayHost is the host this run's Gateway and routes will serve: the overlay's ingress.host when
// it sets one, else the host the run resolved ("" when neither is known).
func targetGatewayHost(st *State) string {
	if v, ok := lookupPath(st.ValuesOverlay, []string{"ingress", "host"}); ok {
		if h := strings.TrimSpace(fmt.Sprint(v)); h != "" {
			return h
		}
	}
	return st.Values["ingressHost"]
}

// refuseAChangeOfServingGateway refuses --drop-legacy-ingress in an upgrade that also changes the Gateway
// the Ingress objects hand over to. The readiness this check reads is the LIVE Gateway's, so it is
// evidence about the configuration being replaced; the host would go dark on the new one if it did not
// come up. Two steps: apply the change while the Ingress objects still serve, then drop them.
func refuseAChangeOfServingGateway(st *State, vs []gatewayCertVerdict, chartRoutes []string) error {
	class, host := targetGatewayClass(st), targetGatewayHost(st)
	listeners := map[string]string{"http": host}
	if !st.NoTLS {
		listeners["https"] = host
	}
	var mqttHosts []string
	if st.MQTTExposure == MQTTExposureGateway {
		listeners["mqtt-tls"] = st.MQTTHost
		mqttHosts = []string{st.MQTTHost}
	}
	var changes []string
	for _, v := range vs {
		if !v.Gateway {
			continue
		}
		if v.ClassName != "" && v.ClassName != class {
			changes = append(changes, fmt.Sprintf("its GatewayClass %s becomes %s", v.ClassName, class))
		}
		if v.ListenerHosts != nil {
			for name, want := range listeners {
				if got, ok := v.ListenerHosts[name]; !ok || got != want {
					changes = append(changes, fmt.Sprintf("listener %s host becomes %q (was %q)", name, want, got))
				}
			}
			for name := range v.ListenerHosts {
				if _, ok := listeners[name]; !ok {
					changes = append(changes, "listener "+name+" would be removed")
				}
			}
		}
		// Only the chart's own routes are compared, by name, live against what the deployed release names:
		// a route of the operator's is neither judged nor allowed to stand in for a chart route that is gone.
		if v.HTTPRouteHosts != nil {
			for _, name := range chartRoutes {
				hosts, live := v.HTTPRouteHosts[name]
				switch {
				case !live:
					changes = append(changes, fmt.Sprintf("HTTPRoute %s, which the deployed release names, is missing on the cluster", name))
				case !slices.Equal(hosts, []string{host}):
					changes = append(changes, fmt.Sprintf("HTTPRoute %s hosts become %q (were %q)", name, []string{host}, hosts))
				}
			}
		}
		if !slices.Equal(v.MQTTRouteHosts, mqttHosts) {
			changes = append(changes, fmt.Sprintf("TLSRoute devicechain-mqtt hosts become %q (were %q)", mqttHosts, v.MQTTRouteHosts))
		}
	}
	if len(changes) == 0 {
		return nil
	}
	sort.Strings(changes)
	return fmt.Errorf("--drop-legacy-ingress is refused in an upgrade that also changes the serving Gateway or routes (%s). "+
		"Use v1.18 dcctl first: run `dcctl upgrade <provider> %s --ingress-controller auto` without --drop-legacy-ingress. "+
		"Pass --values <file> for a GatewayClass change, edit spec.host on Instance %q before running it to change the HTTP host on the Gateway and the retained Ingresses, "+
		"or pass --mqtt-host <host> for an MQTT host change. Wait for Programmed and Accepted, verify TLS and traffic, and move DNS. "+
		"Then run `dcctl upgrade <provider> %s --drop-legacy-ingress` with v1.18 dcctl before upgrading to v2.0. "+
		"Nothing has been changed", strings.Join(changes, "; "), st.Instance, st.Instance, st.Instance)
}

const (
	// defaultTLSSecret is the chart's ingress.tls.secretName, the Secret an Ingress-served host has.
	defaultTLSSecret = "devicechain-tls"
	// gatewayCutoverSecret is the Secret the Gateway takes while an instance moves off its Ingress
	// objects.
	gatewayCutoverSecret = "devicechain-tls-gateway"
)

// gatewaySecretFor is the certificate Secret the Gateway names.
//
// 🔴 THE GATEWAY WAITS FOR A NEW SECRET, THE SERVING SIDE DOES NOT. While an instance has Ingress
// objects DNS still reaches the controller serving them, on devicechain-tls. Moving the Gateway,
// which serves nothing yet, onto a Secret that does not exist is invisible; moving the Ingress
// objects would have the live host present a default certificate until the new one was issued
// (minutes under ACME, indefinitely if the order fails). The Gateway then KEEPS its name: the
// Ingress objects going away does not hand it the old Secret back, because the old Certificate
// belongs to the Ingress it was issued for. Read off the Gateway itself, so it follows what is
// deployed rather than a record of it.
func gatewaySecretFor(f frontEndFacts) string {
	secret := f.InstanceGatewaySecret
	if secret == "" && !f.InstanceHasIngress {
		return "" // a new instance: the chart's own name
	}
	if secret == "" {
		return gatewayCutoverSecret
	}
	if secret == defaultTLSSecret {
		return "" // the chart's own name, already the Gateway's
	}
	return secret
}

// nginxOnlyOverlayKeys are the tunable values that only meant something to the Ingress objects,
// which the chart no longer renders. The chart's schema rejects them.
var nginxOnlyOverlayKeys = [][]string{
	{"ingress", "uploadMaxBodySize"},
	{"ingress", "className"},
	{"ingress", "annotations"},
}

// effectiveOverlay is the overlay the render merges: the operator's, less the Ingress-only keys,
// which the chart has no Ingress objects to apply to. The record is untouched.
//
// 🔴 THEY ARE NOT MERELY INERT. The chart's schema rejects them, so an instance that carried
// one from its nginx days would be unable to render at all.
func effectiveOverlay(st *State) map[string]interface{} {
	return withoutNginxOnlyKeys(st.ValuesOverlay)
}

// withoutNginxOnlyKeys is a copy of overlay less the Ingress-only keys.
func withoutNginxOnlyKeys(overlay map[string]interface{}) map[string]interface{} {
	if len(overlay) == 0 {
		return overlay
	}
	overlay = deepCopyValues(overlay)
	for _, path := range nginxOnlyOverlayKeys {
		deletePath(overlay, path)
	}
	return overlay
}

// removedIngressValuesNotice names the settings of the removed Ingress front end that the release
// being replaced still holds, so an operator who set them by hand in Helm hears they are not
// carried. "" when there are none.
func removedIngressValuesNotice(previous map[string]interface{}) string {
	var found []string
	for _, path := range append(slices.Clone(nginxOnlyOverlayKeys), []string{"ingress", "legacy"}) {
		if _, ok := lookupPath(previous, path); ok {
			found = append(found, strings.Join(path, "."))
		}
	}
	if len(found) == 0 {
		return ""
	}
	return "The release being replaced sets " + strings.Join(found, ", ") + ", which belong to the Ingress objects this release " +
		"no longer renders. They are not carried, so they have no effect after this upgrade."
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
			"is served by the Gateway: the Gateway API controller caps no request body and takes no annotations "+
			"from the instance, so the value would have no effect. Remove it from the overlay (the largest "+
			"artifact is functionalAreas.update-management.config.updates.maxArtifactBytes). Nothing has been changed",
			strings.Join(fresh, ", "))
	}
	if len(kept) > 0 {
		c.println(color.YellowString("  warning: the overlay recorded on this instance sets %s; the Gateway front end has "+
			"no use for it, so it is not applied (it stays recorded).",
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

// ErrLegacyIngressInUse is the refusal to remove ingress-nginx while Ingress objects still
// name its class. Typed so the command layer and the tests can tell it from a failed read.
type ErrLegacyIngressInUse struct {
	Ingresses []string
}

func (e *ErrLegacyIngressInUse) Error() string {
	shown := e.Ingresses
	more := ""
	if len(shown) > 12 {
		shown, more = shown[:12], fmt.Sprintf("\n  ... and %d more", len(e.Ingresses)-12)
	}
	return fmt.Sprintf("ingress-nginx is still serving %d Ingress object(s), and removing the controller leaves them in "+
		"place with nothing to serve them, so every host they carry stops answering:\n  %s%s\n"+
		"Move each instance to the Gateway first: point DNS at the new controller, then run "+
		"`dcctl upgrade <provider> <instance> --drop-legacy-ingress` for it. Nothing has been changed",
		len(e.Ingresses), strings.Join(shown, "\n  "), more)
}

// ErrIngressSnippetsInUse refuses to disable snippets while a served Ingress still carries one.
type ErrIngressSnippetsInUse struct {
	Ingresses []string
}

func (e *ErrIngressSnippetsInUse) Error() string {
	return fmt.Sprintf("dcctl install disables snippets on the retained ingress-nginx controller, but these Ingress annotations are still in use:\n  %s\n"+
		"Upgrade the instance that owns each Ingress with `dcctl upgrade`, or remove the annotation, then re-run `dcctl install`. Nothing has been changed",
		strings.Join(e.Ingresses, "\n  "))
}

// clusterFrontEndPlan is what `dcctl install` asks of the cluster root.
type clusterFrontEndPlan struct {
	// Vars are the -var settings, "name=value".
	Vars []string
	// Notes are printed before the apply.
	Notes []string
}

// planClusterFrontEnd decides which controllers the cluster root runs.
//
//	no ingress-nginx on the cluster     -> Traefik alone. A fresh cluster never gets the retired
//	                                       controller; one it was removed from does not get it back.
//	ingress-nginx present               -> kept, Traefik added beside it. On a local cluster
//	                                       ingress-nginx keeps the node's host ports and Traefik
//	                                       sits on a NodePort until the removal hands them over.
//	ingress-nginx present, removal asked -> refused while any Ingress names its class (the
//	                                       preflight); otherwise removed, and on a local cluster
//	                                       Traefik takes the host ports in the same apply.
//
// local is whether the cluster is the local kind-style one that publishes node host ports.
func planClusterFrontEnd(f clusterFrontEnd, local, removeLegacy bool) (clusterFrontEndPlan, error) {
	var p clusterFrontEndPlan
	p.Vars = append(p.Vars, "enable_gateway_api_crds=true", "enable_traefik=true")
	switch {
	case f.NginxClass && f.ForeignNginx:
		// Not dcctl's: enable_ingress_nginx=false is "this root does not manage it", and with no
		// release of this root's own the removal guard has nothing to guard, so nothing here
		// can remove, reconfigure or refuse over it. On a local cluster it keeps the node's
		// host ports, so Traefik is not asked for them and is reached on its NodePort.
		p.Vars = append(p.Vars, "enable_ingress_nginx=false", "ingress_nginx_is_foreign=true")
		p.Notes = append(p.Notes, "this cluster has an ingress-nginx that DeviceChain did not install; it is left as it is, and "+
			"instances are served through Traefik and the Gateway API. "+
			"On a local cluster that controller keeps node ports 80/443, so Traefik is reached on its NodePort until you move them")
		if removeLegacy {
			p.Notes = append(p.Notes, "--remove-legacy-ingress: that ingress-nginx is yours, not DeviceChain's, so there is nothing to remove")
		}
	case !f.NginxClass:
		p.Vars = append(p.Vars, "enable_ingress_nginx=false")
		if local {
			p.Vars = append(p.Vars, "traefik_use_host_port=true")
		}
		if removeLegacy {
			p.Notes = append(p.Notes, "--remove-legacy-ingress: this cluster has no ingress-nginx to remove")
		}
	case removeLegacy:
		if len(f.NginxIngresses) > 0 {
			return clusterFrontEndPlan{}, &ErrLegacyIngressInUse{Ingresses: f.NginxIngresses}
		}
		p.Vars = append(p.Vars, "enable_ingress_nginx=false", "allow_ingress_nginx_removal=true")
		if local {
			p.Vars = append(p.Vars, "traefik_use_host_port=true")
		}
		p.Notes = append(p.Notes, "removing ingress-nginx; no Ingress object names its class")
	default:
		if len(f.NginxSnippetIngresses) > 0 {
			return clusterFrontEndPlan{}, &ErrIngressSnippetsInUse{Ingresses: f.NginxSnippetIngresses}
		}
		// 🔴 SAID OUT LOUD, BECAUSE THE ROOT'S DEFAULT IS NOW OFF. enable_ingress_nginx defaults to
		// false (a new cluster never gets the retired controller), so a cluster that has it keeps it
		// only by being told to; leaving it to the default would be a removal.
		p.Vars = append(p.Vars, "enable_ingress_nginx=true")
		if local {
			p.Vars = append(p.Vars, "ingress_use_host_port=true")
		}
		p.Notes = append(p.Notes, "DEPRECATED: ingress-nginx is retired upstream and is no longer installed on a new cluster; "+
			"this cluster has it, so it stays and keeps serving, and Traefik is installed beside it. When every "+
			"instance has moved (`dcctl upgrade --drop-legacy-ingress`), `dcctl install --remove-legacy-ingress` removes it")
	}
	return p, nil
}

// The --aws-nlb values.
const (
	awsNLBTraefik = "traefik"
	awsNLBNginx   = "nginx"
	awsNLBAll     = "all"
	awsNLBNone    = "none"
)

// ValidateAWSNLB refuses a value --aws-nlb does not take. Empty is "keep what is there".
func ValidateAWSNLB(v string) error {
	switch v {
	case "", awsNLBTraefik, awsNLBNginx, awsNLBAll, awsNLBNone:
		return nil
	}
	return fmt.Errorf("--aws-nlb %q: want traefik, nginx, all or none (or leave it off to keep what each controller's "+
		"Service already has)", v)
}

// The namespaces of the controllers this root installs (the root's defaults, which dcctl does
// not override). The read is scoped to them and to the release's own labels, never cluster-wide,
// so a controller someone else runs elsewhere with the annotation decides nothing here.
const (
	traefikNamespace      = "traefik"
	ingressNginxNamespace = "ingress-nginx"
)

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

// awsNLBPlan is the cluster root's NLB settings for both controllers, and a warning for each
// that would change an existing Service.
//
//	""        keep what each of THIS root's controller Services already has
//	traefik   Traefik's on, nginx's as it is;  nginx: the reverse;  all: both on
//	none      both off
//
// 🔴 ABSENT MEANS KEEP, BECAUSE THE ROOT'S VARIABLE DEFAULTS TO OFF. A re-run that forgot the flag
// would otherwise take the annotation off, which replaces the load balancer and the hostname
// clients resolve. Like the controllers themselves, it is read from the cluster, not recorded.
func awsNLBPlan(ctx context.Context, typed kubernetes.Interface, mode string) (vars, warnings []string, err error) {
	controllers := []struct{ name, variable, ns, selector string }{
		{awsNLBTraefik, "traefik_aws_nlb", traefikNamespace,
			"app.kubernetes.io/name=traefik,app.kubernetes.io/instance=traefik-" + traefikNamespace},
		{awsNLBNginx, "ingress_nginx_aws_nlb", ingressNginxNamespace,
			"app.kubernetes.io/name=ingress-nginx,app.kubernetes.io/instance=ingress-nginx,app.kubernetes.io/component=controller"},
	}
	for _, c := range controllers {
		have, exists, err := awsNLBOnService(ctx, typed, c.ns, c.selector)
		if err != nil {
			return nil, nil, err
		}
		want := have
		switch mode {
		case c.name, awsNLBAll:
			want = true
		case awsNLBNone:
			want = false
		}
		if want {
			vars = append(vars, c.variable+"=true")
		}
		if exists && want != have {
			what := "gives the " + c.name + " Service a Network Load Balancer"
			if !want {
				what = "takes the " + c.name + " Service's Network Load Balancer off"
			}
			warnings = append(warnings, "--aws-nlb "+what+": AWS REPLACES the load balancer, so the hostname "+
				"clients resolve changes. Repoint DNS to the new one afterwards")
		}
	}
	return vars, warnings, nil
}

// awsLoadBalancerTypeAnnotation is what makes EKS provision a Network Load Balancer.
const awsLoadBalancerTypeAnnotation = "service.beta.kubernetes.io/aws-load-balancer-type"

// settleClusterFrontEnd reads the cluster and plans the cluster root's controllers into the
// State, for infraVars to emit. A read that fails stops the install: planning from a guess
// would either remove a controller that is serving or install one that was removed on purpose.
func settleClusterFrontEnd(ctx context.Context, st *State, typed kubernetes.Interface) error {
	if typed == nil {
		// A rehearsal of a first install has no cluster to ask. It decides nothing, and the cluster
		// root's own defaults stand; a run that applies is always handed a client.
		st.ClusterFrontEndVars = nil
		return nil
	}
	classes, ings, err := listIngressObjects(ctx, typed)
	if err != nil {
		return err
	}
	f := frontEndFactsFrom(classes, ings, false, nil, "", !st.NoMonitoring)
	if f.NginxClass {
		own, err := ownsIngressNginx(ctx, typed, st.ClusterUID)
		if err != nil {
			return err
		}
		f.ForeignNginx = !own
	}
	plan, err := planClusterFrontEnd(f.clusterFrontEnd, looksLocal(st.KubeContext), st.RemoveLegacyIngress)
	if err != nil {
		return err
	}
	if st.RemoveLegacyIngress && slices.Contains(plan.Vars, "allow_ingress_nginx_removal=true") {
		// 🔴 EVERY INSTANCE ON THE CLUSTER, not only the one named: the controller is shared, and an
		// instance whose Gateway has no certificate yet is one removing it leaves with nothing.
		vs, err := readGatewayCertificates(ctx, st.KubeContext, "", nil)
		if err != nil {
			return err
		}
		if err := refuseUnlessGatewayCertificatesReady(vs, false,
			"--remove-legacy-ingress is refused while these instances' Gateways have no usable certificate (Ready, and issued as configured). Removing "+
				"ingress-nginx does not change how they are served, but the check keeps a broken Gateway "+
				"certificate from going unnoticed until nothing else serves the host",
			"Wait for each Certificate to show Ready (`kubectl get certificate -A`), then run it again."); err != nil {
			return err
		}
	}
	nlb, nlbWarnings, err := awsNLBPlan(ctx, typed, st.AWSNLB)
	if err != nil {
		return err
	}
	plan.Vars = append(plan.Vars, nlb...)
	for _, w := range nlbWarnings {
		out(ctx).println(color.YellowString("  warning: %s", w))
	}
	var dyn dynamic.Interface
	if d, _, _, derr := kubeClients(st.KubeContext); derr == nil {
		dyn = d
	}
	mqttVars, mqttWarnings, err := mqttGatewayPlan(ctx, typed, dyn, st.MQTTGateway)
	if err != nil {
		return err
	}
	plan.Vars = append(plan.Vars, mqttVars...)
	for _, w := range mqttWarnings {
		out(ctx).println(color.YellowString("  warning: %s", w))
	}
	st.ClusterFrontEndVars = plan.Vars
	for _, n := range plan.Notes {
		out(ctx).printf("  ingress          %s\n", n)
	}
	return nil
}

// sayFrontEnd is the front-end line of the upgrade report: what serves the host, and the choice
// the declaration records.
func sayFrontEnd(st *State) string {
	out := st.IngressController
	switch rec := st.IngressControllerOverride; {
	case rec != "" && st.IngressControllerChange:
		out += "; recorded on the instance: " + rec
	case rec != "":
		out += "; the instance records " + rec + " (--ingress-controller auto clears it)"
	case st.IngressControllerChange:
		out += "; the recorded choice is cleared"
	}
	return out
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

// servingTLSSecret is the Secret whose ca.crt a client that should verify the instance trusts: the
// one the front end serving the host presents. While the Ingress objects still render they serve
// it, on the chart's name; the Gateway alone serves its own.
func servingTLSSecret(st *State) string {
	return gatewaySecretOf(st)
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

// waitForGatewayCertificate holds an upgrade that put an instance on the Gateway until the
// Gateway has a certificate of its own, and fails with the reason when it does not. The services
// being rolled out proves nothing about this: a Gateway with no certificate is a green release.
//
// 🔴 WHILE THE INGRESS OBJECTS ARE STILL RENDERED THE GATE ONLY WARNS. The Gateway serves nothing
// until DNS moves, and the host is being served, certificate and all, by the Ingress objects, so
// an upgrade into the window is healthy whether or not the Gateway's certificate exists yet. A
// solver that can only succeed once DNS points at the new controller (HTTP-01, most of them)
// cannot issue it before the operator has moved DNS, which is a step after this upgrade; failing
// here would make the cutover impossible to start. The certificate is instead a precondition of
// the step that makes the Gateway the only front end: --drop-legacy-ingress refuses until it is
// Ready (settleFrontEnd), and --remove-legacy-ingress re-checks every instance.
func waitForGatewayCertificate(ctx context.Context, dyn dynamic.Interface, st *State) error {
	if st.IngressController != frontEndGateway {
		return nil
	}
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
	timeout := gatewayCertTimeout
	out(ctx).doing("waiting for the Gateway's certificate")
	deadline := time.Now().Add(timeout)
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
	// SuppliedSecret is the https Secret the Gateway names when nothing issues it (no cert-manager
	// annotation), and SuppliedMissing says it does not exist or is no certificate (SuppliedWhy).
	SuppliedSecret  string
	SuppliedMissing bool
	SuppliedWhy     string
	// NotServing is why the Gateway does not serve yet ("" when it does): it is not Programmed, or an
	// HTTPRoute of the instance is not Accepted by it, or it has none. Read for one instance only.
	NotServing string
	// Live hostnames are keyed by listener and route so distinct HTTP and MQTT names can coexist.
	// A nil HTTPRouteHosts means the routes could not be judged. An empty map records their absence.
	ClassName      string
	ListenerHosts  map[string]string
	HTTPRouteHosts map[string][]string
	MQTTRouteHosts []string
}

// readGatewayCertificates reads the Gateway certificate verdict of one instance, or of every
// instance on the cluster when instance is empty. Indirected like the other cluster reads.
var readGatewayCertificates = func(ctx context.Context, kubeContext, instance string, chartRoutes []string) ([]gatewayCertVerdict, error) {
	dyn, _, _, err := kubeClients(kubeContext)
	if err != nil {
		return nil, fmt.Errorf("connecting to the cluster to read the Gateway's certificate: %w", err)
	}
	return gatewayCertificatesFrom(ctx, dyn, instance, chartRoutes)
}

// gatewayCertificatesFrom is readGatewayCertificates' read, over a client.
func gatewayCertificatesFrom(ctx context.Context, dyn dynamic.Interface, instance string, chartRoutes []string) ([]gatewayCertVerdict, error) {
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
		v.ClassName, _, _ = unstructured.NestedString(g.Object, "spec", "gatewayClassName")
		if instance != "" {
			v.ListenerHosts = make(map[string]string)
			ls, _, _ := unstructured.NestedSlice(g.Object, "spec", "listeners")
			for _, l := range ls {
				if lm, ok := l.(map[string]interface{}); ok {
					name, _ := lm["name"].(string)
					v.ListenerHosts[name], _ = lm["hostname"].(string)
				}
			}
			if _, hasMQTT := v.ListenerHosts["mqtt-tls"]; hasMQTT {
				route, err := getGatewayAPIObject(ctx, dyn, tlsRouteGVR, v.Namespace, "devicechain-mqtt")
				if err != nil {
					return nil, fmt.Errorf("reading TLSRoute %s/devicechain-mqtt: %w", v.Namespace, err)
				}
				if route != nil {
					v.MQTTRouteHosts, _, _ = unstructured.NestedStringSlice(route.Object, "spec", "hostnames")
				}
			}
		}
		secret := gatewayCertificateSecret(g)
		v.Expected = secret != ""
		if !v.Expected {
			if supplied := gatewayListenerSecret(g.Object); supplied != "" {
				v.SuppliedSecret = supplied
				sec, err := dyn.Resource(secretGVR).Namespace(v.Namespace).Get(ctx, supplied, metav1.GetOptions{})
				switch {
				case apierrors.IsNotFound(err):
					v.SuppliedMissing, v.SuppliedWhy = true, fmt.Sprintf("Secret %s does not exist", supplied)
				case err != nil:
					return nil, fmt.Errorf("reading Secret %s/%s: %w", v.Namespace, supplied, err)
				default:
					for _, k := range []string{"tls.crt", "tls.key"} {
						if d, _, _ := unstructured.NestedString(sec.Object, "data", k); d == "" {
							v.SuppliedMissing, v.SuppliedWhy = true, fmt.Sprintf("Secret %s has no %s", supplied, k)
							break
						}
					}
				}
			}
		}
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
		if instance != "" {
			why, hosts, err := gatewayNotServing(ctx, dyn, g, chartRoutes)
			if err != nil {
				return nil, err
			}
			v.NotServing, v.HTTPRouteHosts = why, hosts
		}
		out = append(out, v)
	}
	return out, nil
}

// conditionCurrentTrue is whether a status condition list holds a condition of this type with status
// True that the controller wrote for the CURRENT generation of the object (generation 0 when the
// object carries none). A condition from an older generation says nothing about the configuration that
// is there now.
func conditionCurrentTrue(conds []interface{}, typ string, generation int64) bool {
	for _, c := range conds {
		cm, ok := c.(map[string]interface{})
		if !ok || cm["type"] != typ || cm["status"] != "True" {
			continue
		}
		observed, _, _ := unstructured.NestedInt64(cm, "observedGeneration")
		if observed == generation {
			return true
		}
	}
	return false
}

// routeParentIsGateway is whether an HTTPRoute status parent is exactly this Gateway: group, kind,
// namespace and name, each with its Gateway API default.
func routeParentIsGateway(pm map[string]interface{}, routeNamespace string, g *unstructured.Unstructured) bool {
	ref, _, _ := unstructured.NestedMap(pm, "parentRef")
	str := func(key, def string) string {
		if v, _ := ref[key].(string); v != "" {
			return v
		}
		return def
	}
	return str("group", "gateway.networking.k8s.io") == "gateway.networking.k8s.io" && str("kind", "Gateway") == "Gateway" &&
		str("namespace", routeNamespace) == g.GetNamespace() && str("name", "") == g.GetName()
}

// gatewayNotServing says why an instance's Gateway would not serve its host once the Ingress objects
// are gone, or "", and the hostnames its HTTPRoutes carry. A Ready certificate says nothing about
// that: the Gateway has to be Programmed by the controller, and every HTTPRoute named by the chart
// Accepted by exactly this Gateway, each condition written for the generation that is there now.
func gatewayNotServing(ctx context.Context, dyn dynamic.Interface, g *unstructured.Unstructured, chartRoutes []string) (string, map[string][]string, error) {
	conds, _, _ := unstructured.NestedSlice(g.Object, "status", "conditions")
	if !conditionCurrentTrue(conds, "Programmed", g.GetGeneration()) {
		return fmt.Sprintf("the Gateway %s is not Programmed for its current configuration: no controller is serving it", g.GetName()), nil, nil
	}
	// A rehearsal without a readable release can still judge the Gateway and certificate.
	if chartRoutes == nil {
		return "", nil, nil
	}
	routes, err := dyn.Resource(httpRouteGVR).Namespace(g.GetNamespace()).List(ctx, metav1.ListOptions{})
	switch {
	case err == nil:
	case apierrors.IsNotFound(err), meta.IsNoMatchError(err):
		return "the HTTPRoute API is not installed on this cluster", nil, nil
	default:
		return "", nil, fmt.Errorf("listing HTTPRoutes in %s: %w", g.GetNamespace(), err)
	}
	var rejected []string
	hosts := make(map[string][]string, len(chartRoutes))
	for _, r := range routes.Items {
		if !slices.Contains(chartRoutes, r.GetName()) {
			continue
		}
		hosts[r.GetName()], _, _ = unstructured.NestedStringSlice(r.Object, "spec", "hostnames")
		parents, _, _ := unstructured.NestedSlice(r.Object, "status", "parents")
		accepted := false
		for _, p := range parents {
			pm, ok := p.(map[string]interface{})
			if !ok || !routeParentIsGateway(pm, r.GetNamespace(), g) {
				continue
			}
			pc, _, _ := unstructured.NestedSlice(pm, "conditions")
			accepted = accepted || conditionCurrentTrue(pc, "Accepted", r.GetGeneration())
		}
		if !accepted {
			rejected = append(rejected, r.GetName())
		}
	}
	if len(hosts) == 0 {
		return "the instance has no HTTPRoute for its host", hosts, nil
	}
	if len(rejected) > 0 {
		sort.Strings(rejected)
		return "HTTPRoute " + strings.Join(rejected, ", ") + " is not Accepted by the Gateway", hosts, nil
	}
	return "", hosts, nil
}

// gatewayClassNotAccepted says why a GatewayClass cannot serve ("" when it can): its controller has to
// have ACCEPTED it for its current generation. No condition at all is a controller that has not
// looked at it, not an accepted class.
func gatewayClassNotAccepted(obj *unstructured.Unstructured, class string) string {
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if conditionCurrentTrue(conds, "Accepted", obj.GetGeneration()) {
		return ""
	}
	return fmt.Sprintf("GatewayClass %s is not accepted by its controller", class)
}

// readGatewayClass says why the GatewayClass the upgrade will apply cannot serve ("" when it can):
// it does not exist, or its controller has not accepted it. Indirected like the other cluster reads.
var readGatewayClass = func(ctx context.Context, kubeContext, class string) (string, error) {
	dyn, _, _, err := kubeClients(kubeContext)
	if err != nil {
		return "", fmt.Errorf("connecting to the cluster to read GatewayClass %s: %w", class, err)
	}
	obj, err := getGatewayAPIObject(ctx, dyn, gatewayClassGVR, "", class)
	if err != nil {
		return "", fmt.Errorf("reading GatewayClass %s: %w", class, err)
	}
	if obj == nil {
		return fmt.Sprintf("GatewayClass %s does not exist", class), nil
	}
	return gatewayClassNotAccepted(obj, class), nil
}

// targetGatewayClass is the GatewayClass the Gateway of this run will name: the overlay's
// ingress.gateway.className when it sets one, else the chart's default.
func targetGatewayClass(st *State) string {
	if v, ok := lookupPath(st.ValuesOverlay, []string{"ingress", "gateway", "className"}); ok {
		if name := strings.TrimSpace(fmt.Sprint(v)); name != "" {
			return name
		}
	}
	return traefikGatewayClass
}

// refuseUnlessGatewayCertificatesReady is the precondition of making the Gateway the only front
// end: every verdict that expects a certificate has a Ready one the Gateway controls. A
// verdict for an instance with no Gateway is a refusal only when missingIsRefusal (the instance
// is being moved off its Ingress objects, which needs a Gateway to move to).
func refuseUnlessGatewayCertificatesReady(vs []gatewayCertVerdict, missingIsRefusal bool, what, remedy string) error {
	var bad []string
	for _, v := range vs {
		switch {
		case !v.Gateway:
			if missingIsRefusal {
				bad = append(bad, fmt.Sprintf("%s: the instance has no Gateway yet", v.Namespace))
			}
		case v.Expected && !v.Ready:
			bad = append(bad, fmt.Sprintf("%s: %s", v.Namespace, v.Why))
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("%s:\n  %s\n%s Nothing has been changed", what, strings.Join(bad, "\n  "), remedy)
}

// ClusterChartControllers is which ingress controllers the cluster root installs (and so
// whose charts an install downloads) on a cluster with these IngressClasses, read from the
// plan an install makes there (planClusterFrontEnd): Traefik always, and ingress-nginx
// while the cluster runs it, unless removeLegacy (--remove-legacy-ingress) removes it.
// It is for advice: the install itself also weighs the cluster's Ingress objects, which
// can refuse a plan but never change which controllers it keeps.
func ClusterChartControllers(classes []networkingv1.IngressClass, ownNginx, removeLegacy bool) (traefik, nginx bool, err error) {
	f := frontEndFactsFrom(classes, nil, false, nil, "", false)
	f.ForeignNginx = f.NginxClass && !ownNginx
	plan, err := planClusterFrontEnd(f.clusterFrontEnd, false, removeLegacy)
	if err != nil {
		return false, false, err
	}
	return slices.Contains(plan.Vars, "enable_traefik=true"), slices.Contains(plan.Vars, "enable_ingress_nginx=true"), nil
}

// addressReportLines are the Console and GraphQL lines of the bootstrap report (plain text, the
// caller colours them), or, while the Gateway is answered only on Traefik's NodePort, the one
// way in that works: a port-forward to Traefik. The kind cluster does not publish that port and
// ingress-nginx holds 80/443, so the usual addresses would reach the wrong controller.
// Return the same console URL for the sign-in prompt, or "" when there is no direct route.
func addressReportLines(st *State) (lines []string, consoleURL string) {
	host := st.Values["ingressHost"]
	if host == "" {
		return nil, ""
	}
	scheme := st.Values["scheme"]
	if st.GatewayNodePortOnly {
		port, target := "8443", "443"
		if scheme != "https" {
			port, target = "8080", "80"
		}
		return []string{
			"Console:  not served on this cluster's ports yet: an ingress-nginx still holds 80/443 (DeviceChain's own is handed to Traefik by `dcctl install --remove-legacy-ingress`; one you installed is yours to move)",
			fmt.Sprintf("Until then: kubectl --context %s -n %s port-forward svc/traefik %s:%s, then open %s://%s:%s/ with %s resolving to 127.0.0.1",
				st.KubeContext, traefikNamespace, port, target, scheme, host, port, host),
		}, ""
	}
	consoleURL = ConsoleURL(st.KubeContext, scheme, host)
	return []string{
		"Console:  " + consoleURL,
		"GraphQL:  " + consoleURL + "api/<area>/graphql",
	}, consoleURL
}
