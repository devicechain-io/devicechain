// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// instanceGVR addresses the cluster-scoped Instance resource through v1.
//
// Instance v1beta1 is deprecated (still served): every dcctl read and write goes through
// v1, so no run provokes the API server's deprecation warning. A v2 dcctl only ever acts
// on a cluster the v1.18 bridge has taken through install, whose Instance CRD the preflight
// has proved to serve v1 and v1beta1 with v1 storage, so there is no v1beta1 fallback to keep.
var instanceGVR = schema.GroupVersionResource{
	Group: "core.devicechain.io", Version: "v1", Resource: "instances",
}

// InstanceSpecFrom builds the declaration this run would write.
//
// 🔴 IT TAKES THE RESOLVED STATE, NOT argv, and that is the whole point of doing
// it here. Every value below has already been settled — the image source in the
// command layer, the cluster binding by EnsureCluster, the area set by
// ResolveEnabledAreas — so what lands in the cluster is what this run ACTUALLY
// deployed, not what was asked for. A declaration built from flags would record
// an empty registry as an empty registry and leave the next reader to re-derive
// a default that may have changed between releases.
//
// Two fields are deliberately inverted from the flags they come from. --no-tls
// and --no-monitoring are conveniences on a command line, where the default is
// implicit; a declaration is read by someone asking what this instance IS, and
// making them invert a negative to learn that Prometheus is installed is a
// needless step in front of the answer.
func InstanceSpecFrom(st *State, binding ClusterBinding, provider string) dcv1beta1.InstanceSpec {
	// The ingress host is RESOLVED here, not copied. stepRenderConfig defaults it
	// into st.Values, and the declaration is written before that step runs — so
	// reading the raw field would record an omitted host on every default
	// bootstrap, which is precisely the "leave the next reader to re-derive a
	// default that may have changed between releases" this function exists to
	// avoid. One definition of the default, consulted twice.
	host := st.IngressHost
	if host == "" {
		host = DefaultIngressHost
	}

	spec := dcv1beta1.InstanceSpec{
		Provider:      provider,
		Cluster:       binding.Cluster,
		Managed:       binding.Managed,
		Profile:       st.Profile,
		HA:            st.HA,
		Compact:       st.Compact,
		Size:          recordedSize(st),
		Sharding:      recordedSharding(st),
		Monitoring:    !st.NoMonitoring,
		CNPG:          !st.NoCNPG,
		Host:          host,
		TLS:           !st.NoTLS,
		ImageRegistry: st.ImageRegistry,
		ImageVersion:  st.ImageVersion,
		Restored:      st.Restore.RestoresEventStore(),
	}
	// The DELTA, not the expansion. st.EnabledAreas is the resolved union the chart
	// is told about; st.EnableAreas is what the operator asked for on top of the
	// profile. Recording the union would freeze a profile's membership into the
	// declaration, and a profile's membership is a property of the RELEASE — "full"
	// is contractually exhaustive, so it gains an area whenever the platform does.
	// A later dcctl would then deploy the old contents from this object and the new
	// ones from the equivalent command line.
	if len(st.EnableAreas) > 0 {
		spec.ExtraFunctionalAreas = append([]string(nil), st.EnableAreas...)
	}
	// The store as RESOLVED (the provider's default applied), for the reason the ingress
	// host is: an unset flag recorded as unset leaves the next reader to re-derive a default.
	spec.ObjectStore = st.ObjectStore.DeepCopy()
	// The fail-closed choice as made: nil is "never chose" and is recorded as that.
	spec.MQTTFailClosed = copyBoolPtr(st.MqttFailClosed)
	spec.MQTTWebSocket = copyBoolPtr(st.MQTTWebSocket)
	spec.MQTTDeviceUplinks = copyBoolPtr(st.MqttDeviceUplinks)
	if raw, ok := lookupPath(authoringValues(st), splitPath(shardGroupsValuesPath)); ok {
		b, _ := json.Marshal(raw)
		spec.ShardGroups = &dcv1beta1.ShardGroupsSpec{}
		_ = json.Unmarshal(b, spec.ShardGroups) // validated before declaration write
	}
	recordTrustedProxies(&spec, st)
	recordMQTTExposure(&spec, st)
	spec.BrokerMaxConnections = int32(st.BrokerMaxConnections)
	if spec.Restored {
		now := metav1.NewTime(time.Now().UTC())
		spec.RestoredAt = &now
	}
	return spec
}

