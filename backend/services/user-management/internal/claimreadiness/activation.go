// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"unicode/utf8"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

// Keys is the durable activation signer. Evidence carries its signed payload, the key ID
// and a purpose. Verify reads the key registry through the caller's own transaction.
type Keys interface {
	// Check reads the key and changes nothing. It passes before the first key exists.
	Check(context.Context) error
	// Mint makes sure a key exists. It creates the first one only on the census's proof
	// that no older user-management pod runs (IssuerBlockers).
	Mint(context.Context, Census) error
	Sign(context.Context, cj.ActivationPurpose, []byte) ([]byte, error)
	Verify(*gorm.DB, cj.ActivationPurpose, []byte) ([]byte, error)
	CollectorKeys(*gorm.DB) cj.CollectorKeys
}

var (
	// ErrNoKey is the state before the first activation, not a fault.
	ErrNoKey         = errors.New("no activation signing key has been created yet")
	ErrKeyMissing    = errors.New("the sealed activation signing key is missing")
	ErrKeyUnreadable = errors.New("the sealed activation signing key cannot be used")
	ErrOldIssuer     = errors.New("the first activation signing key needs proof that every user-management pod runs this release")
)

// Both user-management decisions are authorizations. Every other stored
// receipt, its own census included, records what was observed.
func receiptPurpose(r cj.ActivationReceipt) cj.ActivationPurpose {
	if r.Owner == cj.UserManagement && r.Kind == cj.ReceiptAbort {
		return cj.PurposeAbortAuthorization
	}
	if r.Owner == cj.UserManagement && r.Kind == cj.ReceiptRelease {
		return cj.PurposeReleaseAuthorization
	}
	return cj.PurposeStoredReceipt
}

// Attest signs the receipt's columns. The result is stored unchanged as its evidence.
func Attest(ctx context.Context, keys Keys, r cj.ActivationReceipt) ([]byte, error) {
	// ABORT requires the signed audit and purge floors.
	if r.Kind == cj.ReceiptAbort {
		return nil, cj.ErrOwnerProof
	}
	return keys.Sign(ctx, receiptPurpose(r), Statement(r))
}

// One stored CENSUS signature fixes both primary floors even if the
// coordinator crashes before the first STAGED answer. Never infer zero
// from a legacy receipt that lacks either field.
type censusStatement struct {
	Receipt json.RawMessage
	Floors  cj.ErasureFloors
}

func CensusPayload(r cj.ActivationReceipt, f cj.ErasureFloors) []byte {
	data, _ := json.Marshal(censusStatement{Statement(r), f})
	return data
}

func decodeCensus(payload []byte, r cj.ActivationReceipt) (cj.ErasureFloors, error) {
	var s censusStatement
	if json.Unmarshal(payload, &s) != nil || s.Floors.Device < 0 || s.Floors.Command < 0 || !bytes.Equal(payload, CensusPayload(r, s.Floors)) {
		return cj.ErasureFloors{}, cj.ErrOwnerProof
	}
	return s.Floors, nil
}

func PinnedFloors(db *gorm.DB, keys Keys, r cj.ActivationReceipt) (cj.ErasureFloors, error) {
	payload, err := keys.Verify(db, cj.PurposeStoredReceipt, r.Evidence)
	if err != nil {
		return cj.ErasureFloors{}, err
	}
	return decodeCensus(payload, r)
}

