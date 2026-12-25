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

const (
	testRegistry = "ghcr.io/devicechain-io"
	selfUID      = "um-uid"
)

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

// runtimeID is what containerd reports for a container started from a platform child.
func runtimeID(c *releasecatalogue.Catalogue, name string, child int) string {
	image := imageOf(c, name)
	return c.Registry + "/" + image.Repository + "@" + image.Children[child].Digest
}

func running(name, imageID string) containerState {
	s := containerState{Name: name, ImageID: imageID}
	s.State.Running = &runningState{}
	return s
}

// releasePod is a running, ready pod of the instance, holding the shared instance document,
// whose one container runs area's image from the catalogue.
func releasePod(c *releasecatalogue.Catalogue, name, area string) pod {
	var p pod
	p.Metadata.Name, p.Metadata.UID = name, name+"-uid"
	p.Metadata.Labels = map[string]string{"devicechain.io/instance": "acme", "devicechain.io/functional-area": area}
	p.Spec.Containers = []container{{Name: area, Image: pinned(c, area)}}
	if err := json.Unmarshal([]byte(`[{"secret":{"secretName":"dci-acme-config"}}]`), &p.Spec.Volumes); err != nil {
		panic(err)
	}
	p.Status.Phase, p.Status.PodIP = "Running", "10.0.0.1"
	p.Status.Conditions = []podCondition{{Type: "Ready", Status: "True"}}
	p.Status.ContainerStatuses = []containerState{running(area, runtimeID(c, area, 0))}
	return p
}

