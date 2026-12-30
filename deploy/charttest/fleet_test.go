// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// The Preview fleet manager chart is observation-only. These tests hold that on the rendered
// objects rather than on review: what it installs, the one permission it grants, the fixed mode
// its workload runs in, and the values it refuses.

const (
	fleetChartDir  = "../helm/devicechain-fleet"
	fleetNamespace = "dc-fleet"
	fleetName      = "devicechain-fleet-manager"
	fleetDigest    = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func renderFleet(t *testing.T, input string) (map[string]string, error) {
	t.Helper()
	ch, err := loader.LoadDir(fleetChartDir)
	if err != nil {
		t.Fatal(err)
	}
	vals, err := chartutil.ReadValues([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	// ToRenderValues validates the merged values against values.schema.json, as helm install does.
	data, err := chartutil.ToRenderValues(ch, vals,
		chartutil.ReleaseOptions{Name: "devicechain-fleet", Namespace: fleetNamespace, IsInstall: true}, nil)
	if err != nil {
		return nil, err
	}
	return engine.Render(ch, data)
}

// fleetObjects decodes every rendered document, keyed "Kind/name".
func fleetObjects(t *testing.T, files map[string]string) map[string]*unstructured.Unstructured {
	t.Helper()
	objs := map[string]*unstructured.Unstructured{}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.HasSuffix(name, "NOTES.txt") {
			continue
		}
		decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(files[name]), 4096)
		for {
			var u unstructured.Unstructured
			if err := decoder.Decode(&u.Object); err != nil {
				if err == io.EOF {
					break
				}
				t.Fatalf("%s: %v", name, err)
			}
			if len(u.Object) == 0 {
				continue
			}
			key := u.GetKind() + "/" + u.GetName()
			if _, dup := objs[key]; dup {
				t.Fatalf("%s rendered twice", key)
			}
			objs[key] = &u
		}
	}
	return objs
}

func convert[T any](t *testing.T, u *unstructured.Unstructured) T {
	t.Helper()
	var out T
	if u == nil {
		t.Fatal("object not rendered")
	}
	raw, err := u.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(string(raw)), 4096).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFleetChartInventory(t *testing.T) {
	files, err := renderFleet(t, "image:\n  tag: v1.17.0\n")
	if err != nil {
		t.Fatal(err)
	}
	objs := fleetObjects(t, files)
	var got []string
	for key := range objs {
		got = append(got, key)
	}
	sort.Strings(got)
	want := []string{
		"ClusterRole/" + fleetName,
		"ClusterRoleBinding/" + fleetName,
		"Deployment/" + fleetName,
		"FleetManager/cluster",
		"ServiceAccount/" + fleetName,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rendered objects = %v, want exactly %v", got, want)
	}

	fm := objs["FleetManager/cluster"]
	if fm.GetAPIVersion() != "core.devicechain.io/v1alpha1" || fm.GetNamespace() != "" {
		t.Fatalf("FleetManager is %s in namespace %q, want core.devicechain.io/v1alpha1 cluster-scoped",
			fm.GetAPIVersion(), fm.GetNamespace())
	}
	if ns, _, _ := unstructured.NestedString(fm.Object, "spec", "namespace"); ns != fleetNamespace {
		t.Fatalf("FleetManager spec.namespace = %q, want the release namespace %q", ns, fleetNamespace)
	}

	sa := convert[corev1.ServiceAccount](t, objs["ServiceAccount/"+fleetName])
	if sa.Namespace != fleetNamespace {
		t.Fatalf("service account namespace = %q", sa.Namespace)
	}

	role := convert[rbacv1.ClusterRole](t, objs["ClusterRole/"+fleetName])
	if err := observerOnly(role.Rules); err != nil {
		t.Fatal(err)
	}
	binding := convert[rbacv1.ClusterRoleBinding](t, objs["ClusterRoleBinding/"+fleetName])
	wantSubjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: fleetName, Namespace: fleetNamespace}}
	if binding.RoleRef != (rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: fleetName}) ||
		!reflect.DeepEqual(binding.Subjects, wantSubjects) {
		t.Fatalf("unexpected binding: %+v", binding)
	}

	dep := convert[appsv1.Deployment](t, objs["Deployment/"+fleetName])
	if dep.Namespace != fleetNamespace || dep.Spec.Replicas == nil || *dep.Spec.Replicas != 1 ||
		dep.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatalf("deployment must be one replica in %s, replaced with Recreate: %+v", fleetNamespace, dep.Spec)
	}
	pod := dep.Spec.Template.Spec
	if pod.ServiceAccountName != fleetName || pod.HostNetwork || pod.HostPID || len(pod.Volumes) != 0 ||
		len(pod.Containers) != 1 || len(pod.InitContainers) != 0 {
		t.Fatalf("unexpected pod spec: %+v", pod)
	}
	if pod.SecurityContext == nil || pod.SecurityContext.RunAsNonRoot == nil || !*pod.SecurityContext.RunAsNonRoot {
		t.Fatal("pod must run as non-root")
	}
	c := pod.Containers[0]
	if c.Image != "ghcr.io/devicechain-io/operator:v1.17.0" {
		t.Fatalf("image = %q", c.Image)
	}
	wantArgs := []string{"--fleet-manager", "--leader-elect=false", "--metrics-bind-address=0", "--health-probe-bind-address=:8081"}
	if !reflect.DeepEqual(c.Args, wantArgs) || len(c.Command) != 0 {
		t.Fatalf("args = %v command = %v, want args %v and the image's own entrypoint", c.Args, c.Command, wantArgs)
	}
	if len(c.Env) != 1 || c.Env[0].Name != "POD_NAMESPACE" || c.Env[0].ValueFrom == nil ||
		c.Env[0].ValueFrom.FieldRef == nil || c.Env[0].ValueFrom.FieldRef.FieldPath != "metadata.namespace" {
		t.Fatalf("env = %+v, want only POD_NAMESPACE from the downward API", c.Env)
	}
	if len(c.EnvFrom) != 0 || len(c.VolumeMounts) != 0 {
		t.Fatal("the fleet manager must mount and import nothing: it holds no credentials")
	}
	if len(c.Ports) != 1 || c.Ports[0].ContainerPort != 8081 {
		t.Fatalf("ports = %+v, want only the probe port", c.Ports)
	}
	if c.LivenessProbe == nil || c.LivenessProbe.HTTPGet == nil || c.LivenessProbe.HTTPGet.Path != "/healthz" ||
		c.ReadinessProbe == nil || c.ReadinessProbe.HTTPGet == nil || c.ReadinessProbe.HTTPGet.Path != "/readyz" {
		t.Fatal("probes must use the manager's /healthz and /readyz")
	}
	sc := c.SecurityContext
	if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
		sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
		sc.Capabilities == nil || !reflect.DeepEqual(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) {
		t.Fatalf("container security context = %+v", sc)
	}
}

