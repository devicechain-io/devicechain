// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// Map logical output names to the request that created each replacement.
// The install request remains the scope of the release and untouched outputs.
type providerGenerations map[string]string

type providerRotation struct {
	BaseRevision                     int
	Credential, Tag, OldSigner, Step string
	Compromised                      bool
	From                             providerGenerations
	OldPods                          map[types.UID]bool
	// Unacknowledged names staged Secrets whose UID the receipt took from
	// the cluster after a create whose reply was lost, never from a create
	// reply. A forward run uses them, after its content check. An abort
	// never deletes one: a foreign Secret can carry the same name and
	// annotations.
	Unacknowledged []string `json:",omitempty"`
	// Marked is written only by a dcctl that records Unacknowledged. A
	// rotation started by an earlier build may have taken a staged Secret's
	// UID from a lost create reply without marking it, so without this flag
	// an abort treats every staged Secret as unacknowledged. An earlier build
	// refuses a receipt that carries it.
	Marked bool `json:",omitempty"`
	// Retain names original Secrets the operator confirmed, before the
	// rotation started, that dcctl did not create. Retirement releases them
	// from the receipt and leaves them in place, never deletes them.
	Retain []string `json:",omitempty"`
}

// stagedKeys names the Secrets this open rotation stages: its replacements
// under the rotation's own request. They follow from the receipt alone,
// whether or not it still records their UIDs.
func (s providerReceipt) stagedKeys() []string {
	rot := s.Rotation
	if rot == nil || s.Operation.Phase == completedPhase {
		return nil
	}
	var keys []string
	for _, base := range (ProviderRotateOptions{Credential: rot.Credential, Compromised: rot.Compromised}).replacements() {
		if rot.From[base] != s.Operation.Request {
			keys = append(keys, "Secret/"+(providerGenerations{base: s.Operation.Request}).name(base))
		}
	}
	return keys
}

// stagedKey reports a Secret this open rotation stages.
func (s providerReceipt) stagedKey(key string) bool {
	return slices.Contains(s.stagedKeys(), key)
}

// installID is the request that stamped the release's Secrets and routes:
// the one a rotation, a reattachment or an upgrade inherited, else the
// current operation's own.
func (s providerReceipt) installID() string {
	if s.InstallRequest != "" {
		return s.InstallRequest
	}
	if s.Origin != "" {
		return s.Origin
	}
	return s.Operation.installRequest()
}

// retainedLineage reports a receipt that went through uninstall,
// reattachment or offline restore. Upgrade and rotation do not carry its
// session and backup records yet, so both refuse it before any write.
func (s providerReceipt) retainedLineage() bool {
	return s.Origin != "" || s.Session != 0 || s.BackupPair != ""
}

func (g providerGenerations) name(base string) string {
	if id := g[base]; id != "" {
		return base + "-" + providerHash(id)[:24]
	}
	return base
}
func (g providerGenerations) request(base, initial string) string {
	if id := g[base]; id != "" {
		return id
	}
	return initial
}

func (g providerGenerations) apply(values map[string]any) {
	if identity, ok := values["providerIdentity"].(map[string]any); ok {
		identity["databaseSecretName"] = g.name("fleet-identity-db")
	}
	if p, ok := values["provider"].(map[string]any); ok {
		p["databaseSecretName"] = g.name("fleet-db")
		p["authSecretName"] = g.name("fleet-auth")
		console := p["console"].(map[string]any)
		if g[consoleTrust] != "" {
			console["trustSecretName"] = g.name(consoleTrust)
		}
		if g["fleet-browser"] != "" {
			console["keySecretName"] = g.name("fleet-browser")
		}
	}
}

func (s providerReceipt) outputNames() map[string]string {
	outputs := map[string]string{}
	for _, base := range s.outputs() {
		outputs[s.Generations.name(base)] = s.Generations.request(base, s.installID())
		if rot := s.Rotation; rot != nil && s.Operation.Phase != completedPhase {
			name := rot.From.name(base)
			// A retained foreign Secret, once released, is no output.
			if key := "Secret/" + name; slices.Contains(rot.Retain, key) && s.Objects[key] == "" {
				continue
			}
			outputs[name] = rot.From.request(base, s.installID())
		}
	}
	return outputs
}

