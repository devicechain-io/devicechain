// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	helmtime "helm.sh/helm/v3/pkg/time"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	typed "k8s.io/client-go/kubernetes/typed/core/v1"
	"sigs.k8s.io/yaml"
)

const (
	providerService      = "devicechain-fleet-provider"
	identityService      = "devicechain-fleet-identity"
	brokerService        = identityService + "-nats"
	consoleRoute         = "devicechain-fleet-console"
	issuerRoute          = "devicechain-fleet-issuer"
	providerGateway      = "fleet-login-gateway"
	installScope         = "devicechain.io/provider-install"
	attemptKey           = "devicechain.io/provider-revision"
	operationKey         = "devicechain.io/provider-operation"
	providerRequestLimit = 5 * time.Second
	providerRecheckWait  = time.Minute
)

var errRevision = errors.New("devicechain-fleet Helm revision, ownership or stamped values changed or unverified")

// Helm's Secrets driver supplies its own background contexts, even on
// reads. Bind each call to this operation instead, at the client boundary.
type revisionSecrets struct {
	typed.SecretInterface
	work     context.Context
	claim    *Claim
	expected *v1.Secret
}

func (r *providerRollout) history(ctx context.Context, expected *v1.Secret) *storage.Storage {
	return storage.Init(driver.NewSecrets(&revisionSecrets{r.c.typed.CoreV1().Secrets(r.p.Namespace), ctx, r.fence.claim, expected}))
}

func (s *revisionSecrets) Get(_ context.Context, name string, opts metav1.GetOptions) (*v1.Secret, error) {
	ctx, cancel := context.WithTimeout(s.work, providerRequestLimit)
	defer cancel()
	return s.SecretInterface.Get(ctx, name, opts)
}

func (s *revisionSecrets) List(_ context.Context, opts metav1.ListOptions) (*v1.SecretList, error) {
	ctx, cancel := context.WithTimeout(s.work, providerRequestLimit)
	defer cancel()
	list, err := s.SecretInterface.List(ctx, opts)
	if err != nil || list.Continue != "" {
		return nil, errRevision
	}
	return list, nil
}

func providerWrite(ctx context.Context, claim *Claim, step string, write func(context.Context) error) error {
	if claim == nil {
		return errRevision
	}
	w := Writers{fence: claimFence{claim}}
	// Confirm a 15s lease reserve even though this request (including
	// the confirmation itself) can consume at most five seconds.
	work, cancel := context.WithTimeout(ctx, providerRequestLimit)
	defer cancel()
	return w.Attempt(work, step, fenceWriteWindow, write)
}

func (s *revisionSecrets) Create(_ context.Context, obj *v1.Secret, opts metav1.CreateOptions) (out *v1.Secret, err error) {
	err = providerWrite(s.work, s.claim, "creating provider revision", func(ctx context.Context) error {
		out, err = s.SecretInterface.Create(ctx, obj, opts)
		return err
	})
	return
}

func (s *revisionSecrets) Update(_ context.Context, obj *v1.Secret, opts metav1.UpdateOptions) (out *v1.Secret, err error) {
	old := s.expected
	if old == nil || old.Name != obj.Name || old.UID == "" || old.ResourceVersion == "" || old.DeletionTimestamp != nil || old.Type != obj.Type {
		return nil, errRevision
	}
	obj.ResourceVersion, obj.UID = old.ResourceVersion, old.UID
	err = providerWrite(s.work, s.claim, "updating provider revision", func(ctx context.Context) error {
		out, err = s.SecretInterface.Update(ctx, obj, opts)
		return err
	})
	return
}

// Persist the operation before any route POST. Empty UID means that the
// server might have committed a create whose reply never reached us.
type publicationRecord struct {
	Operation string
	UID       [2]types.UID
	Workload  string
	// Bind a pending publication at either edge of a rotation to its
	// request, including a crash before the first or after the last CAS.
	Rotation string `json:",omitempty"`
	// Bind the pending guard before detach and through the attach CAS.
	Handoff string `json:",omitempty"`
}

func (p publicationRecord) notes() string {
	raw, _ := json.Marshal(p)
	return string(raw)
}

type phaseRender struct {
	manifest string
	objects  map[string]*unstructured.Unstructured
	values   map[string]any
}

