// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	ownerTemplate = "devicechain/templates/owner-enrolment.yaml"
	ownerSecret   = "dc-devicechain-owner-tls"
	// An area that sends traffic out turns the chart's NetworkPolicies on.
	ownerBase = "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n" +
		"enabledFunctionalAreas: [user-management, device-management, command-delivery, event-processing, outbound-connectors]\nnetworkPolicy:\n  enabled: true\n"
	ownerOn = ownerBase + "claimReadinessCensus:\n  enabled: true\n  release: catalogue\n"
)

// decodeKind returns every object of one kind in a rendered template.
func decodeKind[T any](t *testing.T, body, kind string) []T {
	t.Helper()
	var out []T
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(body), 4096)
	for {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err == io.EOF {
			return out
		} else if err != nil {
			t.Fatal(err)
		}
		var meta struct{ Kind string }
		if len(raw) == 0 || json.Unmarshal(raw, &meta) != nil || meta.Kind != kind {
			continue
		}
		var object T
		if err := json.Unmarshal(raw, &object); err != nil {
			t.Fatal(err)
		}
		out = append(out, object)
	}
}

// Nothing of enrolment renders until the census is on and dcctl has supplied a catalogue.
func TestOwnerEnrolmentIsOffWithoutTheCensusAndItsCatalogue(t *testing.T) {
	for name, values := range map[string]string{
		"default":     "",
		"census off":  "claimReadinessCensus:\n  enabled: false\n  release: catalogue\n",
		"no release":  "claimReadinessCensus:\n  enabled: true\n  release: ''\n",
		"control, on": strings.TrimPrefix(ownerOn, ownerBase),
	} {
		t.Run(name, func(t *testing.T) {
			files, err := renderWithRootKeyLookup(t, ownerBase+values, nil)
			if err != nil {
				t.Fatal(err)
			}
			on := name == "control, on"
			if (strings.TrimSpace(files[ownerTemplate]) != "") != on {
				t.Fatalf("owner objects rendered: %s", files[ownerTemplate])
			}
			for _, mark := range []string{"DC_OWNER_", "DC_PUBLISHER_OBSERVER_PASSWORD", "owner-enrolment", "8444", "-owner-", "publisher-key", "terminationMessage"} {
				found := false
				for file, body := range files {
					found = found || (!strings.HasSuffix(file, "NOTES.txt") && strings.Contains(body, mark))
				}
				if found != on {
					t.Errorf("%q rendered: %v, want %v", mark, found, on)
				}
			}
		})
	}
}

