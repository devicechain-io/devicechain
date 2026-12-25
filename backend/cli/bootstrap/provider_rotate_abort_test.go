// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
)

// abortRig drives forward and abort runs of one rotation against the
// rollout fixture. The databases are one flag: whether the switch committed.
type abortRig struct {
	t    *testing.T
	f    *rolloutFixture
	h    *installHarness
	o    ProviderRotateOptions
	base providerReceipt // the completed receipt the rotation starts from
	// switched is the database: the rotation's switch has committed.
	switched bool
	// commit cuts a forward run right after (true) or right before (false)
	// its database commit. nil cuts nothing.
	commit *bool
	// stopAt cuts a run right after the first receipt write of this step.
	stopAt string
	// proofs counts the abort proofs. lateCommit opens a switch transaction
	// just after the given proof has read: its COMMIT is in flight, invisible
	// to reads, and lands as soon as that proof returns.
	proofs, lateCommit int
	// open is that transaction. It holds the switch's lock until it commits.
	open bool
	// skipProof is the planted control: the proof always says "unswitched".
	skipProof bool
	// holdOff is the other planted control: the exclusion does not exclude,
	// so the decision runs while a switch is still open.
	holdOff bool
	// holding is true while the exclusion holds; held records the receipt
	// steps written under it.
	holding bool
	held    map[string]bool
	// onProof runs inside the given proof, after its read.
	onProof map[int]func()
	// afterDecide runs once a decision has been made under the hold, as a
	// change the hold does not exclude (the runtime role altering its own
	// password) can. loseHold makes that hold's session end before the hold
	// does.
	afterDecide func()
	loseHold    bool
	// loseReply cuts the run right after it creates this Secret: the create
	// lands and its reply is lost. beforeDelete runs between an abort's GET
	// and its DELETE of a staged Secret.
	loseReply    string
	beforeDelete func(name string)
	// advertised is the signer the serving endpoints advertise. Empty: the
	// one in use, "old" until the switch.
	advertised string
	probed     []string
	// casAt is the write number of the first aborting CAS.
	casAt   int
	events  []string
	stepped map[string]bool
	// stopCompleted cuts a run right after its completion CAS, before Helm
	// is marked deployed.
	stopCompleted bool
	// idpDown is what the external issuer's live discovery and JWKS check
	// answers. nil: it passes.
	idpDown error
}

var secretsResource = v1.SchemeGroupVersion.WithResource("secrets")

func newAbortRig(t *testing.T, credential string) *abortRig {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	rotationController(t, f)
	g := &abortRig{t: t, f: f, h: h, stepped: map[string]bool{}, held: map[string]bool{}, onProof: map[int]func(){}}
	g.o = ProviderRotateOptions{ProviderInstallOptions: h.o, Credential: credential}
	g.o.Request, g.o.Operation = "rotate-abort", "rotate"
	if credential == "identity-db" {
		yes := true
		g.o.CandidateSecret = "candidate"
		require.NoError(t, f.k.Tracker().Add(&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "candidate", Namespace: "fleet", UID: "candidate", ResourceVersion: "1"}, Immutable: &yes,
			Data: map[string][]byte{"plan": []byte(h.p.digest()), "request": []byte(g.o.Request), "candidate": []byte(strings.Repeat("c", 32))}}))
	}
	// Count staged Secret creations and every Secret deletion as writes, so a
	// cut can land after each. A delete honours its preconditions as the API
	// server does.
	prependFakeReactor(&f.k.Fake, "create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		s := a.(kt.CreateAction).GetObject().(*v1.Secret)
		if strings.HasPrefix(s.Name, "sh.helm.") {
			return false, nil, nil
		}
		s.UID, s.ResourceVersion, s.Namespace = types.UID(s.Name), "1", "fleet"
		if err := f.k.Tracker().Create(secretsResource, s, "fleet"); err != nil {
			return true, nil, err
		}
		if g.loseReply == s.Name {
			g.loseReply = ""
			panic("interrupted after the create landed")
		}
		g.wrote("create " + s.Name)
		return true, s, nil
	})
	prependFakeReactor(&f.k.Fake, "delete", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		name := a.(kt.DeleteAction).GetName()
		pre := a.(kt.DeleteAction).GetDeleteOptions().Preconditions
		require.NotNil(t, pre, "Secret/%s deleted without preconditions", name)
		require.NotNil(t, pre.UID)
		require.NotNil(t, pre.ResourceVersion)
		if hook := g.beforeDelete; hook != nil {
			g.beforeDelete = nil
			hook(name)
		}
		obj, err := f.k.Tracker().Get(secretsResource, "fleet", name)
		if err != nil {
			return true, nil, err
		}
		live := obj.(*v1.Secret)
		if *pre.UID != live.UID || *pre.ResourceVersion != live.ResourceVersion {
			return true, nil, apierrors.NewConflict(secretsResource.GroupResource(), name, errors.New("precondition failed"))
		}
		require.NoError(t, f.k.Tracker().Delete(secretsResource, "fleet", name))
		g.wrote("delete " + name)
		return true, nil, nil
	})
	prependFakeReactor(&f.k.Fake, "update", "configmaps", func(a kt.Action) (bool, runtime.Object, error) {
		cm := a.(kt.UpdateAction).GetObject().(*v1.ConfigMap)
		var s providerReceipt
		require.NoError(t, json.Unmarshal([]byte(cm.Data[lifecycleKey]), &s))
		if s.Rotation == nil {
			return false, nil, nil
		}
		g.events = append(g.events, "receipt "+s.Rotation.Step)
		if s.Rotation.Step == "aborting" && g.casAt == 0 {
			g.casAt = len(f.writes) + 1
		}
		if g.holding {
			g.held[s.Rotation.Step] = true
		}
		if g.stopCompleted && s.Operation.Phase == completedPhase {
			g.stopCompleted = false
			f.record(a)
			panic("cut after the completion CAS")
		}
		if s.Rotation.Step == g.stopAt && !g.stepped[g.stopAt] {
			g.stepped[g.stopAt] = true
			f.record(a)
			panic("cut")
		}
		return false, nil, nil
	})
	// Every endpoint advertises one signer. The probe checks it as the real
	// one does: only when the run knows which signer to expect.
	probe := f.r.probe
	f.r.probe = func(ctx context.Context, ep providerEndpoint) error {
		if err := probe(ctx, ep); err != nil {
			return err
		}
		advertised := g.advertised
		if advertised == "" {
			advertised = "old"
			if g.switched {
				advertised = "new"
			}
		}
		g.probed = append(g.probed, f.r.signer)
		if f.r.signer != "" && advertised != f.r.signer {
			return fmt.Errorf("endpoint %s advertises signer %s", ep.name, advertised)
		}
		return nil
	}
	g.base = f.r.fence.lifecycle.state
	return g
}

