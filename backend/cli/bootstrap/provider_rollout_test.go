// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	apps "k8s.io/api/apps/v1"
	auth "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	v1 "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
	certutil "k8s.io/client-go/util/cert"
)

type rolloutFixture struct {
	t            *testing.T
	r            *providerRollout
	k            *fake.Clientset
	d            *dynamicfake.FakeDynamicClient
	writes       []string
	cut          int
	bad          string
	checked      map[string]bool
	final, https bool
	afterProbe   func()
	afterOpen    func()
	// checks replaces the simulated database verification.
	checks func(context.Context, bool) error
	// serving replaces the simulated Gateway requests of a published console.
	serving func(context.Context) error
	// ctx is the context of the next run. The default is the test's.
	ctx context.Context
}

func testCondition(name string) map[string]any {
	return map[string]any{"type": name, "status": "True", "observedGeneration": int64(1)}
}

func rolloutGateway() *unstructured.Unstructured {
	gw := providerInstallTestGateway()
	gw.SetUID("gateway")
	spec := gw.Object["spec"].(map[string]any)
	spec["gatewayClassName"] = "customer"
	spec["listeners"] = append(spec["listeners"].([]any), map[string]any{"name": "fleet-issuer", "protocol": "HTTPS", "hostname": "login.example.org", "port": int64(443), "tls": map[string]any{"mode": "Terminate", "certificateRefs": []any{map[string]any{"name": "fleet-identity-tls"}}}})
	status := gw.Object["status"].(map[string]any)
	status["addresses"] = []any{map[string]any{"value": "192.0.2.1"}}
	status["listeners"] = append(status["listeners"].([]any), map[string]any{"name": "fleet-issuer", "supportedKinds": []any{map[string]any{"kind": "HTTPRoute"}}, "conditions": []any{testCondition("Accepted"), testCondition("ResolvedRefs"), testCondition("Programmed")}})
	return gw
}

func newRolloutFixture(t *testing.T, h *installHarness) *rolloutFixture {
	t.Helper()
	ctx := t.Context()
	c := providerInstallReady(t, false)
	k := c.typed.(*fake.Clientset)
	backend := gatewayGVR.GroupVersion().WithResource("backendtlspolicies")
	d := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		httpRouteGVR: "HTTPRouteList", tlsRouteGVR: "TLSRouteList", backend: "BackendTLSPolicyList", gatewayGVR.GroupVersion().WithResource("grpcroutes"): "GRPCRouteList", {Group: gatewayGVR.Group, Version: "v1alpha2", Resource: "tcproutes"}: "TCPRouteList"})
	fm, err := c.dyn.Resource(fleetManagerGVR).Get(ctx, "cluster", metav1.GetOptions{})
	require.NoError(t, err)
	require.NoError(t, d.Tracker().Create(fleetManagerGVR, fm, ""))
	require.NoError(t, d.Tracker().Create(gatewayGVR, rolloutGateway(), "fleet"))
	put := func(gvr schema.GroupVersionResource, name, kind, ns string, spec, status map[string]any) {
		obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": gvr.GroupVersion().String(), "kind": kind, "metadata": map[string]any{"name": name, "namespace": ns, "generation": int64(1)}, "spec": spec, "status": status}}
		require.NoError(t, d.Tracker().Create(gvr, obj, ns))
	}
	put(gatewayClassGVR, "customer", "GatewayClass", "", map[string]any{"controllerName": "example.org/controller"}, nil)
	put(backend, "identity", "BackendTLSPolicy", "fleet", map[string]any{"targetRefs": []any{map[string]any{"group": "", "kind": "Service", "name": identityService}}, "validation": map[string]any{"hostname": "login.example.org", "caCertificateRefs": []any{map[string]any{"group": "", "kind": "ConfigMap", "name": "issuer-ca"}}}}, map[string]any{"ancestors": []any{map[string]any{"controllerName": "example.org/controller", "ancestorRef": map[string]any{"name": providerGateway, "sectionName": "fleet-issuer"}, "conditions": []any{testCondition("Accepted")}}}})
	c.dyn = d
	yes := true
	for _, name := range []string{"fleet-tls", "fleet-identity-tls", "fleet-provider-intent", "fleet-provider-operator", "fleet-identity-db", providerRoot, "fleet-identity-broker", "fleet-identity-broker-tls", "fleet-db", "fleet-auth", "fleet-browser", "fleet-standing", consoleTrust} {
		obj := h.secret(t, name)
		obj.Immutable = &yes
		obj.UID = types.UID(name)
		obj.ResourceVersion = "1"
		require.NoError(t, k.Tracker().Add(obj))
	}
	raw, err := os.ReadFile(h.o.BuiltinCA)
	require.NoError(t, err)
	require.NoError(t, k.Tracker().Add(&v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "issuer-ca", Namespace: "fleet", UID: "ca", ResourceVersion: "1"}, Immutable: &yes, Data: map[string]string{"ca.crt": string(raw)}}))
	k.PrependReactor("create", "selfsubjectreviews", func(a kt.Action) (bool, runtime.Object, error) {
		obj, err := h.k.AuthenticationV1().SelfSubjectReviews().Create(ctx, a.(kt.CreateAction).GetObject().(*auth.SelfSubjectReview), metav1.CreateOptions{})
		return true, obj, err
	})
	img, issues := providerInstallImages(StampedReleaseManifest())
	require.Empty(t, issues)
	r, err := newProviderRollout(h.o, h.p, c, img)
	require.NoError(t, err)
	f := &rolloutFixture{t: t, r: r, k: k, d: d}
	for _, arch := range []string{"amd64", "arm64"} {
		require.NoError(t, k.Tracker().Add(&v1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: arch},
			Status:     v1.NodeStatus{NodeInfo: v1.NodeSystemInfo{OperatingSystem: "linux", Architecture: arch}},
		}))
	}
	f.workloads()
	k.PrependReactor("create", "secrets", f.record)
	k.PrependReactor("update", "secrets", f.record)
	k.PrependReactor("create", "configmaps", f.record)
	k.PrependReactor("update", "configmaps", f.record)
	for _, verb := range []string{"create", "update", "delete"} {
		d.PrependReactor(verb, "*", f.record)
	}
	require.NoError(t, r.fence.acquire(ctx, r.o.Context))
	t.Cleanup(func() { r.fence.claim.Release(context.Background()) })
	observer := r.phases[0]
	require.NoError(t, r.history(ctx, nil).Create(&release.Release{Name: FleetManagerReleaseName, Namespace: "fleet", Version: 1, Chart: r.chart, Config: observer.values, Manifest: observer.manifest, Info: &release.Info{Status: release.StatusDeployed}}))
	// The rollout starts after the separately tested preparation phase.
	require.NoError(t, r.fence.inspect(ctx, r.p, r.o.Request, "install", r.img.operator.Tag))
	live, err := r.fence.lifecycle.inventory(ctx, 1, "preparing", true)
	require.NoError(t, err)
	// Preparation records each Secret's create reply, as Created. The
	// receipt it leaves proves every one (TestProviderLostSecretReplies).
	live.Created = map[string]types.UID{}
	for key, uid := range live.Objects {
		if strings.HasPrefix(key, "Secret/") {
			live.Created[key] = uid
		}
	}
	require.NoError(t, r.fence.lifecycle.save(ctx, live))
	require.NoError(t, r.fence.lifecycle.reservation(ctx, true))
	f.writes = nil
	return f
}