func TestOwnerEnrolmentObjects(t *testing.T) {
	const namespace, reviewer, role = "dci-devicechain", "dc-devicechain-claim-readiness", "dc-devicechain-owner-review-dci-devicechain"
	files, err := renderWithRootKeyLookup(t, ownerOn, nil)
	if err != nil {
		t.Fatal(err)
	}
	accounts := map[string]bool{}
	for _, a := range decodeKind[corev1.ServiceAccount](t, files[ownerTemplate], "ServiceAccount") {
		accounts[a.Name] = a.Namespace == namespace && a.AutomountServiceAccountToken != nil && !*a.AutomountServiceAccountToken
	}
	if want := map[string]bool{"dc-devicechain-owner-device-management": true, "dc-devicechain-owner-command-delivery": true}; !reflect.DeepEqual(accounts, want) {
		t.Fatalf("owner accounts: %v", accounts)
	}
	clusterRoles := decodeKind[rbacv1.ClusterRole](t, files[ownerTemplate], "ClusterRole")
	if len(clusterRoles) != 1 || clusterRoles[0].Name != role || !reflect.DeepEqual(clusterRoles[0].Rules,
		[]rbacv1.PolicyRule{{APIGroups: []string{"authentication.k8s.io"}, Resources: []string{"tokenreviews"}, Verbs: []string{"create"}},
			{APIGroups: []string{""}, Resources: []string{"nodes"}, Verbs: []string{"get"}}}) {
		t.Fatalf("cluster role: %+v", clusterRoles)
	}
	bindings := decodeKind[rbacv1.ClusterRoleBinding](t, files[ownerTemplate], "ClusterRoleBinding")
	if len(bindings) != 1 || bindings[0].RoleRef.Kind != "ClusterRole" || bindings[0].RoleRef.Name != role ||
		!reflect.DeepEqual(bindings[0].Subjects, []rbacv1.Subject{{Kind: "ServiceAccount", Name: reviewer, Namespace: namespace}}) {
		t.Fatalf("cluster role binding: %+v", bindings)
	}
	leases := decodeKind[rbacv1.Role](t, files[ownerTemplate], "Role")
	if len(leases) != 1 || leases[0].Namespace != "kube-node-lease" || leases[0].Name != role || !reflect.DeepEqual(leases[0].Rules,
		[]rbacv1.PolicyRule{{APIGroups: []string{"coordination.k8s.io"}, Resources: []string{"leases"}, Verbs: []string{"get"}}}) {
		t.Fatalf("node lease role: %+v", leases)
	}
	leaseBindings := decodeKind[rbacv1.RoleBinding](t, files[ownerTemplate], "RoleBinding")
	if len(leaseBindings) != 1 || leaseBindings[0].Namespace != "kube-node-lease" || leaseBindings[0].RoleRef.Kind != "Role" || leaseBindings[0].RoleRef.Name != role ||
		!reflect.DeepEqual(leaseBindings[0].Subjects, []rbacv1.Subject{{Kind: "ServiceAccount", Name: reviewer, Namespace: namespace}}) {
		t.Fatalf("node lease binding: %+v", leaseBindings)
	}
	roles := decodeKind[rbacv1.Role](t, files["devicechain/templates/claim-readiness-census.yaml"], "Role")
	if len(roles) != 1 || roles[0].Namespace != namespace || roles[0].Name != reviewer || !reflect.DeepEqual(roles[0].Rules, []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"list", "get"}},
		{APIGroups: []string{"apps"}, Resources: []string{"statefulsets"}, ResourceNames: []string{"dc-nats"}, Verbs: []string{"get"}},
		{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, ResourceNames: []string{"dc-devicechain-owner-device-management", "dc-devicechain-owner-command-delivery"}, Verbs: []string{"get"}}}) {
		t.Fatalf("census role: %+v", roles)
	}

	// The port is on user-management's Service alone.
	served := 0
	for _, s := range decodeKind[corev1.Service](t, files["devicechain/templates/service.yaml"], "Service") {
		for _, p := range s.Spec.Ports {
			if p.Port == 8444 {
				served++
				if s.Name != "user-management" || p.Name != "owner-tls" || p.TargetPort.StrVal != "owner-tls" {
					t.Errorf("port 8444 on %s: %+v", s.Name, p)
				}
			}
		}
	}
	if served != 1 {
		t.Errorf("port 8444 is on %d Services", served)
	}

	// Only the two owner areas reach it.
	var from []string
	for _, np := range decodeKind[networkingv1.NetworkPolicy](t, files["devicechain/templates/networkpolicy.yaml"], "NetworkPolicy") {
		for _, rule := range np.Spec.Ingress {
			for _, p := range rule.Ports {
				if p.Port == nil || p.Port.IntVal != 8444 {
					continue
				}
				if np.Spec.PodSelector.MatchLabels["devicechain.io/functional-area"] != "user-management" || len(rule.Ports) != 1 {
					t.Errorf("port 8444 admitted by %s", np.Name)
				}
				for _, peer := range rule.From {
					if peer.PodSelector == nil || peer.NamespaceSelector != nil || peer.IPBlock != nil || peer.PodSelector.MatchLabels["devicechain.io/instance"] != "devicechain" {
						t.Fatalf("port 8444 admits a peer outside the instance: %+v", peer)
					}
					from = append(from, peer.PodSelector.MatchLabels["devicechain.io/functional-area"])
				}
			}
		}
	}
	if !reflect.DeepEqual(from, []string{"device-management", "command-delivery"}) {
		t.Errorf("port 8444 admits %v", from)
	}

	_, pods := censusRender(t, ownerOn)
	for area, pod := range pods {
		owner, issuer := area == "device-management" || area == "command-delivery", area == "user-management"
		c := pod.Containers[0]
		env := map[string]string{}
		observer := false
		for _, e := range c.Env {
			if e.Name == "DC_PUBLISHER_OBSERVER_PASSWORD" {
				if observer || area != "device-management" || e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil ||
					e.ValueFrom.SecretKeyRef.Name != "dci-devicechain-callout" || e.ValueFrom.SecretKeyRef.Key != "observerPassword" {
					t.Fatalf("unexpected observer credential for %s", area)
				}
				observer = true
			}
			if strings.HasPrefix(e.Name, "DC_OWNER_") {
				env[e.Name] = e.Value
				if e.ValueFrom != nil && e.ValueFrom.FieldRef != nil {
					env[e.Name] = e.ValueFrom.FieldRef.FieldPath
				}
			}
		}
		if observer != (area == "device-management") {
			t.Errorf("observer login projected into %s: %v", area, observer)
		}
		want := map[string]string{}
		if owner {
			want = map[string]string{"DC_OWNER_POD_NAME": "metadata.name"}
		} else if issuer {
			want = map[string]string{"DC_OWNER_DM_ACCOUNT": "dc-devicechain-owner-device-management", "DC_OWNER_CD_ACCOUNT": "dc-devicechain-owner-command-delivery"}
		}
		if !reflect.DeepEqual(env, want) {
			t.Errorf("%s env: %v", area, env)
		}
		// Only command-delivery leaves its process key. Without File, a crash could
		// put log lines in its place. An emptyDir lives exactly as long as the pod.
		publisher, volume := area == "command-delivery", false
		wantPath, wantPolicy := "", corev1.TerminationMessagePolicy("")
		if publisher {
			wantPath, wantPolicy = "/dev/termination-log", corev1.TerminationMessageReadFile
		}
		if c.TerminationMessagePath != wantPath || c.TerminationMessagePolicy != wantPolicy {
			t.Errorf("%s termination message: %q %q", area, c.TerminationMessagePath, c.TerminationMessagePolicy)
		}
		for _, v := range pod.Volumes {
			volume = volume || v.Name == "publisher-key" && v.EmptyDir != nil
		}
		for _, m := range c.VolumeMounts {
			if m.Name == "publisher-key" && (!publisher || m.MountPath != "/var/run/devicechain/publisher" || m.ReadOnly) {
				t.Errorf("%s mounts the publisher key: %+v", area, m)
			}
			publisher = publisher && m.Name != "publisher-key"
		}
		if publisher || volume != (area == "command-delivery") {
			t.Errorf("%s: publisher key volume %v, mount missing %v", area, volume, publisher)
		}
		mounted, listens := false, false
		for _, m := range c.VolumeMounts {
			if m.Name == "owner-enrolment" {
				mounted = m.MountPath == "/var/run/devicechain/owner" && m.ReadOnly
			}
		}
		for _, p := range c.Ports {
			listens = listens || (p.ContainerPort == 8444 && p.Name == "owner-tls")
		}
		if mounted != (owner || issuer) || listens != issuer {
			t.Errorf("%s: mounted %v, listens %v", area, mounted, listens)
		}
	}
}