// observerOnly is the chart's permission contract: read verbs on the FleetManager kind, nothing
// else. Written as a predicate so its negative controls below can show it refuses a wider grant.
func observerOnly(rules []rbacv1.PolicyRule) error {
	want := []rbacv1.PolicyRule{{
		APIGroups: []string{"core.devicechain.io"},
		Resources: []string{"fleetmanagers"},
		Verbs:     []string{"get", "list", "watch"},
	}}
	if !reflect.DeepEqual(rules, want) {
		return fmt.Errorf("fleet manager rules = %+v, want exactly %+v", rules, want)
	}
	return nil
}

func TestObserverOnlyRefusesWiderGrants(t *testing.T) {
	base := func() rbacv1.PolicyRule {
		return rbacv1.PolicyRule{APIGroups: []string{"core.devicechain.io"}, Resources: []string{"fleetmanagers"},
			Verbs: []string{"get", "list", "watch"}}
	}
	if err := observerOnly([]rbacv1.PolicyRule{base()}); err != nil {
		t.Fatalf("positive control refused: %v", err)
	}
	write := base()
	write.Verbs = append(write.Verbs, "update")
	wildcard := base()
	wildcard.Resources = []string{"*"}
	extra := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}
	for name, rules := range map[string][]rbacv1.PolicyRule{
		"write verb":     {write},
		"wildcard":       {wildcard},
		"second rule":    {base(), extra},
		"no rule at all": nil,
	} {
		if observerOnly(rules) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestFleetChartPinsDigest(t *testing.T) {
	files, err := renderFleet(t, "image:\n  registry: registry.example.com:5000/mirror\n  tag: v1.17.0-rc.1\n  digest: "+fleetDigest+"\n")
	if err != nil {
		t.Fatal(err)
	}
	dep := convert[appsv1.Deployment](t, fleetObjects(t, files)["Deployment/"+fleetName])
	want := "registry.example.com:5000/mirror/operator:v1.17.0-rc.1@" + fleetDigest
	if got := dep.Spec.Template.Spec.Containers[0].Image; got != want {
		t.Fatalf("image = %q, want %q", got, want)
	}
}

func TestFleetChartProvider(t *testing.T) {
	const (
		name    = "devicechain-fleet-provider"
		image   = "image:\n  registry: mirror.example/devicechain\n  tag: v2.0.0-rc.1\n  digest: " + fleetDigest + "\n"
		enabled = "provider:\n  enabled: true\n"
		digest  = "sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
		config  = "  imageDigest: " + digest + "\n  issuer: https://identity.example/um\n" +
			"  databaseSecretName: fleet-db\n  authSecretName: fleet-auth\n  tlsSecretName: fleet-tls\n"
	)
	off, err := renderFleet(t, image)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renderFleet(t, image+enabled); err == nil {
		t.Fatal("provider rendered without its digest, issuer and Secret names")
	}
	for _, line := range strings.Split(strings.TrimSuffix(config, "\n"), "\n") {
		if _, err := renderFleet(t, image+enabled+strings.Replace(config, line+"\n", "", 1)); err == nil {
			t.Errorf("provider rendered without %s", strings.TrimSpace(line))
		}
	}
	if _, err := renderFleet(t, image+enabled+config+"  args: [--executor]\n"); err == nil {
		t.Fatal("provider accepted extra command arguments")
	}
	on, err := renderFleet(t, image+enabled+config)
	if err != nil {
		t.Fatal(err)
	}
	baseline, installed := fleetObjects(t, off), fleetObjects(t, on)
	if len(installed) != len(baseline)+2 {
		t.Fatalf("provider changed inventory by %d objects, want two", len(installed)-len(baseline))
	}
	for key, old := range baseline {
		if !reflect.DeepEqual(installed[key], old) {
			t.Errorf("provider changed observer object %s", key)
		}
	}
	dep := convert[appsv1.Deployment](t, installed["Deployment/"+name])
	svc := convert[corev1.Service](t, installed["Service/"+name])
	pod := dep.Spec.Template.Spec
	if dep.Namespace != fleetNamespace || svc.Namespace != fleetNamespace || pod.AutomountServiceAccountToken == nil ||
		*pod.AutomountServiceAccountToken || pod.ServiceAccountName != "" || len(pod.Containers) != 1 || len(pod.InitContainers) != 0 {
		t.Fatalf("provider needs one container and no Kubernetes API credentials: %+v", pod)
	}
	if svc.Spec.Type != corev1.ServiceTypeClusterIP || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 9443 ||
		svc.Spec.Ports[0].TargetPort.StrVal != "https" || !reflect.DeepEqual(svc.Spec.Selector, dep.Spec.Template.Labels) {
		t.Fatalf("expected private HTTPS Service targeting the provider pod: %+v", svc.Spec)
	}
	c := pod.Containers[0]
	if c.Image != "mirror.example/devicechain/fleet-provider:v2.0.0-rc.1@"+digest || len(c.Args) != 0 || len(c.Command) != 0 {
		t.Fatalf("unexpected provider image or entrypoint: %+v", c)
	}
	optionalKey := true
	wantEnv := []corev1.EnvVar{
		{Name: "DC_PROVIDER_LISTEN", Value: ":9443"},
		{Name: "DC_PROVIDER_RELEASE", Value: "v2.0.0-rc.1"},
		{Name: "DC_PROVIDER_ISSUER", Value: "https://identity.example/um"},
		{Name: "DC_PROVIDER_DB_DSN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "fleet-db"}, Key: "dsn",
		}}},
		{Name: "PGSSLROOTCERT", Value: "/etc/fleet-provider/db/ca.crt"},
		{Name: "DC_PROVIDER_ADOPTION_KEYS", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "fleet-auth"}, Key: "adoption-keys.json", Optional: &optionalKey,
		}}},
		{Name: "DC_PROVIDER_AUTH_PUBLIC_KEY", Value: "/etc/fleet-provider/auth/public.pem"},
		{Name: "DC_PROVIDER_TLS_CERT", Value: "/etc/fleet-provider/tls/tls.crt"},
		{Name: "DC_PROVIDER_TLS_KEY", Value: "/etc/fleet-provider/tls/tls.key"},
	}
	if !reflect.DeepEqual(c.Env, wantEnv) || len(c.EnvFrom) != 0 {
		t.Fatalf("unexpected provider environment: %+v", c.Env)
	}
	wantMounts := []corev1.VolumeMount{
		{Name: "db", MountPath: "/etc/fleet-provider/db", ReadOnly: true},
		{Name: "auth", MountPath: "/etc/fleet-provider/auth", ReadOnly: true},
		{Name: "tls", MountPath: "/etc/fleet-provider/tls", ReadOnly: true},
	}
	wantVolumes := []corev1.Volume{
		{Name: "db", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: "fleet-db", Items: []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}},
		}}},
		{Name: "auth", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: "fleet-auth", Items: []corev1.KeyToPath{{Key: "public.pem", Path: "public.pem"}},
		}}},
		{Name: "tls", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: "fleet-tls", Items: []corev1.KeyToPath{{Key: "tls.crt", Path: "tls.crt"}, {Key: "tls.key", Path: "tls.key"}},
		}}},
	}
	if !reflect.DeepEqual(c.VolumeMounts, wantMounts) || !reflect.DeepEqual(pod.Volumes, wantVolumes) {
		t.Fatalf("unexpected provider Secret mounts: %+v, %+v", c.VolumeMounts, pod.Volumes)
	}
}