func (s providerReceipt) rotationMayOmit(key string) bool {
	if s.Rotation == nil || s.Operation.Phase == completedPhase {
		return false
	}
	return s.Objects[key] == "" || s.Operation.Pending == "delete "+key
}

func (o ProviderRotateOptions) replacements() []string {
	var names []string
	switch o.Credential {
	case "identity-db":
		names = []string{"fleet-identity-db"}
	case "fleet-db":
		names = []string{"fleet-db"}
	case "adoption":
		names = []string{"fleet-auth"}
	case "trust":
		names = []string{consoleTrust}
	case "signing":
	default:
		return nil
	}
	if o.Compromised || o.Credential == "signing" {
		names = append(names, "fleet-browser")
	}
	return names
}

// Check the generation delta before using receipt data to select Secrets
// for creation or retirement. A previous request can never be reused.
func (s providerReceipt) validRotation() bool {
	rot := s.Rotation
	if s.Operation.Kind != "rotate" {
		if rot != nil {
			return false
		}
		if s.InstallRequest == "" {
			return len(s.Generations) == 0 && len(s.UsedRequests) == 0 && s.Lineage == nil
		}
		// An upgrade after a rotation keeps the rotation's record.
		return s.Operation.Kind == "upgrade" && s.Lineage == nil && s.validLineage()
	}
	if rot == nil || rot.BaseRevision < 1 || rot.BaseRevision > s.Revision || rot.Tag == "" || rot.OldSigner == "" || rot.OldPods == nil || !s.validLineage() {
		return false
	}
	if l := s.Lineage; l != nil && (!slices.Contains(s.UsedRequests, l.Request) || slices.Contains(l.Previous, l.Request) || l.Observer.Tag == "") {
		return false
	}
	switch rot.Step {
	case "staging", "draining", "switching", "proving", "retiring", "retired", "aborting", "restoring":
	case "aborted":
		if s.Operation.Phase != completedPhase {
			return false
		}
	default:
		return false
	}
	if s.Operation.Phase == completedPhase && rot.Step != "retired" && rot.Step != "aborted" {
		return false
	}
	// A compromised rotation is never aborted.
	restored := rot.Step == "restoring" || rot.Step == "aborted"
	if rot.Compromised && (restored || rot.Step == "aborting") {
		return false
	}
	for i, key := range rot.Unacknowledged {
		if restored || !s.stagedKey(key) || slices.Contains(rot.Unacknowledged[:i], key) {
			return false
		}
	}
	names := (ProviderRotateOptions{Credential: rot.Credential, Compromised: rot.Compromised}).replacements()
	want := providerGenerations{}
	for base, id := range rot.From {
		if !slices.Contains(s.UsedRequests, id) || id == s.InstallRequest || !slices.Contains([]string{"fleet-identity-db", "fleet-db", "fleet-auth", "fleet-browser", consoleTrust}, base) {
			return false
		}
		want[base] = id
	}
	// Once the staged Secrets are gone the receipt names exactly the
	// generation the rotation started from.
	if !restored {
		for _, base := range names {
			want[base] = s.Operation.Request
		}
	}
	return len(names) != 0 && maps.Equal(want, s.Generations)
}

// The install request and every generation's request are recorded as
// used. The current operation's request is not yet.
func (s providerReceipt) validLineage() bool {
	if !fleetNamespaceRE.MatchString(s.InstallRequest) || !slices.Contains(s.UsedRequests, s.InstallRequest) || slices.Contains(s.UsedRequests, s.Operation.Request) {
		return false
	}
	if u := s.Operation.Upgrade; u != nil && u.Install != s.InstallRequest {
		return false
	}
	for _, id := range s.Generations {
		if id != s.Operation.Request && !slices.Contains(s.UsedRequests, id) {
			return false
		}
	}
	return true
}

