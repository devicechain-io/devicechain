// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	typed "k8s.io/client-go/kubernetes/typed/core/v1"
	strict "sigs.k8s.io/json"
)

const (
	providerSchema  = 2
	lifecycleName   = "fleet-provider-lifecycle"
	reservationName = "fleet-provider-reservation"
	lifecycleKey    = "receipt.json"
	completedPhase  = "complete"
	brokerClaim     = "store-" + brokerService + "-0"
)

var providerOutputs = []string{"fleet-provider-intent", consoleTrust, providerRoot, "fleet-identity-db", "fleet-identity-broker", "fleet-db", "fleet-auth", "fleet-browser", "fleet-standing"}

var errProviderFormat = errors.New("unsupported provider receipt or pin format. Block traffic externally and verify route UIDs in the API audit log before manual removal")

var errReceipt = errors.New("ConfigMap/" + lifecycleName + " missing, changed or invalid. Verify the original provider receipt before retrying")

// One CAS covers both ownership and progress. Only public coordinates, never
// providerConnection, credential files, Helm values or Secret contents.
type providerReceipt struct {
	Schema                                                int
	Cluster, Namespace, Realm, Project, EscrowFingerprint string
	NamespaceUID, ReservationUID                          types.UID
	Identity, Fleet                                       providerDatabase
	Release, Version                                      string
	Revision                                              int
	RevisionUID, PreviousRevisionUID                      types.UID
	Objects                                               map[string]types.UID // Kind/name, all in Namespace
	Operation                                             providerOperation
	// The immutable Secrets and ownership stamps retain the original request.
	Origin         string `json:",omitempty"`
	Session        int    `json:",omitempty"`
	BackupPair     string `json:",omitempty"`
	InstallRequest string `json:",omitempty"`
	// Created records the UIDs of provider Secrets taken from a create reply,
	// at install and at every rotation. Retiring a Secret by deleting it
	// requires its entry. Neither a UID recovered from the cluster after a
	// lost reply nor an operator's --confirm-origin answer ever enters it.
	Created      map[string]types.UID `json:",omitempty"`
	Generations  providerGenerations  `json:",omitempty"`
	Rotation     *providerRotation    `json:",omitempty"`
	UsedRequests []string             `json:",omitempty"`
	// The last completed upgrade, carried through rotation or detach.
	Lineage *providerUpgradeLineage `json:",omitempty"`
	// Only a post-upgrade detach writes these. Older strict readers must
	// refuse the handoff even at the observer-only revision.
	Handoff         string `json:",omitempty"`
	PreviousSession int    `json:",omitempty"`
	// Requests that completed before an uninstall or reattachment took the
	// receipt over. None of them may start another transition.
	Retired []string `json:",omitempty"`
}

type providerOperation struct {
	Request, Kind, Target, Phase string
	// A lost reply can account for exactly this one inventory delta. Deletes
	// retain the old UID until absence is confirmed. A revision creation also
	// pins the intended chart phase.
	Pending, NextPhase string
	Upgrade            *providerUpgradeReceipt `json:",omitempty"`
	Withdrawal         *providerWithdrawal     `json:",omitempty"`
}

func (s providerReceipt) conflict() error {
	op := s.Operation
	if rot := s.Rotation; rot != nil && undoing(rot.Step) {
		hint := ""
		if rot.Step == "aborting" {
			hint = ". If a switch landed, finish with the original candidate and without --abort"
		}
		return fmt.Errorf("%s has an open provider rotation (%s). Finish with dcctl fleet-manager provider rotate --request %s --abort and the original plan, escrow and trust files%s", lifecycleName, rot.Step, op.Request, hint)
	}
	return op.conflict()
}

func (op providerOperation) conflict() error {
	return fmt.Errorf("%s has an open provider %s request %s (%s). Finish it with dcctl fleet-manager provider %s --request %s and the original plan and escrow", lifecycleName, op.Kind, op.Request, op.Phase, op.Kind, op.Request)
}

type providerLifecycle struct {
	f   *providerInstallFence
	api typed.ConfigMapInterface
	// The exact preflight object, including its UID and resourceVersion.
	current *v1.ConfigMap
	state   providerReceipt
}

