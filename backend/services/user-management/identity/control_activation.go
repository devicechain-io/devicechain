// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	dispatchidentity "github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
)

// ActivationSigner is the in-process issuer and verifier for activation evidence.
// All replicas use the same committed key registry and instance secret store.
type ActivationSigner struct {
	db    *rdb.RdbManager
	store secrets.SecretStore
}

type activationSigningKey struct {
	KeyID     string `gorm:"primaryKey"`
	PublicKey []byte
	Active    bool
}

func (activationSigningKey) TableName() string { return "iam_control_activation_signing_keys" }

var ErrUnknownActivationKey = errors.New("unknown activation verification key")

const (
	activationKeyLockWait  = time.Second
	activationKeyStatement = 5 * time.Second
	activationKeyAttempts  = 3
)

// NewActivationSigner reads and writes nothing. The registry stays empty until an
// activation must sign and no older user-management pod runs beside this one.
func NewActivationSigner(db *rdb.RdbManager, store secrets.SecretStore) *ActivationSigner {
	return &ActivationSigner{db: db, store: store}
}

// Check opens the active key and changes nothing. An empty registry passes. A key that
// cannot be used is claimreadiness.ErrKeyMissing or ErrKeyUnreadable; a database failure
// is neither.
func (s *ActivationSigner) Check(ctx context.Context) error {
	// System context: the registry is instance-wide and has no tenant to scope by.
	err := s.read(s.db.DB(core.WithSystemContext(ctx)), func(ed25519.PrivateKey) error { return nil })
	if errors.Is(err, claimreadiness.ErrNoKey) {
		return nil
	}
	return err
}

// Mint makes sure an active key exists, and creates the first one. Only that creation needs
// the census: it must prove that every user-management pod runs this release. Once a key
// exists this is a read.
func (s *ActivationSigner) Mint(ctx context.Context, census claimreadiness.Census) error {
	// System context: the registry is instance-wide and has no tenant to scope by.
	err := s.read(s.db.DB(core.WithSystemContext(ctx)), func(ed25519.PrivateKey) error { return nil })
	if !errors.Is(err, claimreadiness.ErrNoKey) {
		return err
	}
	if blockers := census.IssuerBlockers(); len(blockers) != 0 {
		subject := blockers[0].Subject
		if subject == "" {
			subject = "none was found"
		}
		return fmt.Errorf("%w (%s: %s)", claimreadiness.ErrOldIssuer, blockers[0].Code, subject)
	}
	_, err = s.writeKey(ctx, false)
	return err
}

// Rotate commits a fresh active key and retires the previous private half.
// Every published public half remains available. It never creates the first key.
func (s *ActivationSigner) Rotate(ctx context.Context) (string, error) {
	return s.writeKey(ctx, true)
}

// Sign returns evidence only for a committed key. A concurrent rotation can
// retire the key after this read. Its public half remains valid for this proof.
func (s *ActivationSigner) Sign(ctx context.Context, purpose controljournal.ActivationPurpose, payload []byte) ([]byte, error) {
	var evidence []byte
	// System context: one instance key signs every tenant's evidence.
	err := s.read(s.db.DB(core.WithSystemContext(ctx)), func(key ed25519.PrivateKey) (err error) {
		evidence, err = controljournal.SignActivationEvidence(purpose, key, payload)
		return err
	})
	if err != nil {
		return nil, err
	}
	return evidence, nil
}

type DispatchScope = controljournal.DispatchScope

type DispatchCredentialRequest struct {
	DispatchScope
	Producer         handoff.Producer
	ProcessStartedAt time.Time
}

// DispatchGrant is the issuing server's authorization for one scope and one
// currently registered process. Resolve Boot and ProcessStartedAt from live
// registration and the scope from owner policy. Only Endorsement may come from
// the caller. Verification pins it to the independently resolved boot.
type DispatchGrant struct {
	DispatchScope
	Boot             controljournal.OwnerBoot
	ProcessStartedAt time.Time
	Endorsement      []byte
	ValidUntil       time.Time
}

var errDispatchIssuance = errors.New("could not issue dispatch credential")