func (s providerReceipt) nextRotation(o ProviderRotateOptions, tag, kid string, pods map[types.UID]bool) (providerReceipt, error) {
	if s.Operation.Phase != completedPhase || s.usedRequest(o.Request) || len(o.replacements()) == 0 {
		return s, errReceipt
	}
	s.Lineage = s.lastUpgrade()
	s.InstallRequest = s.installID()
	used := slices.Clone(s.UsedRequests)
	for _, id := range []string{s.InstallRequest, s.Operation.Request} {
		if !slices.Contains(used, id) {
			used = append(used, id)
		}
	}
	s.UsedRequests = used
	s.Rotation = &providerRotation{BaseRevision: s.Revision, Credential: o.Credential, Tag: tag, OldSigner: kid, Compromised: o.Compromised, From: s.Generations, OldPods: pods, Step: "staging", Marked: true}
	s.Operation = providerOperation{Kind: "rotate", Request: o.Request, Target: s.Operation.Target, Phase: "withdrawing"}
	s.Generations = providerGenerations{}
	maps.Copy(s.Generations, s.Rotation.From)
	for _, name := range o.replacements() {
		s.Generations[name] = o.Request
	}
	return s, s.provenance(o)
}

var errProvenance = errors.New("provider rotation refused: the receipt records no create reply for the Secret this rotation would retire, so dcctl cannot prove it created it")

// provenance runs before a rotation writes anything. Every Secret it will
// retire must have been created by dcctl, as a create reply recorded in
// Created proves. For a Secret without that record (its install lost the
// reply, or the receipt predates the record), the operator's finding from
// the API audit log decides: --confirm-origin NAME=dcctl records the
// proof in the opening receipt write, NAME=foreign keeps the Secret in place.
func (s *providerReceipt) provenance(o ProviderRotateOptions) error {
	retiring := map[string]bool{}
	var missing []string
	created := maps.Clone(s.Created)
	for _, base := range o.replacements() {
		name := s.Rotation.From.name(base)
		key := "Secret/" + name
		retiring[name] = true
		uid := s.Objects[key]
		origin := o.Origins[name]
		switch {
		case uid == "":
			// Absent, as an omitted input may be: nothing to retire.
			if origin != "" {
				return fmt.Errorf("--confirm-origin names %s, which this receipt does not record", name)
			}
		case created[key] == uid:
			if origin == "foreign" {
				return fmt.Errorf("--confirm-origin %s=foreign contradicts the create reply recorded for %s", name, key)
			}
		case origin == "dcctl":
			if created == nil {
				created = map[string]types.UID{}
			}
			created[key] = uid
		case origin == "foreign":
			s.Rotation.Retain = append(s.Rotation.Retain, key)
		default:
			missing = append(missing, name)
		}
	}
	for name, origin := range o.Origins {
		if !retiring[name] {
			return fmt.Errorf("--confirm-origin names %s, which this rotation does not retire", name)
		}
		if origin != "dcctl" && origin != "foreign" {
			return fmt.Errorf("--confirm-origin %s=%s: the origin must be dcctl or foreign", name, origin)
		}
	}
	if len(missing) != 0 {
		slices.Sort(missing)
		return fmt.Errorf("%w: %s. Nothing was changed. Find each creator in the Kubernetes API audit log, then repeat with --confirm-origin NAME=dcctl for a Secret dcctl created, or NAME=foreign to leave it in place after the rotation", errProvenance, strings.Join(missing, ", "))
	}
	s.Created = created
	return nil
}

// Exactly one private-to-private revision changes Secret references. Its
// predecessor must match the original chart even after a lost Helm reply.
func (r *providerRollout) rotationTransition() bool {
	return r.previous != nil && r.last.Version == r.firstRevision && r.phase == providerPrivatePhase
}

