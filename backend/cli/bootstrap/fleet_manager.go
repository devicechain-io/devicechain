// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"
)

// `dcctl fleet-manager` puts the fleet manager on a management cluster and takes it off
// again. It installs the embedded devicechain-fleet chart (deploy/helm/devicechain-fleet) as ONE
// Helm release with a fixed name, in a namespace of its own, and nothing else: it never touches
// the operator `dcctl install` manages, an instance, or OpenTofu.
//
// 🔴 OBSERVATION-ONLY IS THE CHART'S CONTRACT, NOT THIS FILE'S. The chart fixes the workload's
// mode, arguments and permissions, and refuses values that would widen them. This command adds
// only what a chart cannot decide for itself: which image (this dcctl's own release, pinned by
// the digest the release published), which cluster (an explicit --kube-context), and whether the
// release it is about to change is really the one it owns.

const (
	// FleetManagerReleaseName is the fleet manager's Helm release. Fixed: the chart's objects
	// are per-cluster singletons, so a second release could only collide with the first.
	FleetManagerReleaseName = "devicechain-fleet"
	// DefaultFleetManagerNamespace is where the release and its workload live unless --namespace
	// names another.
	DefaultFleetManagerNamespace = "dc-fleet"

	fleetManagerObjectName = "cluster"
	fleetManagerCRDName    = "fleetmanagers.core.devicechain.io"
	fleetManagerVersion    = "v1alpha1"
)

var (
	fleetManagerGVR  = schema.GroupVersionResource{Group: "core.devicechain.io", Version: fleetManagerVersion, Resource: "fleetmanagers"}
	crdGVR           = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}
	fleetNamespaceRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	imageDigestRE    = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

// FleetManagerInstallOptions selects the cluster, namespace and image of an install.
type FleetManagerInstallOptions struct {
	KubeContext string
	Namespace   string
	// Registry overrides the registry the operator image is pulled from, for a mirror. Empty
	// is the published registry. The tag and digest stay this release's.
	Registry string
	// ImageTag and ImageDigest select an operator image explicitly instead of this dcctl's
	// release, for a development build that has no release of its own. Both empty is the
	// ordinary case.
	ImageTag    string
	ImageDigest string
	DryRun      bool

	// noWait skips waiting for the workload, for the API-server tests: envtest runs no
	// controllers, so nothing there ever becomes ready.
	noWait bool
}

// FleetManagerUninstallOptions selects the release an uninstall removes.
type FleetManagerUninstallOptions struct {
	KubeContext string
	Namespace   string
	Yes         bool
}

// ValidateFleetManagerTarget refuses a run with no explicit cluster or an unusable namespace
// before anything is contacted. The context is required, not defaulted to the current one: the
// fleet manager belongs on a management cluster, and "whichever cluster kubectl last pointed at"
// is not a way to choose one.
func ValidateFleetManagerTarget(kubeContext, namespace string) error {
	if strings.TrimSpace(kubeContext) == "" {
		return errors.New("--kube-context is required: name the management cluster's context explicitly")
	}
	if strings.HasPrefix(namespace, instanceNamespacePrefix) {
		return fmt.Errorf("--namespace %q is reserved for instances", namespace)
	}
	if len(namespace) > 63 || !fleetNamespaceRE.MatchString(namespace) {
		return fmt.Errorf("--namespace %q is not a valid namespace name (a DNS label of at most 63 characters)", namespace)
	}
	return nil
}

// fleetImage is the settled operator image of a run.
type fleetImage struct{ Registry, Tag, Digest string }

func (i fleetImage) ref() string {
	ref := strings.TrimSuffix(i.Registry, "/") + "/" + operator.ImageName + ":" + i.Tag
	if i.Digest != "" {
		ref += "@" + i.Digest
	}
	return ref
}

