// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package identity authenticates v2 dispatch handoff messages. It has no
// mint endpoint, activation path or authority over gate storage.
//
// Pattern-exempt: private wire protocol specific to the handoff contract.
package identity

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/devicechain-io/dc-microservice/auth"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
)

const WorkloadAudience = "devicechain/handoff/v2/certify"

var (
	ErrWorkload    = errors.New("handoff: workload credential or grant refused")
	ErrCertificate = errors.New("handoff: invalid workload certification")
)

// Certifier runs locally at UM. ClusterKey verifies projected pod credentials.
// Key is the instance signing key. Neither comes from the certification request.
type Certifier struct {
	Issuer        string
	Key           *rsa.PrivateKey
	ClusterIssuer string
	ClusterKey    *rsa.PublicKey
}

// Lifecycle is UM's current state of the tenant row. Any other value, such as
// a standing fence, certifies nothing.
type Lifecycle string

const (
	TenantActive  Lifecycle = "ACTIVE"
	TenantPurging Lifecycle = "PURGING"
)

// certifies lets a tenant being purged close its gate and settle what is
// outstanding. Nothing new may start for it.
func (l Lifecycle) certifies(op h.Operation) bool {
	switch op {
	case h.OpSeal, h.OpDrained, h.OpDecision, h.OpSettle, h.OpGetAttempt, h.OpInspect, h.OpReconcile, h.OpStatus:
		return l == TenantActive || l == TenantPurging
	}
	return l == TenantActive
}

// Grant is UM's independently authorized snapshot, never request data. UM must
// obtain it from current tenant lifecycle, release and pod/boot registration
// and owner policy for this operation. ValidUntil bounds that authorization.
// The service account must be dedicated to this workload in this namespace.
type Grant struct {
	Namespace      string
	ServiceAccount string
	AccountUID     string
	PodName        string
	Producer       h.Producer
	PublicKey      ed25519.PublicKey
	Tenant         string
	Incarnation    uint
	Lifecycle      Lifecycle
	Operation      h.Operation
	Audience       string
	ValidUntil     time.Time
}

// BootKeyID pins the signing key across operation-specific certificates.
func BootKeyID(public ed25519.PublicKey) string {
	sum := sha256.Sum256(public)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func validRSA(key *rsa.PublicKey) bool {
	return key != nil && key.N != nil && key.N.BitLen() >= auth.KeyBits && key.E >= 3
}

func (i Certifier) authenticate(token string, g Grant, now time.Time) (time.Time, error) {
	if i.ClusterIssuer == "" || !validRSA(i.ClusterKey) || g.Namespace == "" ||
		g.ServiceAccount == "" || g.AccountUID == "" || g.PodName == "" {
		return time.Time{}, ErrWorkload
	}
	var claims workload.Projection
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return i.ClusterKey, nil
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(i.ClusterIssuer),
		jwt.WithAudience(WorkloadAudience), jwt.WithExpirationRequired(), jwt.WithIssuedAt(),
		jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil || !claims.Matches(g.Namespace, g.ServiceAccount, g.AccountUID, g.PodName, g.Producer.PodUID, WorkloadAudience, now) {
		return time.Time{}, ErrWorkload
	}
	return claims.ExpiresAt.Time.UTC(), nil
}

// Certify signs only a scoped boot key. A service token with the right
// subject and authorities cannot substitute for the projection.
func (i Certifier) Certify(token string, g Grant, now time.Time) (h.Certification, error) {
	expires, err := i.authenticate(token, g, now)
	if err != nil {
		return h.Certification{}, err
	}
	return i.CertifyReviewed(g, now, expires)
}

// CertifyReviewed requires a successful live TokenReview for this exact boot.
// The projection must still be current after the tenant lock wait.
func (i Certifier) CertifyReviewed(g Grant, now, expires time.Time) (h.Certification, error) {
	if !expires.After(now) || i.Key == nil || !validRSA(&i.Key.PublicKey) || i.Issuer == "" || !g.Lifecycle.certifies(g.Operation) ||
		!g.ValidUntil.After(now) || len(g.PublicKey) != ed25519.PublicKeySize ||
		g.Producer.KeyID != BootKeyID(g.PublicKey) {
		return h.Certification{}, ErrWorkload
	}
	if g.ValidUntil.Before(expires) {
		expires = g.ValidUntil.UTC()
	}
	c := h.Certification{
		Issuer: i.Issuer, IssuerKeyID: auth.Thumbprint(&i.Key.PublicKey),
		Tenant: g.Tenant, Incarnation: g.Incarnation, Producer: g.Producer,
		PublicKey: base64.RawURLEncoding.EncodeToString(g.PublicKey),
		Operation: g.Operation, Audience: g.Audience, IssuedAt: now.UTC(), ValidUntil: expires,
	}
	if !validScope(c) || now.IsZero() {
		return h.Certification{}, ErrWorkload
	}
	hash, err := certificateHash(c)
	if err != nil {
		return h.Certification{}, err
	}
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.Key, crypto.SHA256, hash[:])
	if err != nil {
		return h.Certification{}, err
	}
	c.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return c, nil
}

// VerifyDispatch pins a certificate to the independently expected owner and scope.
func VerifyDispatch(c, want h.Certification, key *rsa.PublicKey, now time.Time) error {
	if _, err := verifyCertificate(c, want.Issuer, key); err != nil || c.Producer != want.Producer ||
		c.Tenant != want.Tenant || c.Incarnation != want.Incarnation || c.Audience != want.Audience || c.Operation != want.Operation ||
		c.IssuedAt.IsZero() || now.Before(c.IssuedAt) || !now.Before(c.ValidUntil) {
		return ErrCertificate
	}
	return nil
}

func certificateHash(c h.Certification) (h.Digest, error) {
	c.Signature = ""
	data, err := canonical(c)
	if err != nil {
		return h.Digest{}, err
	}
	return sha256.Sum256(append([]byte("devicechain/handoff/v2/certificate\x00"), data...)), nil
}

func verifyCertificate(c h.Certification, issuer string, key *rsa.PublicKey) (ed25519.PublicKey, error) {
	if issuer == "" || c.Issuer != issuer || !validRSA(key) || c.IssuerKeyID != auth.Thumbprint(key) || !validScope(c) {
		return nil, ErrCertificate
	}
	hash, err := certificateHash(c)
	if err != nil {
		return nil, err
	}
	sig := decode(c.Signature, key.Size())
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, hash[:], sig) != nil {
		return nil, ErrCertificate
	}
	pub := decode(c.PublicKey, ed25519.PublicKeySize)
	if pub == nil || BootKeyID(pub) != c.Producer.KeyID {
		return nil, ErrCertificate
	}
	return pub, nil
}

func decode(s string, size int) []byte {
	enc := base64.RawURLEncoding
	if len(s) != enc.EncodedLen(size) {
		return nil
	}
	b, err := enc.Strict().DecodeString(s)
	if err != nil || len(b) != size {
		return nil
	}
	return b
}