func (f *rolloutFixture) workloads() {
	t, r := f.t, f.r
	add := func(obj runtime.Object) { require.NoError(t, f.k.Tracker().Add(obj)) }
	meta := func(name string) metav1.ObjectMeta {
		obj := &unstructured.Unstructured{}
		r.stamp(obj, 0)
		return metav1.ObjectMeta{Name: name, Namespace: "fleet", UID: types.UID(name), Generation: 1, ResourceVersion: "1", Labels: obj.GetLabels(), Annotations: obj.GetAnnotations()}
	}
	yes := true
	owner := func(kind, name string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{Kind: kind, APIVersion: "apps/v1", UID: types.UID(name), Name: name, Controller: &yes}}
	}
	data, _, _ := unstructured.NestedStringMap(r.phases[providerPrivatePhase].objects["ConfigMap/"+brokerService].Object, "data")
	add(&v1.ConfigMap{ObjectMeta: meta(brokerService), Immutable: &yes, Data: data})
	add(&apps.StatefulSet{ObjectMeta: meta(brokerService), Status: apps.StatefulSetStatus{ObservedGeneration: 1, ReadyReplicas: 1, UpdatedReplicas: 1, CurrentRevision: "v1", UpdateRevision: "v1"}})
	for _, service := range []string{providerService, identityService} {
		name, digest := "provider", r.img.provider
		if service == identityService {
			name, digest = "user-management", r.img.identity
		}
		n := int32(2)
		add(&apps.Deployment{ObjectMeta: meta(service), Spec: apps.DeploymentSpec{Replicas: &n}, Status: apps.DeploymentStatus{ObservedGeneration: 1, Replicas: n, UpdatedReplicas: n, AvailableReplicas: n, ReadyReplicas: n}})
		label := map[string]string{"app.kubernetes.io/name": service}
		add(&v1.Service{ObjectMeta: meta(service), Spec: v1.ServiceSpec{Type: v1.ServiceTypeClusterIP, Selector: label, Ports: []v1.ServicePort{{Name: "https", Port: 9443, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromString("https")}}}})
		rs := meta(service + "-rs")
		rs.Labels = label
		rs.OwnerReferences = owner("Deployment", service)
		add(&apps.ReplicaSet{ObjectMeta: rs})
		port, https, tcp := int32(9443), "https", v1.ProtocolTCP
		es := &discovery.EndpointSlice{ObjectMeta: meta(service + "-slice"), Ports: []discovery.EndpointPort{{Name: &https, Port: &port, Protocol: &tcp}}}
		es.Labels = map[string]string{discovery.LabelServiceName: service}
		es.OwnerReferences = owner("Service", service)
		for i := range 2 {
			m := meta(fmt.Sprintf("%s-%d", name, i))
			m.Labels = label
			m.OwnerReferences = owner("ReplicaSet", rs.Name)
			ip := fmt.Sprintf("10.1.1.%d", i+1)
			if service == identityService {
				ip = fmt.Sprintf("10.1.2.%d", i+1)
			}
			pod := &v1.Pod{ObjectMeta: m, Status: v1.PodStatus{PodIP: ip, Phase: v1.PodRunning, Conditions: []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}}, ContainerStatuses: []v1.ContainerStatus{{Name: name, ImageID: digest, ContainerID: m.Name, Ready: true, State: v1.ContainerState{Running: &v1.ContainerStateRunning{}}}}}}
			if service == providerService {
				pod.Status.InitContainerStatuses = []v1.ContainerStatus{{Name: "fleet-console", ImageID: r.img.ui, ContainerID: "frontend", State: v1.ContainerState{Terminated: &v1.ContainerStateTerminated{}}}}
			}
			add(pod)
			es.Endpoints = append(es.Endpoints, discovery.Endpoint{TargetRef: &v1.ObjectReference{Kind: "Pod", Name: m.Name, Namespace: "fleet", UID: m.UID}, Addresses: []string{ip}, Conditions: discovery.EndpointConditions{Ready: &yes}})
		}
		add(es)
	}
}

