// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
)

const censusMount = "/var/run/devicechain/claim-readiness"

type pod struct {
	Metadata struct {
		Name, Namespace   string
		UID               string
		Labels            map[string]string
		OwnerReferences   []podOwner
		DeletionTimestamp *string
	}
	Spec struct {
		NodeName            string
		ServiceAccountName  string
		Containers          []container
		InitContainers      []container
		EphemeralContainers []container
		Volumes             []struct {
			Secret    struct{ SecretName string }
			Projected struct {
				Sources []struct{ Secret struct{ Name string } }
			}
		}
	}
	Status struct {
		PodIP, Phase, Reason       string
		Conditions                 []podCondition
		ContainerStatuses          []containerState
		InitContainerStatuses      []containerState
		EphemeralContainerStatuses []containerState
	}
}

type podOwner struct {
	APIVersion, Kind, Name, UID string
	Controller                  bool
}

type podCondition struct {
	Type, Status, Reason string
}

type runningState struct{ StartedAt time.Time }

type terminatedState struct {
	ExitCode              int32
	ContainerID, Reason   string
	Message               string // command-delivery leaves its process key ID here
	StartedAt, FinishedAt time.Time
}

type containerState struct {
	RestartCount         int
	Name                 string
	ImageID, ContainerID string
	State                struct {
		Running    *runningState
		Terminated *terminatedState
		Waiting    *struct{}
	}
	LastState struct{ Terminated *terminatedState }
}

// ended is the newest container of this status that has stopped. The kubelet
// moves it to LastState when it starts the next container.
func (s containerState) ended() terminatedState {
	if s.State.Terminated != nil {
		return *s.State.Terminated
	}
	if s.LastState.Terminated != nil {
		return *s.LastState.Terminated
	}
	return terminatedState{}
}

type container struct {
	Name    string
	Image   string
	Command []string
	Env     []struct {
		Name, Value string
		ValueFrom   struct {
			SecretKeyRef struct{ Name string }
		}
	}
	EnvFrom []struct {
		SecretRef    struct{ Name string }
		ConfigMapRef struct{ Name string }
	}
}

// clusterAccess is what the census mount says now. Read it for every use: Kubernetes
// replaces the token while the pod runs.
type clusterAccess struct {
	base, namespace, token string
	ca                     []byte
}

func readCluster(dir string) (clusterAccess, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return clusterAccess{}, errors.New("in-cluster claim writer inventory unavailable")
	}
	namespace, nsErr := os.ReadFile(filepath.Join(dir, "namespace"))
	token, tokenErr := os.ReadFile(filepath.Join(dir, "token"))
	ca, caErr := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err := errors.Join(nsErr, tokenErr, caErr); err != nil {
		return clusterAccess{}, err
	}
	if len(namespace) == 0 || len(token) == 0 {
		return clusterAccess{}, errClusterCredentials
	}
	return clusterAccess{"https://" + net.JoinHostPort(host, port), strings.TrimSpace(string(namespace)), strings.TrimSpace(string(token)), ca}, nil
}

var errClusterCredentials = errors.New("invalid in-cluster claim writer inventory credentials")

func clusterClient(ca []byte) (*http.Client, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errClusterCredentials
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}, nil
}

// InClusterInventory lists the namespace with user-management's dedicated projected credential.
func InClusterInventory(instance string) Inventory {
	return clusterInventory(instance, classifyPods)
}

// InClusterIssuerInventory attests running images before readiness, including
// command-delivery while it is waiting to register its publisher.
func InClusterIssuerInventory(instance string) Inventory {
	return clusterInventory(instance, classifyIssuerPods)
}

func classifyIssuerPods(instance, configSecret, self string, catalogue *releasecatalogue.Catalogue, pods []pod) map[string][]Writer {
	return classifyWriters(instance, configSecret, self, catalogue, pods, false)
}

const censusSecretEnv = "DC_CLAIM_READINESS_CONFIG_SECRET"

// CensusConfigured reports whether the chart turned the writer census on for this pod.
func CensusConfigured() bool { return os.Getenv(censusSecretEnv) != "" }