// IssueReviewedDispatch consumes the enrolment listener's live TokenReview and
// running container registration. The endorsement pins the process within it.
// Every operation is certified under one lock on the tenant, or none is.
func (m *Manager) IssueReviewedDispatch(ctx context.Context, q controljournal.DispatchRequest, boot controljournal.OwnerBoot, until time.Time) ([]handoff.Certification, error) {
	if len(q.Operations) == 0 {
		return nil, dispatchidentity.ErrWorkload
	}
	for i, op := range q.Operations {
		if slices.Contains(q.Operations[:i], op) || !dispatchidentity.OwnerScope(q.Scope(op).Expected(q.Producer)) {
			return nil, dispatchidentity.ErrWorkload
		}
	}
	scope := q.Scope(q.Operations[0])
	req := DispatchCredentialRequest{DispatchScope: scope, Producer: q.Producer, ProcessStartedAt: boot.StartedAt}
	grant := DispatchGrant{DispatchScope: scope, Boot: boot, ProcessStartedAt: boot.StartedAt, Endorsement: q.Endorsement, ValidUntil: until}
	return m.issueDispatchCredentials(core.WithTenant(ctx, q.Tenant), req, grant, q.Operations, func(i dispatchidentity.Certifier, g dispatchidentity.Grant, now time.Time) (handoff.Certification, error) {
		return i.CertifyReviewed(g, now, until)
	})
}

// IssueDispatchCredential runs after live owner review. It only uses an
// existing activation key, and only returns public certificate material. The
// local certifier uses the instance signing key and the trusted cluster key.
func (m *Manager) IssueDispatchCredential(ctx context.Context, clusterIssuer string, clusterKey *rsa.PublicKey, projection string, req DispatchCredentialRequest, grant DispatchGrant) (handoff.Certification, error) {
	issued, err := m.issueDispatchCredentials(ctx, req, grant, []handoff.Operation{grant.Operation}, func(i dispatchidentity.Certifier, g dispatchidentity.Grant, now time.Time) (handoff.Certification, error) {
		i.ClusterIssuer, i.ClusterKey = clusterIssuer, clusterKey
		return i.Certify(projection, g, now)
	})
	if err != nil {
		return handoff.Certification{}, err
	}
	return issued[0], nil
}

func (m *Manager) issueDispatchCredentials(ctx context.Context, req DispatchCredentialRequest, grant DispatchGrant, ops []handoff.Operation,
	certify func(dispatchidentity.Certifier, dispatchidentity.Grant, time.Time) (handoff.Certification, error)) ([]handoff.Certification, error) {
	if m.providerOnly {
		return nil, errInstanceOnly
	}
	tenantToken, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || tenantToken != grant.Tenant ||
		req.Tenant != grant.Tenant || req.Incarnation != grant.Incarnation ||
		req.Operation != grant.Operation || req.Audience != grant.Audience ||
		grant.ProcessStartedAt.IsZero() || !req.ProcessStartedAt.Equal(grant.ProcessStartedAt) {
		return nil, dispatchidentity.ErrWorkload
	}
	m.mu.RLock()
	certifier := dispatchidentity.Certifier{Issuer: m.issuerName, Key: m.activeKey}
	m.mu.RUnlock()
	signer := NewActivationSigner(m.db, m.secrets)
	db := m.db.DB(ctx)
	var issued []handoff.Certification
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := actiongate.SetExecutionTimeouts(tx, activationKeyLockWait, activationKeyStatement); err != nil {
			return err
		}
		tenant, err := iam.NewStore(&rdb.RdbManager{Database: tx}).LockTenant(ctx, tenantToken)
		if err != nil {
			return err
		}
		if tenant.Token != grant.Tenant || tenant.ID != req.Incarnation {
			return dispatchidentity.ErrWorkload
		}
		var lifecycle dispatchidentity.Lifecycle
		switch {
		case tenant.PurgeState == iam.PurgePurging:
			lifecycle = dispatchidentity.TenantPurging
		case tenant.Enabled && tenant.PurgeState == iam.PurgeActive:
			lifecycle = dispatchidentity.TenantActive
		default:
			return dispatchidentity.ErrWorkload
		}
		owner, err := controljournal.VerifyOwnerEndorsement(grant.Boot, grant.Endorsement, signer.CollectorKeys(tx).Live, time.Now())
		if err != nil {
			return dispatchidentity.ErrWorkload
		}
		boot := owner.Boot
		producer := dispatchidentity.OwnerProducer(boot, owner.PublicKey)
		if req.Producer != producer {
			return dispatchidentity.ErrWorkload
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if grant.ProcessStartedAt.After(now) {
			return dispatchidentity.ErrWorkload
		}
		expires := owner.ValidUntil
		if grant.ValidUntil.Before(expires) {
			expires = grant.ValidUntil
		}
		issued = make([]handoff.Certification, len(ops))
		for i, op := range ops {
			issued[i], err = certify(certifier, dispatchidentity.Grant{
				Namespace: boot.Namespace, ServiceAccount: boot.ServiceAccount, AccountUID: boot.AccountUID, PodName: boot.PodName,
				Producer: producer, PublicKey: owner.PublicKey, Tenant: tenant.Token, Incarnation: tenant.ID,
				Lifecycle: lifecycle, Operation: op, Audience: grant.Audience, ValidUntil: expires,
			}, now)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, dispatchidentity.ErrWorkload) || errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, dispatchidentity.ErrWorkload
	}
	if err != nil {
		return nil, errDispatchIssuance
	}
	return issued, nil
}

