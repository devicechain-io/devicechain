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
	"sort"
	"strings"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dcctl/dcdir"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ingressNginxStateModule and the resource beside it are where the cluster root's OpenTofu state
// keeps the ingress-nginx release it installed.
const (
	ingressNginxStateModule = "module.ingress_nginx[0]"
	ingressNginxStateType   = "helm_release"
	ingressNginxStateName   = "ingress_nginx"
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
			"(reading the cluster root's state %s: %w). Nothing has been changed", path, err)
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
			"(the cluster root's state %s is not readable: %w). Nothing has been changed", path, err)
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
	list, err := typed.CoreV1().Secrets(rec.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "owner=helm,name=" + rec.Release})
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("the cluster root's state says DeviceChain installed ingress-nginx, but its Helm release record cannot be "+
			"read (listing Helm release records in namespace %s: %w). Nothing has been changed; fix the access and run it again", rec.Namespace, err)
	}
	var statuses []string
	for _, s := range list.Items {
		if s.Labels["status"] == "deployed" {
			return true, nil
		}
		statuses = append(statuses, s.Labels["status"])
	}
	if len(statuses) == 0 {
		return false, fmt.Errorf("the cluster root's state says DeviceChain installed ingress-nginx as release %s in namespace %s, but no Helm release "+
			"record of it exists there (Helm keeps releases in another storage, or it was removed outside OpenTofu). Nothing has been changed; "+
			"restore the release, or remove it from the cluster root's state, and run it again", rec.Release, rec.Namespace)
	}
	sort.Strings(statuses)
	return false, fmt.Errorf("the cluster root's state says DeviceChain installed ingress-nginx as release %s in namespace %s, but its Helm release "+
		"is not deployed (record status: %s). Nothing has been changed; finish or roll back that release, then run it again",
		rec.Release, rec.Namespace, strings.Join(statuses, ", "))
}