func TestOwnerEnrolmentRefusesABorrowedIdentity(t *testing.T) {
	extraEnv := func(area, name string) string {
		return ownerOn + "functionalAreas:\n  " + area + ":\n    extraEnv: [{name: " + name + ", value: other}]\n"
	}
	const replaced = "extraEnv cannot replace an owner enrolment identity"
	for _, c := range []struct{ input, want string }{
		{ownerOn + "serviceAccount:\n  name: dc-devicechain-owner-command-delivery\n", "must differ from the dedicated owner account"},
		{extraEnv("user-management", "DC_OWNER_DM_ACCOUNT"), replaced},
		{extraEnv("user-management", "DC_OWNER_CD_ACCOUNT"), replaced},
		{extraEnv("command-delivery", "DC_OWNER_POD_NAME"), replaced},
	} {
		if _, err := renderWithRootKeyLookup(t, c.input, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want %q, got %v", c.want, err)
		}
	}
	if _, err := renderWithRootKeyLookup(t, extraEnv("command-delivery", "OTHER"), nil); err != nil {
		t.Errorf("another variable was refused: %v", err)
	}
}

// ownerCertificate renders the Secret and checks that owners can verify the leaf in it.
func ownerCertificate(t *testing.T, secrets map[string]string) (map[string][]byte, *x509.Certificate) {
	t.Helper()
	files, err := renderWithRootKeyLookup(t, ownerOn, secrets)
	if err != nil {
		t.Fatal(err)
	}
	objects := decodeKind[corev1.Secret](t, files[ownerTemplate], "Secret")
	if len(objects) != 1 || objects[0].Name != ownerSecret || objects[0].Type != corev1.SecretTypeTLS {
		t.Fatal("expected the one owner TLS Secret")
	}
	data := objects[0].Data
	maps := decodeKind[corev1.ConfigMap](t, files[ownerTemplate], "ConfigMap")
	if len(maps) != 1 || maps[0].Name != "dc-devicechain-owner-ca" || maps[0].Data["ca.crt"] != string(data["ca.crt"]) {
		t.Fatal("owners are not given the CA in the Secret")
	}
	pair, err := tls.X509KeyPair(data["tls.crt"], data["tls.key"])
	if err != nil {
		t.Fatal("the pair does not match")
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(data["ca.crt"])
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "user-management", Roots: roots}); err != nil {
		t.Fatal(err)
	}
	return data, leaf
}