// Authenticate verifies the stored evidence bytes and that they state exactly the stored
// columns. A signed field this build does not know is refused, not ignored.
func Authenticate(db *gorm.DB, keys Keys, r cj.ActivationReceipt) error {
	payload, err := keys.Verify(db, receiptPurpose(r), r.Evidence)
	if err != nil {
		return err
	}
	if r.Kind == cj.ReceiptCensus {
		_, err := decodeCensus(payload, r)
		return err
	}
	if r.Kind == cj.ReceiptAbort {
		a, err := cj.DecodeAbort(payload)
		if err != nil || !bytes.Equal(Statement(a.ActivationReceipt), Statement(r)) {
			return cj.ErrOwnerProof
		}
		return nil
	}
	var signed cj.ActivationReceipt
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&signed); err != nil {
		return fmt.Errorf("decode signed activation receipt: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("signed activation receipt has trailing data")
	}
	// Statement drops the evidence, so a nested one would go unnoticed below.
	if signed.Evidence != nil {
		return errors.New("signed activation receipt carries evidence")
	}
	if !bytes.Equal(Statement(signed), Statement(r)) {
		return errors.New("signed activation receipt differs from the stored columns")
	}
	return nil
}

type Requirement struct {
	Owner   string
	Kind    cj.ReceiptKind
	Subject string
}

type AbortTarget struct {
	Boot        cj.OwnerBoot
	Endorsement []byte
}

// Resolve independently qualifies every writer (including leaving replicas)
// and selects a live process. Only Probe returns signed primary evidence.
type Discovery interface {
	Resolve(context.Context, Census, cj.ActivationProof, string) (AbortTarget, error)
	Probe(context.Context, cj.OwnerBoot, []byte) ([]byte, error)
}

// RecoveryTransport also confirms both delivery fences are clear before
// the coordinator closes a released SHADOW return.
type RecoveryTransport interface {
	Discovery
	Deliver(context.Context, cj.OwnerBoot, []byte) ([]byte, error)
}

type AbortTransport interface {
	RecoveryTransport
	Send(context.Context, cj.OwnerBoot, []byte) ([]byte, error)
}

// Owners is the coordinator's owner transport. Registered reads CD's
// registry under a WRITERS_IDLE read-back of the supplied proof. Claims reads
// the claims that a return to SHADOW stops applying.
type Owners struct {
	Capabilities Capabilities
	Abort        AbortTransport
	Collect      Collect
	Registered   func(context.Context, Census, cj.ActivationProof) ([]cj.ShadowBoot, error)
	Claims       func(context.Context, Census, cj.ClaimsLook) (cj.ClaimsSeen, error)
	Routes       RouteControls
}

// RouteControls asks one owner about its command routes.
type RouteControls func(context.Context, Census, string, cj.RouteControl) ([]cj.RouteState, error)

// BindBoots reconciles the staged registry with the independently live
// census. A UID can have a dead predecessor as well as a live process.
// Require a separate signed response for each key in that case.
func (c *Census) BindBoots(boots []cj.ShadowBoot) error {
	live := make(map[string]string)
	for _, w := range c.Writers[cj.CommandDelivery] {
		live[w.UID] = w.Name
	}
	answered := make(map[string]bool)
	seen := make(map[string]bool)
	for _, b := range boots {
		name, ok := live[b.PodUID]
		if !ok || name != b.PodName || b.BootID == "" || b.BootID == cj.StoreSubject || seen[b.BootID] {
			return fmt.Errorf("no unique live command publisher for boot %s (pod %s)", b.BootID, b.PodName)
		}
		seen[b.BootID], answered[b.PodUID] = true, true
	}
	for uid := range live {
		if !answered[uid] {
			return fmt.Errorf("command writer %s has no registered boot", uid)
		}
	}
	c.Boots = boots
	return nil
}

// ClearedBoots supplies OwnerOperation.ClearedBoots only for GRANTS_CLEAR,
// requested after the coordinator has verified every handoff receipt.
func (c Census) ClearedBoots() []string {
	var ids []string
	for _, b := range c.Boots {
		ids = append(ids, b.BootID)
	}
	return ids
}

// Collect asks one owner for one receipt. Production collection stays closed
// until the coordinator supplies independently pinned routes.
type Collect func(context.Context, Census, cj.ActivationProof, Requirement, *cj.ActivationReceipt) (cj.ActivationReceipt, error)

