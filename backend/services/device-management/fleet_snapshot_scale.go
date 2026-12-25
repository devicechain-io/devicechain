// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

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
	"regexp"
	"strings"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
)

// SnapshotScaleCensus is nil unless this replica opted in (model.EnvSnapshotScalePreview).
var SnapshotScaleCensus *core.PeriodicTask

// snapshotScaleMount is where the chart projects the census's own credential
// (fleetSnapshotScalePreview): a token for a ServiceAccount that may only list pods, the
// cluster CA and the namespace.
const snapshotScaleMount = "/var/run/devicechain/snapshot-scale"

// configureSnapshotScalePreview reads the opt-in before the bulk-change driver is built,
// so the driver picks up the scale pacer's cadence. A bad value refuses to start. An
// opted-in replica without its credential still starts: its census fails every read and
// activation stays closed.
func configureSnapshotScalePreview(api *model.Api, getenv func(string) string) error {
	if err := api.ConfigureFleetStriping(getenv); err != nil {
		return err
	}
	enabled, err := model.SnapshotScalePreviewEnabled(getenv)
	if err != nil || !enabled {
		return err
	}
	api.EnableSnapshotScalePreview(getenv("DC_POD_UID"), inClusterSnapshotScaleInventory(getenv, snapshotScaleMount))
	return nil
}

func initSnapshotScaleCensus() error {
	if !Api.SnapshotScalePreview() {
		return nil
	}
	SnapshotScaleCensus = core.NewPeriodicTask(Microservice.FunctionalArea, "fleet-snapshot-scale-census",
		model.SnapshotScaleCensusPeriod, Api.RunSnapshotScaleCensus, core.NewNoOpLifecycleCallbacks(),
		Microservice.NewPeriodicTaskMetrics("fleet_snapshot_scale_census"), core.WithImmediateFirstPass())
	return SnapshotScaleCensus.Initialize(context.Background())
}

type scaleContainerSpec struct {
	Name, Image string
	Env         []struct{ Name, Value string }
	// RestartPolicy is set only on an init container; "Always" makes it a sidecar that
	// runs beside the pod's containers for the pod's whole life.
	RestartPolicy string
}

type scaleContainerStatus struct{ Name, ImageID string }

type scalePod struct {
	Metadata struct {
		UID    string
		Labels map[string]string
	}
	Spec struct {
		Containers     []scaleContainerSpec
		InitContainers []scaleContainerSpec
	}
	Status struct {
		Phase                 string
		ContainerStatuses     []scaleContainerStatus
		InitContainerStatuses []scaleContainerStatus
	}
}

// A device-management image under any registry, by tag or by digest.
var dmImage = regexp.MustCompile(`(^|/)device-management([:@]|$)`)

// scalePods keeps every pod that runs device-management code, whatever its release: by its
// area label, its container's name or its image. A pod matched by any one of the three is
// counted, so a predecessor that names itself differently is still seen. Every matching
// container of a pod, a sidecar init container included, is its own entry (with the pod's
// UID), so a second device-management writer of another build, or without the opt-in, is
// judged like any other.
func scalePods(pods []scalePod) []model.SnapshotScalePod {
	var out []model.SnapshotScalePod
	for _, p := range pods {
		area := p.Metadata.Labels["devicechain.io/functional-area"] == "device-management"
		running := append([]scaleContainerSpec(nil), p.Spec.Containers...)
		for _, c := range p.Spec.InitContainers {
			if c.RestartPolicy == "Always" {
				running = append(running, c)
			}
		}
		statuses := append(append([]scaleContainerStatus(nil), p.Status.ContainerStatuses...), p.Status.InitContainerStatuses...)
		var matched []int
		for i, c := range running {
			if c.Name == "device-management" || dmImage.MatchString(c.Image) {
				matched = append(matched, i)
			}
		}
		if !area && len(matched) == 0 {
			continue
		}
		if len(matched) == 0 {
			matched = []int{-1}
			if len(running) > 0 {
				matched[0] = 0
			}
		}
		for _, at := range matched {
			out = append(out, scaleContainer(p, running, statuses, at))
		}
	}
	return out
}

// scaleContainer is the census entry for running[at] of pod p (at < 0: a labelled pod with
// no containers, which can never be clean).
func scaleContainer(p scalePod, running []scaleContainerSpec, statuses []scaleContainerStatus, at int) model.SnapshotScalePod {
	var image, name string
	var optedIn bool
	if at >= 0 {
		c := running[at]
		image, name = c.Image, c.Name
		// The chart sets the opt-in as a literal value. Anything else (absent,
		// "false", a reference the census cannot read) counts as not opted in.
		for _, e := range c.Env {
			if e.Name == model.EnvSnapshotScalePreview {
				optedIn = e.Value == "true"
			}
		}
	}
	pod := model.SnapshotScalePod{UID: p.Metadata.UID, Image: image, OptedIn: optedIn,
		Finished: p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed"}
	for _, s := range statuses {
		if s.Name == name {
			pod.ImageID = s.ImageID
		}
	}
	return pod
}

func inClusterSnapshotScaleInventory(getenv func(string) string, mount string) model.SnapshotScaleInventory {
	return func(ctx context.Context) ([]model.SnapshotScalePod, error) {
		host, port := getenv("KUBERNETES_SERVICE_HOST"), getenv("KUBERNETES_SERVICE_PORT")
		if host == "" || port == "" {
			return nil, errors.New("snapshot scale census: not running in a cluster")
		}
		namespace, nsErr := os.ReadFile(filepath.Join(mount, "namespace"))
		token, tokenErr := os.ReadFile(filepath.Join(mount, "token"))
		cert, caErr := os.ReadFile(filepath.Join(mount, "ca.crt"))
		if err := errors.Join(nsErr, tokenErr, caErr); err != nil {
			return nil, err
		}
		roots := x509.NewCertPool()
		if len(namespace) == 0 || len(token) == 0 || !roots.AppendCertsFromPEM(cert) {
			return nil, errors.New("snapshot scale census: invalid inventory credential")
		}
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		endpoint := "https://" + net.JoinHostPort(host, port) + "/api/v1/namespaces/" +
			url.PathEscape(strings.TrimSpace(string(namespace))) + "/pods"
		pods, err := listScalePods(ctx, client, endpoint, strings.TrimSpace(string(token)))
		if err != nil {
			return nil, err
		}
		return scalePods(pods), nil
	}
}

// listScalePods reads every page. A partial list is an error, never a smaller census.
func listScalePods(ctx context.Context, client *http.Client, endpoint, token string) ([]scalePod, error) {
	var pods []scalePod
	var next string
	for {
		query := url.Values{"limit": {"500"}}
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
			Items []scalePod
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&page)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || err != nil || page.Items == nil ||
			(page.Metadata.Continue == "" && page.Metadata.RemainingItemCount != 0) {
			return nil, errors.New("snapshot scale census: could not list the namespace's pods")
		}
		pods = append(pods, page.Items...)
		next = page.Metadata.Continue
		if next == "" {
			return pods, nil
		}
	}
}