// release is the candidate's own pods: user-management (the census's own pod), one owner each.
func release(c *releasecatalogue.Catalogue, extra ...pod) []pod {
	return append([]pod{releasePod(c, "um", "user-management"), releasePod(c, "dm", "device-management"),
		releasePod(c, "cd", "command-delivery")}, extra...)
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

	for _, imageID := range []string{
		testRegistry + "/event-management@" + imageOf(c, "event-management").Digest, // pulled by the index digest
		runtimeID(c, "event-management", 0), runtimeID(c, "event-management", 1),    // either platform
		"docker-pullable://GHCR.io:443/devicechain-io/event-management@" + imageOf(c, "event-management").Digest,
	} {
		healthy := releasePod(c, "em", "event-management")
		healthy.Status.ContainerStatuses[0].ImageID = imageID
		writers := classifyPods("acme", "", selfUID, c, release(c, healthy))
		require.Equal(t, []string{"dm"}, writerNames(writers[controljournal.DeviceManagement]), imageID)
		require.Equal(t, []string{"cd"}, writerNames(writers[controljournal.CommandDelivery]), imageID)
	}

	// Without a catalogue every holder of the shared document is a possible writer of both
	// areas, the other owner included.
	writers := classifyPods("acme", "", selfUID, nil, release(c, releasePod(c, "em", "event-management")))
	require.Equal(t, []string{"dm", "um", "cd", "em"}, writerNames(writers[controljournal.DeviceManagement]))
	require.Equal(t, []string{"cd", "um", "dm", "em"}, writerNames(writers[controljournal.CommandDelivery]))

	for name, plant := range map[string]func(p *pod){
		"another release's image": func(p *pod) {
			other := testCatalogue("v1.18.0")
			p.Spec.Containers[0].Image = pinned(other, "event-management")
			p.Status.ContainerStatuses[0].ImageID = runtimeID(other, "event-management", 0)
		},
		"declared current, running an older build": func(p *pod) {
			p.Status.ContainerStatuses[0].ImageID = runtimeID(testCatalogue("v1.18.0"), "event-management", 0)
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
			p.Status.ContainerStatuses[0].ImageID = runtimeID(c, "user-management", 0)
		},
		"runtime ID unknown yet": func(p *pod) { p.Status.ContainerStatuses[0].ImageID = "" },
		"an overridden entrypoint": func(p *pod) {
			p.Spec.Containers[0].Command = []string{"/bin/sh"}
		},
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
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, running("ghost", runtimeID(c, "event-management", 0)))
		},
		"missing status": func(p *pod) { p.Status.ContainerStatuses = nil },
		"unknown init container": func(p *pod) {
			p.Spec.InitContainers = []container{{Name: "init", Image: "docker.io/library/busybox:1"}}
			s := containerState{Name: "init", ImageID: "docker.io/library/busybox@" + testDigest("busybox")}
			s.State.Terminated = &terminatedState{}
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
			writers := classifyPods("acme", "", selfUID, c, release(c, planted))
			for _, area := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery} {
				require.Contains(t, writerNames(writers[area]), "em", "%s: cleared from %s", name, area)
			}
		})
	}

	// Its images are what clear it. Whether it is ready, starting or crash looping adds nothing.
	for name, settle := range map[string]func(p *pod){
		"crash looping": func(p *pod) {
			p.Status.Conditions = nil
			s := &p.Status.ContainerStatuses[0]
			s.RestartCount, s.State.Running, s.State.Waiting = 9, nil, &struct{}{}
			s.LastState.Terminated = &terminatedState{ExitCode: 1}
		},
		"waiting": func(p *pod) { p.Status.ContainerStatuses[0].State.Running = nil },
		"terminating": func(p *pod) {
			deleted := "2026-12-16T12:00:00Z"
			p.Metadata.DeletionTimestamp = &deleted
		},
		"pending":   func(p *pod) { p.Status.Phase = "Pending" },
		"no pod IP": func(p *pod) { p.Status.PodIP = "" },
		"not ready (unreachable)": func(p *pod) {
			p.Status.Conditions = []podCondition{{Type: "Ready", Status: "Unknown"}}
		},
		"no ready condition": func(p *pod) { p.Status.Conditions = nil },
		"failed init container": func(p *pod) {
			p.Spec.InitContainers = []container{{Name: "init", Image: pinned(c, "event-management")}}
			s := containerState{Name: "init", ImageID: runtimeID(c, "event-management", 0)}
			s.State.Terminated = &terminatedState{ExitCode: 1}
			p.Status.InitContainerStatuses = []containerState{s}
		},
	} {
		planted := releasePod(c, "em", "event-management")
		settle(&planted)
		writers := classifyPods("acme", "", selfUID, c, release(c, planted))
		for _, area := range []string{controljournal.UserManagement, controljournal.DeviceManagement, controljournal.CommandDelivery} {
			require.NotContains(t, writerNames(writers[area]), "em", "%s: %s", name, area)
		}
	}

	// Attested init and ephemeral containers of the release do not stop clearance.
	withExtras := releasePod(c, "em", "event-management")
	withExtras.Spec.InitContainers = []container{{Name: "init", Image: pinned(c, "event-management")}}
	done := containerState{Name: "init", ImageID: runtimeID(c, "event-management", 0)}
	done.State.Terminated = &terminatedState{}
	withExtras.Status.InitContainerStatuses = []containerState{done}
	withExtras.Spec.EphemeralContainers = []container{{Name: "debug", Image: pinned(c, "user-management")}}
	withExtras.Status.EphemeralContainerStatuses = []containerState{running("debug", runtimeID(c, "user-management", 0))}
	writers = classifyPods("acme", "", selfUID, c, release(c, withExtras))
	require.NotContains(t, writerNames(writers[controljournal.DeviceManagement]), "em")
}

// The catalogue clears nothing unless it attests the census's own pod as user-management: a
// catalogue of some other release (stale, or not this one) is no catalogue.
func TestCatalogueMustAttestTheCensusItself(t *testing.T) {
	c := testCatalogue("v2.0.0")
	em := releasePod(c, "em", "event-management")
	for name, pods := range map[string][]pod{
		"self missing": release(c, em)[1:],
		"self another release": func() []pod {
			pods := release(c, em)
			other := testCatalogue("v2.0.1")
			pods[0].Spec.Containers[0].Image = pinned(other, "user-management")
			pods[0].Status.ContainerStatuses[0].ImageID = runtimeID(other, "user-management", 0)
			return pods
		}(),
		"self not attested": func() []pod {
			pods := release(c, em)
			pods[0].Spec.Containers = append(pods[0].Spec.Containers, container{Name: "sidecar", Image: "docker.io/library/envoy:1"})
			return pods
		}(),
		"self runs another area's image": func() []pod {
			pods := release(c, em)
			pods[0].Spec.Containers[0].Image = pinned(c, "event-management")
			pods[0].Status.ContainerStatuses[0].ImageID = runtimeID(c, "event-management", 0)
			return pods
		}(),
	} {
		writers := classifyPods("acme", "", selfUID, c, pods)
		require.Contains(t, writerNames(writers[controljournal.DeviceManagement]), "em", name)
	}
	writers := classifyPods("acme", "", "", c, release(c, em))
	require.Contains(t, writerNames(writers[controljournal.DeviceManagement]), "em", "no self UID")
}