// resolveFleetImage settles the image from the options and this dcctl's release.
//
// 🔴 NO FALLBACK TO A TAG ALONE. A release build pins the operator by the digest its stamped
// release manifest records; a build that claims a release but carries no manifest is refused
// rather than quietly installing by tag, because the tag is the half of the reference that can
// move. A development build has no release at all, so it must be told which image to run.
func resolveFleetImage(opts FleetManagerInstallOptions, version, stamped string) (fleetImage, error) {
	img := fleetImage{Registry: strings.TrimSpace(opts.Registry)}
	if img.Registry == "" {
		img.Registry = DefaultImageRegistry
	}
	if opts.ImageDigest != "" && !imageDigestRE.MatchString(opts.ImageDigest) {
		return fleetImage{}, fmt.Errorf("--image-digest %q is not sha256:<64 lowercase hex digits>", opts.ImageDigest)
	}
	if opts.ImageTag != "" {
		if _, ok := parseRelease(opts.ImageTag); !ok || !strings.HasPrefix(opts.ImageTag, "v") {
			return fleetImage{}, fmt.Errorf("--image-tag %q is not a release tag (v<major>.<minor>.<patch>)", opts.ImageTag)
		}
		img.Tag, img.Digest = opts.ImageTag, opts.ImageDigest
		return img, nil
	}
	if opts.ImageDigest != "" {
		return fleetImage{}, errors.New("--image-digest needs --image-tag: the digest pins a tag you choose")
	}
	if _, ok := parseRelease(version); !ok || IsUnpublishedImageVersion(version) {
		return fleetImage{}, fmt.Errorf("this dcctl is a development build (%q) and has no released operator image to install; "+
			"choose one with --image-tag (and --image-digest), or use a released dcctl", version)
	}
	m, err := releasemanifest.Decode(stamped, version)
	if err != nil {
		return fleetImage{}, fmt.Errorf("this dcctl (%s) cannot pin the operator image by digest: %w; "+
			"use the released dcctl for %s, or choose the image with --image-tag and --image-digest", version, err, version)
	}
	for _, a := range m.Images() {
		if a.Name != operator.ImageName {
			continue
		}
		if a.Repository != operator.ImageName {
			return fleetImage{}, fmt.Errorf("release %s publishes the operator as %q, not %q; this dcctl cannot install it", version, a.Repository, operator.ImageName)
		}
		img.Tag, img.Digest = version, a.Digest
		return img, nil
	}
	return fleetImage{}, fmt.Errorf("release %s's manifest names no %q image", version, operator.ImageName)
}

// fleetChart loads the embedded chart and stamps it with the release it installs, so `helm list`
// and a later re-run can tell which release is deployed.
func fleetChart(tag string) (*chart.Chart, error) {
	ch, err := loadChartFS(assets.FleetHelmChart())
	if err != nil {
		return nil, fmt.Errorf("loading the embedded fleet manager chart: %w", err)
	}
	ch.Metadata.AppVersion = tag
	ch.Metadata.Version = strings.TrimPrefix(tag, "v")
	return ch, nil
}

func fleetValues(img fleetImage) map[string]interface{} {
	return map[string]interface{}{"image": map[string]interface{}{
		"registry": strings.TrimSuffix(img.Registry, "/"),
		"tag":      img.Tag,
		"digest":   img.Digest,
	}}
}

// fleetClusterState is what an install or uninstall must know about the cluster before it
// changes anything. An interface so the lifecycle decisions are testable without one.
type fleetClusterState interface {
	// crd reports whether the FleetManager CRD exists and, if it does, a non-empty reason when
	// this release cannot use it.
	crd(ctx context.Context) (present bool, unusable string, err error)
	// fleetManager reports the cluster's FleetManager record, if any.
	fleetManager(ctx context.Context) (fleetManagerRecord, error)
	checkNamespace(context.Context, string) error
	providerOperation(context.Context, string) (providerOperation, error)
}

// fleetManagerRecord is the cluster's FleetManager and the Helm release that owns it, read from
// the ownership annotations Helm writes on every object it manages.
type fleetManagerRecord struct {
	Present          bool
	SpecNamespace    string
	ReleaseName      string
	ReleaseNamespace string
}

type dynamicFleetCluster struct{ dyn dynamic.Interface }

func (c dynamicFleetCluster) crd(ctx context.Context) (bool, string, error) {
	obj, err := c.dyn.Resource(crdGVR).Get(ctx, fleetManagerCRDName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("reading CustomResourceDefinition %s: %w", fleetManagerCRDName, err)
	}
	return true, fleetCRDUnusable(obj), nil
}