// A clean advisory result alone is insufficient. The activation path also
// needs the armed successor guards and a nonempty, unambiguous pod census.
func (c Census) ActivationBlockers(tenant string) []cj.ReadinessBlocker {
	if blockers := c.ReadinessBlockers(tenant); len(blockers) > 0 {
		return blockers
	}
	return c.RecoveryBlockers()
}

// RoundBlockers applies once the request is recorded. A stage stops command-delivery's verdict
// refresh, so any waiting command's verdict lapses and cannot return before the round ends.
// That command stays unsent until it has a verdict under the new policy.
func (c Census) RoundBlockers(tenant string) []cj.ReadinessBlocker {
	blockers := slices.DeleteFunc(c.ReadinessBlockers(tenant), func(b cj.ReadinessBlocker) bool {
		return b.Area == cj.CommandDelivery && b.Code == "COMMAND_VERDICT_STALE"
	})
	if len(blockers) > 0 {
		return blockers
	}
	return c.RecoveryBlockers()
}

// RecoveryBlockers also applies to returns and to finishing a committed round.
// Store observations can lag the change being recovered. Never waive a failed
// replica probe, including one from a pod that did not supply store evidence.
func (c Census) RecoveryBlockers() []cj.ReadinessBlocker {
	if issuers := c.IssuerBlockers(); len(issuers) != 0 {
		return issuers
	}
	for _, b := range c.Blockers {
		switch b.Code {
		case "POLICY_FLOOR_STALE", "PATH_OBSERVATION_MISSING", "CLAIM_FLOOR_STALE", "COMMAND_VERDICT_STALE", "WRITER_FLOOR_NOT_RAISED":
			continue
		default:
			return []cj.ReadinessBlocker{b}
		}
	}
	if c.Blockers == nil || c.Hash() == nil {
		return []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: "READINESS_EVIDENCE_UNAVAILABLE"}}
	}
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		e := c.Evidence[area]
		if e.Guard != cj.GuardArmed || e.WriterBlocker(area) != "" {
			return []cj.ReadinessBlocker{{Area: area, Code: "WRITER_UNVERIFIED"}}
		}
	}
	return nil
}

// Capable reports whether every writer of the named areas, and of
// user-management, can take part in recovery. It reads a Capabilities answer.
func (c Census) Capable(tenant string, areas ...string) bool {
	if len(areas) == 0 || len(c.Blockers) != 0 || len(c.IssuerBlockers()) != 0 ||
		c.writerHash(append([]string{cj.UserManagement}, areas...)...) == nil {
		return false
	}
	for _, area := range areas {
		if e := c.Evidence[area]; e.Tenant != tenant || e.WriterBlocker(area) != "" {
			return false
		}
	}
	return true
}

// IssuerBlockers proves that every user-management pod runs this release. The first
// activation signing key waits for this. The release catalogue attests no older pod, and
// without a catalogue nothing is attested.
func (c Census) IssuerBlockers() []cj.ReadinessBlocker {
	const code = "USER_MANAGEMENT_RELEASE_UNPROVEN"
	if len(c.Writers[cj.UserManagement]) == 0 {
		return []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: code}}
	}
	var blockers []cj.ReadinessBlocker
	for _, w := range c.Writers[cj.UserManagement] {
		if !w.Trusted {
			blockers = append(blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: code, Subject: w.Name})
		}
	}
	return blockers
}

// Serving leaves out the pods of this release that are only starting or leaving, so that one
// restart does not stop the renewal for every tenant. Only a renewal pass uses it: everything
// that signs new authority needs the whole inventory. A settling pod renews nothing itself.
func (c Census) Serving() Census {
	writers := make(map[string][]Writer, len(c.Writers))
	for area, all := range c.Writers {
		writers[area] = slices.DeleteFunc(slices.Clone(all), func(w Writer) bool { return w.Settling && !w.Self })
	}
	c.Writers = writers
	return c
}

