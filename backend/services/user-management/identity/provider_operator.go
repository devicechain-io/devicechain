// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/model"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ProviderOperator is constructed offline with the operator's connection.
// No serving route takes a database handle, request ID or operator identity.
type ProviderOperator struct {
	// BeforeCommit rechecks the live install lease inside the transaction.
	BeforeCommit                                                             func(context.Context) error
	ManagedKids                                                              []string
	DB                                                                       *gorm.DB
	Store                                                                    secrets.SecretStore
	Issuer, Client, Callback, First, Binding, Cluster, Fingerprint, Operator string
}

type providerRealm struct {
	ID, Binding          string
	FirstID              uint
	Cluster, Fingerprint string
}

type providerEnrollment struct {
	IdentityID  uint
	ExpiresAt   time.Time
	Incarnation string
}

type providerAction struct {
	Request, Operator, Operation, Principal, SidHash string
	CreatedAt                                        time.Time
}

var errRealm = errors.New("provider realm or operator request refused")
var ErrProviderEnrollment = errors.New("provider enrollment requires offline recovery")
var ErrProviderLive = errors.New("provider realm already initialized")

func (p ProviderOperator) valid() bool {
	email, err := emailaddr.Canonical(p.First)
	return err == nil && email == p.First && p.Operator != "" && p.Binding != "" && p.Cluster != "" && p.Fingerprint != "" && config.ValidateProviderLogin(p.Issuer, p.Client, p.Callback) == nil
}

func (p ProviderOperator) transaction(ctx context.Context, write bool, fn func(*gorm.DB, *iam.Store) error) error {
	if !p.valid() {
		return errRealm
	}
	// An IAM snapshot in the context carries another manager's transaction,
	// and every store read would follow it there instead of this realm.
	if iam.InSnapshot(ctx) {
		return iam.ErrOutsideSnapshot
	}
	ctx = core.WithSystemContext(ctx)
	work := func(tx *gorm.DB, manager *rdb.RdbManager) error {
		for _, row := range []any{&iam.Tenant{}, &iam.Membership{}, &iam.Role{}, &iam.Invitation{}, &iam.IdpConnection{}, &iam.IdentityLink{}, &iam.ServiceAccount{}} {
			var n int64
			if err := tx.Unscoped().Model(row).Limit(1).Count(&n).Error; err != nil || n != 0 {
				return errRealm
			}
		}
		var n int64
		if err := tx.Unscoped().Model(&iam.Identity{}).Where("password_from_invitation = ?", true).Count(&n).Error; err != nil || n != 0 {
			return errRealm
		}
		if err := fn(tx, iam.NewStore(manager)); err != nil {
			return err
		}
		if p.BeforeCommit != nil {
			return p.BeforeCommit(tx.Statement.Context)
		}
		return nil
	}
	if !write {
		// Read-only checks share a bounded snapshot. Only a writer
		// needs to serialize against the first seed, before any row exists.
		// The store must read through the manager that owns the snapshot. Any
		// other manager refuses the snapshot's context.
		manager := &rdb.RdbManager{Database: p.DB}
		return manager.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
			return work(tx, manager)
		})
	}
	return p.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("LOCK TABLE provider_realms IN EXCLUSIVE MODE").Error; err != nil {
				return err
			}
		}
		return work(tx, &rdb.RdbManager{Database: tx})
	})
}

func (p ProviderOperator) checkClient(tx *gorm.DB) error {
	var rows []iam.OAuthClient
	if err := tx.Unscoped().Limit(2).Find(&rows).Error; err != nil || len(rows) != 1 {
		return errRealm
	}
	c := rows[0]
	client := iam.ProviderClient{ClientID: p.Client, Callback: p.Callback}
	if !client.Matches(&c) {
		return errRealm
	}
	return nil
}

func (p ProviderOperator) realm(tx *gorm.DB) (providerRealm, error) {
	var r providerRealm
	if tx.Where("id = ?", "builtin").Take(&r).Error != nil || r.Binding != p.Binding || r.Fingerprint != p.Fingerprint || r.FirstID == 0 || p.checkClient(tx) != nil {
		return r, errRealm
	}
	return r, p.separateKeys(tx)
}

// Reject provisioned managed key fingerprints, including retained keys.
// Trust enrollment never comes from a registration or an incoming token.
func (p ProviderOperator) separateKeys(tx *gorm.DB) error {
	var keys []model.SigningKey
	if err := tx.Find(&keys).Error; err != nil || len(keys) == 0 {
		return errRealm
	}
	for _, key := range keys {
		pub, err := auth.DecodePublicKeyPEM([]byte(key.PublicKeyPem))
		if err != nil || slices.Contains(p.ManagedKids, auth.Thumbprint(pub)) {
			return errRealm
		}
	}
	return nil
}