// fleetCRDUnusable names why an existing CRD cannot serve this release's FleetManager, or "".
// Helm never changes a CRD it finds already installed, so a CRD this release cannot use would
// otherwise surface as a failed apply after the release was half written.
func fleetCRDUnusable(obj *unstructured.Unstructured) string {
	if scope, _, _ := unstructured.NestedString(obj.Object, "spec", "scope"); scope != "Cluster" {
		return fmt.Sprintf("it is %s-scoped, not Cluster-scoped", scope)
	}
	versions, _, _ := unstructured.NestedSlice(obj.Object, "spec", "versions")
	for _, v := range versions {
		m, _ := v.(map[string]interface{})
		if m["name"] == fleetManagerVersion && m["served"] == true {
			return ""
		}
	}
	return "it does not serve " + fleetManagerVersion
}

func (c dynamicFleetCluster) fleetManager(ctx context.Context) (fleetManagerRecord, error) {
	obj, err := c.dyn.Resource(fleetManagerGVR).Get(ctx, fleetManagerObjectName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		// Also the answer when the CRD itself is absent: the resource is not served at all.
		return fleetManagerRecord{}, nil
	}
	if err != nil {
		return fleetManagerRecord{}, fmt.Errorf("reading FleetManager %q: %w", fleetManagerObjectName, err)
	}
	spec, _, _ := unstructured.NestedString(obj.Object, "spec", "namespace")
	ann := obj.GetAnnotations()
	return fleetManagerRecord{
		Present: true, SpecNamespace: spec,
		ReleaseName: ann["meta.helm.sh/release-name"], ReleaseNamespace: ann["meta.helm.sh/release-namespace"],
	}, nil
}

// fleetHelmConfig is a Helm action configuration whose release storage is the fleet manager's
// namespace. Not helmActionConfig: that one is fixed to the instance releases' namespace.
func fleetHelmConfig(ctx context.Context, kubeContext, namespace string, target *rest.Config, claim *fleetObserverClaim) (*action.Configuration, error) {
	settings := cli.New()
	settings.KubeContext = kubeContext
	settings.SetNamespace(namespace)
	cfg := new(action.Configuration)
	flags := settings.RESTClientGetter().(*genericclioptions.ConfigFlags)
	wrap := flags.WrapConfigFn
	flags.WrapConfigFn = func(*rest.Config) *rest.Config {
		// Helm must reach the same cluster as the lease, even when Helm's
		// environment or a later kubeconfig read points to a different API server.
		config := rest.CopyConfig(target)
		if wrap != nil {
			config = wrap(config)
		}
		config.Wrap(func(rt http.RoundTripper) http.RoundTripper { return observerTransport{rt, ctx, claim} })
		return config
	}
	if err := cfg.Init(flags, namespace, "secret", func(string, ...interface{}) {}); err != nil {
		return nil, err
	}
	return cfg, nil
}