// WithContinuitySigner closes the key snapshot before issue takes any
// admission locks. As with Sign, rotation retains the verification key.
// The callback may use the in-memory signer only until it returns.
func (s *ActivationSigner) WithContinuitySigner(db *gorm.DB, issue func(func(controljournal.ActivationPurpose, []byte) ([]byte, error)) error) error {
	var key ed25519.PrivateKey
	defer func() { zero(key) }()
	if err := s.read(db, func(current ed25519.PrivateKey) error {
		key = append(key, current...)
		return nil
	}); err != nil {
		return err
	}
	return issue(func(purpose controljournal.ActivationPurpose, payload []byte) ([]byte, error) {
		if purpose != controljournal.PurposeContinuity && purpose != controljournal.PurposeReleasedContinuity {
			return nil, fmt.Errorf("continuity signer does not sign %q", purpose)
		}
		return controljournal.SignActivationEvidence(purpose, key, payload)
	})
}

// read opens the active key in one read-only snapshot. The key is zeroed after use.
func (s *ActivationSigner) read(db *gorm.DB, use func(ed25519.PrivateKey) error) error {
	opts := rdb.SnapshotOptions{LockTimeout: activationKeyLockWait}
	return rdb.ReadSnapshotDB(db.Statement.Context, db, opts, func(tx *gorm.DB) error {
		current, err := activeActivationKey(tx)
		if err != nil {
			return err
		}
		store, err := secrets.BindTx(s.store, tx)
		if err != nil {
			return err
		}
		key, err := current.open(tx.Statement.Context, store)
		if err != nil {
			return err
		}
		defer zero(key)
		return use(key)
	})
}

func activeActivationKey(tx *gorm.DB) (activationSigningKey, error) {
	var current activationSigningKey
	err := tx.Where("active").Take(&current).Error
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		if err != nil {
			err = fmt.Errorf("read the activation key registry: %w", err)
		}
		return current, err
	}
	var count int64
	if err := tx.Model(&activationSigningKey{}).Count(&count).Error; err != nil {
		return current, fmt.Errorf("read the activation key registry: %w", err)
	}
	if count != 0 {
		return current, fmt.Errorf("%w: the registry has keys and none is active", claimreadiness.ErrKeyMissing)
	}
	return current, claimreadiness.ErrNoKey
}

// Verify returns the authenticated original payload using the activation registry.
// It reads the registry through db, the caller's own transaction or snapshot: a
// second connection taken while the caller holds row locks could exhaust the pool.
func (s *ActivationSigner) Verify(db *gorm.DB, purpose controljournal.ActivationPurpose, evidence []byte) ([]byte, error) {
	return controljournal.VerifyActivationEvidence(purpose, evidence, func(kid string) (ed25519.PublicKey, error) {
		return activationPublicKey(db, kid)
	})
}

// CollectorKeys are the lookups for an owner's answer. db is the caller's, as for Verify.
func (s *ActivationSigner) CollectorKeys(db *gorm.DB) controljournal.CollectorKeys {
	return controljournal.CollectorKeys{
		Live:   func(kid string) (ed25519.PublicKey, error) { return activationPublicKey(db.Where("active"), kid) },
		Stored: func(kid string) (ed25519.PublicKey, error) { return activationPublicKey(db, kid) },
	}
}

// Active reports whether a key exists to sign with, and opens nothing. Before the
// first activation the answer is claimreadiness.ErrNoKey.
func (s *ActivationSigner) Active(ctx context.Context) error {
	// System context: the registry is instance-wide and has no tenant to scope by.
	db := s.db.DB(core.WithSystemContext(ctx))
	// One snapshot: a first key committed between its two reads would look like a lost one.
	return rdb.ReadSnapshotDB(db.Statement.Context, db, rdb.SnapshotOptions{LockTimeout: activationKeyLockWait}, func(tx *gorm.DB) error {
		_, err := activeActivationKey(tx)
		return err
	})
}

// ActiveKey resolves the key in use for distribution to owners. A retired one is refused.
func (s *ActivationSigner) ActiveKey(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	return s.OwnerKeys(ctx).Live(kid)
}

// OwnerKeys reads the instance registry for evidence on the owner transport. A signed release
// or abort may outlive a rotation, so it needs the retired keys as well as the active one.
func (s *ActivationSigner) OwnerKeys(ctx context.Context) controljournal.CollectorKeys {
	// System context: a public key belongs to the instance, not to a tenant.
	return s.CollectorKeys(s.db.DB(core.WithSystemContext(ctx)))
}