func (p ProviderOperator) Seed(ctx context.Context, request, temporary string, resume bool) error {
	if request == "" {
		return errRealm
	}
	return p.transaction(ctx, true, func(tx *gorm.DB, store *iam.Store) error {
		var rows []providerRealm
		if err := tx.Limit(2).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 0 {
			if !resume {
				return ErrProviderLive
			}
			r, err := p.realm(tx)
			if err != nil || r.Cluster != p.Cluster || len(rows) != 1 {
				return errRealm
			}
			var seed providerAction
			if tx.Where("request = ? AND operation = ?", request, "bootstrap").Take(&seed).Error != nil || seed.Principal != p.First {
				return errRealm
			}
			id, err := lockedAccount(tx, p.First)
			if err != nil || id.ID != r.FirstID {
				return errRealm
			}
			if err := p.verifyKey(ctx, tx); err != nil {
				return err
			}
			var pending providerEnrollment
			if id.Enabled || tx.Where("identity_id = ?", id.ID).Take(&pending).Error != nil ||
				pending.Incarnation != identityIncarnation(id.SessionEpoch) ||
				bcrypt.CompareHashAndPassword([]byte(id.PasswordHash), []byte(temporary)) != nil {
				return ErrProviderEnrollment
			}
			now, err := rdb.WallNow(tx, time.Now)
			if err != nil || !now.Before(pending.ExpiresAt) {
				return ErrProviderEnrollment
			}
			return nil
		}
		for _, row := range []any{&iam.Identity{}, &iam.OAuthClient{}, &model.SigningKey{}, &providerAction{}, &providerEnrollment{}} {
			var n int64
			if tx.Unscoped().Model(row).Count(&n).Error != nil || n != 0 {
				return errRealm
			}
		}
		if err := store.CreateOAuthClient(ctx, &iam.OAuthClient{ClientId: p.Client, Enabled: true, Scopes: []string{"openid"}, RedirectURIs: []string{p.Callback}}); err != nil {
			return err
		}
		if err := p.checkClient(tx); err != nil {
			return err
		}
		bound, err := secrets.BindTx(p.Store, tx)
		if err != nil {
			return err
		}
		if _, err = (&Manager{}).mintSigningKey(ctx, tx, bound); err != nil {
			return err
		}
		if err := p.separateKeys(tx); err != nil {
			return err
		}
		id, err := p.pending(ctx, tx, store, nil, p.First, temporary)
		if err != nil {
			return err
		}
		if err = tx.Create(&providerRealm{ID: "builtin", Binding: p.Binding, FirstID: id.ID, Cluster: p.Cluster, Fingerprint: p.Fingerprint}).Error; err != nil {
			return err
		}
		return tx.Create(&providerAction{Request: request, Operator: p.Operator, Operation: "bootstrap", Principal: p.First}).Error
	})
}

func (p ProviderOperator) verifyKey(ctx context.Context, tx *gorm.DB) error {
	bound, err := secrets.BindTx(p.Store, tx)
	if err != nil {
		return err
	}
	var active []model.SigningKey
	if tx.Where("active = ?", true).Limit(2).Find(&active).Error != nil || len(active) != 1 {
		return errRealm
	}
	_, err = openPrivateHalf(ctx, bound, &active[0])
	return err
}