// Renewable reports whether a pass may renew releases on these writers. Each area
// has a writer that proved its capabilities, and the only thing wrong with any other
// is that it did not answer. The pass skips that one, and learns nothing from it.
func (c Census) Renewable() bool {
	if c.Hash() == nil || slices.ContainsFunc(c.Blockers, func(b cj.ReadinessBlocker) bool { return b.Code != "WRITER_UNVERIFIED" }) {
		return false
	}
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		if e, ok := c.Evidence[area]; !ok || e.WriterBlocker(area) != "" {
			return false
		}
	}
	return true
}

// Unanswered reports that this pod learned nothing about either owner. An old
// release does answer, without evidence, and an inventory that shows a replica
// nobody qualified is knowledge too.
func (c Census) Unanswered() bool {
	for _, writers := range c.Writers {
		if slices.ContainsFunc(writers, func(w Writer) bool { return !w.Trusted && !w.Settling }) {
			return false
		}
	}
	// Another area's evidence says nothing about the owners.
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		if _, ok := c.Evidence[area]; ok {
			return false
		}
	}
	return !slices.ContainsFunc(c.Blockers, func(b cj.ReadinessBlocker) bool { return b.Code == "LIVE_OLD_WRITER" })
}

// SilentWriter is a listed writer that gave no answer. Without a name or UID it stands for an
// area that lists no writer at all.
type SilentWriter struct{ Area, Name, UID string }

// Silence names the writers that gave no usable answer, and reports whether the census shows
// anything else against participation: an answer that disqualifies a writer, or a pod that
// nobody qualified. Silence alone can be a pod that is starting or leaving (Settling), so the caller waits for it to
// last. A census without an inventory names nobody.
func (c Census) Silence() (silent []SilentWriter, other bool) {
	add := func(w SilentWriter) {
		if !slices.Contains(silent, w) {
			silent = append(silent, w)
		}
	}
	uids := map[string]bool{}
	for _, area := range []string{cj.UserManagement, cj.DeviceManagement, cj.CommandDelivery} {
		if len(c.Writers) != 0 && len(c.Writers[area]) == 0 {
			if area == cj.UserManagement {
				other = true // this process is one
			} else {
				add(SilentWriter{Area: area})
			}
		}
		for _, w := range c.Writers[area] {
			if w.Settling && w.UID != "" {
				add(SilentWriter{area, w.Name, w.UID})
				continue
			}
			if !w.Trusted || !w.ExpectedArea || w.UID == "" || uids[w.UID] {
				other = true
			} else if net.ParseIP(w.IP) == nil {
				add(SilentWriter{area, w.Name, w.UID})
			}
			uids[w.UID] = true
		}
		if e, ok := c.Evidence[area]; ok && e.WriterBlocker(area) != "" {
			other = true
		}
	}
	for _, b := range c.Blockers {
		switch b.Code {
		case "POLICY_FLOOR_STALE", "PATH_OBSERVATION_MISSING", "CLAIM_FLOOR_STALE", "COMMAND_VERDICT_STALE",
			"STORE_EVIDENCE_UNAVAILABLE", "WRITER_INVENTORY_UNAVAILABLE":
			// Each follows from a silent writer, or says nothing about participation.
		case "WRITER_UNVERIFIED":
			i := slices.IndexFunc(c.Writers[b.Area], func(w Writer) bool { return w.Name == b.Subject })
			if i < 0 {
				other = true
				continue
			}
			add(SilentWriter{b.Area, b.Subject, c.Writers[b.Area][i].UID})
		default:
			other = true
		}
	}
	return silent, other
}

// Include every replica, even when only one returned full store evidence.
// Order changes in a Kubernetes list do not constitute a new round.
func (c Census) Hash() []byte {
	return c.writerHash(cj.UserManagement, cj.DeviceManagement, cj.CommandDelivery)
}

// CreationWriterHash binds the two authorities participating in tenant birth.
func (c Census) CreationWriterHash() []byte {
	return c.writerHash(cj.UserManagement, cj.CommandDelivery)
}