func withFleetObserverClaim(ctx context.Context, typed kubernetes.Interface, kubeContext, namespace string, dryRun bool,
	out io.Writer, run func(context.Context, *fleetObserverClaim) error) (result error) {
	if dryRun {
		return run(ctx, nil)
	}
	ns, err := operator.Namespace()
	if err != nil {
		return err
	}
	namespaces := typed.CoreV1().Namespaces()
	_, err = namespaces.Get(ctx, ns, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = namespaces.Create(ctx, &v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{})
		if apierrors.IsForbidden(err) {
			fmt.Fprintf(out, "Operator namespace %s is missing and this account cannot create it. Proceeding without a dcctl claim.\n", ns)
			return run(ctx, nil)
		}
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("creating namespace %s: %w", ns, err)
		}
	} else if err != nil && !apierrors.IsForbidden(err) {
		return fmt.Errorf("reading namespace %s: %w", ns, err)
	}
	claim, err := acquireClaim(ctx, typed, ns, "", kubeContext, nil, sleepCtx)
	if err != nil {
		return err
	}
	observer := &fleetObserverClaim{Claim: claim}
	defer func() {
		observer.mu.Lock()
		keep := observer.inFlight != 0 || observer.uncertain
		observer.mu.Unlock()
		var lost error
		if keep {
			claim.stopRenewing()
			check, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimRenewInterval)
			defer cancel()
			lost = claim.ConfirmHeld(check)
			fmt.Fprintln(out, "A Helm write may still have taken effect. This run did not remove the fleet observer claim.")
		} else if err := claim.ReleaseHeld(ctx); errors.Is(err, errClaimNotHeld) {
			lost = fmt.Errorf("%w: %v", ErrClaimLost, err)
		} else if err != nil {
			fmt.Fprintf(out, "Could not release the fleet observer claim (%v). Rerun the same dcctl fleet-manager command to check for expiry.\n", err)
		}
		if observed := claim.cachedLoss(); observed != nil {
			lost = observed
		}
		if lost != nil {
			result = errors.Join(result, fmt.Errorf("fleet observer claim could not be confirmed: %w", lost))
		}
		if keep || lost != nil {
			fmt.Fprintf(out, "Run `helm history %s` with --namespace and --kube-context for namespace %q and context %q. "+
				"Check the release before rerunning the same dcctl fleet-manager command.\n", FleetManagerReleaseName, namespace, kubeContext)
		}
	}()
	if err := claim.renew(ctx, true); err != nil {
		return fmt.Errorf("renewing the fleet observer claim before Helm: %w", err)
	}
	return run(ctx, observer)
}

func runFleetObserver(ctx context.Context, kubeContext, namespace string, dryRun bool, out io.Writer,
	run func(context.Context, *action.Configuration, dynamicFleetCluster) error) error {
	target, err := RestConfig(kubeContext)
	if err != nil {
		return err
	}
	dyn, err := dynamic.NewForConfig(target)
	if err != nil {
		return err
	}
	typed, err := kubernetes.NewForConfig(target)
	if err != nil {
		return err
	}
	return withFleetObserverClaim(ctx, typed, kubeContext, namespace, dryRun, out, func(work context.Context, claim *fleetObserverClaim) error {
		cfg, err := fleetHelmConfig(work, kubeContext, namespace, target, claim)
		if err != nil {
			return err
		}
		return run(work, cfg, dynamicFleetCluster{dyn})
	})
}

// InstallFleetManager installs the fleet manager, or upgrades the release it already owns.
func InstallFleetManager(ctx context.Context, opts FleetManagerInstallOptions, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	if err := ValidateFleetManagerTarget(opts.KubeContext, opts.Namespace); err != nil {
		return err
	}
	img, err := resolveFleetImage(opts, DefaultImageVersion, DefaultReleaseManifest)
	if err != nil {
		return err
	}
	ch, err := fleetChart(img.Tag)
	if err != nil {
		return err
	}
	return runFleetObserver(ctx, opts.KubeContext, opts.Namespace, opts.DryRun, out, func(work context.Context, cfg *action.Configuration, cluster dynamicFleetCluster) error {
		return installFleetManager(work, cfg, cluster, ch, img, opts, out)
	})
}