func (l *providerLifecycle) unchanged(ctx context.Context) error {
	ns, err := l.f.k.CoreV1().Namespaces().Get(ctx, l.state.Namespace, metav1.GetOptions{})
	if err != nil || ns.UID != l.state.NamespaceUID || ns.DeletionTimestamp != nil || instanceOwned(ns.Name, ns.Labels) || ns.Status.Phase != v1.NamespaceActive {
		return fmt.Errorf("Namespace/%s changed or unreadable", l.state.Namespace)
	}
	cm, err := l.api.Get(ctx, lifecycleName, metav1.GetOptions{})
	if l.current == nil && apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil || l.current == nil || cm.UID != l.current.UID || cm.ResourceVersion != l.current.ResourceVersion || cm.DeletionTimestamp != nil || !maps.Equal(cm.Data, l.current.Data) {
		return errReceipt
	}
	if l.state.ReservationUID != "" {
		return l.reservation(ctx, false)
	}
	return nil
}

func (l *providerLifecycle) save(ctx context.Context, next providerReceipt) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return errReceipt
	}
	if err = l.f.check(ctx); err != nil {
		return err
	}
	cm := l.current
	if cm != nil && cm.Data[lifecycleKey] == string(raw) {
		return nil
	}
	err = providerWrite(ctx, l.f.claim, "persisting provider progress", func(ctx context.Context) error {
		var e error
		if cm == nil {
			cm, e = l.api.Create(ctx, &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: lifecycleName}, Data: map[string]string{lifecycleKey: string(raw)}}, metav1.CreateOptions{})
		} else {
			update := cm.DeepCopy()
			update.Data[lifecycleKey] = string(raw)
			cm, e = l.api.Update(ctx, update, metav1.UpdateOptions{})
		}
		return e
	})
	if err != nil || cm == nil || cm.UID == "" || cm.ResourceVersion == "" || cm.DeletionTimestamp != nil || cm.Data[lifecycleKey] != string(raw) || len(cm.Data) != 1 || l.current != nil && cm.UID != l.current.UID {
		return errReceipt
	}
	l.current, l.state = cm, next
	return nil
}

// Read before taking the Lease, so another operator gets actionable advice
// even if this request would fail later Helm or escrow checks.
func (f *providerInstallFence) inspect(ctx context.Context, p providerPlan, request, kind, version string) error {
	ns, err := f.k.CoreV1().Namespaces().Get(ctx, p.Namespace, metav1.GetOptions{})
	if err != nil || ns.UID == "" || ns.DeletionTimestamp != nil || instanceOwned(ns.Name, ns.Labels) || ns.Status.Phase != v1.NamespaceActive {
		return errTarget
	}
	l := &providerLifecycle{f: f, api: f.k.CoreV1().ConfigMaps(p.Namespace)}
	f.lifecycle = l
	expected := providerReceipt{Schema: providerSchema, Cluster: p.ClusterUID, Namespace: p.Namespace, NamespaceUID: ns.UID, Realm: p.binding(), Project: p.Project, Identity: p.Identity, Fleet: p.Fleet, Release: FleetManagerReleaseName, Version: version, Objects: map[string]types.UID{}, Operation: providerOperation{Kind: kind, Request: request, Target: p.digest(), Phase: "preparing"}}
	if err := l.load(ctx); err != nil {
		return err
	}
	if l.current == nil {
		if kind == "upgrade" {
			if err := checkProviderHistory(ctx, f.k.CoreV1().Secrets(p.Namespace)); err != nil {
				return err
			}
			return errReceipt
		}
		l.state = expected
	} else {
		s := &l.state
		if (kind == "install" || kind == "uninstall") && s.hasRotation() {
			if s.Operation.Phase != completedPhase {
				return s.conflict()
			}
			return errRotationHandoff
		}
		if kind == "upgrade" {
			// Upgrade does not yet carry a reattached or restored lineage.
			if s.retainedLineage() {
				return errReceipt
			}
			if err := s.acceptUpgrade(expected.Operation, version); err != nil {
				return err
			}
			request, kind, version = s.Operation.Request, s.Operation.Kind, s.Version
		}
		op := s.Operation
		// Rotation starts only from a completed install, upgrade or rotation
		// outside a reattached or restored lineage. The receipt carries the
		// install request and the upgrade lineage that stamp the release.
		starting := kind == "rotate" && op.Phase == completedPhase && (op.Kind == "install" || op.Kind == "upgrade" || op.Kind == "rotate") && op.Request != request && !s.retainedLineage()
		// advance only changes the candidate. start persists it after the second inventory.
		if (op.Target != expected.Operation.Target || !starting && (op.Request != request || op.Kind != kind)) && !s.advance(expected.Operation) {
			if op.Phase != completedPhase {
				return s.conflict()
			}
			return fmt.Errorf("%s already records completed provider %s request %s. Check the original request and target", lifecycleName, op.Kind, op.Request)
		}
		if s.NamespaceUID != ns.UID || s.Namespace != p.Namespace {
			return fmt.Errorf("Namespace/%s disagrees with %s", p.Namespace, lifecycleName)
		}
		if s.Cluster != p.ClusterUID || s.Realm != expected.Realm || s.Project != p.Project || s.Identity != p.Identity || s.Fleet != p.Fleet {
			return fmt.Errorf("%s cluster, realm or database identities disagree with plan", lifecycleName)
		}
		if s.Version != version || s.Release != FleetManagerReleaseName || s.Revision < 1 || s.RevisionUID == "" {
			return errRevision
		}
		if s.Operation.Phase == completedPhase && (s.Operation.Pending != "" || s.ReservationUID == "") {
			return errReceipt
		}
	}
	return l.reservation(ctx, false)
}