// ValidateInstanceSpec judges a declaration on its own, before anything is
// written or acted on.
//
// The CRD carries the same rules as CEL, which is what stops a hand-edited CR.
// This is the check that runs on the SUPPORTED path, where dcctl is the only
// writer — so it is the one that has to be right, and the one worth testing.
func ValidateInstanceSpec(spec dcv1beta1.InstanceSpec) error {
	if spec.ShardGroups != nil {
		if spec.HA {
			return fmt.Errorf("shardGroups requires R1 streams; --ha requests replicated streams")
		}
		b, err := json.Marshal(spec.ShardGroups)
		if err != nil {
			return err
		}
		var raw interface{}
		if err := json.Unmarshal(b, &raw); err != nil {
			return err
		}
		vals := shardGroupsValues(raw)
		if _, err := shardGroupsFromValues(vals); err != nil {
			return err
		}
	}
	if _, err := CanonicalTrustedProxies(spec.TrustedProxies); len(spec.TrustedProxies) > 0 && err != nil {
		return fmt.Errorf("trustedProxies: %w", err)
	}
	if spec.MQTTExposure != "" && spec.MQTTExposure != MQTTExposureNone {
		if err := ValidateMQTTHost(spec.MQTTHost); err != nil {
			return fmt.Errorf("mqttHost: %w", err)
		}
	}
	if spec.Provider == "" {
		return fmt.Errorf("the instance declaration names no provider, so nothing could later " +
			"tell which kind of cluster this instance lives in")
	}
	if err := validateRecordedSize(spec); err != nil {
		return err
	}
	if err := validateRecordedSharding(spec); err != nil {
		return err
	}
	if spec.RestoredAt != nil && !spec.Restored {
		return fmt.Errorf("the instance declaration carries a restore timestamp and says the " +
			"instance was not restored")
	}
	if spec.Restored && spec.RestoredAt == nil {
		return fmt.Errorf("the instance declaration says this instance was restored and carries " +
			"no timestamp for it")
	}
	if err := ValidateObjectStore(spec.ObjectStore); err != nil {
		return fmt.Errorf("the instance declaration's object store is unusable: %w", err)
	}
	// 🔴 THE AREA SET IS JUDGED AGAINST THE CATALOG, not merely against itself.
	// This is the read-back check: a declaration is an INPUT to a later run, and an
	// unknown area or an unmet hard dependency in it is a bootstrap that fails
	// somewhere in the chart, minutes in, rather than here. ResolveEnabledAreas is
	// the same function the command layer runs over the same two values, so a
	// declaration that passes here is one dcctl can act on.
	if _, err := ResolveEnabledAreas(spec.Profile, spec.ExtraFunctionalAreas); err != nil {
		return fmt.Errorf("the instance declaration names an area set this build cannot "+
			"deploy: %w", err)
	}
	return nil
}

// ValidateInstanceSpecChange judges a declaration against the one already in the
// cluster.
//
// 🔴 THE IMMUTABLE FIELDS ARE THE BINDING, AND THE REASON IS DESTROY. provider,
// cluster and managed together answer "which cluster is this instance in, and is
// that cluster ours to delete". Rewriting any of them on a re-run does not move
// the instance — the instance stays exactly where it is — it moves the ANSWER,
// so a later `dcctl destroy` reads a binding that describes somewhere else.
// `managed` is the sharpest: flipping it false-to-true turns a scoped teardown
// into a cluster deletion.
//
// Everything else is expected to change. That is what `dcctl upgrade` is for —
// bootstrap no longer re-writes a declaration at all, because it refuses to run
// against an instance that already has one.
func ValidateInstanceSpecChange(existing, desired dcv1beta1.InstanceSpec) error {
	for _, f := range []struct {
		name        string
		was, is     string
		consequence string
	}{
		{"provider", existing.Provider, desired.Provider,
			"an instance cannot move between providers in place"},
		{"cluster", existing.Cluster, desired.Cluster,
			"a later `dcctl destroy` would be pointed at a different cluster"},
		{"managed", fmt.Sprint(existing.Managed), fmt.Sprint(desired.Managed),
			"it records whether the instance lives in the cluster dcctl names by convention or in one it was pointed at"},
	} {
		if f.was != f.is {
			return fmt.Errorf("this run would change the instance's %s from %q to %q, and that "+
				"binding is fixed at bootstrap: %s. If the instance really does live somewhere "+
				"else now, destroy it from the cluster that holds it and bootstrap it again",
				f.name, f.was, f.is, f.consequence)
		}
	}
	if err := validateObjectStoreChange(existing.ObjectStore, desired.ObjectStore); err != nil {
		return err
	}
	return ValidateInstanceSpec(desired)
}