// Simulate the Deployment controller rolling out the actual submitted template.
func (f *rolloutFixture) installTemplate(o *unstructured.Unstructured) {
	t, k, name := f.t, f.k, o.GetName()
	ctx := t.Context()
	raw, _, _ := unstructured.NestedMap(o.Object, "spec", "template")
	var template v1.PodTemplateSpec
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &template))
	deps := k.AppsV1().Deployments("fleet")
	dep, e := deps.Get(ctx, name, metav1.GetOptions{})
	require.NoError(t, e)
	dep.Spec.Template = template
	_, e = deps.Update(ctx, dep, metav1.UpdateOptions{})
	require.NoError(t, e)
	template.Labels[apps.DefaultDeploymentUniqueLabelKey] = "verified"
	sets := k.AppsV1().ReplicaSets("fleet")
	rs, e := sets.Get(ctx, name+"-rs", metav1.GetOptions{})
	require.NoError(t, e)
	rs.Labels = template.Labels
	rs.Spec.Template = template
	_, e = sets.Update(ctx, rs, metav1.UpdateOptions{})
	require.NoError(t, e)
	pods := k.CoreV1().Pods("fleet")
	list, e := pods.List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + name})
	require.NoError(t, e)
	for _, pod := range list.Items {
		node := pod.Spec.NodeName
		pod.Labels, pod.Annotations, pod.Spec = template.Labels, template.Annotations, template.Spec
		pod.Spec.NodeName = node
		if len(pod.Spec.Containers) == 2 && len(pod.Status.ContainerStatuses) == 1 {
			reader := pod.Status.ContainerStatuses[0]
			reader.Name, reader.ContainerID = "reader", pod.Name+"-reader"
			pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, reader)
		}
		_, e = pods.Update(ctx, &pod, metav1.UpdateOptions{})
		require.NoError(t, e)
	}
}

func (f *rolloutFixture) record(a kt.Action) (bool, runtime.Object, error) {
	t, r := f.t, f.r
	gvr := a.GetResource()
	tracker := f.d.Tracker()
	var obj runtime.Object
	var err error
	var name string
	if a.GetVerb() == "delete" {
		name = a.(kt.DeleteAction).GetName()
		saved, e := f.k.Tracker().Get(v1.SchemeGroupVersion.WithResource("configmaps"), "fleet", lifecycleName)
		require.NoError(t, e)
		var receipt providerReceipt
		require.NoError(t, json.Unmarshal([]byte(saved.(*v1.ConfigMap).Data[lifecycleKey]), &receipt))
		require.Equal(t, "withdrawing", receipt.Operation.Phase, "route deletion preceded durable withdrawal intent")
		require.NotNil(t, receipt.Operation.Withdrawal)
		require.Equal(t, r.record.Operation, receipt.Operation.Withdrawal.Operation)
		require.Contains(t, []string{issuerRoute, consoleRoute}, name)
		live, e := tracker.Get(gvr, "fleet", name)
		if e != nil {
			return true, nil, e
		}
		obj := live.(*unstructured.Unstructured)
		pre := a.(kt.DeleteAction).GetDeleteOptions().Preconditions
		require.NotNil(t, pre)
		require.NotNil(t, pre.UID)
		require.NotNil(t, pre.ResourceVersion)
		if *pre.UID != obj.GetUID() || *pre.ResourceVersion != obj.GetResourceVersion() {
			return true, nil, apierrors.NewConflict(gvr.GroupResource(), name, errors.New("delete precondition failed"))
		}
		err = tracker.Delete(gvr, "fleet", name)
	} else {
		obj = a.(kt.CreateAction).GetObject()
		switch o := obj.(type) {
		case *v1.ConfigMap:
			tracker = f.k.Tracker()
			name = o.Name
			o.Namespace = "fleet"
			o.UID = types.UID(name)
			o.ResourceVersion = fmt.Sprint(len(f.writes) + 1)
		case *v1.Secret:
			tracker = f.k.Tracker()
			name = o.Name
			require.True(t, strings.HasPrefix(name, "sh.helm.release.v1."))
			o.UID = types.UID(name)
			o.ResourceVersion = "1"
		case *unstructured.Unstructured:
			name = o.GetName()
			o.SetUID(types.UID(name))
			o.SetResourceVersion("1")
			o.SetGeneration(1)
			if o.GetKind() == "Deployment" {
				f.installTemplate(o)
			}
			if o.GetKind() == "StatefulSet" && a.GetVerb() == "create" {
				if r.img.session == 0 {
					require.NoError(t, f.k.Tracker().Add(&v1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: brokerClaim, Namespace: "fleet", UID: "pvc", Labels: map[string]string{"app.kubernetes.io/name": brokerService}}}))
				}
				yes := true
				require.NoError(t, f.k.Tracker().Add(&v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: brokerService + "-0", Namespace: "fleet", UID: "broker", OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", APIVersion: "apps/v1", Name: brokerService, UID: o.GetUID(), Controller: &yes}}}, Spec: v1.PodSpec{Volumes: []v1.Volume{{Name: "store", VolumeSource: v1.VolumeSource{PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{ClaimName: brokerClaim}}}}}}))
			}
			if name == issuerRoute || name == consoleRoute {
				if r.phase != providerPublishPhase {
					// Only a server dry run may reach a route before publication.
					require.Equal(t, []string{metav1.DryRunAll}, a.(interface{ GetCreateOptions() metav1.CreateOptions }).GetCreateOptions().DryRun, "route %s created before publication", name)
					return true, o, nil
				}
				require.NotEmpty(t, o.GetAnnotations()[operationKey])
				require.Equal(t, r.record.Operation, o.GetAnnotations()[operationKey])
				require.Equal(t, r.record.notes(), r.last.Info.Notes)
				require.True(t, f.final && f.checked["provider-0"] && f.checked["provider-1"] && f.checked["user-management-0"] && f.checked["user-management-1"], "early exposure")
				switch f.bad {
				case "replace", "drift", "one", "receipt", "policy":
					t.Fatalf("route creation attempted after failed private check %s", f.bad)
				}
				accepted, resolved := testCondition("Accepted"), testCondition("ResolvedRefs")
				controller, section := "example.org/controller", "fleet-issuer"
				if name == consoleRoute {
					section = "fleet-console"
					switch f.bad {
					case "rejected":
						accepted["status"] = "False"
					case "stale":
						accepted["observedGeneration"] = int64(0)
					case "refs":
						resolved["status"] = "False"
					case "controller":
						controller = "other"
					case "section":
						section = "other"
					}
				}
				o.Object["status"] = map[string]any{"parents": []any{map[string]any{"controllerName": controller, "parentRef": map[string]any{"name": providerGateway, "sectionName": section}, "conditions": []any{accepted, resolved}}}}
			}
		}
		if a.GetVerb() == "create" {
			err = tracker.Create(gvr, obj, "fleet")
		} else {
			err = tracker.Update(gvr, obj, "fleet")
		}
	}
	require.NoError(t, err)
	f.writes = append(f.writes, a.GetVerb()+" "+name)
	if f.cut == len(f.writes) || (f.bad == "interrupt" && name == consoleRoute && a.GetVerb() == "create") {
		panic("interrupted after write")
	}
	if name == consoleRoute && a.GetVerb() == "create" && f.bad == "lost" {
		return true, nil, errors.New(providerDryRunCanary)
	}
	return true, obj, nil
}

