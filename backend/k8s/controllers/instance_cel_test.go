// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	sigsyaml "sigs.k8s.io/yaml"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// 🔴 THESE RULES ARE ENFORCED BY THE API SERVER, SO THEY ARE TESTED AGAINST ONE.
//
// An earlier version of this asserted only that the rules were PRESENT in the
// generated CRD, on the grounds that CI does not download envtest binaries. That
// was a mistake of exactly the kind this project keeps finding: a structural
// check cannot see whether a rule FIRES, and the rule it could not see was
// wrong. `self == oldSelf` on an optional field is skipped whenever the field is
// absent on either side, so `cluster` — the value `dcctl destroy` reads to decide
// which cluster to act on — could be repointed in two edits: remove it, then set
// it to anything. The message said that could not happen. The test said nothing.
//
// The binaries cost about seven seconds and CI now installs them; see the
// `envtest` job. If they are genuinely absent the suite FAILS rather than skips,
// because a silent skip in CI is the same defect wearing a different hat.
func withAPIServer(t *testing.T) client.WithWatch {
	t.Helper()
	_, c := startInstanceAPIServer(t)
	return c
}

func startInstanceAPIServer(t *testing.T) (*rest.Config, client.WithWatch) {
	t.Helper()

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("starting the test API server: %v.\n\n"+
			"This suite needs envtest binaries. Install them with:\n"+
			"  cd backend/k8s && make envtest && "+
			"KUBEBUILDER_ASSETS=$(bin/setup-envtest use 1.33.0 -p path) go test ./controllers/...\n"+
			"KUBEBUILDER_ASSETS is currently %q. It is deliberately NOT skipped when absent: "+
			"these rules are the only thing standing between a hand-edited CR and a destroy "+
			"pointed at the wrong cluster, and a green run that checked nothing is worse than a "+
			"red one.", err, os.Getenv("KUBEBUILDER_ASSETS"))
	}
	t.Cleanup(func() { _ = env.Stop() })

	if err := dcv1beta1.AddToScheme(scheme.Scheme); err != nil {
		t.Fatal(err)
	}
	// The CRD serves v1 beside v1beta1, so a typed v1 client has to be possible
	// from the same scheme (instance_v1_test.go).
	if err := dcv1.AddToScheme(scheme.Scheme); err != nil {
		t.Fatal(err)
	}
	c, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	requireCELIsEvaluated(t, c)
	return cfg, c
}

// requireCELIsEvaluated proves the API server under this suite actually runs CEL
// before any test trusts it to.
//
// 🔴 WITHOUT THIS, AN API SERVER THAT IGNORES CEL LOOKS EXACTLY LIKE A CRD WHOSE
// RULES ARE ALL BROKEN, and that is not a hypothetical — it happened while this
// check was being written. `x-kubernetes-validations` does not exist before
// Kubernetes 1.25, so an older envtest binary accepts every object silently.
// Every test below then fails with a message blaming the rule ("removing the
// cluster was accepted, which is half of a repoint"), pointing an investigation
// at a CEL expression that is perfectly correct.
//
// The failing direction is merely misleading. The dangerous one is a test that
// asserts something IS accepted: on such a server it passes for the wrong reason,
// and the suite goes green having evaluated nothing at all. This is the
// gate-that-cannot-fail shape, one layer down — the tests can fail, but what they
// are testing may not be running.
//
// The probe is the API server's own behaviour rather than its version string,
// because the version is a proxy for the thing we care about and this is the
// thing itself: CEL can also be disabled by feature gate on a new-enough server.
func requireCELIsEvaluated(t *testing.T, c client.Client) {
	t.Helper()

	// restoredAt without restored is refused by a spec-level rule. If this is
	// ACCEPTED, no rule ran — nothing else about this object is invalid.
	at := metav1.NewTime(time.Now().UTC())
	probe := newInstance("cel-probe", func(i *dcv1beta1.Instance) {
		i.Spec.Restored = false
		i.Spec.RestoredAt = &at
	})
	err := c.Create(context.Background(), probe)
	if err == nil {
		_ = c.Delete(context.Background(), probe)
		t.Fatalf("this API server accepted an Instance that every CEL rule in the CRD forbids, "+
			"so it is not evaluating CEL at all and nothing below is being tested.\n"+
			"x-kubernetes-validations needs Kubernetes 1.25 or newer; KUBEBUILDER_ASSETS is %q.\n"+
			"Point it at the version in the Makefile:\n"+
			"  cd backend/k8s && KUBEBUILDER_ASSETS=$(bin/setup-envtest use 1.33.0 -p path) go test ./controllers/...",
			os.Getenv("KUBEBUILDER_ASSETS"))
	}
}

