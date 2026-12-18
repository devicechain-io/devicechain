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
	Name string
	Env  []struct {
		Name      string
		ValueFrom struct {
			SecretKeyRef struct{ Name string }
		}
	}
	EnvFrom []struct {
		SecretRef struct{ Name string }
	}
}

// InClusterInventory lists the namespace with user-management's dedicated projected credential.
func InClusterInventory(instance string) Inventory {
	return func(ctx context.Context) (map[string][]Writer, error) {
		host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
		configSecret := os.Getenv("DC_CLAIM_READINESS_CONFIG_SECRET")
		if host == "" || port == "" || instance == "" || configSecret == "" {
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
		if err != nil {
			return nil, err
		}
		return classifyPods(instance, configSecret, pods), nil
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

func classifyPods(instance, configSecret string, pods []pod) map[string][]Writer {
	writers := make(map[string][]Writer)
	// Both instance documents carry the shared database login. Count any pod
	// referencing them, including one using a mount copy from an older rollout.
	configName := "dci-" + instance + "-config"
	shared := func(name string) bool {
		return name != "" && (name == configSecret || name == configName || strings.HasPrefix(name, configName+"-mount-"))
	}
	isArea := func(p pod, area string) bool {
		return p.Metadata.Labels["devicechain.io/instance"] == instance &&
			p.Metadata.Labels["devicechain.io/functional-area"] == area
	}
	for _, area := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery} {
		secrets := make(map[string]bool)
		for _, p := range pods {
			if isArea(p, area) {
				for _, c := range p.Spec.Containers {
					for _, env := range c.Env {
						if name := env.ValueFrom.SecretKeyRef.Name; env.Name == "DC_RDB_USER" && name != "" {
							secrets[name] = true
						}
					}
				}
			}
		}
		var named, possible []Writer
		for _, p := range pods {
			if terminalPod(p) {
				continue
			}
			if isArea(p, area) || sharesCredentials(p, func(name string) bool { return shared(name) || secrets[name] }) {
				writer := Writer{Name: p.Metadata.Name, UID: p.Metadata.UID, ExpectedArea: isArea(p, area) ||
					slices.ContainsFunc(p.Spec.Containers, func(c container) bool { return c.Name == area })}
				owner := p.Metadata.Labels["devicechain.io/functional-area"]
				otherOwner := !writer.ExpectedArea &&
					(owner == controljournal.DeviceManagement || owner == controljournal.CommandDelivery) &&
					isArea(p, owner) && slices.ContainsFunc(p.Spec.Containers, func(c container) bool { return c.Name == owner })
				// A known writer for the other store still blocks readiness through
				// shared credentials. Keep it in the census without a probe target.
				if !otherOwner && p.Status.Phase == "Running" && p.Metadata.DeletionTimestamp == nil {
					writer.IP = p.Status.PodIP
				}
				if writer.ExpectedArea {
					named = append(named, writer)
				} else {
					possible = append(possible, writer)
				}
			}
		}
		writers[area] = append(named, possible...)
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