const consoleSettings = identityValues + `
  login:
    clientId: console
    callback: https://provider.example/auth/callback/builtin
provider:
  enabled: true
  issuer: https://login.example.org
  databaseSecretName: fleet-db
  authSecretName: fleet-auth
  tlsSecretName: fleet-tls
  imageDigest: ` + fleetDigest + `
  console:
    replicasReady: true
    origin: https://provider.example
    clientId: console
    frontendDigest: ` + fleetDigest

func TestFleetReaderIsolation(t *testing.T) {
	const reader = `
  reader:
    databaseSecretName: observer-db
    credentialsSecretName: readers`
	for _, bad := range []string{
		strings.Split(consoleSettings, "  console:")[0] + reader,
		consoleSettings + reader + `
    args: []`,
		consoleSettings + strings.Split(reader, "    credentials")[0],
		consoleSettings + strings.Replace(reader, "observer-db", "''", 1),
	} {
		if _, err := renderFleet(t, bad); err == nil {
			t.Fatal("invalid reader settings accepted")
		}
	}
	render := func(values string) corev1.PodSpec {
		files, err := renderFleet(t, values)
		if err != nil {
			t.Fatal(err)
		}
		return convert[appsv1.Deployment](t, fleetObjects(t, files)["Deployment/devicechain-fleet-provider"]).Spec.Template.Spec
	}
	before, pod := render(consoleSettings), render(consoleSettings+reader)
	if len(before.Containers) != 1 || len(pod.Containers) != 2 || !reflect.DeepEqual(before.Containers[0], pod.Containers[0]) {
		t.Fatal("reader changed console container or its mounts")
	}
	c, r := pod.Containers[0], pod.Containers[1]
	if r.Name != "reader" || r.Image != c.Image || !reflect.DeepEqual(r.SecurityContext, c.SecurityContext) ||
		len(r.Ports)+len(r.EnvFrom) != 0 || r.ReadinessProbe != nil || r.StartupProbe != nil || r.LivenessProbe != nil ||
		r.Resources.Requests.Memory().IsZero() || r.Resources.Limits.Memory().Value() < 256<<20 {
		t.Fatalf("unexpected reader configuration: %+v", r)
	}
	if !reflect.DeepEqual(r.Env, []corev1.EnvVar{
		{Name: "DC_PROVIDER_MODE", Value: "inventory"},
		{Name: "DC_PROVIDER_DB_DSN_FILE", Value: "/etc/fleet-reader/db/dsn"},
		{Name: "PGSSLROOTCERT", Value: "/etc/fleet-reader/db/ca.crt"},
		{Name: "DC_PROVIDER_READER_DIR", Value: "/etc/fleet-reader/clusters"},
		{Name: "GOMEMLIMIT", Value: "192MiB"},
	}) || len(r.VolumeMounts) != 2 {
		t.Fatal("unexpected reader inputs")
	}
	for i, secret := range []string{"observer-db", "readers"} {
		m, v := r.VolumeMounts[i], pod.Volumes[len(before.Volumes)+i]
		if !m.ReadOnly || m.SubPath != "" || m.Name != v.Name || m.MountPath != "/etc/fleet-reader/"+[]string{"db", "clusters"}[i] ||
			v.Secret == nil || v.Secret.SecretName != secret || v.Secret.Optional == nil || !*v.Secret.Optional {
			t.Fatalf("incorrect projection for %s", secret)
		}
	}
}