func newInstance(name string, mutate func(*dcv1beta1.Instance)) *dcv1beta1.Instance {
	inst := &dcv1beta1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: dcv1beta1.InstanceSpec{
			Provider: "local",
			Cluster:  "kind-devicechain",
			Managed:  true,
			Profile:  "default",
		},
	}
	if mutate != nil {
		mutate(inst)
	}
	return inst
}

// The cluster binding is what `dcctl destroy` reads to decide which cluster to
// act on, and for `managed`, whether it may delete that cluster at all.
func TestTheAPIServerRefusesToRepointTheClusterBinding(t *testing.T) {
	c := withAPIServer(t)
	ctx := context.Background()

	update := func(t *testing.T, name string, mutate func(*dcv1beta1.Instance)) error {
		t.Helper()
		live := &dcv1beta1.Instance{}
		if err := c.Get(ctx, client.ObjectKey{Name: name}, live); err != nil {
			t.Fatal(err)
		}
		mutate(live)
		return c.Update(ctx, live)
	}

	t.Run("a named cluster cannot be renamed", func(t *testing.T) {
		inst := newInstance("bound", nil)
		if err := c.Create(ctx, inst); err != nil {
			t.Fatal(err)
		}
		if err := update(t, "bound", func(i *dcv1beta1.Instance) {
			i.Spec.Cluster = "someone-elses"
		}); err == nil {
			t.Fatal("the cluster was renamed in place")
		}
	})

	// 🔴 THE TWO-EDIT BYPASS, which a field-level rule did not catch. Removing an
	// optional field is not a transition the field's own rule ever sees, so
	// `remove, then set` walked straight through a rule whose message says it
	// cannot happen.
	t.Run("a named cluster cannot be removed and then re-set", func(t *testing.T) {
		inst := newInstance("twostep", nil)
		if err := c.Create(ctx, inst); err != nil {
			t.Fatal(err)
		}
		if err := update(t, "twostep", func(i *dcv1beta1.Instance) {
			i.Spec.Cluster = ""
		}); err == nil {
			t.Fatal("removing the cluster was accepted, which is half of a repoint")
		}
	})

	// 🔴 THE QUADRANT THE REWRITE COULD HAVE SILENTLY CHANGED, AND NOTHING COVERED.
	// The rule was rewritten to avoid a string literal (gofmt mangles one in a doc
	// comment; see the marker's own comment). The old form compared two ternaries
	// defaulting to an empty string, so it treated an ABSENT cluster and an EXPLICIT
	// EMPTY ONE as equal. The new form distinguishes them — which is stricter, and
	// deliberate, but it is a behaviour change that no test would have noticed.
	//
	// What must NOT change is that an adopted instance, which records no cluster at
	// all, can still be re-run: both sides absent has to be accepted, or every
	// --kube-context bootstrap breaks on its second run. That is the case this pins.
	t.Run("an adopted instance with no cluster can be re-run", func(t *testing.T) {
		c := withAPIServer(t)
		inst := newInstance("adopted-rerun", func(i *dcv1beta1.Instance) { i.Spec.Cluster = "" })
		if err := c.Create(context.Background(), inst); err != nil {
			t.Fatalf("creating an adopted instance: %v", err)
		}
		inst.Spec.Profile = "full"
		if err := c.Update(context.Background(), inst); err != nil {
			t.Fatalf("an adopted instance could not be re-run with no cluster on either side, "+
				"which would break every --kube-context bootstrap on its second run: %v", err)
		}
	})

	// ...and the same rule from the other side: an adopted instance records an
	// empty cluster honestly, and that emptiness must not become a free slot.
	t.Run("an adopted instance cannot be given a cluster later", func(t *testing.T) {
		inst := newInstance("adopted", func(i *dcv1beta1.Instance) { i.Spec.Cluster = "" })
		if err := c.Create(ctx, inst); err != nil {
			t.Fatal(err)
		}
		if err := update(t, "adopted", func(i *dcv1beta1.Instance) {
			i.Spec.Cluster = "somewhere-else"
		}); err == nil {
			t.Fatal("an adopted instance was bound to a named cluster after the fact")
		}
	})

	t.Run("provider is immutable", func(t *testing.T) {
		if err := c.Create(ctx, newInstance("prov", nil)); err != nil {
			t.Fatal(err)
		}
		if err := update(t, "prov", func(i *dcv1beta1.Instance) { i.Spec.Provider = "gcp" }); err == nil {
			t.Fatal("the provider was changed in place")
		}
	})

	t.Run("managed is immutable", func(t *testing.T) {
		if err := c.Create(ctx, newInstance("mgd", nil)); err != nil {
			t.Fatal(err)
		}
		if err := update(t, "mgd", func(i *dcv1beta1.Instance) { i.Spec.Managed = false }); err == nil {
			t.Fatal("managed was flipped, which changes whether destroy may delete the cluster")
		}
	})

	// 🔴 THE COUNTERWEIGHT, AND IT IS NOT A FORMALITY. Every rule above refuses a
	// change. A rule set that refused ORDINARY changes too would break every
	// upgrade while looking careful, and would pass all five tests above.
	t.Run("an ordinary re-run may change everything else", func(t *testing.T) {
		if err := c.Create(ctx, newInstance("rerun", nil)); err != nil {
			t.Fatal(err)
		}
		if err := update(t, "rerun", func(i *dcv1beta1.Instance) {
			i.Spec.ImageVersion = "v0.18.0"
			i.Spec.Profile = "full"
			i.Spec.HA = true
			i.Spec.Host = "dc.example.com"
			i.Spec.Monitoring = true
			i.Spec.CNPG = true
			i.Spec.GrafanaSSO = true
			i.Spec.ExtraFunctionalAreas = []string{"lwm2m-ingest"}
		}); err != nil {
			t.Fatalf("an ordinary re-run was refused: %v", err)
		}
	})
}