func (g *abortRig) wrote(w string) {
	f := g.f
	f.writes = append(f.writes, w)
	if f.cut == len(f.writes) {
		panic("interrupted after write")
	}
}

func (g *abortRig) reset(o ProviderRotateOptions) *rotationRun {
	r := g.f.r
	// A new process: nothing carried over, not even the signer.
	r.previous, r.versions, r.retiredPods, r.signer = nil, nil, nil, ""
	r.certs = [2]servingCertificate{}
	r.o = o.ProviderInstallOptions
	// The plan's external issuer is not served here. idpDown is its outage.
	return &rotationRun{o: o, r: r, externalProbe: func(context.Context) error { return g.idpDown }}
}

// forward runs the rotation with its candidate. Its database pass behaves as
// the real one does for this step: see acceptsState.
func (g *abortRig) forward() error {
	t, r, ctx := g.t, g.f.r, g.t.Context()
	x := g.reset(g.o)
	x.checkDB = func(ctx context.Context, apply bool) error {
		if apply {
			require.NoError(t, x.offline(ctx))
			if g.commit != nil && !*g.commit {
				g.commit = nil
				panic("cut before commit")
			}
			g.switched = true
			if g.commit != nil && *g.commit {
				g.commit = nil
				panic("cut after commit")
			}
		}
		if !x.acceptsState(g.switched, apply) {
			return errRotateDB
		}
		x.landed = g.switched
		r.signer = "old"
		if g.switched {
			r.signer = "new"
		}
		return nil
	}
	x.unswitched = func(context.Context, func(context.Context) error) error { panic("a forward run used the abort proof") }
	if err := x.inspect(ctx); err != nil {
		return err
	}
	if s := r.fence.lifecycle.state; s.Operation.Request == g.o.Request && s.Operation.Phase == completedPhase {
		return g.finish(x)
	}
	return x.held(ctx)
}

