// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"maps"
	"reflect"
	"strings"

	"github.com/devicechain-io/dc-fleet/provider"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	strict "sigs.k8s.io/json"
)

var errCandidate = errors.New("provider rotation candidate refused. Verify the credential, private file or immutable input Secret, CA chains and exact issuer endpoints")

func (o ProviderRotateOptions) candidate(ctx context.Context, run *providerRun) ([]byte, error) {
	if (o.CandidateFile == "") == (o.CandidateSecret == "") {
		return nil, errCandidate
	}
	if o.CandidateFile != "" {
		f := openEnrollmentFile(o.CandidateFile, false)
		if f == nil {
			return nil, errCandidate
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 4097))
		if err != nil || len(b) > 4096 || !privateEnrollmentFile(f) {
			return nil, errCandidate
		}
		return bytes.TrimSuffix(bytes.TrimSuffix(b, []byte("\n")), []byte("\r")), nil
	}
	if !fleetNamespaceRE.MatchString(o.CandidateSecret) {
		return nil, errCandidate
	}
	obj, err := run.s.api.Get(ctx, o.CandidateSecret, metav1.GetOptions{})
	if err != nil || obj.Immutable == nil || !*obj.Immutable || obj.DeletionTimestamp != nil || obj.UID == "" || len(obj.Data) != 3 || string(obj.Data["plan"]) != run.p.digest() || string(obj.Data["request"]) != o.Request {
		return nil, errCandidate
	}
	return obj.Data["candidate"], nil
}

// Bind private inputs without publishing a password digest in the receipt.
func (x *rotationRun) tag() string {
	mac := hmac.New(sha256.New, x.run.s.seed)
	_ = json.NewEncoder(mac).Encode([]any{"provider-rotate", x.r.p.digest(), x.o.Request, x.o.Credential, x.o.Compromised, x.run.inputs, x.next, x.r.trust, x.r.certs[0].version, x.r.certs[1].version})
	return hex.EncodeToString(mac.Sum(nil))
}

func (x *rotationRun) inputs(ctx context.Context) error {
	r, o := x.r, x.o
	var err error
	x.run, x.key, x.fp, err = r.custody(ctx)
	if err != nil {
		return err
	}
	if x.fp != r.fence.lifecycle.state.EscrowFingerprint {
		return errInstallEscrow
	}
	x.next = maps.Clone(x.run.inputs)
	switch {
	case o.Abort:
		// An abort keeps the current inputs and never reads a candidate.
		if o.CandidateFile != "" || o.CandidateSecret != "" || len(o.replacements()) == 0 {
			return errAbortInputs
		}
	case o.Credential == "identity-db" || o.Credential == "fleet-db" || o.Credential == "adoption":
		b, e := o.candidate(ctx, x.run)
		if e != nil {
			return e
		}
		if o.Credential == "adoption" {
			var keys, previous map[string]string
			issues, e := strict.UnmarshalStrict(b, &keys)
			next, err := providerAdoption(b, r.p.Project)
			old, prior := providerAdoption(x.next["adoption-keys.json"], r.p.Project)
			if len(issues) != 0 || e != nil || err != nil || prior != nil || bytes.Equal(old, next) || json.Unmarshal(x.next["adoption-keys.json"], &previous) != nil || strings.EqualFold(keys[r.p.Project], previous[r.p.Project]) || keys[r.p.Project] == strings.Repeat("0", 64) {
				return errCandidate
			}
			x.next["adoption-keys.json"] = b
		} else {
			key := strings.TrimSuffix(o.Credential, "-db") + "-runtime"
			if len(b) < 24 || bytes.Equal(b, x.next[key]) {
				return errCandidate
			}
			if _, e = scramSHA256Verifier(string(b)); e != nil {
				return errCandidate
			}
			x.next[key] = b
		}
	case o.Credential == "trust" || o.Credential == "signing":
		if o.CandidateFile != "" || o.CandidateSecret != "" {
			return errCandidate
		}
	default:
		return errCandidate
	}
	if _, _, err = r.p.connections(x.next); err != nil {
		return errCandidate
	}
	if r.trust, err = r.o.consoleTrust(r.p); err != nil {
		return errCandidate
	}
	if err = r.certificates(ctx); err != nil {
		return x.trustFailure(errCandidate)
	}
	if r.p.checkTLS(ctx, x.run.s, x.run.inputs, r.trust["builtin.crt"]) != nil {
		return x.trustFailure(errCandidate)
	}
	return nil
}