func (l *providerLifecycle) load(ctx context.Context) error {
	cm, err := l.api.Get(ctx, lifecycleName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return errReceipt
	}
	return l.decode(cm)
}

func (l *providerLifecycle) decode(cm *v1.ConfigMap) error {
	if cm.UID == "" || cm.ResourceVersion == "" || cm.DeletionTimestamp != nil || len(cm.OwnerReferences) != 0 || len(cm.Data) != 1 || len(cm.BinaryData) != 0 {
		return errReceipt
	}
	s := &providerReceipt{}
	issues, err := strict.UnmarshalStrict([]byte(cm.Data[lifecycleKey]), s)
	if err == nil && s.Schema != providerSchema {
		return errProviderFormat
	}
	if err != nil || len(issues) != 0 || s.Session < 0 || s.Session > s.Revision || s.Origin != "" && !fleetNamespaceRE.MatchString(s.Origin) || s.Objects == nil || s.Operation.Phase == "" || !fleetNamespaceRE.MatchString(s.Operation.Request) || !(s.Operation.Kind == "bootstrap" || s.Operation.Kind == "install" || s.Operation.Kind == "restore" || s.Operation.Kind == "uninstall" || s.Operation.Kind == "upgrade" || s.Operation.Kind == "rotate" && s.Rotation != nil) || !validProviderPhase(s.Operation.Phase) {
		return errReceipt
	}
	if !s.validUpgrade() || !s.validRetired() || !s.validRotation() || !s.validHandoff() {
		return errReceipt
	}
	l.current, l.state = cm, *s
	return nil
}

// Retired requests belong to a reattached lineage, never repeat, and
// never include the origin or the request in progress.
func (s providerReceipt) validRetired() bool {
	if len(s.Retired) != 0 && s.Origin == "" {
		return false
	}
	for i, id := range s.Retired {
		if !fleetNamespaceRE.MatchString(id) || id == s.Origin || id == s.Operation.Request || slices.Contains(s.Retired[:i], id) {
			return false
		}
	}
	return true
}

func validProviderPhase(phase string) bool {
	switch phase {
	case "preparing", "identity", "private", "publishing", "withdrawing", completedPhase:
		return true
	}
	return false
}