// aborter is an abort run of the same request: no candidate, no credential.
// Its proof is the database as the real one sees it: a committed switch
// fails the reads, an open one fails the exclusion, and decide runs only
// under the exclusion.
func (g *abortRig) aborter() *rotationRun {
	o := g.o
	o.Abort, o.Credential, o.CandidateFile, o.CandidateSecret = true, "", "", ""
	x := g.reset(o)
	x.checkDB = func(context.Context, bool) error { panic("an abort used the forward database pass") }
	x.unswitched = func(ctx context.Context, decide func(context.Context) error) error {
		g.proofs++
		g.events = append(g.events, "proof")
		if g.switched && !g.skipProof {
			return errAbortRefused
		}
		if g.proofs == g.lateCommit {
			g.open = true
		}
		if hook := g.onProof[g.proofs]; hook != nil {
			hook()
		}
		// The open transaction commits once this proof is done with it.
		defer func() {
			if g.open {
				g.open, g.switched = false, true
			}
		}()
		if g.open && !g.holdOff {
			return errAbortLocked
		}
		if decide == nil {
			return nil
		}
		g.holding = true
		err := decide(ctx)
		g.holding = false
		if hook := g.afterDecide; hook != nil {
			g.afterDecide = nil
			hook()
		}
		if g.loseHold {
			g.loseHold = false
			return errors.Join(err, errAbortHoldLost)
		}
		return err
	}
	return x
}

func (g *abortRig) abort() error {
	r, ctx := g.f.r, g.t.Context()
	x := g.aborter()
	if err := x.inspect(ctx); err != nil {
		return err
	}
	if s := r.fence.lifecycle.state; s.Operation.Phase == completedPhase {
		return g.finish(x)
	}
	return x.held(ctx)
}

func (g *abortRig) finish(x *rotationRun) error {
	_, err := x.finished()
	if err == nil && x.r.last.Info.Status == release.StatusPendingUpgrade {
		return x.finishPublication(g.t.Context())
	}
	return err
}

// state reads the receipt as stored: a cut run never updated its copy.
// finishAbort retries the abort. A route whose creation reply was lost is
// never deleted by dcctl: the retry names it, the operator closes it as the
// message says, and the same abort then finishes.
func (g *abortRig) finishAbort() error {
	err := g.abort()
	if err == nil || !strings.Contains(err.Error(), "foreign or unacknowledged") {
		return err
	}
	closed := 0
	for _, route := range []struct {
		gvr  schema.GroupVersionResource
		name string
	}{{httpRouteGVR, issuerRoute}, {tlsRouteGVR, consoleRoute}} {
		if _, e := g.f.d.Tracker().Get(route.gvr, "fleet", route.name); e == nil {
			require.NoError(g.t, g.f.d.Tracker().Delete(route.gvr, "fleet", route.name))
			closed++
		}
	}
	require.Positive(g.t, closed, "an unacknowledged route was named but none survived")
	return g.abort()
}

func (g *abortRig) state() providerReceipt {
	cm, err := g.f.k.CoreV1().ConfigMaps("fleet").Get(g.t.Context(), lifecycleName, metav1.GetOptions{})
	require.NoError(g.t, err)
	var s providerReceipt
	require.NoError(g.t, json.Unmarshal([]byte(cm.Data[lifecycleKey]), &s))
	return s
}

// cut runs fn and reports whether it was interrupted.
func cut(fn func() error) (err error, interrupted bool) {
	defer func() {
		if p := recover(); p != nil {
			if s, ok := p.(string); !ok || !strings.HasPrefix(s, "cut") && !strings.HasPrefix(s, "interrupted") {
				panic(p)
			}
			interrupted = true
		}
	}()
	return fn(), false
}

// staged names the Secrets this rotation stages.
func (g *abortRig) staged() []string {
	var names []string
	for _, base := range g.o.replacements() {
		names = append(names, (providerGenerations{base: g.o.Request}).name(base))
	}
	return names
}

