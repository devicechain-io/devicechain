// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
	"github.com/stretchr/testify/require"
)

type ownerCall struct {
	action  string
	request []byte
	boot    cj.OwnerBoot
}

// wiring is the coordinator's transport as main builds it, over a client whose only substitute
// is the network: the cluster API answers from a fixture, and the owner is a process that proves
// its key with a real endorsement and signs its answers with it. A call records what was sent.
type wiring struct {
	owners *Owners
	client *OwnerClient
	census Census
	proof  cj.ActivationProof
	issuer ed25519.PrivateKey
	calls  *[]ownerCall
	// answer replaces what a non-identify call returns.
	answer *[]byte
	// sign makes an answer with the owner's own key; receipt is its signed OwnerReceipt.
	sign    func(cj.ActivationPurpose, []byte) []byte
	receipt func(request []byte, boot cj.OwnerBoot) []byte
	reply   *func(request []byte, boot cj.OwnerBoot) []byte
	writers *map[string][]Writer // what a later enumeration of the pods returns
}

func newWiring(t *testing.T) wiring {
	t.Helper()
	const area = cj.CommandDelivery
	catalogue := testCatalogue("v2.0.0")
	p := releasePod(catalogue, "cd", area)
	p.Metadata.Namespace, p.Spec.ServiceAccountName = "ns", "cd-sa"
	status := &p.Status.ContainerStatuses[0]
	status.ContainerID, status.State.Running.StartedAt = "containerd://first", time.Now().UTC().Add(-time.Minute)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/ns/pods/cd":
			_, _ = w.Write(raw)
		case "/api/v1/namespaces/ns/serviceaccounts/cd-sa":
			_, _ = w.Write([]byte(`{"metadata":{"namespace":"ns","name":"cd-sa","uid":"account-uid"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	reviewer := ownerReviewer{client: server.Client(), base: server.URL, namespace: "ns", instance: "acme",
		accounts: map[string]string{area: "cd-sa"}, catalogue: catalogue}
	_, issuer, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	ownerPub, ownerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	var calls []ownerCall
	var answer []byte
	var reply func([]byte, cj.OwnerBoot) []byte
	var writers map[string][]Writer
	sign := func(p cj.ActivationPurpose, data []byte) []byte {
		out, err := cj.SignActivationEvidence(p, ownerKey, data)
		require.NoError(t, err)
		return out
	}
	receipt := func(request []byte, boot cj.OwnerBoot) []byte {
		now := time.Now().UTC().Truncate(time.Microsecond)
		claim, err := cj.EndorseOwner(boot, ownerPub, now, now.Add(time.Minute))
		require.NoError(t, err)
		endorsement, err := cj.SignActivationEvidence(cj.PurposeKeyEndorsement, issuer, claim)
		require.NoError(t, err)
		data, err := workload.Canonical(cj.OwnerReceipt{Operation: hashOf(request), Endorsement: endorsement, ObservedAt: now})
		require.NoError(t, err)
		return sign(cj.PurposeOwnerOperation, data)
	}
	client := &OwnerClient{
		inventory: func(context.Context) (map[string][]Writer, error) { return writers, nil },
		sign:      (testOwnerIssuer{key: issuer}).Sign,
		keys: func(context.Context) cj.CollectorKeys {
			return cj.CollectorKeys{Live: func(string) (ed25519.PublicKey, error) { return issuer.Public().(ed25519.PublicKey), nil }}
		},
		open: func() (ownerReviewer, error) { return reviewer, nil },
		call: func(_ context.Context, _ string, boot cj.OwnerBoot, _ cj.CollectorKeys, action string, request []byte) ([]byte, cj.OwnerBoot, error) {
			if action != "identify" {
				calls = append(calls, ownerCall{action, request, boot})
				if reply != nil {
					return reply(request, boot), boot, nil
				}
				return answer, boot, nil
			}
			boot.KeyID = cj.ActivationKeyID(ownerPub)
			now := time.Now()
			claim, err := cj.EndorseOwner(boot, ownerPub, now, now.Add(time.Minute))
			require.NoError(t, err)
			endorsement, err := cj.SignActivationEvidence(cj.PurposeKeyEndorsement, issuer, claim)
			require.NoError(t, err)
			data, err := json.Marshal(struct {
				Request     [32]byte
				Endorsement []byte
				Protocol    int32
			}{sha256.Sum256(request), endorsement, cj.WriterProtocol})
			require.NoError(t, err)
			signed, err := cj.SignActivationEvidence(cj.PurposeIdentified, ownerKey, data)
			return signed, boot, err
		},
	}
	owners := NewOwners(client, func(context.Context, string, ...string) Census { return Census{} })
	require.NotNil(t, owners)
	proof := cj.ActivationProof{ActivationBinding: cj.ActivationBinding{TenantId: "acme", Incarnation: 3, PlacementGroup: 1, PlacementEpoch: 2,
		Epoch: 4, Revision: 5, RequestID: "req", Target: control.ModeEnforce}, ProofRound: 6, CensusHash: make([]byte, sha256.Size)}
	census := Census{Continuity: []byte("signed continuity"), Floors: cj.ErasureFloors{Device: 7, Command: 9},
		Writers: map[string][]Writer{area: {{Name: "cd", UID: "cd-uid", IP: "10.0.0.1", ContainerID: "containerd://first", ExpectedArea: true, Trusted: true}}}}
	return wiring{owners, client, census, proof, issuer, &calls, &answer, sign, receipt, &reply, &writers}
}

func hashOf(b []byte) []byte { sum := sha256.Sum256(b); return sum[:] }

// complete adds the two areas the wiring leaves out, so the census has a whole inventory.
func (w wiring) complete() Census {
	c := w.census
	c.Writers = map[string][]Writer{cj.CommandDelivery: c.Writers[cj.CommandDelivery]}
	for i, area := range []string{cj.UserManagement, cj.DeviceManagement} {
		c.Writers[area] = []Writer{{Name: area, UID: area, IP: fmt.Sprintf("10.0.1.%d", i+1), ContainerID: "c", ExpectedArea: true, Trusted: true}}
	}
	return c
}

// replaced is the same inventory with one area's container restarted in place.
func replaced(writers map[string][]Writer, area string) map[string][]Writer {
	out := maps.Clone(writers)
	out[area] = slices.Clone(out[area])
	out[area][0].ContainerID = "restarted"
	return out
}

func TestRegisteredNeedsAFreshAnswerAndAStillInventory(t *testing.T) {
	w := newWiring(t)
	census := w.complete()
	now := time.Now().UTC().Truncate(time.Microsecond)
	statement, err := cj.Continuity{ActivationProof: w.proof, Instance: "acme", FirstEpoch: 1, FromGeneration: 1, Generation: 2,
		VPartition: 4, IssuedAt: now, Deadline: now.Add(cj.ContinuityLifetime), Floors: &census.Floors}.Encode()
	require.NoError(t, err)
	census.Continuity, err = cj.SignActivationEvidence(cj.PurposeContinuity, w.issuer, statement)
	require.NoError(t, err)
	boots := []cj.ShadowBoot{{BootID: "boot", PodName: "cd", PodUID: "cd-uid"}}
	var first []byte
	answer := func(request []byte, boot cj.OwnerBoot) []byte {
		data, err := workload.Canonical(struct {
			Request [32]byte
			Receipt []byte
			Boots   []cj.ShadowBoot
		}{sha256.Sum256(request), w.receipt(request, boot), boots})
		require.NoError(t, err)
		first = w.sign(cj.PurposeRegistered, data)
		return first
	}
	*w.reply, *w.writers = answer, census.Writers
	got, err := w.owners.Registered(t.Context(), census, w.proof)
	require.NoError(t, err, "control: a fresh answer over a still inventory")
	require.Equal(t, boots, got)
	_, err = w.owners.Claims(t.Context(), w.census, cj.ClaimsLook{Tenant: "acme"})
	require.ErrorIs(t, err, cj.ErrOwnerProof, "no device-management pod in the inventory")

	*w.reply = func([]byte, cj.OwnerBoot) []byte { return first }
	_, err = w.owners.Registered(t.Context(), census, w.proof)
	require.ErrorIs(t, err, cj.ErrOwnerProof, "an earlier answer to the same question")

	*w.reply = answer
	for _, area := range []string{cj.UserManagement, cj.DeviceManagement, cj.CommandDelivery} {
		*w.writers = replaced(census.Writers, area)
		_, err = w.owners.Registered(t.Context(), census, w.proof)
		require.ErrorIs(t, err, cj.ErrOwnerProof, "%s restarted while the registry was read", area)
	}
}

// Before COMMIT a restarted pod needs a new round. After it there are no more rounds, and the
// acknowledgement must still be collectable from the writers that run now.
func TestCollectAfterCommitSurvivesAReplacedPod(t *testing.T) {
	w := newWiring(t)
	_, m, _, _ := routeCensusFixture(t)
	census := w.complete()
	routes, err := census.BindRoutes(m)
	require.NoError(t, err)
	census.PinRoutes(m.RoutePin, routes)
	proof := w.proof
	proof.CensusHash, err = routes.CensusHash()
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	statement, err := cj.RouteContinuity{Placement: cj.Continuity{ActivationProof: proof, Instance: m.Instance, FirstEpoch: 1, FromGeneration: 1,
		Generation: 2, VPartition: m.VPartition, IssuedAt: now, Deadline: now.Add(cj.ContinuityLifetime), Floors: &m.Floors}, Routes: routes}.Encode(m.RoutePin)
	require.NoError(t, err)
	census.RouteContinuity, err = cj.SignActivationEvidence(cj.PurposeContinuity, w.issuer, statement)
	require.NoError(t, err)
	*w.reply, *w.writers = w.receipt, census.Writers
	collect := func(c Census, kind cj.ReceiptKind) error {
		*w.calls = nil
		_, err := w.owners.Collect(t.Context(), c, proof, Requirement{cj.CommandDelivery, kind, cj.StoreSubject}, nil)
		return err
	}
	require.NoError(t, collect(census, cj.ReceiptStaged), "control: the frozen writers")

	version := func() int {
		require.Len(t, *w.calls, 1)
		payload, err := cj.VerifyActivationEvidence(cj.PurposeActivationBinding, (*w.calls)[0].request, w.client.keys(t.Context()).Live)
		require.NoError(t, err)
		var q cj.RouteOperation
		require.NoError(t, json.Unmarshal(payload, &q))
		return q.Version
	}
	require.NoError(t, collect(census, cj.ReceiptAck))
	require.Equal(t, 2, version())
	held := census
	held.Held = true
	require.NoError(t, collect(held, cj.ReceiptAck))
	require.Equal(t, 3, version(), "a held activation finishes with a recovery step")
	require.ErrorIs(t, collect(held, cj.ReceiptStaged), cj.ErrOwnerProof)
	require.Empty(t, *w.calls, "recovery stages nothing")

	rolled := census
	rolled.Writers = replaced(census.Writers, cj.UserManagement)
	*w.writers = rolled.Writers
	require.ErrorIs(t, collect(rolled, cj.ReceiptStaged), cj.ErrOwnerProof)
	require.Empty(t, *w.calls, "no owner is asked for a round that is over")
	require.NoError(t, collect(rolled, cj.ReceiptAck))
	*w.writers = census.Writers
	require.ErrorIs(t, collect(rolled, cj.ReceiptAck), cj.ErrOwnerProof, "a writer changed during the call")
}

// Each coordinator step reaches the owner on the action its handler serves, with the caller's
// bytes untouched, and the answer comes back untouched for the caller to verify.
func TestOwnersCarryEachStepToItsHandler(t *testing.T) {
	w := newWiring(t)
	target, err := w.owners.Abort.Resolve(t.Context(), w.census, w.proof, cj.CommandDelivery)
	require.NoError(t, err)
	require.Equal(t, cj.CommandDelivery, target.Boot.Area)
	require.NotEmpty(t, target.Endorsement)
	for _, step := range []struct {
		action string
		call   func(context.Context, cj.OwnerBoot, []byte) ([]byte, error)
	}{
		{"floor", w.owners.Abort.Probe}, {"operation", w.owners.Abort.Send}, {"delivery", w.owners.Abort.Deliver},
	} {
		t.Run(step.action, func(t *testing.T) {
			*w.calls, *w.answer = nil, []byte("the owner's signed answer")
			got, err := step.call(t.Context(), target.Boot, []byte("the coordinator's signed request"))
			require.NoError(t, err)
			require.Equal(t, []byte("the owner's signed answer"), got)
			require.Equal(t, []ownerCall{{step.action, []byte("the coordinator's signed request"), target.Boot}}, *w.calls)
		})
	}
}

func TestRegisteredAsksTheCommandOwnerForAnIdleReadback(t *testing.T) {
	w := newWiring(t)
	*w.calls, *w.answer = nil, []byte("not a signed registry answer")
	_, err := w.owners.Registered(t.Context(), w.census, w.proof)
	require.Error(t, err, "an answer the owner did not sign is refused")
	require.Len(t, *w.calls, 1)
	sent := (*w.calls)[0]
	require.Equal(t, "registered", sent.action)
	payload, err := cj.VerifyActivationEvidence(cj.PurposeActivationBinding, sent.request, func(string) (ed25519.PublicKey, error) { return w.issuer.Public().(ed25519.PublicKey), nil })
	require.NoError(t, err, "the request is signed by the registry key")
	var op cj.OwnerOperation
	require.NoError(t, json.Unmarshal(payload, &op))
	require.True(t, op.Valid())
	require.Equal(t, cj.CommandDelivery, op.Owner)
	require.Equal(t, cj.ReceiptWritersIdle, op.Action)
	require.Equal(t, sent.boot, op.Boot, "addressed to the boot that proved its key")
	require.Equal(t, w.census.Continuity, op.Continuity)
	require.EqualValues(t, 9, *op.ErasureEpoch, "the command floor, not the device floor")
	require.Equal(t, w.proof.RequestID, op.RequestID)

	t.Run("no continuity, no call", func(t *testing.T) {
		*w.calls = nil
		census := w.census
		census.Continuity = nil
		_, err := w.owners.Registered(t.Context(), census, w.proof)
		require.ErrorIs(t, err, cj.ErrOwnerProof)
		require.Empty(t, *w.calls)
	})
}

// A return to SHADOW has no route manifest: a lost route is why an operator returns. Every step
// goes to the plain endpoint, signed for the exact writers, floors and placement of its round.
func TestCollectReturnsToShadowWithoutRoutes(t *testing.T) {
	w := newWiring(t)
	census, proof := w.complete(), w.proof
	proof.Target, proof.CensusHash = control.ModeShadow, census.Hash()
	now := time.Now().UTC().Truncate(time.Microsecond)
	state := cj.Continuity{ActivationProof: proof, Instance: "acme", FirstEpoch: 1, FromGeneration: 1, Generation: 2,
		VPartition: 4, IssuedAt: now, Deadline: now.Add(cj.ContinuityLifetime), Floors: &census.Floors}
	sign := func(s cj.Continuity) []byte {
		raw, err := s.Encode()
		require.NoError(t, err)
		raw, err = cj.SignActivationEvidence(cj.PurposeContinuity, w.issuer, raw)
		require.NoError(t, err)
		return raw
	}
	census.Continuity = sign(state)
	census.Boots = []cj.ShadowBoot{{BootID: "publisher", PodName: "cd", PodUID: "cd-uid"}}
	*w.reply, *w.writers = w.receipt, census.Writers
	decision, err := workload.Canonical(cj.ActivationReceipt{ActivationProof: proof, Owner: cj.UserManagement, Kind: cj.ReceiptRelease,
		Subject: cj.StoreSubject, ObservedAt: now})
	require.NoError(t, err)
	decision, err = cj.SignActivationEvidence(cj.PurposeReleaseAuthorization, w.issuer, decision)
	require.NoError(t, err)
	keys := w.client.keys
	w.client.keys = func(ctx context.Context) cj.CollectorKeys {
		k := keys(ctx)
		k.Stored = k.Live
		return k
	}
	collect := func(c Census, p cj.ActivationProof, kind cj.ReceiptKind) (cj.ActivationReceipt, error) {
		*w.calls = nil
		var release *cj.ActivationReceipt
		if kind == cj.ReceiptReleased {
			release = &cj.ActivationReceipt{Evidence: decision}
		}
		return w.owners.Collect(t.Context(), c, p, Requirement{cj.CommandDelivery, kind, cj.StoreSubject}, release)
	}
	for _, kind := range []cj.ReceiptKind{cj.ReceiptStaged, cj.ReceiptWritersIdle, cj.ReceiptGrantsClear, cj.ReceiptAck, cj.ReceiptReleased} {
		got, err := collect(census, proof, kind)
		require.NoError(t, err, kind)
		require.Len(t, *w.calls, 1)
		sent := (*w.calls)[0]
		require.Equal(t, "operation", sent.action)
		payload, err := cj.VerifyActivationEvidence(cj.PurposeActivationBinding, sent.request, keys(t.Context()).Live)
		require.NoError(t, err)
		var op cj.OwnerOperation
		require.NoError(t, json.Unmarshal(payload, &op))
		require.Equal(t, state.Deadline, op.Deadline, "never past the placement statement")
		require.EqualValues(t, 9, *op.ErasureEpoch)
		require.Equal(t, sent.boot, op.Boot)
		committed := kind == cj.ReceiptAck || kind == cj.ReceiptReleased
		require.Equal(t, committed, op.DeviceErasureEpoch != nil)
		require.Equal(t, committed, got.ValidUntil == nil)
		if kind == cj.ReceiptGrantsClear {
			require.Equal(t, []string{"publisher"}, op.ClearedBoots)
		}
	}

	rolled := census
	rolled.Writers = replaced(census.Writers, cj.UserManagement)
	*w.writers = rolled.Writers
	_, err = collect(rolled, proof, cj.ReceiptStaged)
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	require.Empty(t, *w.calls, "no owner is asked for a round that is over")
	_, err = collect(rolled, proof, cj.ReceiptAck)
	require.NoError(t, err, "a committed return has no later round")
	*w.writers = census.Writers
	_, err = collect(rolled, proof, cj.ReceiptAck)
	require.ErrorIs(t, err, cj.ErrOwnerProof, "a writer changed during the call")

	for name, change := range map[string]func(*Census, *cj.ActivationProof){
		"ENFORCE without routes": func(_ *Census, p *cj.ActivationProof) { p.Target = control.ModeEnforce },
		"a return with routes":   func(c *Census, _ *cj.ActivationProof) { c.RoutePin = &cj.RoutePin{} },
		"no statement":           func(c *Census, _ *cj.ActivationProof) { c.Continuity = nil },
	} {
		c, p := census, proof
		change(&c, &p)
		_, err := collect(c, p, cj.ReceiptAck)
		require.Error(t, err, name)
		require.Empty(t, *w.calls, name)
	}
	for name, change := range map[string]func(*cj.Continuity){
		"another round": func(s *cj.Continuity) { s.ProofRound++ },
		"another floor": func(s *cj.Continuity) { s.Floors = &cj.ErasureFloors{Device: 7, Command: 10} },
		"expired": func(s *cj.Continuity) {
			s.IssuedAt, s.Deadline = now.Add(-cj.ContinuityLifetime-time.Second), now.Add(-time.Second)
		},
	} {
		s, c := state, census
		change(&s)
		c.Continuity = sign(s)
		_, err := collect(c, proof, cj.ReceiptAck)
		require.ErrorIs(t, err, cj.ErrOwnerProof, name)
	}
}

// The transport carries every owner step, and asks no owner for an ENFORCE receipt while the
// census has no pinned route manifest.
func TestOwnersCollectNothingWithoutAPinnedManifest(t *testing.T) {
	w := newWiring(t)
	require.NotNil(t, w.owners.Capabilities)
	require.NotNil(t, w.owners.Abort)
	require.NotNil(t, w.owners.Registered)
	require.Nil(t, w.census.RoutePin)
	_, err := w.owners.Collect(t.Context(), w.census, w.proof, Requirement{cj.CommandDelivery, cj.ReceiptAck, cj.StoreSubject}, nil)
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	require.Empty(t, *w.calls)
}

// A pod that has just gone away fails the attempt that named it, and nothing is remembered: the
// next attempt takes a fresh census, which no longer lists it, and reaches the next pod.
func TestResolveKeepsNothingAboutAPodThatWentAway(t *testing.T) {
	w := newWiring(t)
	live := w.census.Writers[cj.CommandDelivery][0]
	gone := Writer{Name: "gone", UID: "gone-uid", IP: "10.0.0.9", ContainerID: "containerd://old", ExpectedArea: true, Trusted: true}
	stale := w.census
	stale.Writers = map[string][]Writer{cj.CommandDelivery: {gone, live}}
	_, err := w.owners.Abort.Resolve(t.Context(), stale, w.proof, cj.CommandDelivery)
	require.Error(t, err, "the first pod is not there")
	_, err = w.owners.Abort.Resolve(t.Context(), stale, w.proof, cj.CommandDelivery)
	require.Error(t, err, "the same census keeps naming it, so it keeps failing")
	target, err := w.owners.Abort.Resolve(t.Context(), w.census, w.proof, cj.CommandDelivery)
	require.NoError(t, err, "a fresh census without it")
	require.Equal(t, live.Name, target.Boot.PodName)
}