// A separate immutable backlink detects a deleted or replaced receipt. Close the creation gap before any other work.
func (l *providerLifecycle) reservation(ctx context.Context, create bool) error {
	cm, err := l.api.Get(ctx, reservationName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) && l.state.ReservationUID == "" {
		if !create {
			return nil
		}
		if err = l.f.check(ctx); err != nil {
			return err
		}
		yes := true
		err = providerWrite(ctx, l.f.claim, "reserving provider receipt", func(ctx context.Context) error {
			var e error
			cm, e = l.api.Create(ctx, &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: reservationName}, Immutable: &yes, Data: map[string]string{"receiptUID": string(l.current.UID)}}, metav1.CreateOptions{})
			return e
		})
	}
	if err != nil || cm.UID == "" || cm.DeletionTimestamp != nil || len(cm.OwnerReferences) != 0 || cm.Immutable == nil || !*cm.Immutable || l.current == nil || cm.Data["receiptUID"] != string(l.current.UID) || l.state.ReservationUID != "" && l.state.ReservationUID != cm.UID {
		return fmt.Errorf("ConfigMap/%s conflicts with %w", reservationName, errReceipt)
	}
	if create && l.state.ReservationUID == "" {
		next := l.state
		next.ReservationUID = cm.UID
		return l.save(ctx, next)
	}
	return nil
}

func ownershipError(key string) error {
	return fmt.Errorf("%s ownership, UID or configuration disagrees with %s", key, lifecycleName)
}

// A privileged swap for an identically stamped private object in the create gap is out of scope.
// Only a recorded create or delete can explain a difference on retry.
// The controller creates the broker claim asynchronously after the StatefulSet.
func (l *providerLifecycle) compare(live providerReceipt) error {
	return l.compareInventory(live, false)
}

func (l *providerLifecycle) compareInventory(live providerReceipt, recovering bool) error {
	if l.current == nil {
		if live.Operation.Phase != "preparing" || len(live.Objects) != 0 {
			return errReceipt
		}
		return nil
	}
	s := l.state
	pending := s.Operation.Pending
	for key, uid := range s.Objects {
		if recovering && routeKey(key) && live.Objects[key] == "" && (s.Operation.Phase == completedPhase || s.Operation.Phase == "publishing") {
			continue
		}
		if uid == "" || live.Objects[key] != uid && !(pending == "delete "+key && live.Objects[key] == "") {
			return ownershipError(key)
		}
	}
	for key, uid := range live.Objects {
		if uid == "" {
			return ownershipError(key)
		}
		// Route ownership comes only from acknowledged UIDs in the current
		// publication record. Never infer it from a pending receipt entry.
		if routeKey(key) && s.Operation.Phase == "publishing" {
			continue
		}
		if s.Objects[key] == "" && pending != "create "+key && !(key == "PersistentVolumeClaim/"+brokerClaim && live.Objects["StatefulSet/"+brokerService] != "" && s.Operation.Phase == "identity") {
			return ownershipError(key)
		}
	}
	if s.EscrowFingerprint != live.EscrowFingerprint && !(s.EscrowFingerprint == "" && pending == "create Secret/fleet-provider-intent") {
		return ownershipError("Secret/fleet-provider-intent")
	}
	if s.Revision != live.Revision || s.RevisionUID != live.RevisionUID {
		if pending != "create Secret/"+helmReleaseSecretName(s.Release, s.Revision+1) || live.PreviousRevisionUID != s.RevisionUID || live.Revision != s.Revision+1 || live.Operation.Phase != s.Operation.NextPhase {
			return errRevision
		}
	} else if s.PreviousRevisionUID != live.PreviousRevisionUID || s.Operation.Phase != completedPhase && s.Operation.Phase != live.Operation.Phase {
		return errRevision
	}
	return nil
}

func (l *providerLifecycle) start(ctx context.Context, live providerReceipt) error {
	if err := l.compareInventory(live, true); err != nil {
		return err
	}
	// A staged Secret created by a write whose reply was lost is present
	// under its expected name. Its UID came from the cluster, not from the
	// reply, so the receipt marks it: an abort must never delete it.
	if key := strings.TrimPrefix(live.Operation.Pending, "create "); key != live.Operation.Pending && live.Objects[key] != "" && live.stagedKey(key) && !slices.Contains(live.Rotation.Unacknowledged, key) {
		rot := *live.Rotation
		rot.Unacknowledged = append(slices.Clone(rot.Unacknowledged), key)
		live.Rotation = &rot
	}
	live.Operation.Pending, live.Operation.NextPhase = "", ""
	if l.current != nil && l.state.Operation.Phase == completedPhase {
		live.Operation.Phase = completedPhase
		expected := l.state
		expected.Objects = maps.Clone(expected.Objects)
		for key := range expected.Objects {
			if routeKey(key) && live.Objects[key] == "" {
				delete(expected.Objects, key)
			}
		}
		if !reflect.DeepEqual(expected, live) {
			return errReceipt
		}
		return nil
	}
	if err := l.save(ctx, live); err != nil {
		return err
	}
	return l.reservation(ctx, true)
}