// judgeAborted is the verdict on a finished abort: the receipt is complete
// and aborted, names the generation the rotation started from, holds no
// staged Secret, both routes serve again and no switch lies beneath it.
func (g *abortRig) judgeAborted() error {
	s := g.state()
	switch {
	case s.Operation.Kind != "rotate" || s.Operation.Request != g.o.Request || s.Operation.Phase != completedPhase:
		return fmt.Errorf("operation %+v", s.Operation)
	case s.Rotation == nil || s.Rotation.Step != "aborted" || s.Rotation.Marked:
		return fmt.Errorf("rotation %+v", s.Rotation)
	case !maps.Equal(s.Generations, g.base.Generations):
		return fmt.Errorf("generations %v, started from %v", s.Generations, g.base.Generations)
	case !s.validRotation():
		return errors.New("aborted receipt invalid")
	case g.switched:
		return errors.New("abort recorded over a switched database")
	}
	for _, name := range g.staged() {
		if _, err := g.f.k.CoreV1().Secrets("fleet").Get(g.t.Context(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			return fmt.Errorf("staged Secret/%s survived: %v", name, err)
		}
		if s.Objects["Secret/"+name] != "" {
			return fmt.Errorf("receipt still records Secret/%s", name)
		}
	}
	return g.f.r.exposure(g.t.Context(), 2)
}

// judgeNoAbortOverSwitch is the invariant the proof exists for.
func judgeNoAbortOverSwitch(s providerReceipt, switched bool) error {
	if switched && s.Rotation != nil && (undoing(s.Rotation.Step) || s.Rotation.Step == "aborted") {
		return fmt.Errorf("receipt step %s over a switched database", s.Rotation.Step)
	}
	return nil
}

func (g *abortRig) judgeRetired() error {
	s := g.state()
	if s.Operation.Request != g.o.Request || s.Operation.Phase != completedPhase || s.Rotation.Step != "retired" || s.Rotation.Marked || !g.switched {
		return fmt.Errorf("rotation not completed forward: %+v %+v", s.Operation, s.Rotation)
	}
	return g.f.r.exposure(g.t.Context(), 2)
}

// drive cuts a forward run at the named point: a receipt step, or the
// database commit ("before-commit" or "after-commit").
func (g *abortRig) drive(stop string) {
	switch stop {
	case "before-commit", "after-commit":
		after := stop == "after-commit"
		g.commit = &after
	default:
		g.stopAt = stop
	}
	_, interrupted := cut(g.forward)
	require.True(g.t, interrupted, "forward run was not cut at %s", stop)
	g.stopAt = ""
}

func TestProviderRotateAbort(t *testing.T) {
	for _, credential := range []string{"signing", "identity-db"} {
		for _, stop := range []string{"staging", "draining", "before-commit"} {
			t.Run(credential+"/"+stop, func(t *testing.T) {
				g := newAbortRig(t, credential)
				g.drive(stop)
				require.Contains(t, []string{"staging", "draining"}, g.state().Rotation.Step)
				db, e := g.f.k.CoreV1().Secrets("fleet").Get(t.Context(), "fleet-db", metav1.GetOptions{})
				require.NoError(t, e)
				db.ResourceVersion = "2"
				require.NoError(t, g.f.k.Tracker().Update(secretsResource, db, "fleet"))
				before := len(g.f.writes)
				require.NoError(t, g.abort())
				if stop == "staging" {
					require.NotContains(t, g.f.writes[before:], "update "+providerService)
					require.NotContains(t, g.f.writes[before:], "update "+identityService)
				}
				require.NoError(t, g.judgeAborted())
				// The proof ran before the abort was recorded, in the same held run.
				i := strings.Index(strings.Join(g.events, ","), "receipt aborting")
				require.Positive(t, i)
				require.True(t, strings.HasSuffix(strings.Join(g.events, ",")[:i], "proof,"), g.events)
				require.True(t, g.held["aborting"], "aborting recorded outside the database exclusion")
				// Publication proved the original signer, which a new process
				// learns from the proof, never from memory.
				require.NotEmpty(t, g.probed)
				require.Equal(t, "old", g.probed[len(g.probed)-1])

				// A finished abort repeats as a no-op, and the request stays used.
				n := len(g.f.writes)
				require.NoError(t, g.abort())
				require.ErrorIs(t, g.forward(), errAborted)
				require.Len(t, g.f.writes, n)
				require.True(t, g.state().usedRequest(g.o.Request))
				_, err := g.state().nextRotation(g.o, "tag", "kid", map[types.UID]bool{})
				require.Error(t, err)

				// A new rotation starts from the aborted receipt: once per
				// credential, from the stop that leaves the most to restore.
				if stop != "before-commit" {
					return
				}
				g.o.Request = "rotate-after-abort"
				if g.o.CandidateSecret != "" {
					obj, e := g.f.k.CoreV1().Secrets("fleet").Get(t.Context(), g.o.CandidateSecret, metav1.GetOptions{})
					require.NoError(t, e)
					obj = obj.DeepCopy()
					obj.Name, obj.UID = "candidate-2", "candidate-2"
					obj.Data["request"] = []byte(g.o.Request)
					require.NoError(t, g.f.k.Tracker().Add(obj))
					g.o.CandidateSecret = obj.Name
				}
				require.NoError(t, g.forward())
				require.NoError(t, g.judgeRetired())
			})
		}
	}
}

// Crash after the database commit, before the receipt records the switch.
// The receipt still says draining. An abort must refuse without recording
// anything, and the forward run must still finish. The planted control
// skips the proof: the abort then records "aborting" over the switched
// database and the judge turns red. A forward run then takes that abort
// back, so even a wrong "aborting" is no dead end.
func TestProviderRotateAbortAfterCommit(t *testing.T) {
	for _, credential := range []string{"signing", "identity-db"} {
		t.Run(credential, func(t *testing.T) {
			g := newAbortRig(t, credential)
			g.drive("after-commit")
			require.Equal(t, "draining", g.state().Rotation.Step)
			require.True(t, g.switched)
			n := len(g.f.writes)
			require.ErrorIs(t, g.abort(), errAbortRefused)
			require.Len(t, g.f.writes, n, "a refused abort wrote")
			require.Equal(t, "draining", g.state().Rotation.Step)
			require.NoError(t, judgeNoAbortOverSwitch(g.state(), g.switched))
			require.NoError(t, g.forward())
			require.NoError(t, g.judgeRetired())
		})
		t.Run(credential+"/control", func(t *testing.T) {
			g := newAbortRig(t, credential)
			g.drive("after-commit")
			g.skipProof, g.stopAt = true, "aborting"
			_, interrupted := cut(g.abort)
			require.True(t, interrupted)
			require.Equal(t, "aborting", g.state().Rotation.Step)
			require.Error(t, judgeNoAbortOverSwitch(g.state(), g.switched), "the planted control did not turn the judge red")
			// The honest proof now refuses to continue the abort.
			g.skipProof = false
			require.ErrorIs(t, g.abort(), errAbortRefused)
			require.NoError(t, g.forward())
			require.NoError(t, g.judgeRetired())
		})
	}
}

// A switch transaction is open, its COMMIT in flight, when an abort proof
// reads: the reads still see the current credentials. The commit lands when
// that proof is done. Whichever proof it is, the abort must refuse before
// it records anything, and the forward run must finish. Proof 3 is the last
// read before the aborting CAS. The planted control lets the decision run
// while the transaction is open: the commit then lands after "aborting" is
// durable, and the judge turns red.
func TestProviderRotateAbortLateCommit(t *testing.T) {
	// Proofs: 1 in inspect, 2 in the held validation, 3 under which the CAS
	// runs. 4, the recheck after it, is in TestProviderRotateAbortRecheck.
	for proof := 1; proof <= 3; proof++ {
		t.Run(fmt.Sprint(proof), func(t *testing.T) {
			g := newAbortRig(t, "identity-db")
			g.drive("before-commit")
			require.False(t, g.switched)
			g.lateCommit = proof
			n := len(g.f.writes)
			require.ErrorIs(t, g.abort(), errAbortLocked)
			require.Equal(t, proof, g.proofs)
			require.True(t, g.switched, "the open transaction never committed")
			require.Equal(t, "draining", g.state().Rotation.Step)
			require.NoError(t, judgeNoAbortOverSwitch(g.state(), g.switched))
			for _, w := range g.f.writes[n:] {
				require.NotContains(t, w, lifecycleName, "receipt written after a switch landed")
			}
			require.NotContains(t, g.events, "receipt aborting")
			// The forward run finishes: shown for the proof the CAS runs
			// under; the others leave the same receipt.
			if proof == 3 {
				require.NoError(t, g.forward())
				require.NoError(t, g.judgeRetired())
			}
		})
	}
	t.Run("control", func(t *testing.T) {
		g := newAbortRig(t, "identity-db")
		g.drive("before-commit")
		g.lateCommit, g.holdOff, g.stopAt = 3, true, "aborting"
		_, interrupted := cut(g.abort)
		require.True(t, interrupted)
		require.Equal(t, "aborting", g.state().Rotation.Step)
		require.True(t, g.switched)
		require.Error(t, judgeNoAbortOverSwitch(g.state(), g.switched), "the planted control did not turn the judge red")
		// Even then aborting is no dead end: the forward run takes it back.
		g.holdOff = false
		require.ErrorIs(t, g.abort(), errAbortRefused)
		require.NoError(t, g.forward())
		require.NoError(t, g.judgeRetired())
	})
}

// A crash after every write of an abort, then a retry of the forward run
// and of the abort. Before the aborting CAS the forward run still finishes.
// After it the forward run refuses without a write and the abort finishes.
//
// Two top-level tests, so CI's weighted shards can place them apart.
func TestProviderRotateAbortInterruptionsFromStaging(t *testing.T) {
	abortInterruptions(t, "staging")
}

func TestProviderRotateAbortInterruptionsFromDrained(t *testing.T) {
	abortInterruptions(t, "before-commit")
}

func abortInterruptions(t *testing.T, stop string) {
	// Both entry points must record the decision before withdrawal.
	probe := newAbortRig(t, "signing")
	probe.drive(stop)
	base := len(probe.f.writes)
	require.NoError(t, probe.abort())
	require.NoError(t, probe.judgeAborted())
	from := probe.casAt - base
	require.Equal(t, 1, from, "abort wrote before the decision")
	for n := from; ; n++ {
		g := newAbortRig(t, "signing")
		g.drive(stop)
		g.f.cut = len(g.f.writes) + n
		_, interrupted := cut(g.abort)
		g.f.cut = 0
		if !interrupted {
			require.NoError(t, g.judgeAborted())
			require.Greater(t, n, 3, "too few writes for a real abort")
			return
		}
		step := g.state().Rotation.Step
		require.NoError(t, judgeNoAbortOverSwitch(g.state(), g.switched))
		require.True(t, undoing(step) || step == "aborted", "cut %d after the CAS at %s", n, step)
		before := len(g.f.writes)
		if step == "aborted" {
			// Cut after the final CAS: both directions see a finished abort.
			require.ErrorIs(t, g.forward(), errAborted)
			require.Len(t, g.f.writes, before)
			require.NoError(t, g.abort())
			require.Equal(t, release.StatusDeployed, g.f.r.last.Info.Status)
			require.NoError(t, g.judgeAborted())
			continue
		}
		require.ErrorIs(t, g.forward(), errAborting, "cut %d at %s", n, step)
		require.Len(t, g.f.writes, before, "a refused forward run wrote")
		require.NoError(t, g.finishAbort(), "cut %d at %s", n, step)
		require.NoError(t, g.judgeAborted())
	}
}

// A Secret of a staged name that the receipt does not record is foreign. An
// abort never deletes it, whether it was there before the abort looked or
// replaced the staged one while the abort held the lease.
func TestProviderRotateAbortForeignSecret(t *testing.T) {
	yes := true
	foreign := func(g *abortRig, name string) {
		_ = g.f.k.Tracker().Delete(secretsResource, "fleet", name)
		require.NoError(t, g.f.k.Tracker().Add(&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "fleet", UID: "foreign", ResourceVersion: "7"}, Immutable: &yes}))
	}
	survives := func(g *abortRig, name string) {
		obj, err := g.f.k.CoreV1().Secrets("fleet").Get(t.Context(), name, metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, types.UID("foreign"), obj.UID)
		for _, w := range g.f.writes {
			require.NotEqual(t, "delete "+name, w)
		}
	}
	t.Run("before", func(t *testing.T) {
		g := newAbortRig(t, "signing")
		g.drive("draining")
		name := g.staged()[0]
		foreign(g, name)
		require.ErrorContains(t, g.abort(), name)
		survives(g, name)
		require.Equal(t, "draining", g.state().Rotation.Step)
	})
	t.Run("during", func(t *testing.T) {
		g := newAbortRig(t, "signing")
		g.drive("draining")
		name := g.staged()[0]
		// The third proof is the last read before the CAS and the deletion.
		g.onProof[3] = func() { foreign(g, name) }
		require.ErrorContains(t, g.abort(), name)
		survives(g, name)
		require.Equal(t, "aborting", g.state().Rotation.Step)
		// A foreign object stands where the recorded one was. Every retry
		// refuses, and still leaves it alone.
		require.ErrorContains(t, g.abort(), name)
		survives(g, name)
	})
}