func manifestObjects(manifest string) (map[string]*unstructured.Unstructured, error) {
	result := map[string]*unstructured.Unstructured{}
	for _, part := range releaseutil.SplitManifests(manifest) {
		raw, err := yaml.YAMLToJSON([]byte(part))
		obj := new(unstructured.Unstructured)
		if err != nil || obj.UnmarshalJSON(raw) != nil || obj.GetName() == "" {
			return nil, errRevision
		}
		id := obj.GetKind() + "/" + obj.GetName()
		if result[id] != nil {
			return nil, errRevision
		}
		result[id] = obj
	}
	return result, nil
}

func (r *providerRollout) render(ch *chart.Chart) error {
	for i := range providerInstallPhases {
		phase := providerInstallPhase(i)
		values := providerInstallValues(r.p, r.img, phase)
		r.refs.apply(values)
		files, err := renderProviderValues(ch, r.p, values)
		if err != nil {
			return errRevision
		}
		var b strings.Builder
		for _, name := range slices.Sorted(maps.Keys(files)) {
			if strings.TrimSpace(files[name]) != "" {
				fmt.Fprintf(&b, "---\n# Source: %s\n%s\n", name, files[name])
			}
		}
		manifest := b.String()
		if r.img.session > 0 && phase >= providerIdentityPhase {
			// Keep the claim, but never reopen the old identity session KV.
			const root = `store_dir: "/data"`
			if strings.Count(manifest, root) != 1 {
				return errRevision
			}
			manifest = strings.Replace(manifest, root, fmt.Sprintf(`store_dir: "/data/session-%d"`, r.img.session), 1)
		}
		// dcctl withdraws the console route by UID. An old Helm uninstall
		// must never delete it by name, even after a replacement.
		if phase == providerPublishPhase {
			const header = "kind: TLSRoute\nmetadata:\n  name: " + consoleRoute + "\n"
			if strings.Count(manifest, header) != 1 {
				return errRevision
			}
			manifest = strings.Replace(manifest, header, header+"  annotations:\n    helm.sh/resource-policy: keep\n", 1)
		}
		objects, err := manifestObjects(manifest)
		if err != nil {
			return err
		}
		r.phases[i] = phaseRender{manifest, objects, values}
	}
	// No workload or Service may change under an already completed proof.
	pub := maps.Clone(r.phases[providerPublishPhase].objects)
	route := pub["TLSRoute/"+consoleRoute]
	delete(pub, "TLSRoute/"+consoleRoute)
	if route == nil || !reflect.DeepEqual(pub, r.phases[providerPrivatePhase].objects) || !r.matchesRoute(route, 1) {
		return errors.New("publication must add only the exact console TLSRoute")
	}
	for _, phase := range []providerInstallPhase{providerIdentityPhase, providerPrivatePhase} {
		for _, obj := range r.phases[phase].objects {
			if strings.HasSuffix(obj.GetKind(), "Route") || obj.GetKind() == "Ingress" {
				return errors.New("private Helm phase contains a public route")
			}
		}
	}
	return nil
}

func (r *providerRollout) scope() string { return "dcctl-provider/" + r.p.digest() + "/" + r.origin() }

func (r *providerRollout) identify(rel *release.Release) (providerInstallPhase, error) {
	if rel != nil && r.sourceRevision(rel.Version) {
		return r.source.identify(rel)
	}
	if rel == nil || rel.Name != FleetManagerReleaseName || rel.Namespace != r.p.Namespace || rel.Version < 1 || rel.Info == nil || rel.Chart == nil || rel.Chart.Metadata == nil || rel.Chart.Metadata.Name != FleetManagerReleaseName || rel.Chart.Metadata.AppVersion != r.img.operator.Tag || rel.Chart.Metadata.Version != r.chart.Metadata.Version || len(rel.Hooks) != 0 {
		return 0, errRevision
	}
	if r.previous != nil && rel.Version < r.firstRevision {
		return r.previous.identify(rel)
	}
	for i, render := range r.phases {
		if !reflect.DeepEqual(rel.Config, render.values) {
			continue
		}
		phase := providerInstallPhase(i)
		if (phase != providerObserverPhase || r.uninstalling() || r.img.session > 0) && rel.Info.Description != r.revisionScope() {
			return 0, errRevision
		}
		if rel.Info.Status != release.StatusDeployed && !((phase != providerObserverPhase || r.handingOff()) && rel.Info.Status == release.StatusPendingUpgrade) {
			return 0, errRevision
		}
		actual, err := manifestObjects(rel.Manifest)
		if err != nil || !reflect.DeepEqual(actual, render.objects) {
			return 0, errRevision
		}
		return phase, nil
	}
	return 0, errRevision
}

