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

type scalePod struct {
	Metadata struct {
		UID    string
		Labels map[string]string
	}
	Spec struct {
		Containers []struct{ Name, Image string }
	}
	Status struct {
		Phase             string
		ContainerStatuses []struct{ Name, ImageID string }
	}
}

// A device-management image under any registry, by tag or by digest.
var dmImage = regexp.MustCompile(`(^|/)device-management([:@]|$)`)

// scalePods keeps every pod that runs device-management code, whatever its release: by its
// area label, its container's name or its image. A pod matched by any one of the three is
// counted, so a predecessor that names itself differently is still seen.
func scalePods(pods []scalePod) []model.SnapshotScalePod {
	var out []model.SnapshotScalePod
	for _, p := range pods {
		area := p.Metadata.Labels["devicechain.io/functional-area"] == "device-management"
		var image, name string
		for _, c := range p.Spec.Containers {
			if c.Name == "device-management" || dmImage.MatchString(c.Image) {
				image, name = c.Image, c.Name
				break
			}
		}
		if !area && name == "" {
			continue
		}
		if name == "" && len(p.Spec.Containers) > 0 {
			image, name = p.Spec.Containers[0].Image, p.Spec.Containers[0].Name
		}
		pod := model.SnapshotScalePod{UID: p.Metadata.UID, Image: image,
			Finished: p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed"}
		for _, s := range p.Status.ContainerStatuses {
			if s.Name == name {
				pod.ImageID = s.ImageID
			}
		}
		out = append(out, pod)
	}
	return out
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