func TestProviderRotateAbortRefusals(t *testing.T) {
	t.Run("after-switch", func(t *testing.T) {
		g := newAbortRig(t, "signing")
		g.drive("switching")
		n := len(g.f.writes)
		require.ErrorIs(t, g.abort(), errAbortSwitched)
		require.Len(t, g.f.writes, n)
		require.NoError(t, g.forward())
		require.NoError(t, g.judgeRetired())
		require.ErrorIs(t, g.abort(), errAbortCompleted)
	})
	t.Run("compromised", func(t *testing.T) {
		g := newAbortRig(t, "signing")
		g.o.Compromised = true
		g.drive("draining")
		n := len(g.f.writes)
		require.ErrorIs(t, g.abort(), errAbortCompromised)
		require.Len(t, g.f.writes, n)
	})
	t.Run("no-rotation", func(t *testing.T) {
		g := newAbortRig(t, "signing")
		n := len(g.f.writes)
		require.ErrorIs(t, g.abort(), errAbortNothing)
		require.Len(t, g.f.writes, n)
	})
	t.Run("inputs", func(t *testing.T) {
		h := newInstallHarness(t)
		for _, o := range []ProviderRotateOptions{
			{ProviderInstallOptions: h.o, Abort: true, Compromised: true},
			{ProviderInstallOptions: h.o, Abort: true, CandidateFile: "next"},
			{ProviderInstallOptions: h.o, Abort: true, CandidateSecret: "next"},
			{ProviderInstallOptions: h.o, Abort: true, Credential: "everything"},
		} {
			o.Request = "rotate-abort"
			require.ErrorIs(t, RotateProvider(t.Context(), o, nil), errAbortInputs)
		}
	})
}