func (r *providerRollout) readRevision(ctx context.Context) error {
	last, err := r.history(ctx, nil).Last(FleetManagerReleaseName)
	if err != nil {
		return errRevision
	}
	phase, err := r.identify(last)
	if err != nil {
		return err
	}
	var record publicationRecord
	if phase == providerPublishPhase {
		if json.Unmarshal([]byte(last.Info.Notes), &record) != nil || record.Operation == "" || record.Workload == "" || record.notes() != last.Info.Notes {
			return errRevision
		}
		if !strings.HasPrefix(record.Workload, providerPinVersion) {
			return errProviderFormat
		}
	}
	r.record = record
	r.last, r.phase = last, phase
	return nil
}

func (r *providerRollout) guard(ctx context.Context) error {
	return r.fence.check(ctx)
}

func (r *providerRollout) checkRelease(ctx context.Context) error {
	ns, err := r.c.typed.CoreV1().Namespaces().Get(ctx, r.p.Namespace, metav1.GetOptions{})
	if err != nil || instanceOwned(ns.Name, ns.Labels) || ns.Status.Phase != v1.NamespaceActive || ns.DeletionTimestamp != nil || ns.Annotations[providerPolicyAttestation] != "true" || !r.c.ownsObserver(ctx, r.p.Namespace) {
		return errTarget
	}
	if l := r.fence.lifecycle; l != nil && l.current != nil {
		s := l.state
		helm, e := r.c.typed.CoreV1().Secrets(r.p.Namespace).Get(ctx, helmReleaseSecretName(s.Release, s.Revision), metav1.GetOptions{})
		if e != nil || helm.UID != s.RevisionUID || helm.DeletionTimestamp != nil {
			return errRevision
		}
	}
	last, err := r.view.last(ctx, &revisionSecrets{SecretInterface: r.c.typed.CoreV1().Secrets(r.p.Namespace), work: ctx})
	if err != nil || last.Version != r.last.Version || last.Info == nil || last.Info.Status != r.last.Info.Status || last.Info.Description != r.last.Info.Description || last.Info.Notes != r.last.Info.Notes || last.Manifest != r.last.Manifest || !reflect.DeepEqual(last.Config, r.last.Config) {
		return errRevision
	}
	return nil
}

// Use Helm's renderer and release storage, but dispatch each write
// synchronously. Upgrade.Run's failure handling and implicit resource
// deletion cannot enforce the per-object lease and UID checks required here.
func (r *providerRollout) begin(ctx context.Context, phase providerInstallPhase) error {
	if err := r.guard(ctx); err != nil {
		return err
	}
	render := r.phases[phase]
	rel := &release.Release{Name: FleetManagerReleaseName, Namespace: r.p.Namespace, Version: r.last.Version + 1, Chart: r.chart, Config: render.values, Manifest: render.manifest,
		Info: &release.Info{Description: r.revisionScope(), FirstDeployed: r.last.Info.FirstDeployed, LastDeployed: helmtime.Now(), Status: release.StatusPendingUpgrade}}
	if phase == providerPublishPhase {
		record := publicationRecord{Operation: rand.Text(), Workload: r.workload}
		if op := r.fence.lifecycle.state.Operation; op.Kind == "rotate" {
			record.Rotation = op.Request
		} else if r.handingOff() {
			record.Handoff = op.Request
		}
		rel.Info.Notes = record.notes()
	}
	l := r.fence.lifecycle
	key := helmReleaseSecretName(rel.Name, rel.Version)
	if err := l.plan(ctx, "create Secret/"+key, lifecyclePhases[phase]); err != nil {
		return err
	}
	api := r.c.typed.CoreV1().Secrets(r.p.Namespace)
	if err := r.history(ctx, nil).Create(rel); err != nil {
		return errRevision
	}
	if r.readRevision(ctx) != nil || r.last.Version != rel.Version || r.last.Info.Notes != rel.Info.Notes || r.phase != phase || r.last.Info.Status != release.StatusPendingUpgrade {
		return errRevision
	}
	obj, err := api.Get(ctx, key, metav1.GetOptions{})
	if err != nil || obj.UID == "" || obj.DeletionTimestamp != nil {
		return errRevision
	}
	next := l.state
	next.Operation.Withdrawal = nil
	if phase == providerPublishPhase {
		next.Operation.Withdrawal = r.withdrawal()
	}
	next.PreviousRevisionUID = next.RevisionUID
	next.Revision, next.RevisionUID = rel.Version, obj.UID
	next.Operation.Pending, next.Operation.NextPhase, next.Operation.Phase = "", "", lifecyclePhases[phase]
	return l.save(ctx, next)
}