func (f *rolloutFixture) run() error { return f.runFor(300 * time.Millisecond) }

func (f *rolloutFixture) runFor(timeout time.Duration) error {
	r := f.r
	if r.last != nil {
		prior := r.fence.claim.Holder()
		require.NoError(f.t, r.fence.claim.ReleaseChecked(f.t.Context()))
		r.fence = &providerInstallFence{k: f.k, uid: r.p.ClusterUID}
		require.NoError(f.t, r.fence.acquire(f.t.Context(), r.o.Context))
		require.NotEqual(f.t, prior, r.fence.claim.Holder())
	}
	f.checked = map[string]bool{}
	f.final, f.https = false, false
	r.certs = [2]servingCertificate{}
	r.proof = gatewayProof{}
	r.record = publicationRecord{}
	r.policyCA = ""
	r.timeout = timeout
	r.verify = func(ctx context.Context, final bool) error {
		if f.bad == "adoption" {
			return errors.New("adoption verification refused")
		}
		if final && f.bad == "receipt" {
			return errors.New("finalization receipt missing")
		}
		if final && f.bad == "awaiting" {
			return ErrAwaitingEnrollment
		}
		if f.checks != nil {
			if err := f.checks(ctx, final); err != nil {
				return err
			}
		}
		f.final = final
		return nil
	}
	r.external = func(ctx context.Context, g gatewayProof, open int) error {
		if open == 2 {
			if f.afterOpen != nil {
				f.afterOpen()
				f.afterOpen = nil
			}
			if f.bad == "last" && f.https {
				require.Equal(f.t, release.StatusPendingUpgrade, r.last.Info.Status)
				return errors.New("final check failed")
			}
			if f.bad == "https" {
				return errors.New("Gateway HTTPS failed")
			}
			if f.serving != nil {
				if err := f.serving(ctx); err != nil {
					return err
				}
			}
			f.https = true
		}
		return nil
	}
	r.probe = func(ctx context.Context, ep providerEndpoint) error {
		require.True(f.t, f.final)
		f.checked[ep.name] = true
		if len(f.checked) == 4 && f.afterProbe != nil {
			f.afterProbe()
			f.afterProbe = nil
		}
		require.Equal(f.t, strings.HasPrefix(ep.name, "user-management"), ep.issuer)
		if f.bad == "issuer" && ep.name == "user-management-1" {
			return errors.New("issuer endpoint refused")
		}
		if ep.name == "provider-1" {
			switch f.bad {
			case "one":
				return fmt.Errorf("failed endpoint %s", ep.name)
			case "replace":
				pods := f.k.CoreV1().Pods("fleet")
				p, err := pods.Get(ctx, ep.name, metav1.GetOptions{})
				require.NoError(f.t, err)
				p.UID = "new"
				_, err = pods.Update(ctx, p, metav1.UpdateOptions{})
				require.NoError(f.t, err)
			case "drift":
				api := f.k.CoreV1().Secrets("fleet")
				s, err := api.Get(ctx, "fleet-tls", metav1.GetOptions{})
				require.NoError(f.t, err)
				s.ResourceVersion = "2"
				err = f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), s, "fleet")
				require.NoError(f.t, err)
			}
		}
		return nil
	}
	ctx := f.ctx
	if ctx == nil {
		ctx = f.t.Context()
	}
	if err := r.inspect(ctx); err != nil {
		return err
	}
	if r.phase == providerObserverPhase {
		if err := r.exposure(ctx, 0); err != nil {
			return err
		}
	}
	return r.run(ctx)
}

func (f *rolloutFixture) judge(want string) {
	t, r := f.t, f.r
	var out strings.Builder
	err := r.report(&out, f.run())
	if want == "" {
		require.NoError(t, err)
		require.True(t, f.https)
		require.Equal(t, "Provider sign-in: https://fleet.example.org\n", out.String())
		require.Equal(t, providerPublishPhase, r.phase)
		require.Equal(t, release.StatusDeployed, r.last.Info.Status)
		require.NoError(t, r.exposure(t.Context(), 2))
		deployed, e := r.history(t.Context(), nil).DeployedAll(FleetManagerReleaseName)
		require.NoError(t, e)
		require.Len(t, deployed, 1)
	} else {
		require.Empty(t, out.String())
		switch f.bad {
		case "adoption", "foreign", "direct", "wrong host", "wrong CA", "wrong SAN", "unprogrammed", "stale gateway", "overlap", "alias", "alias slice", "backend":
			require.Empty(t, f.writes)
		case "lost":
			require.ErrorContains(t, err, "API audit logs")
		case "rejected", "stale", "refs", "controller", "section", "https":
			require.Equal(t, providerPrivatePhase, r.phase)
			require.Equal(t, release.StatusDeployed, r.last.Info.Status)
		}
		require.ErrorContains(t, err, want)
		require.NotContains(t, err.Error(), providerDryRunCanary)
		require.NotContains(t, err.Error(), "https://")
		for i, target := range r.routes {
			live, e := f.d.Resource(target.gvr).Namespace("fleet").Get(t.Context(), target.name, metav1.GetOptions{})
			if f.bad == "lost" {
				require.NoError(t, e)
				continue
			}
			if f.bad == "foreign" && i == 1 {
				require.NoError(t, e)
				require.Equal(t, types.UID("customer"), live.GetUID())
			} else {
				require.True(t, apierrors.IsNotFound(e), target.name)
			}
		}
	}
	require.NotContains(t, fmt.Sprint(r.last.Config), providerDryRunCanary)
	gw, e := f.d.Resource(gatewayGVR).Namespace("fleet").Get(t.Context(), providerGateway, metav1.GetOptions{})
	require.NoError(t, e)
	require.Equal(t, types.UID("gateway"), gw.GetUID())
}