func installFleetManager(ctx context.Context, cfg *action.Configuration, cluster fleetClusterState,
	ch *chart.Chart, img fleetImage, opts FleetManagerInstallOptions, out io.Writer) error {
	if present, unusable, err := cluster.crd(ctx); err != nil {
		return err
	} else if present && unusable != "" {
		return fmt.Errorf("refusing to install: CustomResourceDefinition %s exists but %s; Helm does not replace an existing "+
			"CustomResourceDefinition, so this release could not create its FleetManager", fleetManagerCRDName, unusable)
	}
	fm, err := cluster.fleetManager(ctx)
	if err != nil {
		return err
	}
	if err := requireOwnFleetManager(fm, opts.Namespace); err != nil {
		return err
	}
	snapshot, err := guardObserver(ctx, cluster, cfg, opts.Namespace, "upgrade", opts.DryRun)
	last := snapshot.latest
	if err != nil {
		return err
	}
	vals := fleetValues(img)
	verb := "install"
	if last != nil {
		verb = "upgrade"
		if err := upgradableFleetRelease(last, img.Tag); err != nil {
			return err
		}
	} else if fm.Present {
		return fmt.Errorf("refusing to install: FleetManager %q is labelled as release %s in namespace %s, but that namespace "+
			"holds no such release; remove the FleetManager by hand after checking nothing else manages it",
			fleetManagerObjectName, fm.ReleaseName, fm.ReleaseNamespace)
	}
	fmt.Fprintln(out, "The fleet manager is observation-only; it holds no credentials and changes no instance.")
	fmt.Fprintf(out, "Fleet manager %s: release %s in namespace %s, image %s\n", verb, FleetManagerReleaseName, opts.Namespace, img.ref())

	beforeHelm := func() error {
		if !opts.DryRun {
			if err := cluster.checkNamespace(ctx, opts.Namespace); err != nil {
				return err
			}
		}
		return recheckObserver(ctx, cluster, cfg, opts.Namespace, snapshot, opts.DryRun)
	}
	var rel *release.Release
	if last == nil {
		inst := action.NewInstall(cfg)
		inst.ReleaseName = FleetManagerReleaseName
		inst.Namespace = opts.Namespace
		inst.CreateNamespace = true
		inst.Wait = !opts.DryRun && !opts.noWait
		inst.Timeout = helmTimeout
		inst.DryRun = opts.DryRun
		// A first install's dry run renders client-side: Helm does not install crds/ in a dry
		// run, so the FleetManager kind cannot be mapped against a cluster that lacks it yet.
		// The cluster reads above already ran against the real cluster.
		inst.ClientOnly = opts.DryRun
		if err := beforeHelm(); err != nil {
			return err
		}
		rel, err = inst.RunWithContext(ctx, ch, vals)
	} else {
		upg := newHelmUpgrade(pinObserver(cfg, snapshot), opts.Namespace)
		upg.Wait = !opts.DryRun && !opts.noWait
		upg.DryRun = opts.DryRun
		if err := beforeHelm(); err != nil {
			return err
		}
		rel, err = upg.RunWithContext(ctx, FleetManagerReleaseName, ch, vals)
	}
	if err != nil {
		return fmt.Errorf("fleet manager %s failed: %w", verb, err)
	}
	if opts.DryRun {
		fmt.Fprintln(out, "[dry-run] nothing was changed. The release would hold:")
		for _, name := range fleetObjectNames(rel) {
			fmt.Fprintln(out, "  "+name)
		}
		return nil
	}
	fmt.Fprintf(out, "Fleet manager ready: release %s revision %d in namespace %s.\n", rel.Name, rel.Version, rel.Namespace)
	fmt.Fprintln(out, "The pod's readiness shows the observer is running; it is not evidence of any fleet operation.")
	return nil
}

func fleetProviderEnabled(rel *release.Release) bool {
	if rel == nil {
		return false
	}
	for _, name := range []string{"provider", "providerIdentity"} {
		vals, _ := rel.Config[name].(map[string]interface{})
		enabled, set := vals["enabled"].(bool)
		if !set && rel.Chart != nil {
			defaults, _ := rel.Chart.Values[name].(map[string]interface{})
			enabled, _ = defaults["enabled"].(bool)
		}
		if enabled {
			return true
		}
	}
	return false
}

// requireOwnFleetManager refuses a cluster whose FleetManager belongs to something other than
// this release in this namespace. An absent record is the first install's case and passes.
func requireOwnFleetManager(fm fleetManagerRecord, namespace string) error {
	if !fm.Present {
		return nil
	}
	if fm.ReleaseName != FleetManagerReleaseName || fm.ReleaseNamespace == "" {
		return fmt.Errorf("refusing to continue: this cluster already has FleetManager %q, and it was not installed by "+
			"dcctl fleet-manager (it names no %s release); leave it, or remove it by hand first", fleetManagerObjectName, FleetManagerReleaseName)
	}
	if fm.ReleaseNamespace != namespace {
		return fmt.Errorf("refusing to continue: the fleet manager on this cluster is installed in namespace %s, not %s; "+
			"pass --namespace %s, or uninstall it there first", fm.ReleaseNamespace, namespace, fm.ReleaseNamespace)
	}
	return nil
}