func (x *rotationRun) trustFailure(err error) error {
	if x.o.Abort && x.o.Credential == "trust" {
		return errors.Join(err, errors.New("trust abort requires the original trust files. Restore the issuer serving certificate and Gateway BackendTLSPolicy and verify the external IdP against the original CA and pins before retrying --abort"))
	}
	return err
}

// externalFailure names what an abort of any other credential needs from
// the external identity provider before it may restart the console.
func (x *rotationRun) externalFailure(err error) error {
	if x.o.Abort && x.o.Credential != "trust" {
		return errors.Join(err, errors.New("the abort restarts the console, which needs the external identity provider: it must pass discovery and JWKS checks with the current CA and endpoint pins. This run wrote nothing. Retry --abort once it does"))
	}
	return x.trustFailure(err)
}

// The customer owns the TLS Secrets and Gateway. The replacement must
// already authenticate the exact server and match its BackendTLSPolicy.
func (x *rotationRun) trustChange(ctx context.Context, from providerGenerations) error {
	r := x.r
	old, err := x.run.s.api.Get(ctx, from.name(consoleTrust), metav1.GetOptions{})
	if apierrors.IsNotFound(err) && !x.fresh && (r.fence.lifecycle.state.Rotation.Step == "retiring" || r.fence.lifecycle.state.Rotation.Step == "retired") {
		return nil
	}
	if err != nil {
		return errCustody
	}
	if x.o.Credential != "trust" || x.o.Abort {
		if !reflect.DeepEqual(old.Data, r.trust) {
			return errCandidate
		}
		return nil
	}
	if !bytes.Equal(old.Data["managed.json"], r.trust["managed.json"]) {
		return errCandidate
	}
	changed := false
	for _, file := range []string{"builtin.crt", "external.crt"} {
		if bytes.Equal(old.Data[file], r.trust[file]) {
			continue
		}
		if !replacementCA(old.Data[file], r.trust[file]) {
			return errCandidate
		}
		changed = true
	}
	if r.p.ExternalIssuer != "" {
		var a, b externalProviderPins
		if json.Unmarshal(old.Data["external.json"], &a) != nil || json.Unmarshal(r.trust["external.json"], &b) != nil {
			return errCandidate
		}
		changed = changed || a != b
	}
	if !changed {
		return errCandidate
	}
	return nil
}

func replacementCA(old, next []byte) bool {
	previous := map[string]bool{}
	for {
		block, rest := pem.Decode(old)
		if block == nil {
			break
		}
		if cert, e := x509.ParseCertificate(block.Bytes); e == nil {
			previous[string(cert.RawSubjectPublicKeyInfo)] = true
		}
		old = rest
	}
	count := 0
	for len(bytes.TrimSpace(next)) > 0 {
		next = bytes.TrimSpace(next)
		if !bytes.HasPrefix(next, []byte("-----BEGIN CERTIFICATE-----")) {
			return false
		}
		block, rest := pem.Decode(next)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return false
		}
		cert, e := x509.ParseCertificate(block.Bytes)
		if e != nil || !cert.IsCA || previous[string(cert.RawSubjectPublicKeyInfo)] {
			return false
		}
		count++
		next = rest
	}
	return count > 0
}

