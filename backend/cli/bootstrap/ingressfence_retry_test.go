// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fenceChartDownloadFailure = `Error: Get "https://github.com/nats-io/k8s/releases/download/nats-2.15.1/nats-2.15.1.tgz": ` +
	`read tcp 10.1.0.241:52210->140.82.114.3:443: read: connection reset by peer`

// fenceTofu is a fake tofu whose cluster state follows files beside it: $0.nginx says the root tracks
// ingress-nginx, .terraform/environment is the workspace. Each scenario scripts what the FIRST apply
// does to them before it fails; every apply is counted in $0.applies.
func fenceTofu(t *testing.T, firstApply string) (bin string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX fake tofu")
	}
	dir := t.TempDir()
	bin = filepath.Join(dir, "tofu")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("KUBECONFIG", kubeFixture(t, dir, "kubeconfig", testKubeContext, map[string]string{testKubeContext: "unused.invalid"}))
	script := `#!/bin/sh
case "$1" in
  version) echo '{"terraform_version":"1.8.0","platform":"linux_amd64","provider_selections":{}}' ;;
  init) mkdir -p .terraform; echo default > .terraform/environment ;;
  workspace) cat .terraform/environment ;;
  show)
    case "$*" in *traefik-check.tfplan*) echo '{"format_version":"1.2","terraform_version":"1.8.0"}'; exit ;; esac
    namespace='{"address":"module.namespace","resources":[{"address":"module.namespace.kubernetes_namespace_v1.this[0]"}]}'
    traefik='{"address":"module.traefik[0]","resources":[{"address":"module.traefik[0].helm_release.traefik"}]}'
    nginx='{"address":"module.ingress_nginx[0]","resources":[{"address":"module.ingress_nginx[0].helm_release.ingress_nginx"}]}'
    modules="$namespace,$traefik"
    [ -f "$0.nginx" ] && modules="$modules,$nginx"
    printf '{"format_version":"1.0","values":{"root_module":{"child_modules":[%s]}}}\n' "$modules"
    ;;
  plan)
    for arg in "$@"; do case "$arg" in -out=*) : > "${arg#-out=}" ;; esac; done
    ;;
  apply)
    echo x >> "$0.applies"
    if [ "$(wc -l < "$0.applies")" = 1 ]; then
      ` + firstApply + `
    fi
    echo "second attempt ran" >&2; exit 1
    ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func applyCount(t *testing.T, bin string) int {
	t.Helper()
	b, err := os.ReadFile(bin + ".applies")
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "x")
}

// runFencedApply drives the real apply with the variables of a plain install of a cluster with a
// tracked ingress-nginx (tracked true) or of one this run removes under the checked flag.
func runFencedApply(t *testing.T, bin string, tracked, removal bool) error {
	t.Helper()
	inHome(t)
	writeClusterState(t, testClusterUID, nginxStateJSON(false, "", ""))
	if tracked {
		if err := os.WriteFile(bin+".nginx", nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prevSleep, prevWait := chartDownloadSleep, waitForCNPGAdmission
	chartDownloadSleep = func(context.Context, time.Duration) error { return nil }
	waitForCNPGAdmission = func(context.Context, string, time.Duration) error { return nil }
	t.Cleanup(func() { chartDownloadSleep, waitForCNPGAdmission = prevSleep, prevWait })

	st := &State{KubeContext: testKubeContext, RemoveLegacyIngress: removal, ClusterUID: testClusterUID}
	vars := []string{"enable_ingress_nginx=false"}
	if removal {
		vars = append(vars, "allow_ingress_nginx_removal=true")
	} else {
		vars = append(vars, "ingress_nginx_is_foreign=true")
	}
	tf, err := prepareClusterPrereqs(t.Context(), st, vars)
	if err != nil {
		return err
	}
	_, err = applyClusterPrereqs(t.Context(), st, tf, vars, infraNamespace)
	return err
}

// 🔴 EVERY APPLY ATTEMPT IS CHECKED, not only the first: a chart-download retry and the CloudNativePG
// retry each launch another apply. A state restored during the backoff must not reach the second one;
// and a removal this run took, which an attempt completed before failing, must not be refused as if
// the state had been swapped under it.
func TestEveryApplyAttemptChecksTheEffectiveIngressNginxState(t *testing.T) {
	removeNginx := `rm -f "$0.nginx"`
	cnpg := `echo '` + realThroughHelm + `' >&2; exit 1`
	chart := `echo '` + fenceChartDownloadFailure + `' >&2; exit 1`
	t.Run("chart-download retry: state restored during the backoff is refused before the second apply", func(t *testing.T) {
		bin := fenceTofu(t, `touch "$0.nginx"; `+chart)
		err := runFencedApply(t, bin, false, false)
		if err == nil || !strings.Contains(err.Error(), "active OpenTofu workspace tracks ingress-nginx") {
			t.Errorf("err = %v, want the active-workspace refusal", err)
		}
		if n := applyCount(t, bin); n != 1 {
			t.Errorf("%d apply(s) ran, want the first only", n)
		}
	})
	t.Run("chart-download retry: a removal this run completed goes on", func(t *testing.T) {
		bin := fenceTofu(t, removeNginx+`; `+chart)
		err := runFencedApply(t, bin, true, true)
		if n := applyCount(t, bin); n != 2 || err == nil || !strings.Contains(err.Error(), "second attempt ran") {
			t.Errorf("applies = %d, err = %v: the retry after a completed removal did not run", n, err)
		}
	})
	t.Run("CNPG retry: a removal this run completed goes on", func(t *testing.T) {
		bin := fenceTofu(t, removeNginx+`; `+cnpg)
		err := runFencedApply(t, bin, true, true)
		if n := applyCount(t, bin); n != 2 || err == nil || !strings.Contains(err.Error(), "second attempt ran") {
			t.Errorf("applies = %d, err = %v: the retry after a completed removal did not run", n, err)
		}
	})
	t.Run("CNPG retry: a different workspace is refused", func(t *testing.T) {
		bin := fenceTofu(t, removeNginx+`; echo other > .terraform/environment; `+cnpg)
		err := runFencedApply(t, bin, true, true)
		if n := applyCount(t, bin); n != 1 || err == nil || !strings.Contains(err.Error(), "workspace") {
			t.Errorf("applies = %d, err = %v: the retry in another workspace was not refused", n, err)
		}
	})
	t.Run("CNPG retry: state restored for a foreign plan is refused", func(t *testing.T) {
		bin := fenceTofu(t, `touch "$0.nginx"; `+cnpg)
		err := runFencedApply(t, bin, false, false)
		if n := applyCount(t, bin); n != 1 || err == nil || !strings.Contains(err.Error(), "tracks ingress-nginx") {
			t.Errorf("applies = %d, err = %v", n, err)
		}
	})
}