// CreationCapable reports whether a tenant can be born through these writers. A birth records
// only shadow mode over an empty history, so it needs every writer of both areas verified on
// this release, and not the enforcement or transport support that activation needs. Capable,
// which recovery reads, still needs those.
func (c Census) CreationCapable(tenant string) bool {
	if len(c.IssuerBlockers()) != 0 || c.CreationWriterHash() == nil {
		return false
	}
	for _, b := range c.Blockers {
		if b.Code != "WRITER_ENFORCEMENT_UNAVAILABLE" && b.Code != "WRITER_TRANSPORT_UNSUPPORTED" {
			return false
		}
	}
	e := c.Evidence[cj.CommandDelivery]
	return e.Tenant == tenant && e.WriterProtocol == cj.WriterProtocol
}

// HasOwnerInventory checks only the area still owing a durable readback.
// Never use a partial inventory to establish a new proof round.
func (c Census) HasOwnerInventory(area string) bool {
	return (area == cj.DeviceManagement || area == cj.CommandDelivery) && c.writerHash(area) != nil
}

func (c Census) SameInventory(other Census, area string) bool {
	return c.HasOwnerInventory(area) && bytes.Equal(c.writerHash(area), other.writerHash(area))
}

func (c Census) writerHash(areas ...string) []byte {
	var members [][4]string
	seen := map[string]bool{}
	for _, area := range areas {
		if len(c.Writers[area]) == 0 {
			return nil
		}
		for _, w := range c.Writers[area] {
			if w.UID == "" || w.UID == cj.StoreSubject || seen[w.UID] || net.ParseIP(w.IP) == nil || !w.ExpectedArea || !w.Trusted {
				return nil
			}
			seen[w.UID] = true
			members = append(members, [4]string{area, w.UID, w.IP, w.ContainerID})
		}
	}
	slices.SortFunc(members, func(a, b [4]string) int { return slices.Compare(a[:], b[:]) })
	data, _ := json.Marshal(members)
	digest := sha256.Sum256(data)
	return digest[:]
}

// Marshal the immutable receipt columns, never the signature itself or a
// bearer token. PostgreSQL timestamp round trips can change the location.
func Statement(r cj.ActivationReceipt) []byte {
	r.Evidence = nil
	r.ObservedAt = r.ObservedAt.UTC()
	if r.ValidUntil != nil {
		at := r.ValidUntil.UTC()
		r.ValidUntil = &at
	}
	data, err := json.Marshal(r)
	if err != nil {
		return nil
	}
	return data
}

// RouteProof builds the production manifest for one tenant from this census
// alone, and fixes the same complete writer inventory as Hash with it. A
// missing part is an error that names it. Nothing here fills one in.
func (c Census) RouteProof(pin cj.RoutePin) (cj.RouteProof, error) {
	parts, missing := c.routeComponents(pin.TenantId)
	if len(missing) != 0 {
		return cj.RouteProof{}, fmt.Errorf("%w: %s: %s", cj.ErrOwnerProof, missing[0].Code, missing[0].Subject)
	}
	// The other two floors are compared in owner transactions. Only this one
	// has no owner answering in the round, so a purge there must show here.
	if *c.IssuerFloor != pin.IssuerFloor {
		return cj.RouteProof{}, fmt.Errorf("%w: update-management was purged", cj.ErrOwnerProof)
	}
	return c.BindRoutes(cj.RouteManifest{Version: 1, RoutePin: pin, Components: parts})
}

func (c Census) BindRoutes(m cj.RouteManifest) (cj.RouteProof, error) {
	return m.Bind(c.routeWriterHash())
}

func (c Census) routeWriterHash() []byte {
	return c.rosterHash(cj.UserManagement, cj.DeviceManagement, cj.CommandDelivery)
}

// rosterHash also needs every container's identity: a restart in place keeps
// the pod's UID and address.
func (c Census) rosterHash(areas ...string) []byte {
	for _, area := range areas {
		for _, w := range c.Writers[area] {
			if w.ContainerID == "" || !utf8.ValidString(w.UID) || !utf8.ValidString(w.ContainerID) {
				return nil
			}
		}
	}
	return c.writerHash(areas...)
}