func TestProviderPublicationInterruptions(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	clean := newRolloutFixture(t, h)
	clean.judge("")
	count := len(clean.writes)
	require.Greater(t, count, 20)
	clean.judge("")
	require.Len(t, clean.writes, count)
	for i, write := range clean.writes {
		t.Run(fmt.Sprintf("cut-%02d-%s", i, write), func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.cut = i + 1
			require.PanicsWithValue(t, "interrupted after write", func() { _ = f.run() })
			f.cut = 0
			for _, target := range f.r.routes {
				if write == "create "+target.name {
					require.ErrorContains(t, f.run(), "API audit logs")
					require.NoError(t, f.d.Tracker().Delete(target.gvr, "fleet", target.name))
				}
			}
			f.judge("")
		})
	}
	failed := newRolloutFixture(t, h)
	failed.bad = "https"
	failed.judge("Gateway HTTPS")
	for i, write := range failed.writes {
		if strings.HasPrefix(write, "delete ") || i >= count-3 {
			t.Run(fmt.Sprintf("cleanup-%02d-%s", i, write), func(t *testing.T) {
				f := newRolloutFixture(t, h)
				f.bad = "https"
				f.cut = i + 1
				require.PanicsWithValue(t, "interrupted after write", func() { _ = f.run() })
				f.cut = 0
				f.bad = ""
				f.judge("")
			})
		}
	}
}

func TestProviderNodeAccessBeforeChanges(t *testing.T) {
	for _, op := range []string{"rotation", "abort", "upgrade"} {
		t.Run(op, func(t *testing.T) {
			g := newAbortRig(t, "signing")
			f := g.f
			run := g.forward
			switch op {
			case "abort":
				g.drive("staging")
				run = g.abort
			case "upgrade":
				run = func() error { return f.upgrade("next", f.r.img, nil, f.upgradeDB) }
			}
			allowExecutorReviews(f.k, func(*authorizationv1.SelfSubjectAccessReview) bool { return false })
			f.writes = nil
			err := run()
			require.Empty(t, f.writes)
			require.NoError(t, f.r.exposure(t.Context(), 2))
			require.ErrorContains(t, err, "get nodes")
		})
	}
}

func (f *rolloutFixture) requireNodeDenial(retry func() error) {
	f.t.Helper()
	allowExecutorReviews(f.k, func(*authorizationv1.SelfSubjectAccessReview) bool { return false })
	f.k.ClearActions()
	f.d.ClearActions()
	err := retry()
	assertNoProviderWrites(f.t, withoutAccessReviews(f.k.Actions()))
	assertNoProviderWrites(f.t, f.d.Actions())
	require.ErrorContains(f.t, err, "get nodes")
}

func TestProviderInstallRetryDenied(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.afterOpen = func() { panic("both routes acknowledged") }
	require.PanicsWithValue(t, "both routes acknowledged", func() { _ = f.run() })
	require.NoError(t, f.r.fence.claim.ReleaseChecked(t.Context()))
	connect := func(string) (providerInstallCluster, error) { return f.r.c, nil }
	f.requireNodeDenial(func() error { return installProvider(t.Context(), h.o, io.Discard, connect) })
	require.NoError(t, f.r.exposure(t.Context(), 2))

	// Emergency withdrawal still closes both routes without taking over the install.
	o := h.o
	o.Request = "remove-1"
	var err error
	synctest.Test(t, func(t *testing.T) {
		err = uninstallProvider(t.Context(), o, io.Discard, connect)
	})
	require.ErrorContains(t, err, "open provider install request "+h.o.Request)
	for _, target := range f.r.routes {
		_, err := f.d.Tracker().Get(target.gvr, "fleet", target.name)
		require.True(t, apierrors.IsNotFound(err), target.name)
	}
}

func TestProviderRotationRetryDenied(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(fmt.Sprintf("abort=%t", abort), func(t *testing.T) {
			g := newAbortRig(t, "signing")
			run := g.forward
			if abort {
				g.drive("draining")
				run = g.abort
			}
			g.stopCompleted = true
			require.PanicsWithValue(t, "cut after the completion CAS", func() { _ = run() })
			f := g.f
			require.NoError(t, f.r.fence.claim.ReleaseChecked(t.Context()))
			require.Equal(t, completedPhase, g.state().Operation.Phase)
			x := g.reset(g.o)
			if abort {
				x = g.aborter()
			}
			f.requireNodeDenial(func() error { return x.execute(t.Context(), io.Discard) })
			last, err := f.r.history(t.Context(), nil).Last(FleetManagerReleaseName)
			require.NoError(t, err)
			require.Equal(t, release.StatusPendingUpgrade, last.Info.Status)
		})
	}
}

func TestProviderForbiddenNodeRead(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	stampPinTestManifest(t, pinTestManifest("v2.0.0", "operator", "fleet-provider", "user-management", "dc-nats-server", "frontend"))
	f := installedUpgrade(t, h)
	f.editPod("provider-1", func(p *v1.Pod) {
		p.Spec.NodeName = "arm64"
		p.Status.InitContainerStatuses[0].ImageID = pinTestChild("v2.0.0", "frontend", "arm64")
	})
	// A second poll would succeed and hide the failed read.
	denied := false
	prependFakeReactor(&f.k.Fake, "get", "nodes", func(kt.Action) (bool, runtime.Object, error) {
		if denied {
			return false, nil, nil
		}
		denied = true
		return true, nil, apierrors.NewForbidden(v1.Resource("nodes"), "arm64", errors.New(providerDryRunCanary))
	})
	err := f.runFor(3 * time.Second)
	require.ErrorContains(t, err, `cannot read node "arm64"`)
	require.True(t, apierrors.IsForbidden(err))
	require.NotContains(t, err.Error(), providerDryRunCanary)
	require.NoError(t, f.r.exposure(t.Context(), 2))
}