func clusterInventory(instance string, classify func(string, string, string, *releasecatalogue.Catalogue, []pod) map[string][]Writer) Inventory {
	return func(ctx context.Context) (map[string][]Writer, error) {
		configSecret := os.Getenv(censusSecretEnv)
		if instance == "" || configSecret == "" {
			return nil, errors.New("in-cluster claim writer inventory unavailable")
		}
		pods, err := listClusterPods(ctx)
		if err != nil {
			return nil, err
		}
		return classify(instance, configSecret, os.Getenv("DC_POD_UID"), loadCatalogue(censusMount), pods), nil
	}
}

// listClusterPods lists the namespace's pods with user-management's projected census credential.
func listClusterPods(ctx context.Context) ([]pod, error) {
	access, err := readCluster(censusMount)
	if err != nil {
		return nil, err
	}
	client, err := clusterClient(access.ca)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	endpoint := access.base + "/api/v1/namespaces/" + url.PathEscape(access.namespace) + "/pods"
	return listPods(ctx, client, endpoint, access.token)
}

func listPods(ctx context.Context, client *http.Client, endpoint, token string) ([]pod, error) {
	var pods []pod
	var next string
	for {
		query := url.Values{"limit": {"200"}}
		if next != "" {
			query.Set("continue", next)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		var page struct {
			Metadata struct {
				Continue           string
				RemainingItemCount int64
			}
			Items []pod
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&page)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || err != nil || page.Items == nil ||
			(page.Metadata.Continue == "" && page.Metadata.RemainingItemCount != 0) {
			return nil, errors.New("could not list claim writer pods")
		}
		pods = append(pods, page.Items...)
		next = page.Metadata.Continue
		if next == "" {
			return pods, nil
		}
	}
}

// classifyPods names, per owner area, every pod that could write that area's store.
//
// A pod is the area's own (ExpectedArea, always probed) when its labels say so, when any of its
// containers of any kind is named after the area, or when any container or status names the
// area's catalogue repository at any digest. These are looked for in every pod, before and
// independently of the credential test, so an owner cannot leave the census by being relabelled
// or by mounting its login under a name the census has not seen. Any other pod that holds the
// shared credentials, or a Secret an owner pod reads its database user from, is a possible
// writer, unless the catalogue attests it (attestPod), or would but for its being settling
// (accountPod): then it is a workload of the candidate release that is
// not this area, and it is left out, so it is never probed and never issued
// this area's evidence token.
//
// Only an owner the catalogue attests running the area's own image may supply the store
// evidence (Trusted). Without a catalogue, the census cannot attest anything: owners are
// trusted as they always were, and nothing is cleared. A catalogue that does not attest this
// pod (self) as user-management is not this release's, and is treated as absent. A self that is
// only settling keeps it, untrusted: its own restart says nothing about the other pods.
//
// user-management is listed too, for Census.IssuerBlockers. It is never probed. Its Trusted
// means attested by the catalogue, so without one no user-management pod is trusted.
func classifyPods(instance, configSecret, self string, catalogue *releasecatalogue.Catalogue, pods []pod) map[string][]Writer {
	return classifyWriters(instance, configSecret, self, catalogue, pods, true)
}

func classifyWriters(instance, configSecret, self string, catalogue *releasecatalogue.Catalogue, pods []pod, requireReady bool) map[string][]Writer {
	type assessed struct {
		origins            map[string]bool
		attested, settling bool
	}
	assessments := make([]assessed, len(pods))
	for i, p := range pods {
		assessments[i].origins, assessments[i].attested = attestContainers(catalogue, p, requireReady)
		_, accounted, _ := accountPod(catalogue, p)
		assessments[i].settling = accounted && !assessments[i].attested
	}
	if catalogue != nil {
		i := slices.IndexFunc(pods, func(p pod) bool { return self != "" && p.Metadata.UID == self })
		if i < 0 || !assessments[i].attested && !assessments[i].settling || !assessments[i].origins[selfImage] {
			catalogue = nil
			for i := range assessments {
				assessments[i] = assessed{origins: map[string]bool{}}
			}
		}
	}
	writers := make(map[string][]Writer)
	// Both instance documents carry the shared database login. Count any pod
	// referencing them, including one using a mount copy from an older rollout.
	configName := "dci-" + instance + "-config"
	shared := func(name string) bool {
		return name != "" && (name == configSecret || name == configName || strings.HasPrefix(name, configName+"-mount-"))
	}
	for _, area := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery, controljournal.UserManagement,
		controljournal.UpdateManagement} {
		owner := func(i int) bool {
			p := pods[i]
			if p.Metadata.Labels["devicechain.io/instance"] == instance && p.Metadata.Labels["devicechain.io/functional-area"] == area {
				return true
			}
			for _, kind := range containerKinds(p) {
				if slices.ContainsFunc(kind.declared, func(c container) bool { return c.Name == area }) {
					return true
				}
			}
			return assessments[i].origins[area]
		}
		// The Secrets any owner pod reads its database user from, in any container.
		secrets := make(map[string]bool)
		for i, p := range pods {
			if !owner(i) {
				continue
			}
			for _, kind := range containerKinds(p) {
				for _, c := range kind.declared {
					for _, env := range c.Env {
						if name := env.ValueFrom.SecretKeyRef.Name; env.Name == "DC_RDB_USER" && name != "" {
							secrets[name] = true
						}
					}
				}
			}
		}
		var named, possible []Writer
		for i, p := range pods {
			if terminalPod(p) {
				continue
			}
			isOwner := owner(i)
			if !isOwner && !sharesCredentials(p, func(name string) bool { return shared(name) || secrets[name] }) {
				continue
			}
			if (assessments[i].attested || assessments[i].settling) && !isOwner {
				continue
			}
			writer := Writer{Name: p.Metadata.Name, UID: p.Metadata.UID, ExpectedArea: isOwner, Settling: assessments[i].settling, Self: self != "" && p.Metadata.UID == self,
				Trusted: isOwner && ((catalogue == nil && area != controljournal.UserManagement) ||
					(assessments[i].attested && assessments[i].origins[area]))}
			for _, status := range p.Status.ContainerStatuses {
				if status.Name == area {
					writer.ContainerID = status.ContainerID
				}
			}
			// An uncleared writer for the other store still blocks through shared
			// credentials. Never send it this area's evidence token.
			ownerArea := p.Metadata.Labels["devicechain.io/functional-area"]
			otherOwner := !isOwner && p.Metadata.Labels["devicechain.io/instance"] == instance &&
				(ownerArea == controljournal.DeviceManagement || ownerArea == controljournal.CommandDelivery) &&
				slices.ContainsFunc(p.Spec.Containers, func(c container) bool { return c.Name == ownerArea })
			if !otherOwner && p.Status.Phase == "Running" && p.Metadata.DeletionTimestamp == nil {
				writer.IP = p.Status.PodIP
			}
			if writer.ExpectedArea {
				named = append(named, writer)
			} else {
				possible = append(possible, writer)
			}
		}
		writers[area] = append(named, possible...)
	}
	return writers
}