// A pod running an owner's image, at any digest, is that owner's own and always probed,
// however it is labelled, whatever its container is called, and whether or not it holds a
// credential the census recognises. The other owner area clears it only when it is attested.
func TestOwnerIsFoundIndependentlyOfCredentialsAndLabels(t *testing.T) {
	c := testCatalogue("v2.0.0")
	strip := func(p pod) pod {
		p.Metadata.Labels = map[string]string{"app": "something-else"}
		p.Spec.Volumes = nil
		p.Spec.Containers[0].Name = "main"
		p.Status.ContainerStatuses[0].Name = "main"
		return p
	}
	attestedOwner := strip(releasePod(c, "renamed", "device-management"))
	writers := classifyPods("acme", "", selfUID, c, release(c, attestedOwner))
	require.Contains(t, writers[controljournal.DeviceManagement], Writer{Name: "renamed", UID: "renamed-uid", IP: "10.0.0.1", ExpectedArea: true, Trusted: true})
	require.NotContains(t, writerNames(writers[controljournal.CommandDelivery]), "renamed")

	for name, plant := range map[string]func(p *pod){
		"an older owner build, declared and running": func(p *pod) {
			old := testCatalogue("v1.18.0")
			p.Spec.Containers[0].Image = pinned(old, "device-management")
			p.Status.ContainerStatuses[0].ImageID = runtimeID(old, "device-management", 0)
		},
		"declared as another image, running the owner's": func(p *pod) {
			p.Spec.Containers[0].Image = pinned(c, "event-management")
			p.Status.ContainerStatuses[0].ImageID = runtimeID(testCatalogue("v1.18.0"), "device-management", 0)
		},
		"owner image only in a ghost status": func(p *pod) {
			p.Spec.Containers[0].Image = pinned(c, "event-management")
			p.Status.ContainerStatuses[0].ImageID = runtimeID(c, "event-management", 0)
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, running("ghost", runtimeID(c, "device-management", 0)))
		},
		"owner image as an init container": func(p *pod) {
			p.Spec.Containers[0].Image = pinned(c, "event-management")
			p.Status.ContainerStatuses[0].ImageID = runtimeID(c, "event-management", 0)
			p.Spec.InitContainers = []container{{Name: "init", Image: pinned(c, "device-management")}}
		},
	} {
		owner := strip(releasePod(c, "renamed", "device-management"))
		plant(&owner)
		writers := classifyPods("acme", "", selfUID, c, release(c, owner))
		i := slices.IndexFunc(writers[controljournal.DeviceManagement], func(w Writer) bool { return w.Name == "renamed" })
		require.GreaterOrEqual(t, i, 0, "%s: owner left the census", name)
		w := writers[controljournal.DeviceManagement][i]
		require.True(t, w.ExpectedArea, name)
		require.False(t, w.Trusted, "%s: an unattested owner was trusted for store evidence", name)
	}

	// The container name alone makes an owner, without labels or credentials, even with no
	// catalogue at all.
	named := strip(releasePod(c, "named", "device-management"))
	named.Spec.Containers[0].Name = "device-management"
	named.Spec.Containers[0].Image = "registry.example/whatever:1"
	writers = classifyPods("acme", "", selfUID, nil, release(c, named))
	require.Contains(t, writerNames(writers[controljournal.DeviceManagement]), "named")
}

