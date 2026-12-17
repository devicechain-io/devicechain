// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
	"github.com/stretchr/testify/require"
)

const testRegistry = "ghcr.io/devicechain-io"

func testDigest(s string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s))) }

// testCatalogue is a release whose images are named after the areas, as a release's are.
func testCatalogue(release string) *releasecatalogue.Catalogue {
	c := releasecatalogue.Catalogue{Schema: releasecatalogue.Schema, Release: release, ManifestDigest: testDigest(release),
		Registry: testRegistry}
	for _, name := range []string{"command-delivery", "device-management", "event-management", "user-management"} {
		c.Images = append(c.Images, releasecatalogue.Image{Name: name, Repository: name, Digest: testDigest(release + name),
			Children: []releasecatalogue.Child{
				{Platform: "linux/amd64", Digest: testDigest(release + name + "/amd64")},
				{Platform: "linux/arm64", Digest: testDigest(release + name + "/arm64")},
			}})
	}
	raw, err := releasecatalogue.Encode(c)
	if err != nil {
		panic(err)
	}
	decoded, err := releasecatalogue.Decode(raw)
	if err != nil {
		panic(err)
	}
	return &decoded
}

func imageOf(c *releasecatalogue.Catalogue, name string) releasecatalogue.Image {
	i := slices.IndexFunc(c.Images, func(image releasecatalogue.Image) bool { return image.Name == name })
	return c.Images[i]
}

// pinned is the reference dcctl renders for a catalogue image.
func pinned(c *releasecatalogue.Catalogue, name string) string {
	image := imageOf(c, name)
	return c.Registry + "/" + image.Repository + ":" + c.Release + "@" + image.Digest
}

// runtimeID is what containerd reports for a container started from the platform child.
func runtimeID(c *releasecatalogue.Catalogue, name string) string {
	image := imageOf(c, name)
	return c.Registry + "/" + image.Repository + "@" + image.Children[0].Digest
}

// releasePod is a running pod of the instance, holding the shared instance document, whose one
// container runs area's image from the catalogue.
func releasePod(c *releasecatalogue.Catalogue, name, area string) pod {
	var p pod
	p.Metadata.Name, p.Metadata.UID = name, name+"-uid"
	p.Metadata.Labels = map[string]string{"devicechain.io/instance": "acme", "devicechain.io/functional-area": area}
	p.Spec.Containers = []container{{Name: area, Image: pinned(c, area)}}
	if err := json.Unmarshal([]byte(`[{"secret":{"secretName":"dci-acme-config"}}]`), &p.Spec.Volumes); err != nil {
		panic(err)
	}
	p.Status.Phase, p.Status.PodIP = "Running", "10.0.0.1"
	status := containerState{Name: area, ImageID: runtimeID(c, area)}
	status.State.Running = &struct{}{}
	p.Status.ContainerStatuses = []containerState{status}
	return p
}

func writerNames(writers []Writer) []string {
	names := []string{}
	for _, w := range writers {
		names = append(names, w.Name)
	}
	return names
}