func (l *providerLifecycle) plan(ctx context.Context, change, phase string) error {
	next := l.state
	if next.Operation.Phase == completedPhase || next.Operation.Pending != "" {
		return errReceipt
	}
	next.Operation.Pending, next.Operation.NextPhase = change, phase
	if err := l.save(ctx, next); err != nil {
		return err
	}
	return l.f.check(ctx)
}

func (l *providerLifecycle) observed(ctx context.Context, key string, uid types.UID, fp string) error {
	return l.record(ctx, key, uid, fp, false)
}

// created records the UID from a create reply this run received. Only such
// a UID proves that dcctl created the object, so it alone enters Created,
// which every retirement requires. A UID recovered from the cluster after
// a lost reply never does.
func (l *providerLifecycle) created(ctx context.Context, key string, uid types.UID, fp string) error {
	if uid == "" {
		return ownershipError(key)
	}
	return l.record(ctx, key, uid, fp, true)
}

func (l *providerLifecycle) record(ctx context.Context, key string, uid types.UID, fp string, acknowledged bool) error {
	next := l.state
	next.Objects = maps.Clone(next.Objects)
	if uid == "" {
		if next.Operation.Pending != "delete "+key {
			return ownershipError(key)
		}
		delete(next.Objects, key)
		if _, ok := next.Created[key]; ok {
			next.Created = maps.Clone(next.Created)
			delete(next.Created, key)
		}
	} else {
		if next.Operation.Pending != "create "+key {
			return ownershipError(key)
		}
		next.Objects[key] = uid
		if acknowledged {
			next.Created = maps.Clone(next.Created)
			if next.Created == nil {
				next.Created = map[string]types.UID{}
			}
			next.Created[key] = uid
		}
	}
	if fp != "" {
		next.EscrowFingerprint = fp
	}
	next.Operation.Pending = ""
	return l.save(ctx, next)
}

func (l *providerLifecycle) complete(ctx context.Context, live providerReceipt) error {
	if err := l.compare(live); err != nil {
		return contradicts(err)
	}
	if live.Operation.Kind == "upgrade" {
		live.Version = live.Operation.Upgrade.To
	}
	if live.Operation.Kind == "install" || live.Operation.Kind == "upgrade" || live.Operation.Kind == "rotate" {
		for _, key := range []string{"HTTPRoute/" + issuerRoute, "TLSRoute/" + consoleRoute} {
			if live.Objects[key] == "" {
				return ownershipError(key)
			}
		}
	}
	if l.state.Operation.Pending != "" || live.EscrowFingerprint == "" {
		return errReceipt
	}
	live.Operation.Phase = completedPhase
	live.Operation.Withdrawal = nil
	// Carry only acknowledged UIDs into future rotations and upgrades.
	// Legacy receipts without provenance cannot grant delete authority.
	if rot := live.Rotation; rot != nil {
		done := *rot
		if done.Step == "restoring" {
			done.Step = "aborted"
		} else {
			live.Created = maps.Clone(live.Created)
			for _, base := range (ProviderRotateOptions{Credential: rot.Credential, Compromised: rot.Compromised}).replacements() {
				delete(live.Created, "Secret/"+rot.From.name(base))
				key := "Secret/" + live.Generations.name(base)
				if rot.Marked && !slices.Contains(rot.Unacknowledged, key) && live.Objects[key] != "" {
					if live.Created == nil {
						live.Created = map[string]types.UID{}
					}
					live.Created[key] = live.Objects[key]
				}
			}
		}
		done.Unacknowledged, done.Marked = nil, false
		live.Rotation = &done
	}
	return l.save(ctx, live)
}