// A restore is a fact about the instance, and the ordinary re-run that follows it
// restores nothing — so the naive read-modify-write erases it.
func TestTheAPIServerRefusesToUnsetRestored(t *testing.T) {
	c := withAPIServer(t)
	ctx := context.Background()

	now := metav1.Now()
	inst := newInstance("restored", func(i *dcv1beta1.Instance) {
		i.Spec.Restored = true
		i.Spec.RestoredAt = &now
	})
	if err := c.Create(ctx, inst); err != nil {
		t.Fatal(err)
	}

	live := &dcv1beta1.Instance{}
	if err := c.Get(ctx, client.ObjectKey{Name: "restored"}, live); err != nil {
		t.Fatal(err)
	}
	live.Spec.Restored = false
	live.Spec.RestoredAt = nil
	if err := c.Update(ctx, live); err == nil {
		t.Fatal("a re-run erased the fact that this instance was restored from an archive")
	}

	// The counterweight: an instance that was never restored must stay writable.
	if err := c.Create(ctx, newInstance("fresh", nil)); err != nil {
		t.Fatalf("an ordinary instance was refused: %v", err)
	}
}

// A restore timestamp on an instance that says it was not restored is two halves
// of one fact disagreeing. dcctl refuses it; so must the API server, or the two
// answers differ depending on who wrote the object.
func TestTheAPIServerRefusesARestoreTimestampWithoutTheFact(t *testing.T) {
	c := withAPIServer(t)
	now := metav1.Now()
	err := c.Create(context.Background(), newInstance("mismatch", func(i *dcv1beta1.Instance) {
		i.Spec.RestoredAt = &now
	}))
	if err == nil {
		t.Fatal("an instance carrying a restore timestamp and restored=false was accepted")
	}
}