func TestCatalogueClearsOnlyFullyAttestedNonOwnerPods(t *testing.T) {
	c := testCatalogue("v2.0.0")
	dm, cd := releasePod(c, "dm", "device-management"), releasePod(c, "cd", "command-delivery")

	healthy := releasePod(c, "em", "event-management")
	// A pull by the index digest is what containerd records too.
	healthy.Status.ContainerStatuses[0].ImageID = testRegistry + "/event-management@" + imageOf(c, "event-management").Digest
	writers := classifyPods("acme", "", c, []pod{dm, cd, healthy})
	require.Equal(t, []string{"dm"}, writerNames(writers[controljournal.DeviceManagement]))
	require.Equal(t, []string{"cd"}, writerNames(writers[controljournal.CommandDelivery]))

	// Without a catalogue every holder of the shared document is a possible writer of both
	// areas, as before, the other owner included.
	writers = classifyPods("acme", "", nil, []pod{dm, cd, healthy})
	require.Equal(t, []string{"dm", "cd", "em"}, writerNames(writers[controljournal.DeviceManagement]))
	require.Equal(t, []string{"cd", "dm", "em"}, writerNames(writers[controljournal.CommandDelivery]))

	running := func(name, imageID string) containerState {
		s := containerState{Name: name, ImageID: imageID}
		s.State.Running = &struct{}{}
		return s
	}
	for name, plant := range map[string]func(p *pod){
		"another release's image": func(p *pod) {
			other := testCatalogue("v1.18.0")
			p.Spec.Containers[0].Image = pinned(other, "event-management")
			p.Status.ContainerStatuses[0].ImageID = runtimeID(other, "event-management")
		},
		"a mutable tag": func(p *pod) { p.Spec.Containers[0].Image = testRegistry + "/event-management:v2.0.0" },
		"declared by a child digest": func(p *pod) {
			p.Spec.Containers[0].Image = testRegistry + "/event-management@" + imageOf(c, "event-management").Children[0].Digest
		},
		"another registry": func(p *pod) {
			p.Spec.Containers[0].Image = "registry.example/event-management:v2.0.0@" + imageOf(c, "event-management").Digest
		},
		"runtime ID without a repository": func(p *pod) { p.Status.ContainerStatuses[0].ImageID = testDigest("config") },
		"runtime child of an unrelated image": func(p *pod) {
			p.Status.ContainerStatuses[0].ImageID = runtimeID(c, "user-management")
		},
		"runtime ID unknown yet": func(p *pod) { p.Status.ContainerStatuses[0].ImageID = "" },
		"an unknown sidecar": func(p *pod) {
			p.Spec.Containers = append(p.Spec.Containers, container{Name: "proxy", Image: "docker.io/library/envoy:1@" + testDigest("envoy")})
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, running("proxy", "docker.io/library/envoy@"+testDigest("envoy")))
		},
		"a second approved container with no status": func(p *pod) {
			p.Spec.Containers = append(p.Spec.Containers, container{Name: "helper", Image: pinned(c, "user-management")})
		},
		"a duplicated status": func(p *pod) {
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, p.Status.ContainerStatuses[0])
		},
		"a status the spec does not declare": func(p *pod) {
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, running("ghost", runtimeID(c, "event-management")))
		},
		"missing status": func(p *pod) { p.Status.ContainerStatuses = nil },
		"waiting":        func(p *pod) { p.Status.ContainerStatuses[0].State.Running = nil },
		"terminating": func(p *pod) {
			deleted := "2026-12-16T12:00:00Z"
			p.Metadata.DeletionTimestamp = &deleted
		},
		"pending":   func(p *pod) { p.Status.Phase = "Pending" },
		"no pod IP": func(p *pod) { p.Status.PodIP = "" },
		"failed init container": func(p *pod) {
			p.Spec.InitContainers = []container{{Name: "init", Image: pinned(c, "event-management")}}
			s := containerState{Name: "init", ImageID: runtimeID(c, "event-management")}
			s.State.Terminated = &struct{ ExitCode int32 }{ExitCode: 1}
			p.Status.InitContainerStatuses = []containerState{s}
		},
		"unknown init container": func(p *pod) {
			p.Spec.InitContainers = []container{{Name: "init", Image: "docker.io/library/busybox:1"}}
			s := containerState{Name: "init", ImageID: "docker.io/library/busybox@" + testDigest("busybox")}
			s.State.Terminated = &struct{ ExitCode int32 }{}
			p.Status.InitContainerStatuses = []containerState{s}
		},
		"an ephemeral debug container": func(p *pod) {
			p.Spec.EphemeralContainers = []container{{Name: "debug", Image: "docker.io/library/busybox:1"}}
			p.Status.EphemeralContainerStatuses = []containerState{running("debug", "docker.io/library/busybox@"+testDigest("busybox"))}
		},
		"an ephemeral container with no status": func(p *pod) {
			p.Spec.EphemeralContainers = []container{{Name: "debug", Image: pinned(c, "event-management")}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			planted := releasePod(c, "em", "event-management")
			plant(&planted)
			writers := classifyPods("acme", "", c, []pod{dm, cd, planted})
			for _, area := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery} {
				require.Contains(t, writerNames(writers[area]), "em", "%s: cleared from %s", name, area)
			}
		})
	}

	// Attested init and ephemeral containers of the release do not stop clearance.
	withExtras := releasePod(c, "em", "event-management")
	withExtras.Spec.InitContainers = []container{{Name: "init", Image: pinned(c, "event-management")}}
	done := containerState{Name: "init", ImageID: runtimeID(c, "event-management")}
	done.State.Terminated = &struct{ ExitCode int32 }{}
	withExtras.Status.InitContainerStatuses = []containerState{done}
	withExtras.Spec.EphemeralContainers = []container{{Name: "debug", Image: pinned(c, "user-management")}}
	withExtras.Status.EphemeralContainerStatuses = []containerState{running("debug", runtimeID(c, "user-management"))}
	writers = classifyPods("acme", "", c, []pod{dm, cd, withExtras})
	require.NotContains(t, writerNames(writers[controljournal.DeviceManagement]), "em")
}