func TestFleetBrowserConsole(t *testing.T) {
	const settings = consoleSettings
	files, err := renderFleet(t, settings)
	if err != nil {
		t.Fatal(err)
	}
	const name = "Deployment/devicechain-fleet-provider"
	pod := convert[appsv1.Deployment](t, fleetObjects(t, files)[name]).Spec.Template.Spec
	if len(pod.InitContainers) != 1 || pod.InitContainers[0].Image != "ghcr.io/devicechain-io/frontend:v2.0.0@"+fleetDigest ||
		len(pod.InitContainers[0].VolumeMounts) != 1 || pod.InitContainers[0].VolumeMounts[0].Name != "console" ||
		pod.Volumes[0].EmptyDir == nil || !pod.Containers[0].VolumeMounts[0].ReadOnly ||
		pod.Volumes[1].Secret.Items[1].Key != "managed.json" {
		t.Fatalf("unexpected console installation: %+v", pod)
	}
	external := settings + `
    external:
      issuer: https://external.example
      clientId: external-console`
	both, err := renderFleet(t, external)
	if err != nil {
		t.Fatal(err)
	}
	dual := convert[appsv1.Deployment](t, fleetObjects(t, both)[name]).Spec.Template.Spec
	for _, test := range []struct {
		env      []corev1.EnvVar
		external string
	}{{pod.Containers[0].Env, ""}, {dual.Containers[0].Env, "external-console"}} {
		values := make(map[string]string)
		for _, v := range test.env {
			values[v.Name] = v.Value
		}
		if values["DC_PROVIDER_OIDC_CLIENT_ID"] != "console" || values["DC_PROVIDER_EXTERNAL_CLIENT_ID"] != test.external {
			t.Fatal("wrong browser client registration")
		}
	}
	objects := fleetObjects(t, files)
	um := convert[appsv1.Deployment](t, objects["Deployment/devicechain-fleet-identity"]).Spec.Template.Spec
	for _, container := range []corev1.Container{um.Containers[0], pod.Containers[0]} {
		found := false
		for _, v := range container.Env {
			if v.Name == "DC_PROVIDER_STANDING" && v.ValueFrom.SecretKeyRef.Name == "fleet-standing" {
				found = true
			}
		}
		if !found {
			t.Fatal("missing private standing credential")
		}
	}
	const route = "TLSRoute/devicechain-fleet-console"
	want := map[string]any{
		"parentRefs": []any{map[string]any{"name": "fleet-login-gateway", "sectionName": "fleet-console"}},
		"hostnames":  []any{"provider.example"},
		"rules":      []any{map[string]any{"backendRefs": []any{map[string]any{"name": "devicechain-fleet-provider", "port": int64(9443)}}}},
	}
	if objects[route] == nil {
		t.Fatal("missing browser route")
	}
	gotSpec, err := json.Marshal(objects[route].Object["spec"])
	wantSpec, _ := json.Marshal(want)
	if err != nil || string(gotSpec) != string(wantSpec) {
		t.Fatalf("missing or incorrect browser route: %v", objects[route])
	}
	for _, ready := range []string{"", "replicasReady: false"} {
		staged, err := renderFleet(t, strings.Replace(settings, "replicasReady: true", ready, 1))
		if err != nil {
			t.Fatal(err)
		}
		before := fleetObjects(t, staged)
		if before[route] != nil || !reflect.DeepEqual(before[name], objects[name]) {
			t.Fatal("staging must install the same console pods without publishing a route")
		}
	}
	policy := convert[netv1.NetworkPolicy](t, objects["NetworkPolicy/devicechain-fleet-identity"])
	rules := policy.Spec.Ingress
	if len(rules) != 1 || len(rules[0].From) != 2 || len(rules[0].Ports) != 1 || rules[0].Ports[0].Port.IntVal != 9443 {
		t.Fatal("missing gateway ingress on the identity HTTPS port")
	}
	peer := rules[0].From[1]
	const label = "devicechain.io/fleet-login-gateway"
	if peer.NamespaceSelector == nil || peer.NamespaceSelector.MatchLabels[label] != "true" ||
		peer.PodSelector == nil || peer.PodSelector.MatchLabels[label] != "true" {
		t.Fatal("gateway ingress must require both namespace and pod labels")
	}
	for _, bad := range []string{
		strings.Replace(settings, "/callback/builtin", "/callback/external", 1),
		strings.ReplaceAll(settings, "provider.example", "provider.example:443"),
		strings.Replace(settings, "clientId: console", "clientId: wrong", 1),
		strings.Replace(settings, "https://provider.example", "http://provider.example", 1),
		strings.Replace(external, "clientId: external-console", "", 1),
		strings.Replace(settings, "frontendDigest: "+fleetDigest, "", 1),
		strings.Replace(settings, "clientId: console", "", 1),
	} {
		if _, err := renderFleet(t, bad); err == nil {
			t.Fatal("incomplete or insecure console settings accepted")
		}
	}
}