// validateObjectStoreChange refuses the changes to a store that would strand or lose what
// it holds. Nothing moves objects between stores, so each of these leaves them behind (or,
// for a volume, asks Kubernetes to shrink or re-home one) and reports success.
//
// Allowed: adding a store to an instance that had none, growing a volume, and changing which
// Secret the credentials come from or the path style.
func validateObjectStoreChange(e, d *dcv1beta1.ObjectStoreSpec) error {
	const keep = "Nothing moves the objects already stored, so they would be left behind. Keep the " +
		"setting, or destroy the instance and bootstrap it again"
	if e == nil {
		return nil
	}
	if d == nil {
		return fmt.Errorf("this run would remove the instance's object store (%s), and the logos and "+
			"artifacts on it with it. %s", e.Backend, keep)
	}
	if e.Backend != d.Backend {
		return fmt.Errorf("this run would change the instance's object store from %s to %s. %s", e.Backend, d.Backend, keep)
	}
	switch e.Backend {
	case dcv1beta1.ObjectStoreFilesystem:
		was, errWas := resource.ParseQuantity(e.Size)
		is, errIs := resource.ParseQuantity(d.Size)
		if errWas == nil && errIs == nil && is.Cmp(was) < 0 {
			return fmt.Errorf("this run would shrink the object store volume from %s to %s, and "+
				"Kubernetes cannot shrink a volume. Keep the size or grow it", e.Size, d.Size)
		}
		if e.StorageClass != d.StorageClass {
			return fmt.Errorf("this run would change the object store's storage class, which would "+
				"provision a new empty volume. %s", keep)
		}
		if normalAccessMode(e.AccessMode) != normalAccessMode(d.AccessMode) {
			return fmt.Errorf("this run would change the object store's access mode. %s", keep)
		}
	case dcv1beta1.ObjectStoreS3:
		if e.S3 != nil && d.S3 != nil {
			switch {
			case e.S3.Bucket != d.S3.Bucket:
				return fmt.Errorf("this run would change the object store's bucket. %s", keep)
			case e.S3.Endpoint != d.S3.Endpoint:
				return fmt.Errorf("this run would change the object store's endpoint. %s", keep)
			case e.S3.Region != d.S3.Region:
				return fmt.Errorf("this run would change the object store's region. %s", keep)
			}
		}
	}
	return nil
}

// normalAccessMode reads an unset access mode as the chart does: ReadWriteOnce.
func normalAccessMode(m string) string {
	if m == "" {
		return "ReadWriteOnce"
	}
	return m
}

// ReadInstanceCR returns the declaration in the cluster, or nil when there is
// none.
//
// 🔴 nil MEANS "THERE IS NO DECLARATION", AND NOTHING ELSE. A CRD that is not
// installed and an API server that will not answer are both "we could not tell",
// and both fail — the same rule DeployedInstanceConfig follows, for the same
// reason: reading "cannot tell" as "nothing there" is the direction that
// silently re-bootstraps over a live instance.
func ReadInstanceCR(ctx context.Context, kubeContext, id string) (*dcv1beta1.Instance, error) {
	dyn, _, _, err := kubeClients(kubeContext)
	if err != nil {
		return nil, fmt.Errorf("connecting to the cluster to read the instance declaration: %w", err)
	}
	return readInstanceCR(ctx, dyn, id)
}

func readInstanceCR(ctx context.Context, dyn dynamic.Interface, id string) (*dcv1beta1.Instance, error) {
	inst, _, err := readInstanceCRObject(ctx, dyn, id)
	return inst, err
}

// readInstanceCRForWrite is readInstanceCR for a caller about to write the declaration back
// WHOLE. It refuses a declaration carrying fields this dcctl does not know, because the write
// would erase them (see unknownDeclarationFields). A reader that only reads keeps using
// readInstanceCR: refusing to READ a newer declaration would block destroy and status, which
// lose nothing by ignoring a field.
func readInstanceCRForWrite(ctx context.Context, dyn dynamic.Interface, id string) (*dcv1beta1.Instance, error) {
	inst, obj, err := readInstanceCRObject(ctx, dyn, id)
	if err != nil || inst == nil {
		return inst, err
	}
	if unknown := unknownDeclarationFields(obj); len(unknown) > 0 {
		return nil, errDeclarationFromNewerDcctl(id, unknown)
	}
	return inst, nil
}

// readInstanceCRObject reads the declaration, returning it decoded and as the cluster holds it.
func readInstanceCRObject(ctx context.Context, dyn dynamic.Interface, id string) (*dcv1beta1.Instance, map[string]interface{}, error) {
	obj, err := dyn.Resource(instanceGVR).Get(ctx, id, metav1.GetOptions{})
	if err != nil {
		if isInstanceNotFound(err, id) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("reading the instance declaration %q: %w. Refusing to continue: "+
			"if a declaration IS there, treating this as a fresh install would re-bootstrap over "+
			"a live instance", id, err)
	}
	inst := &dcv1beta1.Instance{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, inst); err != nil {
		return nil, nil, fmt.Errorf("decoding the instance declaration %q: %w", id, err)
	}
	return inst, obj.Object, nil
}