func TestProviderReaderPod(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.r.phase = providerPrivatePhase
	obj := f.r.phases[providerPrivatePhase].objects["Deployment/"+providerService].DeepCopy()
	f.r.pinTemplate(obj)
	f.installTemplate(obj)
	check := func() error {
		_, err := f.r.rollout(t.Context(), providerService)
		return err
	}
	require.NoError(t, check())
	original, err := f.k.CoreV1().Pods("fleet").Get(t.Context(), "provider-1", metav1.GetOptions{})
	require.NoError(t, err)
	require.Len(t, original.Spec.Containers, 2)
	for _, tc := range []struct {
		name   string
		change func(*v1.Pod)
	}{
		{"missing", func(p *v1.Pod) { p.Spec.Containers = p.Spec.Containers[:1] }},
		{"extra", func(p *v1.Pod) { p.Spec.Containers = append(p.Spec.Containers, v1.Container{Name: "extra"}) }},
		{"foreign", func(p *v1.Pod) { p.Spec.Containers[1].Image = "foreign" }},
		{"other digest", func(p *v1.Pod) { p.Status.ContainerStatuses[1].ImageID = "sha256:other" }},
		{"missing status", func(p *v1.Pod) { p.Status.ContainerStatuses = p.Status.ContainerStatuses[:1] }},
		{"not yet reported", func(p *v1.Pod) { p.Status.ContainerStatuses = nil }},
		{"duplicate", func(p *v1.Pod) { p.Status.ContainerStatuses[1].Name = "provider" }},
		{"unready", func(p *v1.Pod) { p.Status.ContainerStatuses[1].Ready = false }},
	} {
		f.editPod("provider-1", func(p *v1.Pod) {
			*p = *original.DeepCopy()
			tc.change(p)
		})
		err := check()
		require.Error(t, err, tc.name)
		waits := tc.name == "unready" || tc.name == "missing status" || tc.name == "not yet reported"
		require.Equal(t, !waits, contradicted(err), tc.name)
	}
	f.editPod("provider-1", func(p *v1.Pod) {
		*p = *original.DeepCopy()
		s := p.Status.ContainerStatuses
		s[0], s[1] = s[1], s[0]
	})
	require.NoError(t, check())
}