// PinRoutes sets the round's pin and manifest together from its signed CENSUS.
func (c *Census) PinRoutes(pin cj.RoutePin, routes cj.RouteProof) {
	c.RoutePin, c.Routes, c.Floors = &pin, routes, pin.Floors
}

// RoundHash is the census hash this census would give the round it is pinned
// to, or nil when a part of the manifest no longer stands. A round without
// routes keeps the writer-only hash.
func (c Census) RoundHash() []byte {
	if c.RoutePin == nil {
		return c.Hash()
	}
	routes, err := c.RouteProof(*c.RoutePin)
	if err != nil {
		return nil
	}
	hash, _ := routes.CensusHash()
	return hash
}

// The stored receipt contains the original sorted manifest, so takeover
// never needs to reproduce a frozen proof from a changed inventory.
type routeCensusStatement struct {
	Receipt json.RawMessage
	Routes  cj.RouteProof
}

// RouteCensusPayload returns the v2 PurposeStoredReceipt signing input.
// Check the independent writer snapshot again just before signing.
func (c Census) RouteCensusPayload(r cj.ActivationReceipt, pin cj.RoutePin, routes cj.RouteProof) ([]byte, error) {
	if !bytes.Equal(c.routeWriterHash(), routes.WriterHash) || r.Evidence != nil {
		return nil, cj.ErrOwnerProof
	}
	return routeCensusBytes(r, pin, routes)
}

func routeCensusBytes(r cj.ActivationReceipt, pin cj.RoutePin, routes cj.RouteProof) ([]byte, error) {
	if r.Owner != cj.UserManagement || r.Kind != cj.ReceiptCensus || r.Subject != cj.StoreSubject ||
		r.ValidUntil != nil || r.ObservedAt.IsZero() || r.ObservedAt.Nanosecond()%1000 != 0 ||
		len(r.RequestID) > 128 || !utf8.ValidString(r.RequestID) || routes.Check(pin, r.ActivationProof) != nil {
		return nil, cj.ErrOwnerProof
	}
	receipt := Statement(r)
	if receipt == nil {
		return nil, cj.ErrOwnerProof
	}
	data, err := json.Marshal(routeCensusStatement{receipt, routes})
	if err != nil || len(data) > cj.MaxOwnerBytes {
		return nil, cj.ErrOwnerProof
	}
	return data, nil
}

// PinnedRoutes authenticates a stored route CENSUS against its immutable
// columns and returns the pin and manifest that signature fixed. This is
// where the pin lives: a takeover reads it here and never rebuilds it.
// Never fall back to PinnedFloors or Authenticate on failure. Verify
// current participation separately before advancing.
func PinnedRoutes(db *gorm.DB, keys Keys, r cj.ActivationReceipt, instance string) (cj.RoutePin, cj.RouteProof, error) {
	fail := func(err error) (cj.RoutePin, cj.RouteProof, error) { return cj.RoutePin{}, cj.RouteProof{}, err }
	if !r.ValidShape() {
		return fail(cj.ErrOwnerProof)
	}
	data, err := keys.Verify(db, cj.PurposeStoredReceipt, r.Evidence)
	if err != nil {
		return fail(err)
	}
	var s routeCensusStatement
	if len(data) > cj.MaxOwnerBytes || json.Unmarshal(data, &s) != nil {
		return fail(cj.ErrOwnerProof)
	}
	m, err := cj.DecodeRouteManifest(s.Routes.Manifest)
	if err != nil || m.Instance != instance {
		return fail(cj.ErrOwnerProof)
	}
	want, err := routeCensusBytes(r, m.RoutePin, s.Routes)
	if err != nil || !bytes.Equal(data, want) {
		return fail(cj.ErrOwnerProof)
	}
	return m.RoutePin, s.Routes, nil
}