func (r *providerRollout) status(ctx context.Context, version int, status release.Status) error {
	api := &revisionSecrets{SecretInterface: r.c.typed.CoreV1().Secrets(r.p.Namespace), work: ctx}
	obj, err := api.Get(ctx, helmReleaseSecretName(FleetManagerReleaseName, version), metav1.GetOptions{})
	if err != nil {
		return errRevision
	}
	s := r.fence.lifecycle.state
	if !(version == s.Revision && obj.UID == s.RevisionUID || version == s.Revision-1 && obj.UID == s.PreviousRevisionUID) {
		return errRevision
	}
	rel, err := r.history(ctx, nil).Get(FleetManagerReleaseName, version)
	if err != nil || rel.Info == nil {
		return errRevision
	}
	if rel.Info.Status == release.StatusSuperseded && status == release.StatusSuperseded {
		return nil
	}
	if _, err = r.identify(rel); err != nil {
		return err
	}
	if err = r.guard(ctx); err != nil {
		return err
	}
	rel.Info.Status = status
	if version == r.last.Version && r.phase == providerPublishPhase {
		rel.Info.Notes = r.record.notes()
	}
	cas := r.history(ctx, obj)
	if cas.Update(rel) != nil {
		return errRevision
	}
	return nil
}

func (r *providerRollout) handingOff() bool {
	return r.uninstalling() || r.img.session > 0
}

// Fence v1.18 before the first receipt write. Keep the observer pending
// even between commands, until a proven attach supersedes it.
func (r *providerRollout) fenceHandoff(ctx context.Context) error {
	if !r.handingOff() || r.last.Info.Status != release.StatusDeployed ||
		!r.uninstalling() && r.fence.lifecycle.state.Operation.Phase == completedPhase {
		return nil
	}
	if r.phase == providerPublishPhase {
		r.record.Handoff = r.o.Request
	}
	if err := r.status(ctx, r.last.Version, release.StatusPendingUpgrade); err != nil {
		return err
	}
	r.last.Info.Status = release.StatusPendingUpgrade
	if r.phase == providerPublishPhase {
		r.last.Info.Notes = r.record.notes()
	}
	return nil
}

func (r *providerRollout) finish(ctx context.Context) error {
	if r.last.Info.Status == release.StatusDeployed {
		return r.guard(ctx)
	}
	v := r.last.Version
	if err := r.status(ctx, v-1, release.StatusSuperseded); err != nil {
		return err
	}
	// v1.18 uninstall consults only the latest Helm status. Keep the
	// private revision pending until its successor supersedes it.
	if r.fence.lifecycle.state.Operation.Kind == "rotate" || r.handingOff() {
		return r.guard(ctx)
	}
	return r.markDeployed(ctx)
}

func (r *providerRollout) markDeployed(ctx context.Context) error {
	v := r.last.Version
	r.record.Rotation, r.record.Handoff = "", ""
	if err := r.status(ctx, v, release.StatusDeployed); err != nil {
		return err
	}
	if r.readRevision(ctx) != nil || r.last.Version != v || r.last.Info.Status != release.StatusDeployed {
		return errRevision
	}
	return nil
}

func (r *providerRollout) stamp(obj *unstructured.Unstructured, attempt int) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels["app.kubernetes.io/managed-by"] = "Helm"
	obj.SetLabels(labels)
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	ann["meta.helm.sh/release-name"] = FleetManagerReleaseName
	ann["meta.helm.sh/release-namespace"] = r.p.Namespace
	ann[installScope] = r.scope()
	if attempt > 0 {
		if r.record.Operation != "" {
			ann[operationKey] = r.record.Operation
		}
		ann[attemptKey] = fmt.Sprint(attempt)
	}
	obj.SetAnnotations(ann)
}
func (r *providerRollout) owned(obj metav1.Object) bool {
	return providerOwned(obj, r.p.Namespace, r.scope())
}