// An Instance with no spec at all declares nothing. The required fields INSIDE
// the spec are only checked once a spec exists, so without `spec` being required
// at the root the object that declares nothing passes every rule in the schema.
func TestTheAPIServerRefusesAnInstanceThatDeclaresNothing(t *testing.T) {
	c := withAPIServer(t)
	err := c.Create(context.Background(), &dcv1beta1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "empty"},
	})
	if err == nil {
		t.Fatal("an Instance with an empty spec was accepted")
	}
	if !apierrors.IsInvalid(err) {
		t.Errorf("the refusal was not a validation error: %v", err)
	}
}

// The object store is a block whose halves must agree: an s3 backend without its
// coordinates would deploy a store with nowhere to write, and a filesystem one with
// s3 settings (or the reverse) is two backends in one declaration. dcctl refuses
// each; so must the API server, or the answer depends on who wrote the object.
func TestTheAPIServerRefusesAnObjectStoreWhoseHalvesDisagree(t *testing.T) {
	c := withAPIServer(t)
	ctx := context.Background()

	for name, store := range map[string]*dcv1beta1.ObjectStoreSpec{
		"s3-without-coordinates":  {Backend: dcv1beta1.ObjectStoreS3},
		"filesystem-with-s3":      {Backend: dcv1beta1.ObjectStoreFilesystem, Size: "1Gi", S3: &dcv1beta1.S3ObjectStoreSpec{Bucket: "b"}},
		"filesystem-without-size": {Backend: dcv1beta1.ObjectStoreFilesystem},
		"s3-with-a-volume-size":   {Backend: dcv1beta1.ObjectStoreS3, Size: "1Gi", S3: &dcv1beta1.S3ObjectStoreSpec{Bucket: "b"}},
		"unknown-backend":         {Backend: "gcs"},
	} {
		store := store
		if err := c.Create(ctx, newInstance("os-"+name, func(i *dcv1beta1.Instance) {
			i.Spec.ObjectStore = store
		})); err == nil {
			t.Errorf("%s: an inconsistent object store was accepted", name)
		}
	}

	// The counterweights: the two well-formed shapes must stay writable.
	for name, store := range map[string]*dcv1beta1.ObjectStoreSpec{
		"good-filesystem": {Backend: dcv1beta1.ObjectStoreFilesystem, Size: "1Gi"},
		"good-s3":         {Backend: dcv1beta1.ObjectStoreS3, S3: &dcv1beta1.S3ObjectStoreSpec{Bucket: "b", Region: "us-east-1"}},
	} {
		store := store
		if err := c.Create(ctx, newInstance("os-"+name, func(i *dcv1beta1.Instance) {
			i.Spec.ObjectStore = store
		})); err != nil {
			t.Errorf("%s: a well-formed object store was refused: %v", name, err)
		}
	}
}