// A forward run of an aborting rotation whose database shows no switch is
// refused before any write. One that finds the switch takes the abort back.
func TestProviderRotateForwardAfterAbort(t *testing.T) {
	g := newAbortRig(t, "identity-db")
	g.drive("draining")
	g.stopAt = "restoring"
	_, interrupted := cut(g.abort)
	require.True(t, interrupted)
	n := len(g.f.writes)
	require.ErrorIs(t, g.forward(), errAborting)
	require.Len(t, g.f.writes, n)

	g = newAbortRig(t, "identity-db")
	g.drive("draining")
	// Cut right after the staged Secret is deleted, still aborting.
	g.f.cut = -1
	g.onProof[3] = func() { g.f.cut = len(g.f.writes) + 3 } // receipt aborting, plan delete, delete
	_, interrupted = cut(g.abort)
	require.True(t, interrupted)
	g.f.cut = 0
	require.Equal(t, "aborting", g.state().Rotation.Step)
	for _, name := range g.staged() {
		_, err := g.f.k.CoreV1().Secrets("fleet").Get(t.Context(), name, metav1.GetOptions{})
		require.True(t, apierrors.IsNotFound(err), name)
	}
	n = len(g.f.writes)
	require.ErrorIs(t, g.forward(), errAborting)
	require.Len(t, g.f.writes, n)
	// A switch lands anyway: only the forward run can finish now.
	g.switched = true
	require.ErrorIs(t, g.abort(), errAbortRefused)
	require.NoError(t, g.forward())
	require.NoError(t, g.judgeRetired())
	for _, name := range g.staged() {
		_, err := g.f.k.CoreV1().Secrets("fleet").Get(t.Context(), name, metav1.GetOptions{})
		require.NoError(t, err, "staged Secret not restored on the way back to draining")
	}
}