// isInstanceNotFound distinguishes "this instance is not declared" from "the
// Instance CRD is not installed", which the dynamic client reports IDENTICALLY.
//
// 🔴 THIS IS THE DISTINCTION THE FUNCTION ABOVE PROMISES AND ALMOST DID NOT MAKE.
// A Get through the dynamic client carries no RESTMapper, so a missing resource
// TYPE comes back from the API server as a plain 404 — apierrors.IsNotFound is
// true for both, and meta.IsNoMatchError never fires. Reading the first as "no
// declaration" is the direction that re-bootstraps over a live instance: an
// operator pointed at a cluster whose CRDs have not been installed yet would be
// told the instance is new.
//
// The two are separable by the Details the API server attaches: a missing OBJECT
// names the object and its group, a missing RESOURCE TYPE names neither.
func isInstanceNotFound(err error, id string) bool {
	return isNamedObjectNotFound(err, instanceGVR.Group, id)
}

func isNamedObjectNotFound(err error, group, id string) bool {
	if !apierrors.IsNotFound(err) {
		return false
	}
	var se apierrors.APIStatus
	if !errors.As(err, &se) {
		return false
	}
	d := se.Status().Details
	return d != nil && d.Name == id && d.Group == group
}

// instanceToUnstructured converts the typed object for the dynamic client.
//
// The TYPE stays the source of truth even though the client is dynamic, which is
// what keeps the closed list closed: a field that is not on InstanceSpec cannot
// reach the cluster by being spelled correctly in a map literal.
func instanceToUnstructured(inst *dcv1beta1.Instance) (*unstructured.Unstructured, error) {
	inst.APIVersion = instanceGVR.GroupVersion().String()
	inst.Kind = "Instance"
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(inst)
	if err != nil {
		return nil, err
	}
	return &unstructured.Unstructured{Object: raw}, nil
}

// WriteInstanceCR records the declaration in the cluster: creating it when there
// is none, updating the spec when there is.
//
// 🔴 IT READS BEFORE IT WRITES, AND THE READ IS NOT AN OPTIMISATION. An update
// has to be judged against what is already there — see
// ValidateInstanceSpecChange — because the fields that must not move are exactly
// the ones a blind write would move silently.
//
// The claim that makes this safe under two operators is NOT here and is not a
// field on this object: it is a coordination.k8s.io Lease named `dcctl` in the
// operator namespace (claim.go), which carries the holder and the heartbeat. What
// is here is the declaration itself. dcctl never writes status — the operator is
// its only writer — so the only things this file puts on the object beside the
// spec are the provenance and phase annotations.
//
// It is the BOOTSTRAP path's entry point, which is why it names the phase its
// caller is in (through writeBootstrapDecl) rather than taking one: its single caller is the claim step, and a
// step that could declare an instance under any phase it liked is a step that can
// lie about which verb is running. The verb that needed a different word grew its
// own caller of the inner function instead — see recordUpgradedVersion.
//
// building says whether this run is BUILDING the instance — step 3 found no
// configuration document, or found the record that its first bootstrap never
// finished — and so whether the declaration is marked unfinished
// (AnnotationBootstrapUnfinished) or cleared of the mark. See firstBootstrapMark.
func WriteInstanceCR(ctx context.Context, kubeContext, id string, spec dcv1beta1.InstanceSpec, dcctlVersion string, building bool) error {
	dyn, _, _, err := kubeClients(kubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to record the instance declaration: %w", err)
	}
	return writeBootstrapDecl(ctx, dyn, id, spec, dcctlVersion, building)
}

// writeBootstrapDecl is WriteInstanceCR with the client supplied, and it is where the
// building→mark decision lives.
//
// 🔴 THE DECISION IS ON THIS SIDE OF THE SEAM ON PURPOSE. Mapped inside WriteInstanceCR,
// it sat between a stubbed step (stepDeclareInstance's writeInstanceDeclaration) and a
// function the tests called with the mark already chosen (writeInstanceDecl), so no test
// ran it — and a building run mapped to markLive is a bootstrap that never writes the
// record, which is every failed bootstrap refused again on its re-run.
func writeBootstrapDecl(ctx context.Context, dyn dynamic.Interface, id string, spec dcv1beta1.InstanceSpec, dcctlVersion string, building bool) error {
	mark := markLive
	if building {
		mark = markUnfinished
	}
	return writeInstanceDecl(ctx, dyn, id, spec, dcctlVersion, dcv1beta1.PhaseBootstrapping, mark)
}

// firstBootstrapMark is what a declaration write does with AnnotationBootstrapUnfinished.
type firstBootstrapMark int