// A store's backend cannot change and the store cannot be removed once declared: nothing
// moves the objects, so either would leave them behind. dcctl refuses both; so must the API
// server, or a hand edit does what a re-run cannot.
func TestTheAPIServerRefusesToChangeOrRemoveTheObjectStore(t *testing.T) {
	c := withAPIServer(t)
	ctx := context.Background()

	if err := c.Create(ctx, newInstance("os-keep", func(i *dcv1beta1.Instance) {
		i.Spec.ObjectStore = &dcv1beta1.ObjectStoreSpec{Backend: dcv1beta1.ObjectStoreFilesystem, Size: "1Gi"}
	})); err != nil {
		t.Fatal(err)
	}
	live := &dcv1beta1.Instance{}
	if err := c.Get(ctx, client.ObjectKey{Name: "os-keep"}, live); err != nil {
		t.Fatal(err)
	}

	moved := live.DeepCopy()
	moved.Spec.ObjectStore = &dcv1beta1.ObjectStoreSpec{Backend: dcv1beta1.ObjectStoreS3,
		S3: &dcv1beta1.S3ObjectStoreSpec{Bucket: "bucket", Region: "us-east-1"}}
	if err := c.Update(ctx, moved); err == nil {
		t.Error("the object store was moved from a volume to a bucket")
	}

	removed := live.DeepCopy()
	removed.Spec.ObjectStore = nil
	if err := c.Update(ctx, removed); err == nil {
		t.Error("the object store was removed from the declaration")
	}

	// The counterweight: growing the volume is ordinary.
	grown := live.DeepCopy()
	grown.Spec.ObjectStore.Size = "2Gi"
	if err := c.Update(ctx, grown); err != nil {
		t.Errorf("growing the volume was refused: %v", err)
	}
}

func TestShardGroupsCRDValidation(t *testing.T) {
	c := withAPIServer(t)
	cases := []struct {
		name  string
		cfg   *dcv1beta1.ShardGroupsSpec
		valid bool
	}{
		{"shards-off", nil, true},
		{"shards-ha", &dcv1beta1.ShardGroupsSpec{Count: 2, Suffixes: []string{"inbound-events"}}, false},
		{"shards-on", &dcv1beta1.ShardGroupsSpec{Count: 2, Suffixes: []string{"inbound-events", "resolved-events"}}, true},
		{"shards-placed", &dcv1beta1.ShardGroupsSpec{Count: 2, Suffixes: []string{"inbound-events"}, PlacementTags: map[string]dcv1beta1.ShardPlacementTags{"0": {"dc-nats-0"}, "1": {"dc-nats-1"}}}, true},
		{"shards-small", &dcv1beta1.ShardGroupsSpec{Count: 1, Suffixes: []string{"inbound-events"}}, false},
		{"shards-large", &dcv1beta1.ShardGroupsSpec{Count: 6, Suffixes: []string{"inbound-events"}}, false},
		{"shards-empty", &dcv1beta1.ShardGroupsSpec{Count: 2, Suffixes: []string{}}, false},
		{"shards-typo", &dcv1beta1.ShardGroupsSpec{Count: 2, Suffixes: []string{"typo"}}, false},
		{"shards-duplicate", &dcv1beta1.ShardGroupsSpec{Count: 2, Suffixes: []string{"inbound-events", "inbound-events"}}, false},
		{"shards-wrong-tag", &dcv1beta1.ShardGroupsSpec{Count: 2, Suffixes: []string{"inbound-events"}, PlacementTags: map[string]dcv1beta1.ShardPlacementTags{"1": {"dc-nats-0"}}}, false},
		{"shards-outside", &dcv1beta1.ShardGroupsSpec{Count: 2, Suffixes: []string{"inbound-events"}, PlacementTags: map[string]dcv1beta1.ShardPlacementTags{"2": {"dc-nats-2"}}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst := newInstance(tc.name, func(i *dcv1beta1.Instance) { i.Spec.ShardGroups = tc.cfg })
			if tc.name == "shards-ha" {
				inst.Spec.HA = true
			}
			err := c.Create(t.Context(), inst)
			if tc.valid && err != nil {
				t.Fatalf("valid config rejected: %v", err)
			}
			if !tc.valid && !apierrors.IsInvalid(err) {
				t.Fatalf("invalid config accepted or wrong refusal: %v", err)
			}
		})
	}
}