// Exercise Fleet's discovery, exact endpoint, JWKS and denylist checks
// before withdrawal. Include the pinned built-in signer in the denylist.
func (x *rotationRun) externalTrust(ctx context.Context) error {
	r, p := x.r, x.r.p
	// Every abort restarts the console, whose startup refreshes every
	// configured issuer. Prove the external one before the abort writes
	// anything, whatever credential it undoes.
	if p.ExternalIssuer == "" || x.o.Credential != "trust" && !x.o.Abort {
		return nil
	}
	if x.externalProbe != nil {
		return x.externalProbe(ctx)
	}
	var pins externalProviderPins
	roots := x509.NewCertPool()
	if json.Unmarshal(r.trust["external.json"], &pins) != nil || !roots.AppendCertsFromPEM(r.trust["external.crt"]) {
		return errCandidate
	}
	ext := &provider.IssuerPins{Issuer: p.ExternalIssuer, ClientID: p.ExternalClient, DiscoveryURL: pins.DiscoveryURL, JWKSURL: pins.JWKSURL, AuthorizationURL: pins.AuthorizationURL, TokenURL: pins.TokenURL, UserinfoURL: pins.UserinfoURL, Roots: roots}
	builtin := &provider.IssuerPins{Issuer: p.Issuer, ClientID: p.Client, DiscoveryURL: p.Issuer + oidcPaths[0], JWKSURL: p.Issuer + oidcPaths[1], AuthorizationURL: p.Issuer + oidcPaths[2], TokenURL: p.Issuer + oidcPaths[3], UserinfoURL: p.Issuer + oidcPaths[4], Roots: r.certs[0].roots}
	deny := provider.ManagedKeyTrust{Issuers: map[string]struct{}{}, Fingerprints: map[string]struct{}{r.signer: {}}}
	for _, m := range p.Managed {
		deny.Issuers[m.Issuer] = struct{}{}
		for _, kid := range m.Kids {
			deny.Fingerprints[kid] = struct{}{}
		}
	}
	trust, e := provider.NewKeyTrust(provider.KeyTrustConfig{Builtin: builtin, External: ext, Managed: func(context.Context) (provider.ManagedKeyTrust, error) { return deny, nil }})
	if e != nil || trust.Refresh(ctx, provider.IdentityIssuerExternal) != nil {
		return errCandidate
	}
	return nil
}

// Reuse install's exact Secret construction and comparison. Only the
// generation names and selected inputs differ. No operator input is edited.
func (x *rotationRun) outputs(ctx context.Context, g providerGenerations, next, stage bool) error {
	run := *x.run
	run.s.refs = g
	run.s.inspect = !stage
	// Staging creates them, and an abort deletes them while aborting.
	run.s.requireAll = next && !stage && !x.mayLackNext()
	if next {
		run.inputs = x.next
	}
	var err error
	run.um, run.fleet, err = run.p.connections(run.inputs)
	if err != nil {
		return err
	}
	if err = run.publish(ctx, x.key); err != nil {
		return err
	}
	if next {
		_, err = run.s.ensure(ctx, consoleTrust, x.r.trust)
	}
	return err
}

func (x *rotationRun) mayLackNext() bool {
	step := x.r.fence.lifecycle.state.Rotation.Step
	return step == "staging" || step == "aborting" || len(x.stale) != 0
}

// mayRestage reports a forward run that can recreate a staged Secret found
// missing, for a credential whose staged
// Secret holds only the candidate, so the same candidate stages it exactly.
func (x *rotationRun) mayRestage() bool {
	step := x.r.fence.lifecycle.state.Rotation.Step
	switch x.o.Credential {
	case "identity-db", "fleet-db", "adoption":
		switch step {
		case "draining", "aborting", "switching", "proving", "retiring", "retired":
			return !x.o.Abort && !x.o.Compromised
		}
	}
	return false
}

// restageable refuses a forward run that found a staged Secret missing
// unless its database pass found the switch landed. Before that, the abort
// owns the repair.
func (x *rotationRun) restageable() error {
	if !x.o.Abort && len(x.stale) != 0 && !x.landed {
		return ownershipError(x.stale[0])
	}
	return nil
}