func TestProviderRotateAbortReceipt(t *testing.T) {
	o := ProviderRotateOptions{Credential: "signing"}
	o.Request = "rotate"
	s := providerReceipt{Revision: 4, Operation: providerOperation{Request: "initial", Phase: completedPhase}}
	next, err := s.nextRotation(o, "tag", "kid", map[types.UID]bool{})
	require.NoError(t, err)
	staged := maps.Clone(next.Generations)
	at := func(step string, generations providerGenerations, phase string) providerReceipt {
		r := next
		rot := *next.Rotation
		rot.Step = step
		r.Rotation, r.Generations = &rot, generations
		r.Operation.Phase = phase
		return r
	}
	require.True(t, at("aborting", staged, "private").validRotation())
	require.False(t, at("aborting", next.Rotation.From, "private").validRotation())
	require.True(t, at("restoring", next.Rotation.From, "private").validRotation())
	require.False(t, at("restoring", staged, "private").validRotation())
	require.True(t, at("aborted", next.Rotation.From, completedPhase).validRotation())
	require.False(t, at("aborted", next.Rotation.From, "publishing").validRotation())
	require.False(t, at("aborted", staged, completedPhase).validRotation())
	require.False(t, at("restoring", next.Rotation.From, completedPhase).validRotation())
	compromised := at("aborting", staged, "private")
	rot := *compromised.Rotation
	rot.Compromised = true
	compromised.Rotation = &rot
	require.False(t, compromised.validRotation())
}

func TestProviderRotateAbortTrust(t *testing.T) {
	yes := true
	r := &providerRollout{trust: map[string][]byte{"builtin.crt": []byte("current")}, fence: &providerInstallFence{lifecycle: &providerLifecycle{state: providerReceipt{Rotation: &providerRotation{Step: "draining"}}}}}
	k := fake.NewClientset(&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: consoleTrust, Namespace: "fleet", UID: "trust"}, Immutable: &yes, Data: map[string][]byte{"builtin.crt": []byte("current")}}).CoreV1().Secrets("fleet")
	x := &rotationRun{r: r, o: ProviderRotateOptions{Credential: "trust", Abort: true}, run: &providerRun{s: providerSecrets{api: k}}}
	require.NoError(t, x.trustChange(t.Context(), nil), "an abort keeps the current trust")
	r.trust = map[string][]byte{"builtin.crt": []byte("replacement")}
	require.ErrorIs(t, x.trustChange(t.Context(), nil), errCandidate, "an abort supplied replacement trust")
}