func TestFleetChartRefusals(t *testing.T) {
	const tag = "image:\n  tag: v1.17.0\n"
	for _, tc := range []struct{ name, values, want string }{
		{"no tag", "", "image.tag is required"},
		{"floating tag", "image:\n  tag: latest\n", "/image/tag"},
		{"bare semver", "image:\n  tag: 1.17.0\n", "/image/tag"},
		{"malformed digest", "image:\n  tag: v1.17.0\n  digest: sha256:abc\n", "/image/digest"},
		{"upper-case digest", "image:\n  tag: v1.17.0\n  digest: " + strings.ToUpper(fleetDigest) + "\n", "/image/digest"},
		{"registry with a scheme", "image:\n  tag: v1.17.0\n  registry: https://ghcr.io/devicechain-io\n", "/image/registry"},
		{"unknown pull policy", "image:\n  tag: v1.17.0\n  pullPolicy: Sometimes\n", "/image/pullPolicy"},
		{"image repository override", "image:\n  tag: v1.17.0\n  repository: something-else\n", "repository"},
		{"extra args", tag + "args:\n  - --executor\n", "args"},
		{"extra args under image", "image:\n  tag: v1.17.0\n  args: [--executor]\n", "args"},
		{"replica count", tag + "replicas: 2\n", "replicas"},
		{"rbac override", tag + "rbac:\n  extraRules: []\n", "rbac"},
		{"namespace override", tag + "namespace: other\n", "namespace"},
		{"unsupported resource", tag + "resources:\n  limits:\n    nvidia.com/gpu: \"1\"\n", "nvidia.com/gpu"},
		{"pull secret with extra key", tag + "imagePullSecrets:\n  - name: regcred\n    namespace: other\n", "namespace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := renderFleet(t, tc.values)
			if err == nil {
				t.Fatalf("rendered cleanly; want a refusal naming %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("refused for another reason: %v (want %q)", err, tc.want)
			}
		})
	}
	// Positive control: everything a caller may legitimately set, together, renders.
	if _, err := renderFleet(t, "image:\n  registry: localhost:5000\n  tag: v1.17.0\n  digest: "+fleetDigest+
		"\n  pullPolicy: Always\nimagePullSecrets:\n  - name: regcred\nresources:\n  requests:\n    cpu: 50m\n    memory: 64Mi\n"+
		"  limits:\n    cpu: \"1\"\n    memory: 1Gi\n"); err != nil {
		t.Fatalf("positive control refused: %v", err)
	}
}

func TestFleetChartShipsTheCRDThroughCRDsDir(t *testing.T) {
	ch, err := loader.LoadDir(fleetChartDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, crd := range ch.CRDObjects() {
		names = append(names, filepath.ToSlash(crd.Filename))
	}
	if !slices.Equal(names, []string{"devicechain-fleet/crds/core.devicechain.io_fleetmanagers.yaml"}) {
		t.Fatalf("chart CRDs = %v, want only the FleetManager CRD", names)
	}
	for _, tpl := range ch.Templates {
		if strings.Contains(string(tpl.Data), "CustomResourceDefinition") {
			t.Fatalf("%s renders a CRD; the CRD belongs in crds/, which Helm never upgrades or deletes", tpl.Name)
		}
	}
}