// upgradableFleetRelease refuses to touch a release mid-operation or to move it backwards.
func upgradableFleetRelease(last *release.Release, tag string) error {
	if last.Info != nil && last.Info.Status.IsPending() {
		return fmt.Errorf("refusing to continue: release %s in namespace %s is %s (revision %d), so another operation is "+
			"running or was interrupted; check it with `helm history %s -n %s`",
			last.Name, last.Namespace, last.Info.Status, last.Version, last.Name, last.Namespace)
	}
	if last.Chart == nil || last.Chart.Metadata == nil {
		return nil
	}
	current := last.Chart.Metadata.AppVersion
	if tag := observerTag(last); tag != "" {
		current = tag
	}
	deployed, okDeployed := parseRelease(current)
	target, okTarget := parseRelease(tag)
	if okDeployed && okTarget && deployed.compare(target) > 0 {
		return fmt.Errorf("refusing to downgrade the fleet manager from %s to %s; use the dcctl for %s or later",
			current, tag, current)
	}
	return nil
}

// fleetObjectNames lists the objects a rendered release holds, "Kind/name", in manifest order.
func fleetObjectNames(rel *release.Release) []string {
	var names []string
	if rel == nil {
		return names
	}
	for _, crd := range rel.Chart.CRDObjects() {
		names = append(names, "CustomResourceDefinition/"+fleetManagerCRDName+" (from "+crd.Name+", kept on uninstall)")
	}
	for _, m := range releaseutil.SplitManifests(rel.Manifest) {
		var head struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		if err := yaml.Unmarshal([]byte(m), &head); err != nil || head.Kind == "" {
			continue
		}
		names = append(names, head.Kind+"/"+head.Metadata.Name)
	}
	return names
}

// UninstallFleetManager removes the fleet manager release. The CRD and the namespace stay.
func UninstallFleetManager(ctx context.Context, opts FleetManagerUninstallOptions, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	if err := ValidateFleetManagerTarget(opts.KubeContext, opts.Namespace); err != nil {
		return err
	}
	if !opts.Yes {
		return errors.New("uninstall removes the fleet manager's FleetManager record, Deployment and permissions; pass --yes to confirm")
	}
	return runFleetObserver(ctx, opts.KubeContext, opts.Namespace, false, out, func(work context.Context, cfg *action.Configuration, cluster dynamicFleetCluster) error {
		return uninstallFleetManager(work, cfg, cluster, opts.Namespace, true, out)
	})
}

func uninstallFleetManager(ctx context.Context, cfg *action.Configuration, cluster fleetClusterState, namespace string, wait bool, out io.Writer) error {
	fm, err := cluster.fleetManager(ctx)
	if err != nil {
		return err
	}
	if err := requireOwnFleetManager(fm, namespace); err != nil {
		return err
	}
	snapshot, err := guardObserver(ctx, cluster, cfg, namespace, "uninstall", false)
	last := snapshot.latest
	if err != nil {
		return err
	}
	if last == nil {
		if fm.Present {
			return fmt.Errorf("refusing to continue: FleetManager %q names release %s in namespace %s, which holds no such release",
				fleetManagerObjectName, fm.ReleaseName, fm.ReleaseNamespace)
		}
		fmt.Fprintf(out, "No fleet manager release in namespace %s; nothing to uninstall.\n", namespace)
		return nil
	}
	if c, ok := cluster.(dynamicFleetCluster); ok {
		if err := c.noRetainedProvider(ctx, namespace); err != nil {
			return err
		}
	}
	un := action.NewUninstall(pinObserver(cfg, snapshot))
	un.Wait = wait
	un.Timeout = helmTimeout
	if err := recheckObserver(ctx, cluster, cfg, namespace, snapshot, false); err != nil {
		return err
	}
	if _, err := un.Run(FleetManagerReleaseName); err != nil {
		return fmt.Errorf("uninstalling release %s in namespace %s: %w", FleetManagerReleaseName, namespace, err)
	}
	fmt.Fprintf(out, "Fleet manager uninstalled from namespace %s. The CustomResourceDefinition %s and the namespace were kept.\n",
		namespace, fleetManagerCRDName)
	return nil
}