// An owner pod's own database-user Secret is learned from any owner pod, however identified,
// so a non-owner holding only that Secret is still a possible writer.
func TestOwnerSecretsAreLearnedFromEveryOwner(t *testing.T) {
	c := testCatalogue("v2.0.0")
	owner := releasePod(c, "renamed", "device-management")
	owner.Metadata.Labels = nil
	require.NoError(t, json.Unmarshal([]byte(`[{"name":"DC_RDB_USER","valueFrom":{"secretKeyRef":{"name":"dm-db"}}}]`), &owner.Spec.Containers[0].Env))
	var holder pod
	holder.Metadata.Name, holder.Metadata.UID = "holder", "holder-uid"
	holder.Status.Phase = "Running"
	require.NoError(t, json.Unmarshal([]byte(`[{"name":"x","image":"docker.io/library/busybox:1","envFrom":[{"secretRef":{"name":"dm-db"}}]}]`), &holder.Spec.Containers))
	writers := classifyPods("acme", "", selfUID, c, release(c, owner, holder))
	require.Contains(t, writerNames(writers[controljournal.DeviceManagement]), "holder")
}

// A pod labelled as the owner but not running the owner's attested image is probed, but is
// never trusted for the store, in either inventory order, and alone it is no inventory.
func TestFalselyLabelledOwnerIsNeverTrustedForTheStore(t *testing.T) {
	c := testCatalogue("v2.0.0")
	impostor := releasePod(c, "impostor", "event-management")
	impostor.Metadata.Labels["devicechain.io/functional-area"] = controljournal.DeviceManagement
	genuine := releasePod(c, "dm", "device-management")
	for _, order := range [][]pod{{impostor, genuine}, {genuine, impostor}} {
		pods := append([]pod{releasePod(c, "um", "user-management"), releasePod(c, "cd", "command-delivery")}, order...)
		writers := classifyPods("acme", "", selfUID, c, pods)[controljournal.DeviceManagement]
		for _, w := range writers {
			require.Equal(t, w.Name == "dm", w.Trusted, w.Name)
		}
	}
	writers := classifyPods("acme", "", selfUID, c, []pod{releasePod(c, "um", "user-management"), impostor})
	_, blockers := inspectArea(t.Context(), nil, nil, "acme", controljournal.DeviceManagement, config.ServiceEndpoint{Port: 8080},
		writers[controljournal.DeviceManagement], false)
	require.Contains(t, blockers, controljournal.ReadinessBlocker{Area: controljournal.DeviceManagement, Code: "WRITER_INVENTORY_UNAVAILABLE"})
}

// Departure needs every declared container's own terminated status; anything less is counted.
func TestTerminalPodNeedsEveryContainerTerminated(t *testing.T) {
	c := testCatalogue("v2.0.0")
	gone := releasePod(c, "gone", "device-management")
	gone.Status.Phase = "Failed"
	stopped := containerState{Name: "device-management", ImageID: runtimeID(c, "device-management", 0)}
	stopped.State.Terminated = &terminatedState{ExitCode: 137}
	gone.Status.ContainerStatuses = []containerState{stopped}
	require.True(t, terminalPod(gone))
	for name, plant := range map[string]func(p *pod){
		"no statuses":         func(p *pod) { p.Status.ContainerStatuses = nil },
		"waiting status":      func(p *pod) { p.Status.ContainerStatuses[0].State.Terminated = nil },
		"duplicated status":   func(p *pod) { p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, stopped) },
		"init with no status": func(p *pod) { p.Spec.InitContainers = []container{{Name: "init"}} },
		"ephemeral running": func(p *pod) {
			p.Spec.EphemeralContainers = []container{{Name: "debug"}}
			p.Status.EphemeralContainerStatuses = []containerState{running("debug", "")}
		},
	} {
		p := gone
		p.Status.ContainerStatuses = slices.Clone(gone.Status.ContainerStatuses)
		plant(&p)
		require.False(t, terminalPod(p), name)
		require.Contains(t, writerNames(classifyPods("acme", "", selfUID, c, release(c, p))[controljournal.DeviceManagement]), "gone", name)
	}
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
	for _, missing := range []string{"device-management", "command-delivery", "user-management"} {
		partial := *testCatalogue("v2.0.0")
		partial.Images = slices.DeleteFunc(slices.Clone(partial.Images), func(i releasecatalogue.Image) bool { return i.Name == missing })
		raw, err := releasecatalogue.Encode(partial)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0o600))
		require.Nil(t, loadCatalogue(dir), "a catalogue without %s loaded", missing)
	}
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	loaded := loadCatalogue(dir)
	require.NotNil(t, loaded)
	require.Equal(t, "v2.0.0", loaded.Release)
}