// A pod running an owner's image stays that owner's probe target however it is labelled, and
// counts as the owner (so it must answer the owner's contract), while the other owner area
// clears it like any attested workload of the release.
func TestOwnerImageRemainsAnOwnerProbeTargetAfterRelabeling(t *testing.T) {
	c := testCatalogue("v2.0.0")
	dm, cd := releasePod(c, "dm", "device-management"), releasePod(c, "cd", "command-delivery")
	relabeled := releasePod(c, "renamed", "device-management")
	relabeled.Metadata.Labels = map[string]string{"app": "something-else"}
	relabeled.Spec.Containers[0].Name = "main"
	relabeled.Status.ContainerStatuses[0].Name = "main"
	writers := classifyPods("acme", "", c, []pod{dm, cd, relabeled})
	require.Equal(t, []Writer{
		{Name: "dm", UID: "dm-uid", IP: "10.0.0.1", ExpectedArea: true},
		{Name: "renamed", UID: "renamed-uid", IP: "10.0.0.1", ExpectedArea: true},
	}, writers[controljournal.DeviceManagement])
	require.Equal(t, []string{"cd"}, writerNames(writers[controljournal.CommandDelivery]))

	// Declared with the owner image but running something the catalogue cannot place: still
	// the owner's, and still not cleared for the other area.
	relabeled.Status.ContainerStatuses[0].ImageID = testDigest("config")
	writers = classifyPods("acme", "", c, []pod{dm, cd, relabeled})
	require.Contains(t, writers[controljournal.DeviceManagement], Writer{Name: "renamed", UID: "renamed-uid", IP: "10.0.0.1", ExpectedArea: true})
	require.Contains(t, writerNames(writers[controljournal.CommandDelivery]), "renamed")
}

func TestLoadCatalogueFailsClosed(t *testing.T) {
	dir := t.TempDir()
	require.Nil(t, loadCatalogue(dir), "a missing catalogue loaded")
	path := filepath.Join(dir, releasecatalogue.FileName)
	require.NoError(t, os.WriteFile(path, []byte(`{"schema":1}`), 0o600))
	require.Nil(t, loadCatalogue(dir), "an invalid catalogue loaded")
	raw, err := releasecatalogue.Encode(*testCatalogue("v2.0.0"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(raw, ' '), 0o600))
	require.Nil(t, loadCatalogue(dir), "a non-canonical catalogue loaded")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	loaded := loadCatalogue(dir)
	require.NotNil(t, loaded)
	require.Equal(t, "v2.0.0", loaded.Release)
}