// Owners trust this CA and the pods are not restarted together, so an upgrade keeps the pair
// until its last year.
func TestOwnerCertificateIsKeptAcrossUpgrades(t *testing.T) {
	offline, leaf := ownerCertificate(t, nil)
	renew, err := strconv.ParseInt(string(offline["renew-after"]), 10, 64)
	if left := leaf.NotAfter.Sub(time.Unix(renew, 0)); err != nil || left < 300*24*time.Hour || left > 400*24*time.Hour {
		t.Fatalf("renewed %s before the certificate ends (%v)", left, err)
	}
	if len(offline) != 4 {
		t.Fatalf("the Secret has %d keys: is the CA's private key stored?", len(offline))
	}

	live := func(change func(map[string][]byte)) map[string]string {
		data := map[string][]byte{}
		for k, v := range offline {
			data[k] = v
		}
		change(data)
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]string{ownerSecret: string(raw)}
	}
	if kept, _ := ownerCertificate(t, live(func(map[string][]byte) {})); !reflect.DeepEqual(kept, offline) {
		t.Fatal("an upgrade replaced a current pair")
	}
	for name, secrets := range map[string]map[string]string{
		"first install": {},
		"last year": live(func(d map[string][]byte) {
			d["renew-after"] = []byte(strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10))
		}),
		"no time":       live(func(d map[string][]byte) { delete(d, "renew-after") }),
		"unusable time": live(func(d map[string][]byte) { d["renew-after"] = []byte("soon") }),
		"no CA":         live(func(d map[string][]byte) { delete(d, "ca.crt") }),
		"no leaf":       live(func(d map[string][]byte) { delete(d, "tls.crt") }),
		"empty key":     live(func(d map[string][]byte) { d["tls.key"] = nil }),
	} {
		t.Run(name, func(t *testing.T) {
			made, _ := ownerCertificate(t, secrets)
			if reflect.DeepEqual(made["ca.crt"], offline["ca.crt"]) || len(made["renew-after"]) == 0 {
				t.Fatal("the pair was kept")
			}
		})
	}
}