// Temporary credentials can be presented only to the UM continuation.
// A failed or interrupted reset never commits a factorless enabled identity.
func (p ProviderOperator) pending(ctx context.Context, tx *gorm.DB, store *iam.Store, id *iam.Identity, email, temporary string) (*iam.Identity, error) {
	if len(temporary) < 24 || len(temporary) > 72 {
		return nil, errRealm
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(temporary), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	if id == nil {
		id = &iam.Identity{Email: email, PasswordHash: string(hash), Enabled: false}
		if err = store.CreateIdentity(ctx, id); err != nil {
			return nil, err
		}
	} else {
		if err = store.SetIdentityEnabled(ctx, id, false); err != nil {
			return nil, err
		}
		if err = store.ResetMfa(ctx, p.Store, id, string(hash)); errors.Is(err, iam.ErrMfaFactorNotFound) {
			err = store.SetPasswordHash(ctx, id, string(hash))
		}
		if err != nil {
			return nil, err
		}
		if err = tx.Where("identity_id = ?", id.ID).Delete(&providerEnrollment{}).Error; err != nil {
			return nil, err
		}
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return nil, err
	}
	return id, tx.Create(&providerEnrollment{IdentityID: id.ID, ExpiresAt: now.Add(15 * time.Minute), Incarnation: identityIncarnation(id.SessionEpoch)}).Error
}

func sidHash(sid string) string {
	sum := sha256.Sum256([]byte(sid))
	return hex.EncodeToString(sum[:])
}

// Account changes are single-use transactions. A replay hits the audit
// record's primary key before changing credentials, even after a lost reply.
func (p ProviderOperator) Account(ctx context.Context, request, op, email, incarnation, temporary, sid string) error {
	canonical, err := emailaddr.Canonical(email)
	if request == "" || err != nil || canonical != email {
		return errRealm
	}
	return p.transaction(ctx, true, func(tx *gorm.DB, store *iam.Store) error {
		r, err := p.realm(tx)
		if err != nil || r.Cluster != p.Cluster {
			return errRealm
		}
		a := providerAction{Request: request, Operator: p.Operator, Operation: op, Principal: email}
		if op == "revoke-session" {
			parsed, err := uuid.Parse(sid)
			if err != nil || parsed.String() != sid {
				return errRealm
			}
			a.SidHash = sidHash(sid)
		}
		if err = tx.Create(&a).Error; err != nil {
			return err
		}
		if op == "create" {
			_, err = p.pending(ctx, tx, store, nil, email, temporary)
			return err
		}
		id, err := lockedAccount(tx, email)
		if err != nil || incarnation == "" || identityIncarnation(id.SessionEpoch) != incarnation {
			return errRealm
		}
		switch op {
		case "recover", "reset":
			_, err = p.pending(ctx, tx, store, id, email, temporary)
			return err
		case "disable":
			if err = tx.Where("identity_id = ?", id.ID).Delete(&providerEnrollment{}).Error; err != nil {
				return err
			}
			return store.SetIdentityEnabled(ctx, id, false)
		case "revoke-all":
			if !id.Enabled {
				return errRealm
			}
			return store.RotateSessionEpoch(ctx, id)
		case "revoke-session":
			// The committed audit record is also the standing tombstone.
			return nil
		default:
			return errRealm
		}
	})
}

func lockedAccount(tx *gorm.DB, email string) (*iam.Identity, error) {
	return providerAccount(tx.Clauses(clause.Locking{Strength: "UPDATE"}), email)
}

func providerAccount(tx *gorm.DB, email string) (*iam.Identity, error) {
	var id iam.Identity
	err := tx.Where("email = ?", email).Take(&id).Error
	if err != nil || id.Email != email || id.SessionEpoch == "" {
		return nil, errRealm
	}
	return &id, nil
}

// Resolve pins the actual account across the Fleet transaction. A reset
// after commit renders the tuple inert. A lost reply cannot regrant it.
func (p ProviderOperator) Resolve(ctx context.Context, email string, first, eligible bool, fn func(string) error) error {
	if fn == nil {
		return errRealm
	}
	return p.resolve(ctx, email, first, eligible, fn)
}

// VerifyAccount checks the retained account without pinning it for a Fleet write.
func (p ProviderOperator) VerifyAccount(ctx context.Context, enrolled bool) error {
	return p.resolve(ctx, p.First, enrolled, enrolled, nil)
}

func (p ProviderOperator) resolve(ctx context.Context, email string, first, eligible bool, fn func(string) error) error {
	return p.transaction(ctx, fn != nil, func(tx *gorm.DB, store *iam.Store) error {
		r, err := p.realm(tx)
		if err != nil || r.Cluster != p.Cluster {
			return errRealm
		}
		lookup := providerAccount
		if fn != nil {
			lookup = lockedAccount
		}
		id, err := lookup(tx, email)
		if err != nil || first && (id.ID != r.FirstID || email != p.First) {
			return errRealm
		}
		if eligible || first {
			var n int64
			if !id.Enabled || id.PasswordHash == "" || tx.Model(&providerEnrollment{}).Where("identity_id = ?", id.ID).Count(&n).Error != nil || n != 0 {
				return errRealm
			}
			factor, err := store.ActiveMfaFactorFor(tx.Statement.Context, id.ID)
			if err != nil || factor == nil || factor.ConfirmedAt == nil {
				return errRealm
			}
		}
		if fn == nil {
			return nil
		}
		return fn(identityIncarnation(id.SessionEpoch))
	})
}