// End to end: a candidate with unrelated workloads on the shared login probes only the owners
// and issues evidence tokens only to them. Unrelated workloads are never required to answer an
// owner's contract; every owner replica is still judged (none can enforce yet).
func TestCensusProbesOnlyOwnersWhenTheCatalogueAttestsTheRest(t *testing.T) {
	c := testCatalogue("v2.0.0")
	pods := release(c, releasePod(c, "dm-b", "device-management"), releasePod(c, "em", "event-management"))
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
			CanEnforce: false, WriterFloorRaised: true, Transports: []string{}, Paths: []string{}}
		data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
		require.NoError(t, err)
		return json.Unmarshal(data, out)
	})
	endpoint := config.ServiceEndpoint{Port: 8080}
	for _, catalogue := range []*releasecatalogue.Catalogue{c, nil} {
		issued = nil
		check := New(peer, issue, func(context.Context) (map[string][]Writer, error) {
			return classifyPods("acme", "", selfUID, catalogue, pods), nil
		}, endpoint, endpoint)
		var writerBlockers []controljournal.ReadinessBlocker
		for _, b := range check(t.Context(), "acme", "1") {
			if strings.HasPrefix(b.Code, "WRITER_") {
				writerBlockers = append(writerBlockers, b)
			}
		}
		slices.Sort(issued)
		if catalogue != nil {
			require.Equal(t, []string{"command-delivery/cd-uid", "device-management/dm-b-uid", "device-management/dm-uid"}, issued)
			require.ElementsMatch(t, []controljournal.ReadinessBlocker{
				{Area: controljournal.DeviceManagement, Code: "WRITER_ENFORCEMENT_UNAVAILABLE", Subject: "dm"},
				{Area: controljournal.DeviceManagement, Code: "WRITER_ENFORCEMENT_UNAVAILABLE", Subject: "dm-b"},
				{Area: controljournal.CommandDelivery, Code: "WRITER_ENFORCEMENT_UNAVAILABLE", Subject: "cd"},
			}, writerBlockers)
		} else {
			// Without the catalogue the unrelated holders are probed too.
			require.Contains(t, issued, "device-management/em-uid")
			require.Contains(t, issued, "command-delivery/um-uid")
		}
	}
}

// An inventory of credential holders with no trusted owner replica among them is not an
// inventory of the owner, and an untrusted holder never supplies the owner's store evidence.
func TestCensusRequiresATrustedOwnerReplica(t *testing.T) {
	for _, stranger := range []Writer{
		{Name: "stranger", UID: "stranger-uid", IP: "127.0.0.9"},
		{Name: "labelled", UID: "stranger-uid", IP: "127.0.0.9", ExpectedArea: true},
	} {
		peer := queryFunc(func(_ context.Context, _, tenant, _ string, _ map[string]any, out any) error {
			e := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: stranger.UID, WriterProtocol: controljournal.WriterProtocol,
				CanEnforce: true, Transports: []string{"mqtt", "lwm2m", "http_pull", "sparkplug", "lpwan"}, Paths: []string{},
				Guard: controljournal.GuardDormant}
			data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
			require.NoError(t, err)
			return json.Unmarshal(data, out)
		})
		full, blockers := inspectArea(t.Context(), peer, issueTestToken, "acme", controljournal.DeviceManagement,
			config.ServiceEndpoint{Port: 8080}, []Writer{stranger}, false)
		require.Nil(t, full, "%s supplied the owner's store evidence", stranger.Name)
		require.Equal(t, []controljournal.ReadinessBlocker{
			{Area: controljournal.DeviceManagement, Code: "WRITER_INVENTORY_UNAVAILABLE"},
			{Area: controljournal.DeviceManagement, Code: "WRITER_UNVERIFIED", Subject: stranger.Name},
		}, blockers)
	}
}

