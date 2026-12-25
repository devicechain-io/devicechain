// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/hashicorp/terraform-exec/tfexec"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dcctl/dcdir"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/client-go/kubernetes"
)

// ingressNginxStateModule and the resource beside it are where the cluster root's OpenTofu state
// keeps the ingress-nginx release it installed.
const (
	ingressNginxStateModule = "module.ingress_nginx[0]"
	ingressNginxStateType   = "helm_release"
	ingressNginxStateName   = "ingress_nginx"
	ingressNginxAddress     = ingressNginxStateModule + "." + ingressNginxStateType + "." + ingressNginxStateName
)

// nginxStateRecord is what the cluster root's state says about the ingress-nginx release.
type nginxStateRecord struct {
	Tracked            bool
	Release, Namespace string
}

// readNginxStateRecord reads the cluster root's local state for the cluster uid. A cluster with no
// state file has none tracked; a state file that cannot be read is an error, never "not tracked".
func readNginxStateRecord(uid string) (nginxStateRecord, error) {
	dir, err := dcdir.Cluster(uid)
	if err != nil {
		return nginxStateRecord{}, err
	}
	path := filepath.Join(dir, prereqStateSubdir, assets.ClusterRootDir, "terraform.tfstate")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nginxStateRecord{}, nil
	}
	if err != nil {
		return nginxStateRecord{}, fmt.Errorf("cannot tell whether DeviceChain installed the ingress-nginx on this cluster "+
			"(reading the cluster root's state %s: %w). Nothing has been applied to ingress or the cluster prerequisites (a cluster claim or the operator namespace may already exist)", path, err)
	}
	var st struct {
		Resources []struct {
			Module    string `json:"module"`
			Mode      string `json:"mode"`
			Type      string `json:"type"`
			Name      string `json:"name"`
			Instances []struct {
				Attributes struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"attributes"`
			} `json:"instances"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return nginxStateRecord{}, fmt.Errorf("cannot tell whether DeviceChain installed the ingress-nginx on this cluster "+
			"(the cluster root's state %s is not readable: %w). Nothing has been applied to ingress or the cluster prerequisites (a cluster claim or the operator namespace may already exist)", path, err)
	}
	for _, r := range st.Resources {
		if r.Module != ingressNginxStateModule || r.Type != ingressNginxStateType || r.Name != ingressNginxStateName || r.Mode != "managed" {
			continue
		}
		rec := nginxStateRecord{Tracked: true, Release: "ingress-nginx", Namespace: ingressNginxNamespace}
		if len(r.Instances) > 0 {
			if n := r.Instances[0].Attributes.Name; n != "" {
				rec.Release = n
			}
			if n := r.Instances[0].Attributes.Namespace; n != "" {
				rec.Namespace = n
			}
		}
		return rec, nil
	}
	return nginxStateRecord{}, nil
}

// ownsIngressNginx is whether the ingress-nginx on this cluster is DeviceChain's own.
//
// 🔴 OWNERSHIP IS THE CLUSTER ROOT'S STATE, NOT A RELEASE NAME. The upstream quick start installs
// release ingress-nginx in namespace ingress-nginx, the same name and namespace this root uses, so a
// Helm release record proves nothing about who installed it. The state says whether THIS root
// created the release; the live record only corroborates it. State lacks it: not ours, whatever it
// is called, and nothing is passed, removed or refused over it. State has it but the live release
// cannot be confirmed as deployed (another Helm storage, no access, a failed, pending or
// uninstalling record): an error, because planning for it would either fail half way or act on a
// controller whose state is not what the root believes.
func ownsIngressNginx(ctx context.Context, typed kubernetes.Interface, uid string) (bool, error) {
	rec, err := readNginxStateRecord(uid)
	if err != nil {
		return false, err
	}
	if !rec.Tracked {
		return false, nil
	}
	store := storage.Init(driver.NewSecrets(typed.CoreV1().Secrets(rec.Namespace)))
	latest, err := store.Last(rec.Release)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return false, fmt.Errorf("the cluster root's state says DeviceChain installed ingress-nginx as release %s in namespace %s, but no Helm release "+
			"record of it exists there (Helm keeps releases in another storage, or it was removed outside OpenTofu). Nothing has been applied to ingress or the cluster prerequisites (a cluster claim or the operator namespace may already exist); "+
			"restore the release, or remove it from the cluster root's state, and run it again", rec.Release, rec.Namespace)
	}
	if err != nil {
		return false, fmt.Errorf("the cluster root's state says DeviceChain installed ingress-nginx, but its Helm release record cannot be "+
			"read (reading Helm history in namespace %s: %w). Nothing has been applied to ingress or the cluster prerequisites (a cluster claim or the operator namespace may already exist); fix the access and run it again", rec.Namespace, err)
	}
	status := release.StatusUnknown
	if latest.Info != nil {
		status = latest.Info.Status
	}
	if status == release.StatusDeployed {
		return true, nil
	}
	return false, fmt.Errorf("the cluster root's state says DeviceChain installed ingress-nginx as release %s in namespace %s, but its newest Helm "+
		"revision %d is not deployed (record status: %s). Nothing has been applied to ingress or the cluster prerequisites (a cluster claim or the operator namespace may already exist); finish or roll back that release, then run it again",
		rec.Release, rec.Namespace, latest.Version, status)
}