// The tagged v1.18 uninstaller calls Releases.Last and refuses only
// IsPending after checking observer ownership. It knows no receipt.
func TestProviderRotateLegacyUninstall(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(fmt.Sprint(abort), func(t *testing.T) {
			g := newAbortRig(t, "signing")
			pending := func() {
				last, err := g.f.r.history(t.Context(), nil).Last(FleetManagerReleaseName)
				require.NoError(t, err)
				require.True(t, last.Info.Status.IsPending(), "v1.18 would uninstall revision %d", last.Version)
			}
			// Lose the reply to the initial Helm guard, before the first CAS.
			g.f.cut = len(g.f.writes) + 1
			_, interrupted := cut(g.forward)
			require.True(t, interrupted)
			g.f.cut = 0
			pending()
			require.Equal(t, completedPhase, g.state().Operation.Phase)
			g.drive("staging")
			pending()
			g.drive("draining")
			pending()
			run := g.forward
			g.stopAt = "proving"
			if abort {
				run, g.stopAt = g.abort, "restoring"
			}
			_, interrupted = cut(run)
			require.True(t, interrupted)
			pending()
			g.f.afterOpen = pending
			require.NoError(t, run())
			require.Nil(t, g.f.afterOpen)
			require.Equal(t, completedPhase, g.state().Operation.Phase)
			require.Equal(t, release.StatusDeployed, g.f.r.last.Info.Status)
		})
	}
}

func TestProviderRotateAbortLiveTrust(t *testing.T) {
	g := newAbortRig(t, "signing")
	g.drive("draining")
	x := g.aborter()
	ctx := t.Context()
	require.NoError(t, x.inspect(ctx))
	x.o.Credential, x.externalProbe = "trust", nil
	// The supplied files match the stored pins, but live discovery no
	// longer matches. Use a local TLS endpoint and prove it was contacted.
	var calls atomic.Int32
	idp := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"issuer":"https://changed.invalid"}`))
	}))
	defer idp.Close()
	pins, err := json.Marshal(externalProviderPins{DiscoveryURL: idp.URL + "/discovery", JWKSURL: idp.URL + "/keys", AuthorizationURL: idp.URL + "/authorize", TokenURL: idp.URL + "/token"})
	require.NoError(t, err)
	x.r.trust["external.json"] = pins
	x.r.trust["external.crt"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: idp.Certificate().Raw})
	obj, err := g.f.k.Tracker().Get(secretsResource, "fleet", consoleTrust)
	require.NoError(t, err)
	obj.(*v1.Secret).Data = x.r.trust
	require.NoError(t, g.f.k.Tracker().Update(secretsResource, obj, "fleet"))
	x.r.signer = ""
	require.ErrorContains(t, x.validate(ctx), "external IdP")
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, "old", x.r.signer)
	// An unavailable customer-managed certificate names the recovery.
	require.NoError(t, g.f.k.Tracker().Delete(secretsResource, "fleet", "fleet-identity-tls"))
	require.ErrorContains(t, x.inputs(ctx), "BackendTLSPolicy")
}

// An abort can restart the console, whose startup refreshes the external
// issuer. An abort of any credential, not only trust, refuses before its
// first write while that issuer fails, and finishes once it answers again.
func TestProviderRotateAbortExternalIssuerOutage(t *testing.T) {
	g := newAbortRig(t, "signing")
	g.drive("draining")
	before, writes := g.state(), len(g.f.writes)
	g.idpDown = errCandidate
	err := g.abort()
	require.ErrorIs(t, err, errCandidate)
	require.ErrorContains(t, err, "external identity provider")
	require.Equal(t, before, g.state(), "the refused abort wrote the receipt")
	require.Len(t, g.f.writes, writes, "the refused abort wrote")
	for _, name := range g.staged() {
		g.requireSecret(name, types.UID(name))
	}
	g.idpDown = nil
	require.NoError(t, g.abort())
	require.NoError(t, g.judgeAborted())
}

func TestProviderRotateAbortConflict(t *testing.T) {
	for _, step := range []string{"aborting", "restoring"} {
		s := providerReceipt{Operation: providerOperation{Kind: "rotate", Request: "turn", Phase: "private"}, Rotation: &providerRotation{Step: step}}
		err := s.acceptUpgrade(providerOperation{Kind: "upgrade"}, "")
		require.ErrorContains(t, err, "rotate --request turn --abort")
		require.ErrorContains(t, err, step)
	}
}

func TestProviderRotateAbortProofCustody(t *testing.T) {
	t.Setenv("PGSSLROOTCERT", t.TempDir()+"/missing")
	x := &rotationRun{r: &providerRollout{fence: &providerInstallFence{lifecycle: &providerLifecycle{state: providerReceipt{Rotation: &providerRotation{OldSigner: "old"}}}}}, run: &providerRun{inputs: map[string][]byte{"db-ca.crt": []byte("ca")}}}
	require.ErrorIs(t, x.nothingSwitched(t.Context(), func(context.Context) error { panic("decided without a proof") }), errCustody)
}