func (r *providerRollout) drainedDeployment(live *unstructured.Unstructured, key string) bool {
	if live.GetKind() != "Deployment" || r.phase != providerPrivatePhase || r.fence.lifecycle == nil {
		return false
	}
	rot := r.fence.lifecycle.state.Rotation
	switch {
	case rot == nil:
		return false
	case rot.Step == "draining", rot.Step == "switching", rot.Step == "proving", rot.Step == "retiring", rot.Step == "retired", undoing(rot.Step):
	default:
		return false
	}
	// During an interrupted switch either template can already have
	// been drained. Once proving starts only the new one is admissible.
	matches := func(render *providerRollout) bool {
		want := render.phases[providerPrivatePhase].objects[key].DeepCopy()
		if unstructured.SetNestedField(want.Object, int64(0), "spec", "replicas") != nil {
			return false
		}
		// Ownership strips the injected pin. Reconciliation sees the raw object.
		if containsDesired(live.Object, want.Object) {
			return true
		}
		copy := live.DeepCopy()
		return removeServingPin(copy) && containsDesired(copy.Object, want.Object)
	}
	return matches(r) || r.rotationTransition() && rot.Step == "switching" && matches(r.previous)
}

func matchesProviderSigner(keys []json.RawMessage, expected string) bool {
	if expected == "" {
		return len(keys) > 0
	}
	var key auth.JWK
	if len(keys) != 1 || json.Unmarshal(keys[0], &key) != nil || key.Kid != expected {
		return false
	}
	pub, err := key.PublicKey()
	return err == nil && auth.Thumbprint(pub) == expected
}

// Pin every old pod by its controller chain without requiring a healthy
// old signer. A pod outside the two Deployments cannot be drained by us.
func (x *rotationRun) oldConsumers(ctx context.Context) (map[types.UID]bool, error) {
	r := x.r
	s := r.fence.lifecycle.state
	sets, err := r.c.typed.AppsV1().ReplicaSets(r.p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || sets.Continue != "" {
		return nil, errReceipt
	}
	owned := map[types.UID]string{}
	for i := range sets.Items {
		rs := &sets.Items[i]
		parent := fenceWorkloadController(rs, "Deployment")
		if parent != nil && parent.UID != "" && parent.UID == s.Objects["Deployment/"+parent.Name] && (parent.Name == providerService || parent.Name == identityService) {
			owned[rs.UID] = parent.Name
		}
	}
	list, err := r.c.typed.CoreV1().Pods(r.p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || list.Continue != "" {
		return nil, errReceipt
	}
	pods := map[types.UID]bool{}
	for i := range list.Items {
		pod := &list.Items[i]
		name := pod.Labels["app.kubernetes.io/name"]
		parent := fenceWorkloadController(pod, "ReplicaSet")
		if name == providerService || name == identityService {
			if pod.UID == "" || parent == nil || owned[parent.UID] != name {
				return nil, errReceipt
			}
			pods[pod.UID] = true
		}
		used := secretsReferenced(pod.Spec)
		for _, base := range x.o.replacements() {
			if used[(providerGenerations{base: x.o.Request}).name(base)] {
				return nil, errCandidate
			}
		}
		for _, base := range providerConsumerSecrets {
			if used[s.Generations.name(base)] && !pods[pod.UID] {
				return nil, errReceipt
			}
		}
	}
	return pods, nil
}

var providerConsumerSecrets = []string{providerRoot, "fleet-identity-db", "fleet-db", "fleet-auth", "fleet-browser", consoleTrust, "fleet-standing"}

// Verify all credential users, even if an older Pod lost its selector
// label. Before restart there must be none. Afterwards each must be one
// of the exact HTTPS endpoints just checked.
func (r *providerRollout) rotationConsumers(ctx context.Context, expected *privateInventory) error {
	pods, err := r.c.typed.CoreV1().Pods(r.p.Namespace).List(ctx, metav1.ListOptions{})
	refusal := errors.New("unexpected provider credential consumer or surviving old pod")
	if err != nil || pods.Continue != "" {
		return refusal
	}
	s := r.fence.lifecycle.state
	for _, pod := range pods.Items {
		if r.retiredPods[pod.UID] {
			return refusal
		}
		used := secretsReferenced(pod.Spec)
		for _, base := range providerConsumerSecrets {
			current := s.Generations.name(base)
			if prev := s.Rotation.From.name(base); prev != current && used[prev] {
				return refusal
			}
			if !used[current] {
				continue
			}
			if expected == nil {
				return refusal
			}
			if _, ok := expected.identity.endpoints[pod.UID]; !ok {
				if _, ok := expected.console.endpoints[pod.UID]; !ok {
					return refusal
				}
			}
		}
	}
	return nil
}