func providerOwned(obj metav1.Object, ns, scope string) bool {
	ann := obj.GetAnnotations()
	return len(obj.GetOwnerReferences()) == 0 && obj.GetNamespace() == ns && obj.GetDeletionTimestamp() == nil && obj.GetUID() != "" && obj.GetResourceVersion() != "" && obj.GetLabels()["app.kubernetes.io/managed-by"] == "Helm" && ann["meta.helm.sh/release-name"] == FleetManagerReleaseName && ann["meta.helm.sh/release-namespace"] == ns && ann[installScope] == scope
}

// Only transition from an exact predecessor. Never adopt.
func (r *providerRollout) reconcile(ctx context.Context) error {
	objects := r.phases[r.phase].objects
	for _, kind := range []string{"NetworkPolicy", "ServiceAccount", "ConfigMap", "Service", "StatefulSet", "Deployment"} {
		for _, name := range []string{brokerService, identityService, providerService} {
			key := kind + "/" + name
			wanted := objects[key]
			if wanted == nil {
				continue
			}
			gvr := providerResource(wanted)
			api := r.c.dyn.Resource(gvr).Namespace(r.p.Namespace)
			live, err := api.Get(ctx, name, metav1.GetOptions{})
			missing := apierrors.IsNotFound(err)
			refusal := fmt.Errorf("%s ownership or private configuration unverified", key)
			l := r.fence.lifecycle
			if missing && l.state.Objects[key] != "" || !missing && (err != nil || !r.owned(live) || live.GetUID() != l.state.Objects[key]) {
				return refusal
			}
			obj := wanted.DeepCopy()
			if kind == "Deployment" {
				r.pinTemplate(obj)
			}
			r.stamp(obj, 0)
			if !missing {
				if containsDesired(live.Object, obj.Object) {
					if err := r.waitUpgrade(ctx, kind, name); err != nil {
						return err
					}
					continue
				}
				prev := r.previousObject(key)
				if kind == "Deployment" && prev != nil {
					prev = prev.DeepCopy()
					r.pinTemplate(prev)
				}
				if !r.drainedDeployment(live, key) && (!r.canRoll(kind, name) || r.phase != providerPrivatePhase || prev == nil || !containsDesired(live.Object, prev.Object)) {
					return refusal
				}
				obj.SetResourceVersion(live.GetResourceVersion())
				obj.SetUID(live.GetUID())
			}
			if err = r.guard(ctx); err != nil {
				return err
			}
			if missing {
				if kind == "StatefulSet" && r.img.session > 0 {
					pvc, e := r.c.typed.CoreV1().PersistentVolumeClaims(r.p.Namespace).Get(ctx, brokerClaim, metav1.GetOptions{})
					if e != nil || retainedClaim(pvc, l.state.Objects["PersistentVolumeClaim/"+brokerClaim]) != nil {
						return errReceipt
					}
				}
				if err = l.plan(ctx, "create "+key, ""); err != nil {
					return err
				}
			}
			err = providerWrite(ctx, r.fence.claim, key, func(ctx context.Context) error {
				var e error
				if missing {
					live, e = api.Create(ctx, obj, metav1.CreateOptions{})
				} else {
					live, e = api.Update(ctx, obj, metav1.UpdateOptions{})
				}
				return e
			})
			// Updates change resourceVersion even when admission leaves the spec alone.
			obj.SetResourceVersion("")
			if err != nil || !r.owned(live) || !containsDesired(live.Object, obj.Object) {
				return refusal
			}
			if missing {
				if err = l.observed(ctx, key, live.GetUID(), ""); err != nil {
					return err
				}
			} else if live.GetUID() != l.state.Objects[key] {
				return refusal
			}
			if err := r.waitUpgrade(ctx, kind, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// The API adds defaults (including nested pod and PVC defaults).
func containsDesired(live, want any) bool {
	switch v := want.(type) {
	case map[string]any:
		m, ok := live.(map[string]any)
		if !ok {
			return false
		}
		for k, item := range v {
			if !containsDesired(m[k], item) {
				return false
			}
		}
		return true
	case []any:
		// NetworkPolicy omits an empty egress rule set on readback.
		if live == nil && len(v) == 0 {
			return true
		}
		l, ok := live.([]any)
		if !ok || len(l) != len(v) {
			return false
		}
		for i, item := range v {
			if !containsDesired(l[i], item) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(live, want)
	}
}