const (
	// markCarried leaves the record as it is — except that setPhase drops one sitting
	// beside Ready, which is inert and must not be revived by a phase move. The upgrade's
	// write: an upgrade neither starts nor declares a first bootstrap.
	markCarried firstBootstrapMark = iota
	// markUnfinished writes the record. A bootstrap that is BUILDING the instance.
	//
	// 🔴 ON AN EXISTING DECLARATION TOO, and that is safe for the reason the run was let
	// through at all: step 3 found no configuration document (so nothing here has ever
	// served) or found the record already there. A declaration left by an earlier release
	// with no document behind it is thereby brought inside the fix, rather than left to
	// fail late with no record and be refused as live.
	markUnfinished
	// markLive removes it. A bootstrap let through over a LIVE instance by a carve-out
	// (a restore, --allow-legacy-db-removal): such a run must never leave a record behind
	// it, or its failure would hand the next plain bootstrap a running instance.
	markLive
)

// writeInstanceCR is WriteInstanceCR with the client supplied.
//
// Split for the same reason ReadInstanceCR/readInstanceCR is, two functions up:
// the refusals this function makes — a declaration that is terminating, and one
// whose phase says a destroy did not finish — are the part worth testing, and
// they were unreachable while the only entry point built its own client from a
// kubeconfig. A branch that needs a live cluster to reach is a branch that goes
// untested.
//
// 🔴 THE PHASE IS A PARAMETER BECAUSE HARD-CODING IT MADE THE ANNOTATION LIE. This
// function stamped Bootstrapping on every write, and `dcctl upgrade` writes the
// declaration too (recordUpgradedVersion) — so an instance that had ever been
// upgraded read Bootstrapping for good, and any reader of the phase would have
// reported a bootstrap in progress over a healthy instance. A field that names
// which verb is running cannot be filled in by the function every verb shares.
func writeInstanceCR(ctx context.Context, dyn dynamic.Interface, id string, spec dcv1beta1.InstanceSpec, dcctlVersion, phase string) error {
	return writeInstanceDecl(ctx, dyn, id, spec, dcctlVersion, phase, markCarried)
}

// writeInstanceDecl is writeInstanceCR with one more decision: what the write does with
// the first-bootstrap record. Only the bootstrap's write (writeBootstrapDecl) decides
// it; every other writer carries it.
func writeInstanceDecl(ctx context.Context, dyn dynamic.Interface, id string, spec dcv1beta1.InstanceSpec,
	dcctlVersion, phase string, mark firstBootstrapMark, hold ...*Writers) error {
	if err := ValidateInstanceSpec(spec); err != nil {
		return err
	}
	// Read for WRITE: this replaces the declaration whole, so a field this dcctl does not know
	// would not survive it. See unknownDeclarationFields.
	existing, err := readInstanceCRForWrite(ctx, dyn, id)
	if err != nil {
		return err
	}
	write, err := prepareValidatedInstanceDecl(dyn, id, existing, spec, dcctlVersion, phase, mark, hold...)
	if err != nil {
		return err
	}
	return write(ctx)
}