// terminalPod is a pod that has unambiguously departed: Succeeded or Failed, not lost with its
// node or collected by the pod garbage collector, and every container it declares, of every
// kind, reported by exactly one status that has terminated. A missing or running status is not
// evidence of departure, so such a pod is counted.
func terminalPod(p pod) bool {
	if p.Status.Phase != "Succeeded" && p.Status.Phase != "Failed" || p.Status.Reason == "NodeLost" {
		return false
	}
	for _, condition := range p.Status.Conditions {
		if condition.Reason == "DeletionByPodGC" {
			return false
		}
	}
	for _, kind := range containerKinds(p) {
		if slices.ContainsFunc(kind.statuses, func(c containerState) bool { return c.State.Running != nil }) {
			return false
		}
		for _, declared := range kind.declared {
			var terminated int
			for _, status := range kind.statuses {
				if status.Name == declared.Name {
					if status.State.Terminated == nil {
						return false
					}
					terminated++
				}
			}
			if terminated != 1 {
				return false
			}
		}
	}
	return true
}

func sharesCredentials(p pod, matches func(string) bool) bool {
	for _, containers := range [][]container{p.Spec.Containers, p.Spec.InitContainers, p.Spec.EphemeralContainers} {
		for _, c := range containers {
			for _, env := range c.Env {
				if matches(env.ValueFrom.SecretKeyRef.Name) {
					return true
				}
			}
			for _, env := range c.EnvFrom {
				if matches(env.SecretRef.Name) {
					return true
				}
			}
		}
	}
	for _, volume := range p.Spec.Volumes {
		if matches(volume.Secret.SecretName) {
			return true
		}
		for _, source := range volume.Projected.Sources {
			if matches(source.Secret.Name) {
				return true
			}
		}
	}
	return false
}
