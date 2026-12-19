// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dcctl/dcdir"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

// nginxStateJSON is a cluster root state that tracks (or not) the ingress-nginx release.
func nginxStateJSON(tracked bool, name, ns string) string {
	if !tracked {
		return `{"version":4,"resources":[{"module":"module.traefik[0]","mode":"managed","type":"helm_release","name":"traefik","instances":[{"attributes":{"name":"traefik","namespace":"traefik"}}]}]}`
	}
	return `{"version":4,"resources":[{"module":"module.ingress_nginx[0]","mode":"managed","type":"helm_release","name":"ingress_nginx",` +
		`"instances":[{"attributes":{"name":"` + name + `","namespace":"` + ns + `"}}]}]}`
}

// inHome points the home directory at a fresh one, so the cluster state dcctl reads is the test's.
func inHome(t *testing.T) {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
}

// writeClusterState puts the cluster root's tfstate where dcctl keeps it for the cluster uid.
func writeClusterState(t *testing.T, uid, body string) {
	t.Helper()
	dir, err := dcdir.Cluster(uid)
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, prereqStateSubdir, assets.ClusterRootDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "terraform.tfstate"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func helmRecord(name, ns, status string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "sh.helm.release.v1." + name + ".v1",
		Labels: map[string]string{"owner": "helm", "name": name, "status": status}}}
}

func TestIngressNginxIsDcctlsOnlyWhenTheClusterRootsStateTracksIt(t *testing.T) {
	const uid = "uid-1"
	own := func(t *testing.T, state string, objs ...runtime.Object) (bool, error) {
		t.Helper()
		inHome(t)
		if state != "" {
			writeClusterState(t, uid, state)
		}
		return ownsIngressNginx(context.Background(), fake.NewSimpleClientset(objs...), uid)
	}

	t.Run("state tracks it and the live release is deployed: ours", func(t *testing.T) {
		got, err := own(t, nginxStateJSON(true, "ingress-nginx", "ingress-nginx"), helmRecord("ingress-nginx", "ingress-nginx", "deployed"))
		if err != nil || !got {
			t.Fatalf("got=%v err=%v", got, err)
		}
	})
	t.Run("a same-named release the state does not track is not ours, whatever its name", func(t *testing.T) {
		for name, state := range map[string]string{"no state file": "", "state without it": nginxStateJSON(false, "", "")} {
			got, err := own(t, state, helmRecord("ingress-nginx", "ingress-nginx", "deployed"))
			if err != nil || got {
				t.Errorf("%s: got=%v err=%v, want foreign and no refusal", name, got, err)
			}
		}
	})
	t.Run("a foreign controller is never probed", func(t *testing.T) {
		inHome(t)
		c := fake.NewSimpleClientset()
		if got, err := ownsIngressNginx(context.Background(), c, uid); err != nil || got {
			t.Fatalf("got=%v err=%v", got, err)
		}
		if len(c.Actions()) != 0 {
			t.Errorf("the cluster was read for a controller the state does not track: %v", c.Actions())
		}
	})
	t.Run("state tracks it but the live release cannot be confirmed: refuse and say why", func(t *testing.T) {
		tracked := nginxStateJSON(true, "ingress-nginx", "ingress-nginx")
		for name, c := range map[string]struct {
			objs []runtime.Object
			want string
		}{
			"no Secret record (other Helm storage)": {nil, "Helm release record"},
			"failed":                                {[]runtime.Object{helmRecord("ingress-nginx", "ingress-nginx", "failed")}, "failed"},
			"pending-install":                       {[]runtime.Object{helmRecord("ingress-nginx", "ingress-nginx", "pending-install")}, "pending-install"},
			"uninstalling":                          {[]runtime.Object{helmRecord("ingress-nginx", "ingress-nginx", "uninstalling")}, "uninstalling"},
		} {
			got, err := own(t, tracked, c.objs...)
			if err == nil || got || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "Nothing has been changed") {
				t.Errorf("%s: got=%v err=%v", name, got, err)
			}
		}
	})
	t.Run("the state's own release name and namespace are used", func(t *testing.T) {
		got, err := own(t, nginxStateJSON(true, "edge", "edge-ns"), helmRecord("edge", "edge-ns", "deployed"))
		if err != nil || !got {
			t.Fatalf("got=%v err=%v", got, err)
		}
	})
	t.Run("a state that cannot be read is refused, not guessed", func(t *testing.T) {
		if _, err := own(t, "{not json"); err == nil {
			t.Error("an unreadable state was read as 'not tracked'")
		}
	})
}