// A healthy owner supplies the store read. No store blocker can mask a
// missing writer blocker, even if the extra pod claims every capability.
func TestPinnedWriterCensus(t *testing.T) {
	c := testCatalogue("v2.0.0")
	bridge := testCatalogue("v1.18.0")
	for _, area := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery} {
		for _, tc := range []struct{ plant, code string }{
			{"upgraded", ""},
			{"bridge", "LIVE_OLD_WRITER"},
			{"relabeled bridge", "LIVE_OLD_WRITER"},
			{"bridge wrong UID", "WRITER_UNVERIFIED"},
			{"unknown owner digest", "WRITER_UNVERIFIED"},
			{"unknown holder", "WRITER_UNVERIFIED"},
			{"ambiguous bridge", "WRITER_UNVERIFIED"},
			{"wrong UID", "WRITER_UNVERIFIED"},
			{"unreachable", "WRITER_UNVERIFIED"},
			{"terminating", "WRITER_UNVERIFIED"},
		} {
			t.Run(area+"/"+tc.plant, func(t *testing.T) {
				extra := releasePod(c, "extra", area)
				switch tc.plant {
				case "bridge", "relabeled bridge", "bridge wrong UID":
					extra = releasePod(bridge, "extra", area)
					if tc.plant == "relabeled bridge" {
						extra.Metadata.Labels = nil
						extra.Spec.Containers[0].Name = "main"
						extra.Status.ContainerStatuses[0].Name = "main"
					}
				case "unknown owner digest":
					extra.Status.ContainerStatuses[0].ImageID = testDigest("unknown")
				case "unknown holder", "ambiguous bridge":
					extra = releasePod(c, "extra", "event-management")
					extra.Status.ContainerStatuses[0].ImageID = testDigest("unknown")
				case "terminating":
					deleted := "2026-12-16T12:00:00Z"
					extra.Metadata.DeletionTimestamp = &deleted
				}
				extra.Status.PodIP = "10.0.0.2"
				pods := release(c, releasePod(c, "em", "event-management"), extra)
				writers := classifyPods("acme", "", selfUID, c, pods)[area]
				owner := "dm"
				if area == controljournal.CommandDelivery {
					owner = "cd"
				}
				require.Equal(t, []string{owner, "extra"}, writerNames(writers))
				probed := false
				peer := queryFunc(func(_ context.Context, url, tenant, _ string, vars map[string]any, out any) error {
					e := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: owner + "-uid", WriterProtocol: controljournal.WriterProtocol,
						CanEnforce: true, Transports: []string{"mqtt", "lwm2m", "http_pull", "sparkplug", "lpwan"}}
					if strings.Contains(url, extra.Status.PodIP) {
						probed = true
						require.Equal(t, true, vars["probe"])
						e.WriterUID = extra.Metadata.UID
						if strings.Contains(tc.plant, "bridge") {
							e.WriterProtocol, e.CanEnforce, e.Transports = 1, false, nil
						}
						if strings.Contains(tc.plant, "wrong UID") {
							e.WriterUID = "replacement"
						}
						if tc.plant == "unreachable" {
							return fmt.Errorf("connection refused")
						}
					}
					data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
					require.NoError(t, err)
					return json.Unmarshal(data, out)
				})
				full, blockers := inspectArea(t.Context(), peer, issueTestToken, "acme", area, config.ServiceEndpoint{Port: 8080}, writers, false)
				require.NotNil(t, full)
				require.Equal(t, owner+"-uid", full.WriterUID)
				require.Equal(t, tc.plant != "terminating", probed)
				if tc.code == "" {
					require.Empty(t, blockers)
				} else {
					require.Equal(t, []controljournal.ReadinessBlocker{{Area: area, Code: tc.code, Subject: "extra"}}, blockers)
				}
			})
		}
	}
}

