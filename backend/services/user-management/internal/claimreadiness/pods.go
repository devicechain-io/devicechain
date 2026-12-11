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

	"github.com/devicechain-io/dc-microservice/controljournal"
)

const censusMount = "/var/run/devicechain/claim-readiness"

type pod struct {
	Metadata struct {
		Name              string
		UID               string
		Labels            map[string]string
		DeletionTimestamp *string
	}
	Spec struct {
		Containers     []container
		InitContainers []container
		Volumes        []struct {
			Secret    struct{ SecretName string }
			Projected struct {
				Sources []struct{ Secret struct{ Name string } }
			}
		}
	}
	Status struct {
		PodIP, Phase, Reason       string
		Conditions                 []struct{ Reason string }
		ContainerStatuses          []containerState
		InitContainerStatuses      []containerState
		EphemeralContainerStatuses []containerState
	}
}

type containerState struct {
	State struct{ Running *struct{} }
}

type container struct {
	Env []struct {
		Name      string
		ValueFrom struct {
			SecretKeyRef struct{ Name string }
		}
	}
	EnvFrom []struct {
		SecretRef struct{ Name string }
	}
}

// InClusterInventory lists the instance's writer pods with the credential mounted at censusMount.
// The chart does not mount one in this release: granting pod list to the release's shared
// ServiceAccount would widen every workload's access, so the census waits for a dedicated
// user-management account. Until then every call fails and each area reports
// WRITER_INVENTORY_UNAVAILABLE, which keeps the tenant not ready.
func InClusterInventory(instance string) Inventory {
	return func(ctx context.Context) (map[string][]Writer, error) {
		host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
		if host == "" || port == "" || instance == "" {
			return nil, errors.New("in-cluster claim writer inventory unavailable")
		}
		namespace, nsErr := os.ReadFile(filepath.Join(censusMount, "namespace"))
		token, tokenErr := os.ReadFile(filepath.Join(censusMount, "token"))
		cert, caErr := os.ReadFile(filepath.Join(censusMount, "ca.crt"))
		roots := x509.NewCertPool()
		if err := errors.Join(nsErr, tokenErr, caErr); err != nil {
			return nil, err
		}
		if len(namespace) == 0 || len(token) == 0 || !roots.AppendCertsFromPEM(cert) {
			return nil, errors.New("invalid in-cluster claim writer inventory credentials")
		}
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		endpoint := "https://" + net.JoinHostPort(host, port) + "/api/v1/namespaces/" +
			url.PathEscape(strings.TrimSpace(string(namespace))) + "/pods"
		pods, err := listPods(ctx, client, endpoint, strings.TrimSpace(string(token)))
		return classifyPods(instance, pods), err
	}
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
			Metadata struct{ Continue string }
			Items    []pod
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&page)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || err != nil {
			return nil, errors.New("could not list claim writer pods")
		}
		pods = append(pods, page.Items...)
		next = page.Metadata.Continue
		if next == "" {
			return pods, nil
		}
	}
}

func classifyPods(instance string, pods []pod) map[string][]Writer {
	writers := make(map[string][]Writer)
	for _, area := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery} {
		isArea := func(p pod) bool {
			return p.Metadata.Labels["devicechain.io/instance"] == instance &&
				p.Metadata.Labels["devicechain.io/functional-area"] == area
		}
		secrets := make(map[string]bool)
		for _, p := range pods {
			if isArea(p) {
				for _, c := range p.Spec.Containers {
					for _, env := range c.Env {
						if name := env.ValueFrom.SecretKeyRef.Name; env.Name == "DC_RDB_USER" && name != "" {
							secrets[name] = true
						}
					}
				}
			}
		}
		for _, p := range pods {
			if terminalPod(p) {
				continue
			}
			if isArea(p) || sharesCredentials(p, secrets) {
				writer := Writer{Name: p.Metadata.Name, UID: p.Metadata.UID}
				if p.Status.Phase == "Running" && p.Metadata.DeletionTimestamp == nil {
					writer.IP = p.Status.PodIP
				}
				writers[area] = append(writers[area], writer)
			}
		}
	}
	return writers
}

func terminalPod(p pod) bool {
	if p.Status.Phase != "Succeeded" && p.Status.Phase != "Failed" || p.Status.Reason == "NodeLost" {
		return false
	}
	for _, condition := range p.Status.Conditions {
		if condition.Reason == "DeletionByPodGC" {
			return false
		}
	}
	states := slices.Concat(p.Status.ContainerStatuses, p.Status.InitContainerStatuses, p.Status.EphemeralContainerStatuses)
	return !slices.ContainsFunc(states, func(c containerState) bool { return c.State.Running != nil })
}

func sharesCredentials(p pod, secrets map[string]bool) bool {
	for _, containers := range [][]container{p.Spec.Containers, p.Spec.InitContainers} {
		for _, c := range containers {
			for _, env := range c.Env {
				if secrets[env.ValueFrom.SecretKeyRef.Name] {
					return true
				}
			}
			for _, env := range c.EnvFrom {
				if secrets[env.SecretRef.Name] {
					return true
				}
			}
		}
	}
	for _, volume := range p.Spec.Volumes {
		if secrets[volume.Secret.SecretName] {
			return true
		}
		for _, source := range volume.Projected.Sources {
			if secrets[source.Secret.Name] {
				return true
			}
		}
	}
	return false
}