func TestProviderRolloutImagePlatform(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	const version = "v2.0.0"
	stampPinTestManifest(t, pinTestManifest(version, "operator", "fleet-provider", "user-management", "dc-nats-server", "frontend"))
	f := newRolloutFixture(t, h)
	f.r.phase = providerPrivatePhase
	for _, service := range []string{providerService, identityService} {
		obj := f.r.phases[providerPrivatePhase].objects["Deployment/"+service].DeepCopy()
		f.r.pinTemplate(obj)
		f.installTemplate(obj)
	}
	for _, tc := range []struct {
		name, service, pod, node, appArch, initArch string
		refused, contradiction                      bool
	}{
		{name: "matching children", service: providerService, pod: "provider-1", node: "arm64", appArch: "arm64", initArch: "arm64"},
		{name: "matching issuer child", service: identityService, pod: "user-management-1", node: "amd64", appArch: "amd64"},
		{name: "wrong app child", service: providerService, pod: "provider-1", node: "amd64", appArch: "arm64", refused: true, contradiction: true},
		{name: "wrong init child", service: providerService, pod: "provider-1", node: "amd64", initArch: "arm64", refused: true, contradiction: true},
		{name: "wrong issuer child", service: identityService, pod: "user-management-1", node: "arm64", appArch: "amd64", refused: true, contradiction: true},
		{name: "missing node for app child", service: providerService, pod: "provider-1", node: "missing", appArch: "amd64", refused: true},
		{name: "missing node for init child", service: providerService, pod: "provider-1", node: "missing", initArch: "amd64", refused: true},
		{name: "exact indexes without node", service: providerService, pod: "provider-1", node: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.editPod(tc.pod, func(p *v1.Pod) {
				p.Spec.NodeName = tc.node
				repo, digest := "fleet-provider", f.r.img.provider
				if tc.service == identityService {
					repo, digest = "user-management", f.r.img.identity
				}
				if tc.appArch != "" {
					digest = pinTestChild(version, repo, tc.appArch)
				}
				p.Status.ContainerStatuses[0].ImageID = digest
				if tc.service == providerService {
					digest := f.r.img.ui
					if tc.initArch != "" {
						digest = pinTestChild(version, "frontend", tc.initArch)
					}
					p.Status.InitContainerStatuses[0].ImageID = digest
				}
			})
			before := len(f.k.Actions())
			_, err := f.r.rollout(t.Context(), tc.service)
			if tc.appArch == "" && tc.initArch == "" {
				for _, action := range f.k.Actions()[before:] {
					require.NotEqual(t, "nodes", action.GetResource().Resource, "exact index evidence needs no node read")
				}
			}
			if tc.refused && tc.node == "missing" {
				require.True(t, apierrors.IsNotFound(err), "%v", err)
				require.False(t, contradicted(err))
			} else if tc.refused {
				require.EqualError(t, err, tc.service+" endpoint "+tc.pod+" ownership, readiness or stamped image unverified")
				require.Equal(t, tc.contradiction, contradicted(err))
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestProviderPublication(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	newRolloutFixture(t, h).judge("")
	for bad, want := range map[string]string{
		"last": "final check failed", "issuer": "issuer endpoint refused", "adoption": "adoption", "receipt": "finalization", "one": "provider-1", "replace": "EndpointSlice",
		"drift": "fleet-tls changed", "rejected": "Accepted", "stale": "Accepted", "refs": "ResolvedRefs",
		"controller": "controller", "section": "listener", "lost": "acknowledgement", "https": "Gateway HTTPS",
		"foreign": "foreign", "direct": "Service", "wrong host": "hostname", "stale gateway": "Programmed",
		"unprogrammed": "Programmed", "wrong CA": "--console-ca", "wrong SAN": "hostname",
		"empty": "EndpointSlice", "incomplete": "EndpointSlice", "port": "EndpointSlice", "unready": "EndpointSlice",
		"frontend": "stamped image", "image": "stamped image", "overlap": "overlapping", "policy": "BackendTLSPolicy",
		"alias": "alternate Service login selects", "alias slice": "alternate EndpointSlice login exposes", "backend": "alternate backend route",
	} {
		t.Run(bad, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.bad = bad
			switch bad {
			case "policy":
				require.NoError(t, f.d.Tracker().Delete(gatewayGVR.GroupVersion().WithResource("backendtlspolicies"), "fleet", "identity"))
			case "alias":
				// A ClusterIP Service under another name, selecting a label the
				// pod carries besides its own name, is a second way in.
				api := f.k.CoreV1().Pods("fleet")
				p, err := api.Get(t.Context(), "provider-0", metav1.GetOptions{})
				require.NoError(t, err)
				p.Labels["tier"] = "login"
				require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("pods"), p, "fleet"))
				require.NoError(t, f.k.Tracker().Add(&v1.Service{ObjectMeta: metav1.ObjectMeta{Name: "login", Namespace: "fleet"}, Spec: v1.ServiceSpec{Type: v1.ServiceTypeClusterIP, Selector: map[string]string{"tier": "login"}}}))
			case "alias slice":
				// No selector at all: a manually supplied slice names a console pod address.
				require.NoError(t, f.k.Tracker().Add(&v1.Service{ObjectMeta: metav1.ObjectMeta{Name: "login", Namespace: "fleet"}, Spec: v1.ServiceSpec{Type: v1.ServiceTypeClusterIP}}))
				yes := true
				require.NoError(t, f.k.Tracker().Add(&discovery.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: "login", Namespace: "fleet", Labels: map[string]string{discovery.LabelServiceName: "login"}}, Endpoints: []discovery.Endpoint{{Addresses: []string{"10.1.1.1"}, Conditions: discovery.EndpointConditions{Ready: &yes}}}}))
			case "backend":
				// A route on another host that forwards to the identity Service.
				obj := f.r.route(0)
				obj.SetName("other")
				obj.SetUID("customer")
				require.NoError(t, unstructured.SetNestedStringSlice(obj.Object, []string{"elsewhere.example.net"}, "spec", "hostnames"))
				require.NoError(t, f.d.Tracker().Create(httpRouteGVR, obj, "fleet"))
			case "overlap":
				obj := f.r.route(1)
				obj.SetName("other")
				require.NoError(t, unstructured.SetNestedStringSlice(obj.Object, []string{"*.example.org"}, "spec", "hostnames"))
				require.NoError(t, f.d.Tracker().Create(tlsRouteGVR, obj, "fleet"))
			case "frontend", "image":
				api := f.k.CoreV1().Pods("fleet")
				p, err := api.Get(t.Context(), "provider-1", metav1.GetOptions{})
				require.NoError(t, err)
				if bad == "frontend" {
					p.Status.InitContainerStatuses[0].ImageID = "old"
				} else {
					p.Status.ContainerStatuses[0].ImageID = "old"
				}
				_, err = api.Update(t.Context(), p, metav1.UpdateOptions{})
				require.NoError(t, err)
			case "empty", "incomplete", "port", "unready":
				api := f.k.DiscoveryV1().EndpointSlices("fleet")
				s, err := api.Get(t.Context(), providerService+"-slice", metav1.GetOptions{})
				require.NoError(t, err)
				switch bad {
				case "empty":
					s.Endpoints = nil
				case "incomplete":
					s.Endpoints = s.Endpoints[:1]
				case "unready":
					s.Endpoints[1].Conditions.Ready = nil
				case "port":
					*s.Ports[0].Port = 443
				}
				_, err = api.Update(t.Context(), s, metav1.UpdateOptions{})
				require.NoError(t, err)
			case "wrong CA", "wrong SAN":
				host := "fleet.example.org"
				if bad == "wrong SAN" {
					host = "other.example.org"
				}
				crt, key, err := certutil.GenerateSelfSignedCertKey(host, nil, nil)
				require.NoError(t, err)
				s := h.secret(t, "fleet-tls")
				immutable := true
				s.Immutable = &immutable
				s.UID = "tls"
				s.ResourceVersion = "1"
				s.Data = map[string][]byte{"tls.crt": crt, "tls.key": key}
				require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), s, "fleet"))
				if bad == "wrong SAN" {
					f.r.o.ConsoleCA = t.TempDir() + "/ca"
					require.NoError(t, os.WriteFile(f.r.o.ConsoleCA, crt, 0600))
				}
			case "foreign":
				obj := f.r.route(1)
				obj.SetUID("customer")
				require.NoError(t, f.d.Tracker().Create(tlsRouteGVR, obj, "fleet"))
			case "direct":
				require.NoError(t, f.k.Tracker().Add(&v1.Service{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "fleet"}, Spec: v1.ServiceSpec{Type: v1.ServiceTypeLoadBalancer, Selector: map[string]string{"app.kubernetes.io/name": providerService}}}))
			case "wrong host", "stale gateway", "unprogrammed":
				gw := rolloutGateway()
				switch bad {
				case "wrong host":
					gw.Object["spec"].(map[string]any)["listeners"].([]any)[0].(map[string]any)["hostname"] = "*.example.org"
				case "stale gateway":
					gw.Object["status"].(map[string]any)["conditions"].([]any)[0].(map[string]any)["observedGeneration"] = int64(0)
				case "unprogrammed":
					gw.Object["status"].(map[string]any)["conditions"].([]any)[0].(map[string]any)["status"] = "False"
				}
				require.NoError(t, f.d.Tracker().Update(gatewayGVR, gw, "fleet"))
			}
			f.judge(want)
		})
	}
}