// prepareValidatedInstanceDecl builds the request against the caller's snapshot
// so an upgrade can confirm the lease after preparation and before dispatch.
func prepareValidatedInstanceDecl(dyn dynamic.Interface, id string, existing *dcv1beta1.Instance,
	spec dcv1beta1.InstanceSpec, dcctlVersion, phase string, mark firstBootstrapMark, hold ...*Writers) (instanceWrite, error) {
	recovery := len(hold) > 0
	if err := checkRecoveryDeclaration(existing, recovery); err != nil {
		return nil, err
	}
	if existing != nil && existing.Annotations[dcv1beta1.AnnotationPhase] == dcv1beta1.PhaseDestroying {
		// 🔴 THIS IS THE READER THE PHASE ANNOTATION EXISTS FOR. Writing it and
		// never consulting it would make it the thing this slice criticises
		// elsewhere: recorded correctly, connected to nothing.
		//
		// A declaration reading Destroying means a destroy started and did not
		// finish, so the cluster holds some part of an instance and no longer holds
		// the rest. Bootstrapping over that produces a half-old, half-new instance
		// whose failures are attributed to the new run.
		return nil, fmt.Errorf("instance %q was part-way through being destroyed and the destroy did not finish; "+
			"the cluster still holds some of it. Finish the teardown with `dcctl destroy %s` and bootstrap "+
			"afterwards, or, if you are certain nothing of it remains, drop the declaration with "+
			"`dcctl instances release %s`", id, id, id)
	}
	if existing != nil && existing.DeletionTimestamp != nil {
		// 🔴 A TERMINATING DECLARATION IS NOT ADOPTABLE, and saying so is more
		// honest than appearing to resume it. Kubernetes deletion is one-way:
		// once deletionTimestamp is set there is no API to clear it, so an
		// "adopt" here would write a spec into an object that is going to vanish
		// the moment its finalizer clears — a bootstrap that reports success over
		// a declaration with a delete already committed against it.
		return nil, fmt.Errorf("instance %q is being destroyed (its declaration is marked for deletion); "+
			"finish it with `dcctl destroy %s`, or release the declaration without destroying "+
			"anything with `dcctl instances release %s`", id, id, id)
	}

	inst := &dcv1beta1.Instance{}
	if existing != nil {
		if err := ValidateInstanceSpecChange(existing.Spec, spec); err != nil {
			return nil, err
		}
		inst = existing.DeepCopy()
	}
	inst.Name = id
	if existing != nil {
		// Recovery policy belongs to the declaration and can be edited independently of dcctl.
		spec.Recovery = existing.Spec.Recovery.DeepCopy()
		// 🔴 THE RESTORE FACT IS CARRIED FORWARD, and this is the difference between
		// a declaration and a transcript of the last command line. A restore only
		// happens when the cluster is CREATED; every re-run after it is flagless, so
		// a wholesale spec replacement would write restored=false over an instance
		// whose databases genuinely did come from an archive — quietly, on a green
		// run. The API server refuses the write too; this is what stops dcctl
		// attempting it.
		if existing.Spec.Restored && !spec.Restored {
			spec.Restored = true
			spec.RestoredAt = existing.Spec.RestoredAt
		}
	}
	inst.Spec = spec
	applyProvenance(inst, dcctlVersion)
	setPhase(inst, phase)
	if recovery {
		inst.Annotations[recoveryHoldAnnotation] = "held"
	}
	switch mark {
	case markUnfinished:
		inst.Annotations[dcv1beta1.AnnotationBootstrapUnfinished] = dcv1beta1.BootstrapUnfinished
	case markLive:
		delete(inst.Annotations, dcv1beta1.AnnotationBootstrapUnfinished)
	}
	addFinalizer(inst)

	obj, err := instanceToUnstructured(inst)
	if err != nil {
		return nil, err
	}
	write := func(ctx context.Context) error {
		if existing == nil {
			_, err := dyn.Resource(instanceGVR).Create(ctx, obj, metav1.CreateOptions{})
			return err
		}
		_, err := dyn.Resource(instanceGVR).Update(ctx, obj, metav1.UpdateOptions{})
		return err
	}
	return func(ctx context.Context) error {
		var err error
		if recovery {
			err = hold[0].Attempt(ctx, "writing the held instance declaration", 0, write)
		} else {
			err = write(ctx)
		}
		if existing == nil {
			if err != nil {
				return fmt.Errorf("recording the instance declaration %q: %w", id, err)
			}
			return nil
		}
		// The object carries the resourceVersion the read returned, which makes this
		// Update a compare-and-swap: a declaration that changed underneath us is
		// refused with a Conflict rather than overwritten.
		//
		// The claim Lease excludes other dcctl runs. The precondition also protects
		// writes from other clients, including the operator and direct CR edits.
		if err != nil {
			if apierrors.IsConflict(err) {
				return fmt.Errorf("the declaration for instance %q changed while this run was writing it; "+
					"something else is editing it — re-run once you know what: %w", id, err)
			}
			return fmt.Errorf("updating the instance declaration %q: %w", id, err)
		}
		return nil
	}, nil
}

// setPhase records what this run is TRYING to do. See AnnotationPhase: it is
// intent, and it is deliberately not in status, which belongs to the operator.
//
// It also applies the one rule the first-bootstrap record follows on EVERY phase
// write (see firstBootstrapRecordSurvives), so no writer of the phase can forget it.
func setPhase(inst *dcv1beta1.Instance, phase string) {
	if inst.Annotations == nil {
		inst.Annotations = map[string]string{}
	}
	if !firstBootstrapRecordSurvives(inst.Annotations[dcv1beta1.AnnotationPhase], phase) {
		delete(inst.Annotations, dcv1beta1.AnnotationBootstrapUnfinished)
	}
	inst.Annotations[dcv1beta1.AnnotationPhase] = phase
}

// firstBootstrapRecordSurvives says whether AnnotationBootstrapUnfinished may stay on a
// declaration whose phase moves from current to next.
//
// 🔴 THE RECORD NEVER OUTLIVES A READY, IN EITHER DIRECTION.
//   - INTO Ready: a run that ended well has made the instance live, whichever verb it
//     was, and a record left beside it is a later bootstrap let through over a running
//     instance. Removed in the same write, so no reader sees one without the other.
//   - OUT OF Ready: a record already beside Ready is inert (bootstrapUnfinished ignores
//     it) — only a dcctl from before the record leaves one there. Moving the phase away
//     would REVIVE it over a live instance, so the move drops it.
func firstBootstrapRecordSurvives(current, next string) bool {
	return current != dcv1beta1.PhaseReady && next != dcv1beta1.PhaseReady
}