// The first activation key waits until every user-management pod is proved to run this
// release.
func TestIssuerProofCoversEveryUserManagementPod(t *testing.T) {
	c := testCatalogue("v2.0.0")
	const code = "USER_MANAGEMENT_RELEASE_UNPROVEN"
	blocked := func(catalogue *releasecatalogue.Catalogue, pods []pod) []string {
		t.Helper()
		subjects := []string{}
		for _, b := range (Census{Writers: classifyPods("acme", "", selfUID, catalogue, pods)}).IssuerBlockers() {
			require.Equal(t, controljournal.UserManagement, b.Area)
			require.Equal(t, code, b.Code)
			subjects = append(subjects, b.Subject)
		}
		return subjects
	}
	require.Empty(t, blocked(c, release(c, releasePod(c, "um-b", "user-management"), releasePod(c, "em", "event-management"))))

	released := testCatalogue("v1.18.0")
	old := releasePod(released, "um-old", "user-management")
	require.Equal(t, []string{"um-old"}, blocked(c, release(c, old)))
	early := releasePod(testCatalogue("v2.0.0-rc.1"), "um-early", "user-management")
	require.Equal(t, []string{"um-early"}, blocked(c, release(c, early)))
	relabelled := old
	relabelled.Metadata.Labels, relabelled.Spec.Volumes = nil, nil
	relabelled.Spec.Containers = []container{{Name: "main", Image: pinned(released, "user-management")}}
	relabelled.Status.ContainerStatuses = []containerState{running("main", runtimeID(released, "user-management", 0))}
	require.Equal(t, []string{"um-old"}, blocked(c, release(c, relabelled)))
	leaving := releasePod(c, "um-leaving", "user-management")
	now := "2026-12-19T00:00:00Z"
	leaving.Metadata.DeletionTimestamp = &now
	require.Equal(t, []string{"um-leaving"}, blocked(c, release(c, leaving)))

	// Nothing is proved without this release's catalogue, or without any pod at all.
	require.Contains(t, blocked(nil, release(c)), "um")
	require.Contains(t, blocked(released, release(c)), "um")
	require.Equal(t, []string{""}, blocked(c, nil))

	// The advisory readiness answer is about the two stores, as it was before.
	check := New(nil, nil, func(context.Context) (map[string][]Writer, error) {
		return classifyPods("acme", "", selfUID, c, release(c, old)), nil
	}, config.ServiceEndpoint{}, config.ServiceEndpoint{})
	for _, b := range check(t.Context(), "acme", "1") {
		require.NotEqual(t, controljournal.UserManagement, b.Area)
	}
}

func TestIssuerInventoryBeforeOwnersReady(t *testing.T) {
	c := testCatalogue("v2.0.0")
	pods := release(c, releasePod(c, "um-b", selfImage))
	for i := range pods {
		pods[i].Status.Conditions = nil
	}
	require.NoError(t, BootstrapSigner(t.Context(), func(context.Context) (map[string][]Writer, error) {
		return classifyIssuerPods("acme", "", selfUID, c, pods), nil
	}, func(_ context.Context, census Census) error {
		if len(census.IssuerBlockers()) != 0 {
			return ErrOldIssuer
		}
		return nil
	}), "unready owners must not prevent the first signing key")
	issuers := func() []controljournal.ReadinessBlocker {
		return (Census{Writers: classifyIssuerPods("acme", "", selfUID, c, pods)}).IssuerBlockers()
	}
	pods = append(pods, releasePod(testCatalogue("v1.18.0"), "um-old", selfImage))
	require.Equal(t, []controljournal.ReadinessBlocker{{Area: selfImage, Code: "USER_MANAGEMENT_RELEASE_UNPROVEN", Subject: "um-old"}}, issuers())
}

