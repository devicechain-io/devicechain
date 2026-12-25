// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
)

const identityValues = `image:
  tag: v2.0.0
providerIdentity:
  enabled: true
  issuer: https://login.example.org
  imageDigest: ` + fleetDigest + `
  brokerImageDigest: ` + fleetDigest + `
  databaseSecretName: um-db
  tlsSecretName: um-tls
  rootSecretName: um-root
  brokerSecretName: um-accounts
  brokerTlsSecretName: nats-tls
`

func TestFleetIdentityRequiresIndependentSecrets(t *testing.T) {
	for _, line := range strings.Split(strings.TrimSpace(identityValues), "\n")[4:] {
		if _, err := renderFleet(t, strings.Replace(identityValues, line+"\n", "", 1)); err == nil {
			t.Errorf("rendered without %s", line)
		}
	}
	for _, extra := range []string{
		"  rootKey: inline", "  tenant: acme", "  clients: []", "  natsUrl: nats://instance",
		"provider:\n  databaseSecretName: um-db", "imagePullSecrets: [{name: um-root}]",
	} {
		if _, err := renderFleet(t, identityValues+extra+"\n"); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
	for _, change := range [][2]string{{"um-root", "um-accounts"}, {"https://", "http://"}, {"um-db", "um-tls"}} {
		if _, err := renderFleet(t, strings.Replace(identityValues, change[0], change[1], 1)); err == nil {
			t.Errorf("accepted %v", change)
		}
	}
}

// The runtime refuses these issuers at startup, so the chart refuses them at install.
func TestFleetIdentityIssuerPort(t *testing.T) {
	for port, want := range map[string]bool{
		"": true, ":8443": true, ":1443": true, ":65535": true, ":443": false, ":0443": false, ":0": false, ":65536": false,
	} {
		_, err := renderFleet(t, strings.Replace(identityValues, "login.example.org", "login.example.org"+port, 1))
		if (err == nil) != want {
			t.Errorf("port %q: accepted = %v, want %v (%v)", port, err == nil, want, err)
		}
	}
}

func TestOrdinaryInstanceHasNoProviderSettings(t *testing.T) {
	files, err := renderWithRootKeyLookup(t, "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: "+rootKeyFixture+"\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, file := range files {
		for _, setting := range []string{"providerIdentity", "DC_UM_PROFILE", "DC_PROVIDER_", "fleet-identity", "/provider/enroll"} {
			if strings.Contains(file, setting) {
				t.Errorf("ordinary instance includes %s in %s", setting, name)
			}
		}
	}
}

func TestFleetIdentityAlone(t *testing.T) {
	const um = "devicechain-fleet-identity"
	const broker = um + "-nats"
	off, err := renderFleet(t, "image: {tag: v2.0.0}")
	if err != nil {
		t.Fatal(err)
	}
	on, err := renderFleet(t, identityValues)
	if err != nil {
		t.Fatal(err)
	}
	base, objects := fleetObjects(t, off), fleetObjects(t, on)
	for name := range base {
		if strings.Contains(name, um) || strings.Contains(name, "devicechain-fleet-provider") || strings.HasPrefix(name, "Ingress/") {
			t.Errorf("unexpected default provider resource %s", name)
		}
	}
	if len(objects) != len(base)+9 {
		t.Fatalf("unexpected inventory (%d objects)", len(objects))
	}
	for key, obj := range base {
		if !reflect.DeepEqual(obj, objects[key]) {
			t.Errorf("changed observer object %s", key)
		}
	}
	dep := convert[appsv1.Deployment](t, objects["Deployment/"+um])
	sts := convert[appsv1.StatefulSet](t, objects["StatefulSet/"+broker])
	for name, pod := range map[string]corev1.PodSpec{um: dep.Spec.Template.Spec, broker: sts.Spec.Template.Spec} {
		sa := convert[corev1.ServiceAccount](t, objects["ServiceAccount/"+name])
		if pod.ServiceAccountName != sa.Name || pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken ||
			len(pod.Containers) != 1 || len(pod.InitContainers) != 0 || pod.HostNetwork || len(pod.Containers[0].EnvFrom) != 0 {
			t.Fatalf("unexpected privileges or extra containers on %s", name)
		}
		svc := convert[corev1.Service](t, objects["Service/"+name])
		policy := convert[netv1.NetworkPolicy](t, objects["NetworkPolicy/"+name])
		peer, port := "devicechain-fleet-provider", int32(9443)
		if name == broker {
			peer, port = um, 4222
		}
		if svc.Spec.Type != corev1.ServiceTypeClusterIP || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != port ||
			svc.Spec.Selector["app.kubernetes.io/name"] != name || !reflect.DeepEqual(svc.Spec.Selector, policy.Spec.PodSelector.MatchLabels) {
			t.Fatalf("unexpected service or policy for %s", name)
		}
		rules := policy.Spec.Ingress
		if len(rules) != 1 || len(rules[0].From) != 1 || rules[0].From[0].NamespaceSelector != nil ||
			rules[0].From[0].PodSelector.MatchLabels["app.kubernetes.io/name"] != peer ||
			len(rules[0].Ports) != 1 || rules[0].Ports[0].Port.IntVal != port {
			t.Fatalf("unexpected ingress for %s", name)
		}
	}
	pod := dep.Spec.Template.Spec
	c := pod.Containers[0]
	if c.Image != "ghcr.io/devicechain-io/user-management:v2.0.0@"+fleetDigest || len(c.Args)+len(c.Command) != 0 ||
		len(c.Env) != 3 || c.Env[0].Name != "DC_UM_PROFILE" || c.Env[0].Value != "provider-identity" ||
		c.Env[1].Name != "DC_PROVIDER_IDENTITY_CONFIG" || c.Env[1].Value != `{"issuer":"https://login.example.org"}` ||
		c.Env[2].Name != "PGSSLROOTCERT" || c.Env[2].Value != "/etc/provider-identity/db/ca.crt" ||
		len(c.Ports) != 2 || len(pod.Volumes) != 1 || len(c.VolumeMounts) != 1 || c.VolumeMounts[0].MountPath != "/etc/provider-identity" {
		t.Fatal("UM must start with only the restricted config, HTTPS, ops and dedicated projections")
	}
	var projected []string
	for _, src := range pod.Volumes[0].Projected.Sources {
		for _, item := range src.Secret.Items {
			projected = append(projected, src.Secret.Name+"/"+item.Key+"="+item.Path)
		}
	}
	if !reflect.DeepEqual(projected, []string{
		"um-db/host=db/host", "um-db/port=db/port", "um-db/database=db/database", "um-db/username=db/username",
		"um-db/password=db/password", "um-db/ca.crt=db/ca.crt", "um-root/root-key=root-key",
		"um-accounts/app-password=broker/app-password", "um-accounts/identity-password=broker/identity-password",
		"um-accounts/ca.crt=broker/ca.crt", "um-tls/tls.crt=tls/tls.crt", "um-tls/tls.key=tls/tls.key",
	}) {
		t.Fatalf("wrong secret ownership or projection %v", projected)
	}
	b := sts.Spec.Template.Spec
	n := b.Containers[0]
	if *sts.Spec.Replicas != 1 || sts.Spec.ServiceName != broker || len(sts.Spec.VolumeClaimTemplates) != 1 ||
		sts.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests.Storage().String() != "2Gi" ||
		n.Image != "ghcr.io/devicechain-io/dc-nats-server:v2.0.0@"+fleetDigest || len(n.Ports) != 1 ||
		len(b.Volumes) != 2 || b.Volumes[1].Secret.SecretName != "nats-tls" || len(n.Env) != 2 ||
		n.VolumeMounts[0].Name != sts.Spec.VolumeClaimTemplates[0].Name || n.VolumeMounts[0].MountPath != "/data" {
		t.Fatal("expected a single private broker with a persistent bounded store")
	}
	for i, key := range []string{"app-password", "identity-password"} {
		ref := n.Env[i].ValueFrom.SecretKeyRef
		if ref.Name != "um-accounts" || ref.Key != key {
			t.Fatalf("wrong broker credentials %v", ref)
		}
	}
	conf := convert[corev1.ConfigMap](t, objects["ConfigMap/"+broker]).Data["nats.conf"]
	for _, want := range []string{"tls {", "max_file_store: 1GB", "APP {", "IDENTITY {", "$APP_PASSWORD", "$IDENTITY_PASSWORD"} {
		if !strings.Contains(conf, want) {
			t.Errorf("missing broker setting %s", want)
		}
	}
}

func TestFleetIdentitySeededLogin(t *testing.T) {
	const login = "  login: {clientId: fleet-console, callback: https://console.example/callback}\n"
	on, err := renderFleet(t, identityValues+login)
	if err != nil {
		t.Fatal(err)
	}
	dep := convert[appsv1.Deployment](t, fleetObjects(t, on)["Deployment/devicechain-fleet-identity"])
	env := dep.Spec.Template.Spec.Containers[0].Env[1]
	if env.Name != "DC_PROVIDER_IDENTITY_CONFIG" || env.Value != `{"issuer":"https://login.example.org","login":{"callback":"https://console.example/callback","clientId":"fleet-console"}}` {
		t.Fatalf("wrong login configuration: %v", env)
	}
	for _, bad := range []string{"{}", "{clientId: fleet}", "{clientId: fleet, callback: http://console.example/cb}"} {
		if _, err := renderFleet(t, identityValues+"  login: "+bad+"\n"); err == nil {
			t.Errorf("accepted login %s", bad)
		}
	}
}