// The Gateway can report the issuer route before it accepts it. Publication
// waits for acceptance after each route, so the console is never posted
// beside an issuer that is not yet serving.
func TestProviderPublicationWaitsForTheIssuer(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	reads := 0
	f.d.PrependReactor("get", "httproutes", func(a kt.Action) (bool, runtime.Object, error) {
		obj, err := f.d.Tracker().Get(httpRouteGVR, "fleet", a.(kt.GetAction).GetName())
		if err != nil || a.(kt.GetAction).GetName() != issuerRoute || f.r.phase != providerPublishPhase {
			return false, nil, nil
		}
		reads++
		if reads > 1 {
			return false, nil, nil
		}
		// First read after the POST: not yet accepted.
		u := obj.(*unstructured.Unstructured).DeepCopy()
		parents, _, _ := unstructured.NestedSlice(u.Object, "status", "parents")
		require.Len(t, parents, 1)
		parent := parents[0].(map[string]any)
		accepted := testCondition("Accepted")
		accepted["status"] = "False"
		parent["conditions"] = []any{accepted, testCondition("ResolvedRefs")}
		require.NoError(t, unstructured.SetNestedSlice(u.Object, []any{parent}, "status", "parents"))
		return true, u, nil
	})
	consolePosted := 0
	f.d.PrependReactor("create", "tlsroutes", func(kt.Action) (bool, runtime.Object, error) {
		if f.r.phase == providerPublishPhase {
			consolePosted = reads
		}
		return false, nil, nil
	})
	// Long enough for one more poll than the default fixture window.
	require.NoError(t, f.runFor(3*time.Second))
	require.Equal(t, providerPublishPhase, f.r.phase)
	require.NoError(t, f.r.exposure(t.Context(), 2))
	require.Greater(t, reads, 1)
	require.Greater(t, consolePosted, 1, "console posted before the issuer was accepted")
}

// The broker's retained claim has no controller reference. Each link that
// proves it belongs to the recorded StatefulSet is required on its own: the
// claim's label, the ordinal-zero pod's controller, and that pod's store
// volume naming the claim.
func TestProviderBrokerClaimOwnership(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	r, ctx := f.r, t.Context()
	require.NoError(t, r.readRevision(ctx))
	key := "PersistentVolumeClaim/" + brokerClaim
	s, err := r.ownership(ctx)
	require.NoError(t, err)
	require.EqualValues(t, "pvc", s.Objects[key])
	pvcs, pods := f.k.CoreV1().PersistentVolumeClaims("fleet"), f.k.CoreV1().Pods("fleet")
	claim, err := pvcs.Get(ctx, brokerClaim, metav1.GetOptions{})
	require.NoError(t, err)
	pod, err := pods.Get(ctx, brokerService+"-0", metav1.GetOptions{})
	require.NoError(t, err)
	for name, drift := range map[string]func(*v1.PersistentVolumeClaim, *v1.Pod){
		"label":      func(c *v1.PersistentVolumeClaim, _ *v1.Pod) { c.Labels["app.kubernetes.io/name"] = "other" },
		"controller": func(_ *v1.PersistentVolumeClaim, p *v1.Pod) { p.OwnerReferences[0].UID = "other" },
		"volume":     func(_ *v1.PersistentVolumeClaim, p *v1.Pod) { p.Spec.Volumes[0].Name = "other" },
		"claim": func(_ *v1.PersistentVolumeClaim, p *v1.Pod) {
			p.Spec.Volumes[0].PersistentVolumeClaim.ClaimName = "other"
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, p := claim.DeepCopy(), pod.DeepCopy()
			drift(c, p)
			_, err := pvcs.Update(ctx, c, metav1.UpdateOptions{})
			require.NoError(t, err)
			_, err = pods.Update(ctx, p, metav1.UpdateOptions{})
			require.NoError(t, err)
			_, err = r.ownership(ctx)
			require.EqualError(t, err, ownershipError(key).Error())
			_, err = pvcs.Update(ctx, claim.DeepCopy(), metav1.UpdateOptions{})
			require.NoError(t, err)
			_, err = pods.Update(ctx, pod.DeepCopy(), metav1.UpdateOptions{})
			require.NoError(t, err)
			_, err = r.ownership(ctx)
			require.NoError(t, err)
		})
	}
}

// The install path names the setting to change and
// repeats nothing else the database reported.
func TestProviderPreparedNamesUnsafeAdoptionLogging(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	r := newRolloutFixture(t, h).r
	r.phase = providerPrivatePhase
	var err error
	r.trust, err = r.o.consoleTrust(r.p)
	require.NoError(t, err)
	r.adoption = func(context.Context, map[string][]byte, string) provider.DatabaseReport {
		return provider.DatabaseReport{
			State:                "enabled, proof pending",
			Problems:             []string{provider.ProblemParameterLogging, providerDryRunCanary},
			UnsafeLoggingSetting: "log_parameter_max_length",
		}
	}
	err = r.prepared(t.Context(), false)
	require.ErrorContains(t, err, "unsafe PostgreSQL setting log_parameter_max_length.")
	require.NotContains(t, err.Error(), providerDryRunCanary)
}

func TestProviderAdoptionRefusalStates(t *testing.T) {
	for _, state := range []string{"disabled", "partially enabled", "enabled, proof pending"} {
		report := provider.DatabaseReport{State: state, Problems: []string{providerDryRunCanary}}
		want := state
		if state == "enabled, proof pending" {
			report.Problems = append(report.Problems, provider.ProblemAdoptionKey)
			want = "project adoption key mismatch"
		}
		err := adoptionRefusal(report, errCustody)
		require.ErrorIs(t, err, errCustody)
		require.ErrorContains(t, err, want)
		require.NotContains(t, err.Error(), providerDryRunCanary)
	}
}