// End to end: a healthy candidate with unrelated workloads on the shared login probes only the
// owners, issues evidence tokens only to them, and reports no writer blocker. Unrelated
// workloads are never required to answer an owner's contract.
func TestCensusProbesOnlyOwnersWhenTheCatalogueAttestsTheRest(t *testing.T) {
	c := testCatalogue("v2.0.0")
	pods := []pod{releasePod(c, "dm-a", "device-management"), releasePod(c, "dm-b", "device-management"),
		releasePod(c, "cd", "command-delivery"), releasePod(c, "em", "event-management"), releasePod(c, "um", "user-management")}
	for i := range pods {
		pods[i].Status.PodIP = fmt.Sprintf("127.0.0.%d", i+1)
	}
	byIP := map[string]pod{}
	for _, p := range pods {
		byIP["http://"+p.Status.PodIP+":8080/graphql"] = p
	}
	var mu sync.Mutex
	var issued []string
	issue := func(tenant, area, uid string) (auth.IssuedToken, error) {
		mu.Lock()
		defer mu.Unlock()
		issued = append(issued, area+"/"+uid)
		return auth.IssuedToken{Token: uid}, nil
	}
	peer := queryFunc(func(_ context.Context, url, tenant, _ string, vars map[string]any, out any) error {
		p, ok := byIP[url]
		require.True(t, ok, "probed an unknown address %s", url)
		e := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: p.Metadata.UID, WriterProtocol: controljournal.WriterProtocol,
			CanEnforce: false, Transports: []string{}, Paths: []string{}}
		data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
		require.NoError(t, err)
		return json.Unmarshal(data, out)
	})
	endpoint := config.ServiceEndpoint{Port: 8080}
	for _, catalogue := range []*releasecatalogue.Catalogue{c, nil} {
		issued = nil
		check := New(peer, issue, func(context.Context) (map[string][]Writer, error) {
			return classifyPods("acme", "", catalogue, pods), nil
		}, endpoint, endpoint)
		var writerBlockers []controljournal.ReadinessBlocker
		for _, b := range check(t.Context(), "acme", "1") {
			if strings.HasPrefix(b.Code, "WRITER_") {
				writerBlockers = append(writerBlockers, b)
			}
		}
		slices.Sort(issued)
		if catalogue != nil {
			require.Equal(t, []string{"command-delivery/cd-uid", "device-management/dm-a-uid", "device-management/dm-b-uid"}, issued)
			// Every owner replica is still judged: none can enforce yet.
			require.ElementsMatch(t, []controljournal.ReadinessBlocker{
				{Area: controljournal.DeviceManagement, Code: "WRITER_ENFORCEMENT_UNAVAILABLE", Subject: "dm-a"},
				{Area: controljournal.DeviceManagement, Code: "WRITER_ENFORCEMENT_UNAVAILABLE", Subject: "dm-b"},
				{Area: controljournal.CommandDelivery, Code: "WRITER_ENFORCEMENT_UNAVAILABLE", Subject: "cd"},
			}, writerBlockers)
		} else {
			// Without the catalogue the unrelated holders are probed and answer as the
			// process they are not, which the census reports.
			require.Contains(t, issued, "device-management/em-uid")
			require.Contains(t, issued, "command-delivery/um-uid")
		}
	}
}

// An inventory of credential holders with no owner replica among them is not an inventory of
// the owner, and a holder that is not the owner never supplies the owner's store evidence.
func TestCensusRequiresAnOwnerReplica(t *testing.T) {
	stranger := Writer{Name: "stranger", UID: "stranger-uid", IP: "127.0.0.9"}
	peer := queryFunc(func(_ context.Context, _, tenant, _ string, _ map[string]any, out any) error {
		e := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: stranger.UID, WriterProtocol: controljournal.WriterProtocol,
			CanEnforce: true, Transports: []string{"mqtt", "lwm2m", "http_pull", "sparkplug", "lpwan"}, Paths: []string{},
			Guard: controljournal.GuardDormant}
		data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
		require.NoError(t, err)
		return json.Unmarshal(data, out)
	})
	full, blockers := inspectArea(t.Context(), peer, issueTestToken, "acme", controljournal.DeviceManagement,
		config.ServiceEndpoint{Port: 8080}, []Writer{stranger})
	require.Nil(t, full, "a possible writer supplied the owner's store evidence")
	require.Equal(t, []controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "WRITER_INVENTORY_UNAVAILABLE"}}, blockers)
}