// addFinalizer keeps a hand-deleted declaration readable until destroy has run.
// See FinalizerInstance for why the immutability rules depend on it.
func addFinalizer(inst *dcv1beta1.Instance) {
	for _, f := range inst.Finalizers {
		if f == dcv1beta1.FinalizerInstance {
			return
		}
	}
	inst.Finalizers = append(inst.Finalizers, dcv1beta1.FinalizerInstance)
}

// removeFinalizer drops it, reporting whether it was there.
func removeFinalizer(inst *dcv1beta1.Instance) bool {
	out := inst.Finalizers[:0]
	found := false
	for _, f := range inst.Finalizers {
		if f == dcv1beta1.FinalizerInstance {
			found = true
			continue
		}
		out = append(out, f)
	}
	inst.Finalizers = out
	return found
}

// applyProvenance stamps who wrote this declaration and when, leaving every other
// annotation alone.
//
// A named function rather than four inline lines so the set it writes can be
// asserted on: annotations are published with the object and sit outside the
// closed-list checks that cover the spec.
func applyProvenance(inst *dcv1beta1.Instance, dcctlVersion string) {
	if inst.Annotations == nil {
		inst.Annotations = map[string]string{}
	}
	inst.Annotations[dcv1beta1.AnnotationLastAppliedBy] = dcctlVersion
	inst.Annotations[dcv1beta1.AnnotationLastAppliedAt] = time.Now().UTC().Format(time.RFC3339)
}

// SetInstancePhase records intent on an existing declaration, leaving the spec
// untouched.
//
// 🔴 Callers that are about to DELETE something must call this first, not after.
// The value of the phase is entirely in its ordering: written before the first
// destructive act, a process killed at any later point leaves a declaration that
// says Destroying, which is true. Written afterwards, the same kill leaves one
// that still says Ready over an instance that is half gone — which is the failure
// the field exists to prevent, reintroduced by call-site ordering.
//
// A declaration that is not there is not an error. Phase is a courtesy to the next
// reader, and failing a destroy because the thing it is destroying was never
// declared would be the tail wagging the dog.
func SetInstancePhase(ctx context.Context, kubeContext, id, phase string) error {
	dyn, _, _, err := kubeClients(kubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to record the instance phase: %w", err)
	}
	return setInstancePhase(ctx, dyn, id, phase)
}

// setInstancePhase is SetInstancePhase with the client supplied, split for the
// reason writeInstanceCR is split from WriteInstanceCR: a caller that already
// holds a client should not build a second one from a kubeconfig, and a write
// only reachable through a kubeconfig is a write no test can watch.
func setInstancePhase(ctx context.Context, dyn dynamic.Interface, id, phase string) error {
	existing, err := readInstanceCR(ctx, dyn, id)
	if err != nil {
		return err
	}
	if existing == nil {
		return nil
	}
	return patchInstancePhase(ctx, dyn, existing, phase, false)
}

// patchInstancePhase changes the phase and first-bootstrap record atomically.
// Terminal stamps use the revision checked for teardown. Starting teardown can
// still record Destroying across concurrent operator status updates.
func patchInstancePhase(ctx context.Context, dyn dynamic.Interface, existing *dcv1beta1.Instance, phase string, conditional bool) error {
	annotations := map[string]any{dcv1beta1.AnnotationPhase: phase}
	if _, has := existing.Annotations[dcv1beta1.AnnotationBootstrapUnfinished]; has &&
		!firstBootstrapRecordSurvives(existing.Annotations[dcv1beta1.AnnotationPhase], phase) {
		annotations[dcv1beta1.AnnotationBootstrapUnfinished] = nil
	}
	metadata := map[string]any{"annotations": annotations}
	if conditional {
		metadata["resourceVersion"] = existing.ResourceVersion
	}
	patch, err := json.Marshal(map[string]any{"metadata": metadata})
	if err != nil {
		return err
	}
	if _, err := dyn.Resource(instanceGVR).Patch(ctx, existing.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("recording phase %q on instance %q: %w", phase, existing.Name, err)
	}
	return nil
}