func activationPublicKey(db *gorm.DB, kid string) (ed25519.PublicKey, error) {
	var row activationSigningKey
	if err := db.Where("key_id = ?", kid).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUnknownActivationKey
		}
		return nil, err
	}
	key := ed25519.PublicKey(row.PublicKey)
	if len(key) != ed25519.PublicKeySize || controljournal.ActivationKeyID(key) != kid {
		return nil, errors.New("invalid activation registry public key")
	}
	return key, nil
}

// writeKey bounds its wait for the registry lock and tries again a few times.
func (s *ActivationSigner) writeKey(ctx context.Context, rotate bool) (string, error) {
	// System context: the registry and the sealed key are instance-wide.
	db := s.db.DB(core.WithSystemContext(ctx))
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return "", errors.New("activation signer requires its own transaction")
	}
	for attempt := 1; ; attempt++ {
		kid, err := s.writeKeyOnce(db, rotate)
		if attempt == activationKeyAttempts || (!rdb.IsLockNotAvailable(err) && !rdb.IsDeadlock(err)) {
			return kid, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100*time.Millisecond + mathrand.N(200*time.Millisecond)):
		}
	}
}

func (s *ActivationSigner) writeKeyOnce(db *gorm.DB, rotate bool) (string, error) {
	ctx := db.Statement.Context
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	var kid string
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := actiongate.SetExecutionTimeouts(tx, activationKeyLockWait, activationKeyStatement); err != nil {
			return err
		}
		// Lock before the first read of the registry, including when there is no row to
		// lock. Readers can still verify during rotation. READ COMMITTED sees the
		// preceding replica's insert once the lock is granted.
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("LOCK TABLE iam_control_activation_signing_keys IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
				return fmt.Errorf("lock the activation key registry: %w", err)
			}
		}
		store, err := secrets.BindTx(s.store, tx)
		if err != nil {
			return err
		}
		current, err := activeActivationKey(tx)
		switch {
		case err == nil:
			key, err := current.open(ctx, store)
			if err != nil {
				return err
			}
			zero(key)
			if !rotate {
				kid = current.KeyID
				return nil
			}
			if err := tx.Model(&current).UpdateColumn("active", false).Error; err != nil {
				return err
			}
			if err := store.Delete(ctx, current.ref()); err != nil {
				return fmt.Errorf("retire activation signing key %s: %w", current.KeyID, err)
			}
		case rotate || !errors.Is(err, claimreadiness.ErrNoKey):
			return err
		}
		kid, err = mintActivationKey(ctx, tx, store)
		return err
	}, opts)
	if err != nil {
		return "", err
	}
	return kid, nil
}

func mintActivationKey(ctx context.Context, tx *gorm.DB, store secrets.SecretStore) (string, error) {
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	defer zero(key)
	row := activationSigningKey{KeyID: controljournal.ActivationKeyID(public), PublicKey: public, Active: true}
	seed := key.Seed()
	defer zero(seed)
	created, err := secrets.CreateIfAbsent(ctx, store, row.ref(), seed)
	if err != nil {
		return "", fmt.Errorf("seal activation signing key %s: %w", row.KeyID, err)
	}
	if !created {
		return "", fmt.Errorf("sealed activation signing key %s already exists", row.KeyID)
	}
	if err := tx.Create(&row).Error; err != nil {
		return "", err
	}
	return row.KeyID, nil
}

func (row activationSigningKey) ref() secrets.SecretRef {
	return secrets.SecretRef{Scope: secrets.ScopeInstance, Name: "identity/activation-signing-key/" + row.KeyID}
}

func (row activationSigningKey) open(ctx context.Context, store secrets.SecretStore) (ed25519.PrivateKey, error) {
	seed, err := store.Resolve(ctx, row.ref())
	switch {
	case errors.Is(err, secrets.ErrSecretNotFound):
		return nil, fmt.Errorf("%w (key ID %s): restore the secrets table: %w", claimreadiness.ErrKeyMissing, row.KeyID, err)
	case errors.Is(err, secrets.ErrSecretUnreadable):
		return nil, fmt.Errorf("%w (key ID %s): check the instance root key: %w", claimreadiness.ErrKeyUnreadable, row.KeyID, err)
	case err != nil:
		return nil, fmt.Errorf("read sealed activation signing key %s: %w", row.KeyID, err)
	}
	defer zero(seed)
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%w (key ID %s): invalid sealed seed", claimreadiness.ErrKeyUnreadable, row.KeyID)
	}
	key := ed25519.NewKeyFromSeed(seed)
	public := key.Public().(ed25519.PublicKey)
	if !public.Equal(ed25519.PublicKey(row.PublicKey)) || controljournal.ActivationKeyID(public) != row.KeyID {
		zero(key)
		return nil, fmt.Errorf("%w (key ID %s): public and sealed halves differ", claimreadiness.ErrKeyUnreadable, row.KeyID)
	}
	return key, nil
}
