// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

const unitPrefix = ownerPrefix + "unit/"

// ErrUnitRequest is a request that is not the unit exchange its path takes.
var ErrUnitRequest = errors.New("claims: not a unit exchange for this path")

// UnitAPI is what the owner's API adds to take device-management's replacement exchange. step is
// "close", "settle" or "release", self the pod the request must name and payload the bytes the caller signed
// for that step. An owner without it answers 404.
type UnitAPI interface {
	AnswerUnit(ctx context.Context, step, self string, payload []byte) ([]byte, error)
}

// unitEnvelope carries the caller's own registry endorsement beside what it signed with that key.
type unitEnvelope struct{ Endorsement, Signed []byte }

func unitPurpose(step string) (ActivationPurpose, bool) {
	switch step {
	case "close":
		return PurposeUnitClose, true
	case "release":
		return PurposeUnitRelease, true
	case "settle":
		return PurposeUnitSettle, true
	}
	return "", false
}

// openUnit returns the signed payload only for a current endorsement of a device-management process
// of this instance, and a signature by the endorsed key for exactly this step. An endorsement lasts
// OwnerLifetime at most, so a stopped boot is refused once it has run out.
func openUnit(self OwnerBoot, issuer ed25519.PublicKey, step string, raw []byte, now time.Time) ([]byte, error) {
	purpose, ok := unitPurpose(step)
	if !ok {
		return nil, ErrOwnerProof
	}
	return openCaller(self, issuer, purpose, raw, now)
}

// openCaller is openUnit for any one purpose.
func openCaller(self OwnerBoot, issuer ed25519.PublicKey, purpose ActivationPurpose, raw []byte, now time.Time) ([]byte, error) {
	var in unitEnvelope
	if decodeOwner(raw, &in) != nil {
		return nil, ErrOwnerProof
	}
	c, err := endorsedBy(issuer, in.Endorsement, now)
	if err != nil || c.Boot.Area != DeviceManagement || c.Boot.Instance != self.Instance || c.Boot.Namespace != self.Namespace {
		return nil, ErrOwnerProof
	}
	return VerifyActivationEvidence(purpose, in.Signed, func(id string) (ed25519.PublicKey, error) {
		if id != c.Boot.KeyID {
			return nil, ErrOwnerProof
		}
		return c.PublicKey, nil
	})
}

func (t *OwnerTransport) handleUnit(ctx context.Context, path string, raw []byte) ([]byte, int) {
	api, ok := t.api.(UnitAPI)
	step := strings.TrimPrefix(path, unitPrefix)
	if _, known := unitPurpose(step); !ok || !known {
		return nil, 404
	}
	self, issuer, _, err := t.process.endorsed(time.Now())
	if err != nil || self.Area != CommandDelivery {
		return nil, 503
	}
	payload, err := openUnit(self, issuer, step, raw, time.Now())
	if err != nil {
		return nil, 403
	}
	out, err := api.AnswerUnit(ctx, step, self.PodUID, payload)
	return ownerAnswer(ctx, out, err, ErrUnitRequest)
}

// CallUnit posts one signed unit step to a command-delivery pod. payload is built once the pod has
// proved who it is, so that the request names it. Compiled off, it refuses before it dials.
func (p *OwnerProcess) CallUnit(ctx context.Context, ip, step string, payload func(target string) ([]byte, error)) ([]byte, int, error) {
	if !control.Enforced || net.ParseIP(ip) == nil {
		return nil, 0, ErrOwnerProof
	}
	return p.callUnit(ctx, net.JoinHostPort(ip, OwnerRPCPort), step, payload)
}

func (p *OwnerProcess) callUnit(ctx context.Context, address, step string, payload func(string) ([]byte, error)) ([]byte, int, error) {
	self, issuer, evidence, err := p.endorsed(time.Now())
	purpose, ok := unitPurpose(step)
	if !ok || err != nil {
		return nil, 0, ErrOwnerProof
	}
	raw, _, status, err := postEndorsed(ctx, address, unitPrefix+step, self, issuer, func(peer OwnerBoot) ([]byte, error) {
		data, err := payload(peer.PodUID)
		if err != nil {
			return nil, err
		}
		return p.signCaller(purpose, evidence, data)
	})
	return raw, status, err
}

func (p *OwnerProcess) signCaller(purpose ActivationPurpose, evidence, data []byte) ([]byte, error) {
	signed, err := SignActivationEvidence(purpose, p.key, data)
	if err != nil {
		return nil, err
	}
	return ownerBytes(unitEnvelope{Endorsement: evidence, Signed: signed})
}