// The sharding level is fixed at install: an instance's tenants were placed into its groups then, and
// nothing moves them. A field-level `self == oldSelf` would let it be removed and re-set in two
// edits (the cluster binding's lesson), so the rule is on the spec and every quadrant is pinned.
func TestTheAPIServerRefusesToChangeTheShardingLevel(t *testing.T) {
	c := withAPIServer(t)
	ctx := context.Background()
	update := func(t *testing.T, name string, mutate func(*dcv1beta1.Instance)) error {
		t.Helper()
		live := &dcv1beta1.Instance{}
		if err := c.Get(ctx, client.ObjectKey{Name: name}, live); err != nil {
			t.Fatal(err)
		}
		mutate(live)
		return c.Update(ctx, live)
	}
	create := func(t *testing.T, name, level string) {
		t.Helper()
		if err := c.Create(ctx, newInstance(name, func(i *dcv1beta1.Instance) { i.Spec.Sharding = level })); err != nil {
			t.Fatalf("creating %s with sharding %q: %v", name, level, err)
		}
	}

	t.Run("a level cannot be changed", func(t *testing.T) {
		create(t, "level-change", "scale")
		err := update(t, "level-change", func(i *dcv1beta1.Instance) { i.Spec.Sharding = "heavy" })
		if !apierrors.IsInvalid(err) {
			t.Fatalf("the level was changed in place: %v", err)
		}
	})
	t.Run("a level cannot be removed", func(t *testing.T) {
		create(t, "level-remove", "scale")
		err := update(t, "level-remove", func(i *dcv1beta1.Instance) { i.Spec.Sharding = "" })
		if !apierrors.IsInvalid(err) {
			t.Fatalf("the level was removed, which is half of a change: %v", err)
		}
	})
	t.Run("a level cannot be added to an instance installed without one", func(t *testing.T) {
		create(t, "level-add", "")
		err := update(t, "level-add", func(i *dcv1beta1.Instance) { i.Spec.Sharding = "scale" })
		if !apierrors.IsInvalid(err) {
			t.Fatalf("a level was added after install: %v", err)
		}
	})
	// The controls: an instance that keeps its level, or never had one, can still be re-run. A rule
	// that refused every update would pass the three above.
	t.Run("an instance keeping its level can be updated", func(t *testing.T) {
		create(t, "level-keep", "scale")
		if err := update(t, "level-keep", func(i *dcv1beta1.Instance) { i.Spec.Profile = "full" }); err != nil {
			t.Fatalf("an update that kept the level was refused: %v", err)
		}
	})
	t.Run("an instance without a level can be updated", func(t *testing.T) {
		create(t, "level-none", "")
		if err := update(t, "level-none", func(i *dcv1beta1.Instance) { i.Spec.Profile = "full" }); err != nil {
			t.Fatalf("an update of an instance with no level was refused: %v", err)
		}
	})
	t.Run("a level longer than 32 characters is refused", func(t *testing.T) {
		err := c.Create(ctx, newInstance("level-long", func(i *dcv1beta1.Instance) { i.Spec.Sharding = strings.Repeat("x", 33) }))
		if !apierrors.IsInvalid(err) {
			t.Fatalf("a 33-character level was accepted: %v", err)
		}
	})
}

// The shipped samples (config/samples) are resources the API server admits, CEL rules and all.
// A sample that the server refuses is documentation that cannot be followed.
func TestTheSamplesAreAdmittedByTheAPIServer(t *testing.T) {
	c := withAPIServer(t)
	dir := filepath.Join("..", "config", "samples")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "core_") || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		obj := &unstructured.Unstructured{}
		if err := sigsyaml.Unmarshal(b, &obj.Object); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		if err := c.Create(context.Background(), obj); err != nil {
			t.Errorf("%s was refused: %v", e.Name(), err)
		}
		n++
	}
	if n < 2 {
		t.Fatalf("checked %d sample(s); expected the Instance and the InstanceConfiguration", n)
	}
}