// ingressNginxFence fences the variables an install applies against the state the runner will apply
// them to. The default state file read during planning cannot see another workspace or a later
// restore, so it is asked of OpenTofu itself, at every apply attempt.
//
// It remembers what it saw. When this run took the CHECKED removal (the root tracked ingress-nginx and
// the variables remove it), an attempt that removed it and then failed (a chart download, the CNPG
// webhook) leaves the root without it: that is the removal done, in the same workspace, and the retry
// goes on. The same absence in another workspace is not that.
type ingressNginxFence struct {
	sawTracked bool
	workspace  string
}

type workspaceShower interface {
	WorkspaceShow(ctx context.Context, opts ...tfexec.WorkspaceShowOption) (string, error)
}

func (f *ingressNginxFence) check(ctx context.Context, tf stateLister, st *State, vars []string) error {
	ws := ""
	if w, ok := tf.(workspaceShower); ok {
		var err error
		if ws, err = w.WorkspaceShow(ctx); err != nil {
			return fmt.Errorf("reading the active OpenTofu workspace: %w", err)
		}
	}
	tracked, err := stateHasAddress(ctx, tf, ingressNginxAddress)
	if err != nil {
		return fmt.Errorf("checking ingress-nginx in the active OpenTofu workspace: %w", err)
	}
	keep := slices.Contains(vars, "enable_ingress_nginx=true")
	checkedRemoval := st.RemoveLegacyIngress && slices.Contains(vars, "allow_ingress_nginx_removal=true")
	switch {
	case tracked && !keep && !checkedRemoval:
		return errors.New("the active OpenTofu workspace tracks ingress-nginx, but this install did not check its removal. " +
			"Select the workspace for this install or restore its expected state, then rerun dcctl install")
	case tracked:
		if !f.sawTracked {
			f.sawTracked, f.workspace = true, ws
		} else if ws != f.workspace {
			return errors.New("the active OpenTofu workspace changed during this install. Select the workspace for this install, then rerun dcctl install")
		}
	case keep:
		return errors.New("the active OpenTofu workspace does not track the ingress-nginx release planned by this install. " +
			"Select the workspace for this install, then rerun dcctl install")
	case checkedRemoval && !(f.sawTracked && ws == f.workspace):
		return errors.New("the active OpenTofu workspace does not track the ingress-nginx release planned by this install. " +
			"Select the workspace for this install, then rerun dcctl install")
	}
	return nil
}

// checkEffectiveIngressNginxState is one check with no memory: a runner with no history.
func checkEffectiveIngressNginxState(ctx context.Context, tf stateLister, st *State, vars []string) error {
	return (&ingressNginxFence{}).check(ctx, tf, st, vars)
}