// ReleaseInstanceDeclaration removes the finalizer so the declaration can be
// deleted, and deletes it if a delete is already pending.
//
// 🔴 This is the escape hatch a finalizer obliges, and it is a real command rather
// than a documented `kubectl patch` because the alternative is a cluster carrying
// an object nobody can remove. It destroys NOTHING: the namespaces, databases and
// volumes the declaration describes are all still there afterwards, which is
// exactly why the caller has to say out loud that it is what they want.
func ReleaseInstanceDeclaration(ctx context.Context, kubeContext, id string) (released bool, err error) {
	dyn, _, _, err := kubeClients(kubeContext)
	if err != nil {
		return false, fmt.Errorf("connecting to the cluster to release the instance declaration: %w", err)
	}
	return releaseInstanceDeclaration(ctx, dyn, id)
}

// releaseInstanceDeclaration is ReleaseInstanceDeclaration with the client supplied, so the
// writes it makes can be watched by a test.
func releaseInstanceDeclaration(ctx context.Context, dyn dynamic.Interface, id string) (released bool, err error) {
	return releaseDeclaration(ctx, dyn, id, nil, func(ctx context.Context) error {
		return RefuseForPendingOperation(ctx, dyn, id, "a declaration release")
	})
}

func releaseDeclaration(ctx context.Context, dyn dynamic.Interface, id string, original *dcv1beta1.Instance,
	confirm func(context.Context) error) (released bool, err error) {
	existing, err := readInstanceCR(ctx, dyn, id)
	if err != nil {
		return false, err
	}
	if existing == nil {
		return false, fmt.Errorf("instance %q is not declared on this cluster", id)
	}
	if original != nil && existing.UID != original.UID {
		return false, fmt.Errorf("refusing to release a replacement declaration for instance %q", id)
	}
	inst := existing.DeepCopy()
	if !removeFinalizer(inst) && inst.DeletionTimestamp == nil {
		// 🔴 NO FINALIZER IS NOT "ALREADY RELEASED". A run that lost the lock (or died)
		// between the finalizer patch and the delete leaves exactly this: a live declaration,
		// still reading Destroying, that refuses every later bootstrap. Delete it; the
		// UID precondition still keeps the delete to the object that was read.
		if err := deleteReadDeclaration(ctx, dyn, id, existing, confirm); err != nil {
			return false, err
		}
		return true, nil
	}
	// 🔴 A PATCH OF THE FINALIZERS ALONE, NOT AN UPDATE OF THE WHOLE OBJECT. This is the escape
	// hatch for a cluster whose operator is gone or moved, which is exactly when the declaration
	// may carry fields this dcctl does not know; a whole-object Update would erase them on the
	// way out. The resourceVersion in the patch makes it a compare-and-swap, so a finalizer or
	// spec change made since the read is refused rather than overwritten.
	patch, err := finalizerPatch(existing.ResourceVersion, inst.Finalizers)
	if err != nil {
		return false, err
	}
	if err := confirm(ctx); err != nil {
		return false, err
	}
	if _, err := dyn.Resource(instanceGVR).Patch(ctx, id, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		if apierrors.IsConflict(err) {
			return false, fmt.Errorf("the declaration for instance %q changed while it was being released; "+
				"something else is editing it -- re-run once you know what", id)
		}
		return false, fmt.Errorf("removing the finalizer from instance %q: %w", id, err)
	}
	// With the finalizer gone a pending delete completes on its own. When there is
	// no pending delete the caller asked to release a live declaration, so delete
	// it explicitly — otherwise the command would report success having done
	// nothing a reader can see. The UID precondition keeps the delete to the object
	// that was read: a declaration recreated under the same name in between is not it.
	if inst.DeletionTimestamp == nil {
		if err := deleteReadDeclaration(ctx, dyn, id, existing, confirm); err != nil {
			return false, err
		}
	}
	return true, nil
}

// deleteReadDeclaration deletes the declaration that was read, and only that one.
func deleteReadDeclaration(ctx context.Context, dyn dynamic.Interface, id string, existing *dcv1beta1.Instance,
	confirm func(context.Context) error) error {
	if err := confirm(ctx); err != nil {
		return err
	}
	uid := existing.UID
	if err := dyn.Resource(instanceGVR).Delete(ctx, id, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("deleting the declaration for instance %q: %w", id, err)
	}
	return nil
}

// finalizerPatch is the merge patch that sets the finalizer list to exactly finalizers, guarded
// by the resourceVersion it was computed from. A merge patch REPLACES a list, so the list sent is
// the whole of what should remain; an empty one is sent as null, which removes the field.
func finalizerPatch(resourceVersion string, finalizers []string) ([]byte, error) {
	meta := map[string]interface{}{"resourceVersion": resourceVersion}
	if len(finalizers) == 0 {
		meta["finalizers"] = nil
	} else {
		meta["finalizers"] = finalizers
	}
	return json.Marshal(map[string]interface{}{"metadata": meta})
}