// A restart shows a pod starting, unready or leaving, whichever pod it is and also while it
// takes the census itself. That is silence, which has to last. A pod that is not accounted
// for is not. Neither is evidence, and neither lets a key be signed for. Only an owner's pod
// counts while it restarts.
func TestRestartingPodIsSilentAndNeverTrusted(t *testing.T) {
	c := testCatalogue("v2.0.0")
	never := containerState{}
	never.State.Waiting = &struct{}{}
	deleted := "2026-12-24T00:00:00Z"
	settling := map[string]func(*pod){
		"unready":     func(p *pod) { p.Status.Conditions[0].Status = "False" },
		"terminating": func(p *pod) { p.Metadata.DeletionTimestamp = &deleted },
		"stopped": func(p *pod) {
			p.Metadata.DeletionTimestamp = &deleted
			p.Status.ContainerStatuses[0].State.Running = nil
			p.Status.ContainerStatuses[0].State.Terminated = &terminatedState{ExitCode: 143}
		},
		"restarting in place": func(p *pod) {
			p.Status.Conditions = nil
			p.Status.ContainerStatuses[0].State = never.State
		},
		"scheduled": func(p *pod) {
			p.Status.Phase, p.Status.PodIP, p.Status.Conditions, p.Status.ContainerStatuses = "Pending", "", nil, nil
		},
		"creating": func(p *pod) {
			p.Status.Phase, p.Status.PodIP, p.Status.Conditions = "Pending", "", nil
			p.Status.ContainerStatuses[0].ImageID, p.Status.ContainerStatuses[0].State = "", never.State
		},
	}
	unaccounted := map[string]func(*pod){
		"another image running":       func(p *pod) { p.Status.ContainerStatuses[0].ImageID = testDigest("unknown") },
		"another image declared":      func(p *pod) { p.Spec.Containers[0].Image = "docker.io/library/envoy:1" },
		"another command":             func(p *pod) { p.Spec.Containers[0].Command = []string{"sh"} },
		"an undeclared container":     func(p *pod) { p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, running("x", "")) },
		"no status while running":     func(p *pod) { p.Status.ContainerStatuses = nil },
		"running without an image ID": func(p *pod) { p.Status.ContainerStatuses[0].ImageID = "" },
	}
	for _, area := range []string{controljournal.UserManagement, controljournal.DeviceManagement, controljournal.CommandDelivery, "event-management"} {
		for _, name := range []string{"um", "extra"} {
			if name == "um" && area != controljournal.UserManagement {
				continue // the census's own pod
			}
			check := func(t *testing.T, change func(*pod), silence bool) {
				pods := release(c, releasePod(c, "um-b", "user-management"), releasePod(c, "dm-b", "device-management"),
					releasePod(c, "cd-b", "command-delivery"), releasePod(c, "extra", area))
				uids := map[string]string{}
				for i := range pods {
					pods[i].Status.PodIP = fmt.Sprintf("10.0.0.%d", i+1)
					uids[pods[i].Status.PodIP] = pods[i].Metadata.UID
					if pods[i].Metadata.Name == name {
						// Unready also denies its evidence.
						if name == "extra" {
							pods[i].Status.Conditions = []podCondition{{Type: "Ready", Status: "False"}}
						}
						change(&pods[i])
					}
				}
				peer := queryFunc(func(_ context.Context, url, tenant, _ string, _ map[string]any, out any) error {
					ip, _, _ := strings.Cut(strings.TrimPrefix(url, "http://"), ":")
					data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: uids[ip],
						WriterProtocol: controljournal.WriterProtocol, CanEnforce: true, Transports: []string{"mqtt", "lwm2m", "http_pull", "sparkplug", "lpwan"}}})
					require.NoError(t, err)
					return json.Unmarshal(data, out)
				})
				census := NewCapabilities(peer, issueTestToken, func(context.Context) (map[string][]Writer, error) {
					return classifyPods("acme", "", selfUID, c, pods), nil
				}, config.ServiceEndpoint{Port: 8080}, config.ServiceEndpoint{Port: 8080})(t.Context(), "acme", controljournal.DeviceManagement, controljournal.CommandDelivery)
				silent, other := census.Silence()
				if silence && area == "event-management" {
					require.Empty(t, silent)
					require.False(t, other)
					require.NotNil(t, census.Hash())
					return
				}
				require.Equal(t, !silence, other, "%+v", census.Writers)
				require.Nil(t, census.Hash(), "it signs nothing")
				require.NotEmpty(t, census.RecoveryBlockers(), "it activates nothing")
				require.False(t, census.Renewable())
				require.Equal(t, silence && name == "extra", census.Serving().Renewable(), "a pass runs beside a settling pod, and never on one")
				for _, writers := range census.Serving().Writers {
					require.False(t, silence && name == "extra" && slices.ContainsFunc(writers, func(w Writer) bool { return w.Name == name }))
				}
				for _, writers := range census.Writers {
					for _, w := range writers {
						if w.Name == name {
							require.False(t, w.Trusted)
							require.Equal(t, silence, w.Settling)
						}
					}
				}
				if silence {
					require.NotEmpty(t, silent)
					for _, w := range silent {
						require.Equal(t, name, w.Name)
					}
				}
			}
			for state, change := range settling {
				t.Run(area+"/"+name+"/"+state, func(t *testing.T) { check(t, change, true) })
			}
			if name == "extra" {
				for state, change := range unaccounted {
					t.Run(area+"/"+name+"/"+state, func(t *testing.T) { check(t, change, false) })
				}
			}
		}
	}
}
