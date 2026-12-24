// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sqlnull"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// buildDeviceCredential validates a credential create request against an ALREADY
// RESOLVED owning device and renders the row to insert. It performs no I/O, so the
// whole of a credential's admission policy — the type vocabulary, the RFC3339
// expiry parse, the metadata JSON check — is decided before any transaction opens.
//
// It exists so ReplaceDevice (ADR-074) admits a credential by exactly the same
// rules as CreateDeviceCredential rather than by a second, quietly diverging copy.
// That mattered enough to refactor for: the replacement path has to insert its
// credential INSIDE the transaction that retires the outgoing ones, so it cannot
// simply call CreateDeviceCredential, and hand-inlining the four checks is how the
// two paths end up disagreeing about (say) whether "access_token" is a type.
//
// The row carries BOTH Device and DeviceId. DeviceId is what every caller writes: each
// omits the association (`Omit(clause.Associations)`), because the device was read before the
// write and saving it back would insert it again if it was deleted meanwhile. Device is there
// for the caller to answer with.
func buildDeviceCredential(key *credential.DeviceSecretKey, device *Device, request *DeviceCredentialCreateRequest) (*DeviceCredential, error) {
	return buildCredential(key, device, request, newAccessToken)
}

// accessTokenOrigin says whether the access token a write sets is NEW, chosen now and held to
// credential.MinAccessTokenBytes, or EXISTING: a token a device already carries, brought over
// by an import of factory credentials from another platform. An existing token cannot be
// lengthened by the operator without reflashing the device, so it is not refused over its
// length; once it authenticates it is counted and logged like any stored short token, so it
// gets rotated.
type accessTokenOrigin bool

const (
	newAccessToken      accessTokenOrigin = false
	existingAccessToken accessTokenOrigin = true
)

// buildCredential is buildDeviceCredential with the origin of the access token stated.
func buildCredential(key *credential.DeviceSecretKey, device *Device, request *DeviceCredentialCreateRequest, origin accessTokenOrigin) (*DeviceCredential, error) {
	// Validate credential type against the known vocabulary. A certificate credential is built
	// by createX509Credential, which resolves the trust anchor; this function does no I/O.
	if CredentialType(request.CredentialType) == CredentialX509Certificate {
		return nil, identity.RefuseX509Elsewhere()
	}
	if !CredentialType(request.CredentialType).Valid() {
		return nil, fmt.Errorf("invalid credential type: %s", request.CredentialType)
	}
	if err := identity.RefuseX509Fields(request); err != nil {
		return nil, err
	}

	// Parse optional expiration timestamp (RFC3339).
	expiresAt := sql.NullTime{}
	if request.ExpiresAt != nil {
		parsed, err := time.Parse(time.RFC3339, *request.ExpiresAt)
		if err != nil {
			return nil, err
		}
		expiresAt = sql.NullTime{Time: parsed, Valid: true}
	}

	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	// A type that compares no secret stores none: a value sent with it is dropped, so it
	// cannot ride along into a later change of type.
	var secretDigest sql.NullString
	if credentialRequiresSecret(request.CredentialType) {
		if secretDigest, err = digestSecret(key, device.TenantId, request.CredentialValue, minSecretBytes(request.CredentialType)); err != nil {
			return nil, err
		}
	}
	// An ACCESS_TOKEN is stored as its keyed digest, never as the token. The row handed back
	// carries the token as sent in IssuedCredentialId, once, for the response to the write
	// that set it.
	storedId, issued, err := storedCredentialIdSetting(key, device.TenantId, request.CredentialType, request.CredentialId, origin)
	if err != nil {
		return nil, err
	}
	return &DeviceCredential{
		DeviceCredential: identity.DeviceCredential{
			TokenReference: rdb.TokenReference{
				Token: request.Token,
			},
			MetadataEntity: rdb.MetadataEntity{
				Metadata: metadataJSON,
			},
			DeviceId:           device.ID,
			CredentialType:     request.CredentialType,
			CredentialId:       storedId,
			IssuedCredentialId: issued,
			SecretDigest:       secretDigest,
			Enabled:            request.Enabled,
			ExpiresAt:          expiresAt,
		},
		Device: device,
	}, nil
}

// ErrCredentialIdRequiredForType refuses a change of a credential's type to or from
// ACCESS_TOKEN that does not set its id in the same request. INVALID_VALUE.
//
// The stored id of an ACCESS_TOKEN is a digest of the token, and of any other type the id
// itself (an MQTT username). Carrying one over across the change would read a username as
// a digest, or a digest as a username, and the credential would authenticate nobody.
var ErrCredentialIdRequiredForType = integrity.NewRefusal(integrity.ClassInvalid,
	"changing a credential to or from ACCESS_TOKEN requires credentialId in the same request")

// accessTokenCredential reports whether ctype stores its id as a keyed digest of the token.
func accessTokenCredential(ctype string) bool {
	return CredentialType(ctype) == CredentialAccessToken
}

// storedCredentialId is the value a presented (type, id) is stored and looked up as in the
// credential_id column: the id itself, except for an ACCESS_TOKEN, whose id IS the bearer
// secret and is kept only as its keyed digest (credential.DeviceSecretKey.AccessTokenDigest).
// It is deterministic, which is what lets a lookup be an indexed equality on the stored
// value. A missing key refuses: there is nothing to digest or look up by.
func storedCredentialId(key *credential.DeviceSecretKey, tenant, ctype, id string) (string, error) {
	if !accessTokenCredential(ctype) {
		return id, nil
	}
	if key == nil {
		return "", errNoDeviceSecretKey
	}
	return key.AccessTokenDigest(tenant, id)
}

// storedCredentialIdForWrite is storedCredentialId for a create or update that sets the id,
// returning the token as sent as well when it is one, for the one response that shows it.
// An access token over credential.MaxAccessTokenBytes is refused with LIMIT_EXCEEDED, as
// the plaintext column refused it before, and one under credential.MinAccessTokenBytes with
// INVALID_VALUE (ErrAccessTokenTooShort). The floor applies only to a write that SETS the id
// to a NEW token: a token stored before it existed is never refused by a write that leaves the
// id alone, and an import of a device's existing token is not held to it (accessTokenOrigin).
func storedCredentialIdForWrite(key *credential.DeviceSecretKey, tenant, ctype, id string) (stored, issued string, err error) {
	return storedCredentialIdSetting(key, tenant, ctype, id, newAccessToken)
}

// storedCredentialIdSetting is storedCredentialIdForWrite with the origin of the access token
// stated: only a NEW one is held to the floor.
func storedCredentialIdSetting(key *credential.DeviceSecretKey, tenant, ctype, id string, origin accessTokenOrigin) (stored, issued string, err error) {
	if !accessTokenCredential(ctype) {
		return id, "", nil
	}
	if len(id) > credential.MaxAccessTokenBytes {
		return "", "", limit.Exceeded("credentialId bytes", len(id), credential.MaxAccessTokenBytes)
	}
	if id == "" {
		return "", "", errors.New("an ACCESS_TOKEN credential needs a credentialId")
	}
	if origin == newAccessToken && len(id) < credential.MinAccessTokenBytes {
		return "", "", ErrAccessTokenTooShort
	}
	stored, err = storedCredentialId(key, tenant, ctype, id)
	if err != nil {
		return "", "", err
	}
	return stored, id, nil
}

// ErrAccessTokenTooShort refuses an ACCESS_TOKEN id shorter than
// credential.MinAccessTokenBytes. It carries extensions.code INVALID_VALUE and names the
// floor, never the token.
var ErrAccessTokenTooShort = integrity.NewRefusal(integrity.ClassInvalid,
	fmt.Sprintf("credentialId must be at least %d bytes for an ACCESS_TOKEN credential (for example a random UUID, or 16 random bytes in base64url)",
		credential.MinAccessTokenBytes))

// ctxTenant is the tenant of the request context, or an error: a credential lookup is
// tenant-scoped, and an access token digest is bound to the tenant.
func ctxTenant(ctx context.Context) (string, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return "", errors.New("a credential lookup needs a tenant in context")
	}
	return tenant, nil
}

// ErrCredentialSecretTooShort refuses an MQTT_BASIC secret shorter than
// credential.MinDeviceSecretBytes. It carries extensions.code INVALID_VALUE and names the
// floor, never the secret.
var ErrCredentialSecretTooShort = integrity.NewRefusal(integrity.ClassInvalid,
	fmt.Sprintf("credentialValue must be at least %d bytes for an MQTT_BASIC credential", credential.MinDeviceSecretBytes))

// ErrCredentialSecretRequiredForType refuses a change of a credential's type to MQTT_BASIC
// that does not set its password in the same request. INVALID_VALUE.
var ErrCredentialSecretRequiredForType = integrity.NewRefusal(integrity.ClassInvalid,
	"changing a credential to MQTT_BASIC requires credentialValue in the same request")

// minSecretBytes is the shortest secret a write may set on a credential of ctype: the
// floor for MQTT_BASIC, the only type that compares a stored secret, and none for the rest.
func minSecretBytes(ctype string) int {
	if credentialRequiresSecret(ctype) {
		return credential.MinDeviceSecretBytes
	}
	return 0
}

// errNoDeviceSecretKey refuses a write carrying a secret when no DeviceSecretKey is wired:
// there is nothing to digest it with, and storing it as sent is what this replaced.
var errNoDeviceSecretKey = errors.New("device credential secrets cannot be stored: no device secret key is configured")

// digestSecret is the stored form of a secret a create or update carried: NULL for none
// (nil or ""), and otherwise its keyed digest, bound to the credential's tenant. The secret is digested EXACTLY AS SENT: a
// device presents its password byte for byte, so trimming it here would store a digest
// of something no device sends.
//
// A secret longer than credential.MaxDeviceSecretBytes is refused with LIMIT_EXCEEDED. The
// plaintext column refused it before; the digest is fixed-width and would not.
//
// minBytes is the shortest secret this write may set: credential.MinDeviceSecretBytes for
// an MQTT_BASIC credential, refused with INVALID_VALUE (ErrCredentialSecretTooShort), and
// 0 where a stored secret is carried over rather than set (adoptLegacySecret), so a
// secret that predates the floor is never refused by a write that did not choose it.
func digestSecret(key *credential.DeviceSecretKey, tenant string, value *string, minBytes int) (sql.NullString, error) {
	plain := sqlnull.Secret(value)
	if !plain.Valid {
		return sql.NullString{}, nil
	}
	if len(plain.String) > credential.MaxDeviceSecretBytes {
		return sql.NullString{}, limit.Exceeded("credentialValue bytes", len(plain.String), credential.MaxDeviceSecretBytes)
	}
	if len(plain.String) < minBytes {
		return sql.NullString{}, ErrCredentialSecretTooShort
	}
	if key == nil {
		return sql.NullString{}, errNoDeviceSecretKey
	}
	digest, err := key.Digest(tenant, plain.String)
	if err != nil {
		return sql.NullString{}, err
	}
	return sql.NullString{String: digest, Valid: true}, nil
}

// Create a new device credential.
func (api *Api) CreateDeviceCredential(ctx context.Context, request *DeviceCredentialCreateRequest) (*DeviceCredential, error) {
	unit, err := deviceUnit(api.RDB.DB(ctx), request.DeviceToken)
	if err != nil {
		return nil, err
	}
	if CredentialType(request.CredentialType) == CredentialX509Certificate {
		return api.createX509Credential(ctx, &unit.Device, unit.UnitGeneration, request)
	}
	created, err := buildDeviceCredential(api.DeviceSecretKey, &unit.Device, request)
	if err != nil {
		return nil, err
	}
	created.ReplacementGeneration = &unit.UnitGeneration
	initial := *created
	err = unitTransaction(api.RDB.DB(ctx), func(tx *gorm.DB) error {
		*created = initial
		if err := AdmitUnit(tx, unit.ID, unit.UnitGeneration); err != nil {
			return err
		}
		// Never the association: the parent was read before this write, and saving it back
		// would insert it again if it was deleted meanwhile.
		return boundedUnitWrite(tx, func() error { return tx.Omit(clause.Associations).Create(created).Error })
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateDeviceCredential applies a PARTIAL update: a field the caller did not name keeps
// its stored value — including the SECRET, which the full-replace shape blanked on every
// edit that failed to restate it. Only named columns are written; omitted fields stay
// untouched even when another writer changes them after the read.
func (api *Api) UpdateDeviceCredential(ctx context.Context, token string,
	request *DeviceCredentialUpdateRequest) (*DeviceCredential, error) {
	db := api.RDB.DB(ctx)
	var source unitCredential
	err := db.Model(&DeviceCredential{}).Select("device_credentials.*, (?) AS unit_generation", unitGenerationQuery(db, "device_credentials.device_id")).
		Preload("Device").Where("token = ?", token).Take(&source).Error
	if err != nil {
		return nil, err
	}
	updated := &source.DeviceCredential
	if err := loadESIM(db, updated.Device); err != nil {
		return nil, err
	}
	// The device the credential belonged to before this update: a re-point must evict the
	// credential's cached copy under the device it is leaving as well as the one it joins.
	priorDeviceId := updated.DeviceId
	// The type every derived value below (the stored id's encoding, the secret's rules) was resolved
	// against; the locked row must still hold it, or those values are for a credential that is gone.
	readType := updated.CredentialType

	// Everything that can refuse resolves before anything is written, so a refused update
	// leaves the credential exactly as the device last authenticated with it.
	currentDeviceToken := ""
	if updated.Device != nil {
		currentDeviceToken = updated.Device.Token
	}
	repointTo, repoint, err := resolveRequiredTypeRef(request.DeviceToken, currentDeviceToken, "deviceToken")
	if err != nil {
		return nil, err
	}
	var device *Device
	var targetGeneration uint
	if repoint {
		target, err := deviceUnit(db, repointTo)
		if err != nil {
			return nil, err
		}
		device = &target.Device
		targetGeneration = target.UnitGeneration
	}

	credentialType, err := request.CredentialType.ApplyToRequired("credentialType", updated.CredentialType)
	if err != nil {
		return nil, err
	}
	// The vocabulary check runs only when the caller named the type: an absent field has
	// nothing to validate, and checking the stored value instead would refuse a metadata
	// edit over a type the caller never sent.
	if request.CredentialType.Set && !CredentialType(credentialType).Valid() {
		return nil, fmt.Errorf("invalid credential type: %s", credentialType)
	}
	// A certificate credential is its certificate: the type, the pin, the chain's expiry and
	// the anchor are all derived at create and none can be edited, so a credential cannot be
	// turned into one (it would have no certificate) nor out of one (its pin would be read as
	// some other type's id). What can change is whether it is enabled, its metadata, and which
	// device holds it.
	if CredentialType(updated.CredentialType) == CredentialX509Certificate &&
		(request.CredentialType.Set || request.CredentialId.Set || request.CredentialValue.Set || request.ExpiresAt.Set) {
		return nil, identity.InvalidAnchor("a %s credential's type, id, secret and expiry come from its certificate and cannot be edited; "+
			"create a new credential for a new certificate", CredentialX509Certificate)
	}
	if request.CredentialType.Set && CredentialType(credentialType) == CredentialX509Certificate {
		return nil, identity.RefuseX509Elsewhere()
	}
	credentialId, err := request.CredentialId.ApplyToRequired("credentialId", updated.CredentialId)
	if err != nil {
		return nil, err
	}
	// The id is stored as a digest for an ACCESS_TOKEN and as sent for any other type, so
	// it follows the type. An id that is sent is digested for its resulting type; one that is
	// not is kept, which a change to or from ACCESS_TOKEN cannot do.
	var issuedId string
	switch {
	case request.CredentialId.Set:
		if credentialId, issuedId, err = storedCredentialIdForWrite(api.DeviceSecretKey, updated.TenantId, credentialType, credentialId); err != nil {
			return nil, err
		}
	case accessTokenCredential(credentialType) != accessTokenCredential(updated.CredentialType):
		return nil, ErrCredentialIdRequiredForType
	}
	enabled, err := request.Enabled.ApplyToRequired("enabled", updated.Enabled)
	if err != nil {
		return nil, err
	}
	expiresAt, err := request.ExpiresAt.ApplyToNullTime("expiresAt", updated.ExpiresAt)
	if err != nil {
		return nil, err
	}
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata.ApplyTo(dcgraphql.MetadataStr(updated.Metadata)))
	if err != nil {
		return nil, err
	}
	// Absent keeps the stored secret; null or "" clears it; a value replaces it with a
	// digest of the new secret.
	//
	// The secret follows the type. A type that compares none stores none. A change TO
	// MQTT_BASIC must carry a password in the same request, so no secret chosen under another
	// type (or none) becomes a password that skipped the minimum length.
	secretDigest := updated.SecretDigest
	// The secret state this update was derived from. Under the row lock the stored state must still be
	// this one whenever the digest is written without a new password in the request (see below).
	readDigest := updated.SecretDigest
	var readLegacy sql.NullString
	if !request.CredentialValue.Set {
		if readLegacy, err = api.legacySecretOf(api.RDB.DB(ctx), updated.ID); err != nil {
			return nil, err
		}
	}
	switch {
	case !credentialRequiresSecret(credentialType):
		secretDigest = sql.NullString{}
	case !credentialRequiresSecret(updated.CredentialType) &&
		(!request.CredentialValue.Set || request.CredentialValue.Value == nil || *request.CredentialValue.Value == ""):
		return nil, ErrCredentialSecretRequiredForType
	case request.CredentialValue.Set:
		if secretDigest, err = digestSecret(api.DeviceSecretKey, updated.TenantId, request.CredentialValue.Value, minSecretBytes(credentialType)); err != nil {
			return nil, err
		}
	default:
		// Adopted from the plaintext read above, the same read the under-lock comparison uses, so the
		// digest written and the state it is checked against cannot differ.
		if readLegacy.Valid && readLegacy.String != "" {
			if secretDigest, err = digestSecret(api.DeviceSecretKey, updated.TenantId, &readLegacy.String, 0); err != nil {
				return nil, err
			}
		}
	}

	assignments := map[string]any{}
	if request.Metadata.Set {
		assignments["metadata"] = metadataJSON
	}
	if request.CredentialType.Set {
		assignments["credential_type"] = credentialType
	}
	if request.CredentialId.Set {
		// IssuedCredentialId is response-only (gorm:"-"), never a stored column.
		assignments["credential_id"] = credentialId
	}
	if request.Enabled.Set {
		assignments["enabled"] = enabled
	}
	if request.ExpiresAt.Set {
		assignments["expires_at"] = expiresAt
	}
	if request.CredentialValue.Set || request.CredentialType.Set || secretDigest != updated.SecretDigest {
		assignments["secret_digest"] = secretDigest
		// Retire any old pod's plaintext together with the digest, as Save did,
		// so a later adoption cannot bring back the password this write replaced.
		assignments["credential_value"] = sql.NullString{}
	}
	if repoint {
		assignments["device_id"] = device.ID
		// A move cannot establish provenance for an unclassified legacy pin.
		if api.Replacement == nil && updated.ReplacementGeneration != nil {
			assignments["replacement_generation"] = targetGeneration
		}
	}

	updated.Metadata = metadataJSON
	updated.CredentialType = credentialType
	updated.CredentialId = credentialId
	updated.IssuedCredentialId = issuedId
	updated.SecretDigest = secretDigest
	updated.Enabled = enabled
	updated.ExpiresAt = expiresAt
	if device != nil {
		updated.Device = device
		// The named-column update and post-commit logic both use the explicit FK.
		updated.DeviceId = device.ID
	}

	// provisioning_profile_id is provenance: the self-registration operation sets it and nothing
	// else may change it, so an update never writes it (a stale copy would otherwise put back the
	// profile of a credential that was removed and re-issued meanwhile). trust_anchor_id and
	// certificate_pem are the certificate credential's, fixed at create, so an update has no
	// reason to write them either.
	// Every writer, even a withdrawal, locks owners before credentials.
	// A withdrawal may proceed during closure. It never grants authority.
	grants := repoint || (request.Enabled.Set && enabled) || request.CredentialType.Set ||
		request.CredentialId.Set || request.CredentialValue.Set || request.ExpiresAt.Set
	// Owners are taken in ascending order and only the first is waited for (see lockOwners): a
	// later owner another transaction holds rolls the attempt back, and it runs again from the top.
	move := func(tx *gorm.DB) error {
		generations := map[uint]uint{priorDeviceId: source.UnitGeneration}
		if repoint {
			generations[device.ID] = targetGeneration
		}
		x509 := CredentialType(updated.CredentialType) == CredentialX509Certificate
		// A descendant may itself have moved. Include all those devices in
		// the ordered lock set before taking even the predecessor's lock.
		owners := slices.Collect(maps.Keys(generations))
		var successors *gorm.DB
		if x509 && request.Enabled.Set && !enabled && updated.TrustAnchorId != nil {
			anchor := *updated.TrustAnchorId
			successors = x509Successors(tx, updated.TenantId, anchor, renewalPredecessors(tx, updated.TenantId, anchor).Where("predecessor_credential_id = ?", updated.ID))
			var others []uint
			if err := successors.Session(&gorm.Session{}).Model(&DeviceCredential{}).Distinct().Pluck("device_id", &others).Error; err != nil {
				return err
			}
			owners = append(owners, others...)
		}
		slices.Sort(owners)
		owners = slices.Compact(owners)
		for i, id := range owners {
			var err error
			gen, admit := generations[id]
			admit = admit && grants
			switch {
			case i == 0 && admit:
				err = AdmitUnit(tx, id, gen)
			case i == 0:
				_, err = rdb.LockPinned[Device](tx, id, unitLockStrength)
			case admit:
				err = admitLaterUnit(tx, id, gen)
			default:
				err = lockLaterDevice(tx, id)
			}
			if err != nil {
				return err
			}
		}
		if repoint && x509 {
			n, err := countX509Credentials(tx, device.ID)
			if err != nil {
				return err
			}
			if n >= MaxX509CredentialsPerDevice {
				return identity.InvalidAnchor("device %q already holds %d certificate credentials, the most it may hold; remove one first",
					device.Token, n)
			}
		}
		// The credential is read again under its row lock. A concurrent move that committed after the
		// unlocked read changed the owner this update locked and admitted, so it is refused as a stale
		// write (errOwnersMoved: STALE_WRITE, retryable) rather than written over the move.
		cur := new(DeviceCredential)
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).First(cur, updated.ID).Error; err != nil {
			return err
		}
		if cur.DeviceId != priorDeviceId {
			return errOwnersMoved
		}
		return boundedUnitWrite(tx, func() error {
			if grants {
				if err := requireCurrentCredential(tx, cur, source.UnitGeneration); err != nil {
					return err
				}
			}
			if repoint && api.Replacement != nil {
				// Moving clears prior_unit. Decide before that trigger, including
				// disabled rows, and rebuild the stamp on each locked attempt.
				if cur.ReplacementGeneration == nil || cur.PriorUnit {
					if err := refuseQualifiedUnit(tx, device.ID, targetGeneration); err != nil {
						if errors.Is(err, unitswap.ErrBlocked) {
							return fmt.Errorf("%w: %w", err, integrity.NewRefusal(integrity.ClassInvalid,
								"a credential of a prior or unknown unit cannot move to a replaced device"))
						}
						return err
					}
				}
				if cur.ReplacementGeneration != nil {
					assignments["replacement_generation"] = targetGeneration
				} else {
					delete(assignments, "replacement_generation")
				}
			}
			if cur.CredentialType != readType {
				return fmt.Errorf("credential %q changed type while this update was prepared; retry", updated.Token)
			}
			// A digest derived from the unlocked read (kept as it was, adopted from the legacy plaintext, or
			// cleared by a type that holds none) must not be written over a secret rotated since: that would
			// bring back a password the rotation retired. Refused rather than re-derived: the caller retries
			// against the rotated state.
			if _, writes := assignments["secret_digest"]; writes && !request.CredentialValue.Set {
				curLegacy, err := api.legacySecretOf(tx, cur.ID)
				if err != nil {
					return err
				}
				if cur.SecretDigest != readDigest || curLegacy != readLegacy {
					return fmt.Errorf("credential %q's secret changed while this update was prepared; retry", updated.Token)
				}
			}
			// A certificate credential LEAVING a device under a pending revocation: the outgoing owner is
			// the one read here, under the lock.
			var movedFrom string
			var movedAnchor uint
			certMove := repoint && x509 && cur.TrustAnchorId != nil
			if certMove {
				movedAnchor = *cur.TrustAnchorId
				if err := identity.LockTrustAnchorShareByID(tx, movedAnchor); err != nil {
					return err
				}
				var tokens []string
				if err := tx.Unscoped().Model(&Device{}).Where("tenant_id = ? AND id = ?", cur.TenantId, cur.DeviceId).
					Pluck("token", &tokens).Error; err != nil {
					return err
				}
				if len(tokens) == 1 {
					movedFrom = tokens[0]
				}
			}
			var pins []DeviceCredential
			if successors != nil {
				if !certMove {
					if err := identity.LockTrustAnchorShareByID(tx, *cur.TrustAnchorId); err != nil {
						return err
					}
				}
				if err := successors.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Order("id").Find(&pins).Error; err != nil {
					return err
				}
				for _, pin := range pins {
					if _, ok := slices.BinarySearch(owners, pin.DeviceId); !ok {
						return errOwnersMoved
					}
				}
			}
			if len(assignments) != 0 {
				res := rdb.AdvancingFrom(tx, cur.UpdatedAt).Model(cur).Omit(clause.Associations).
					Where("id = ?", updated.ID).Updates(assignments)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return gorm.ErrRecordNotFound
				}
			}
			if len(pins) > 0 {
				if err := api.disableLockedSuccessors(tx, cur.TenantId, *cur.TrustAnchorId, pins); err != nil {
					return err
				}
			}
			if certMove && movedFrom != "" {
				// The device it left is no longer found by the marker's expansion; see
				// queueOwedRevocationKicksOnTx.
				return api.queueOwedRevocationKicksOnTx(tx, updated.TenantId, movedAnchor, []string{movedFrom})
			}
			return nil
		})
	}
	err = unitTransaction(db, move)
	if err != nil {
		return nil, err
	}
	// EVERY committed update evicts, a metadata-only edit included: one database read on
	// the device's next event, in place of a field-by-field judgement of which changes
	// matter that would have to be kept right forever.
	api.evictDeviceCredentials(ctx, updated.TenantId, priorDeviceId, updated.DeviceId)
	// A change that withdraws or alters what a session authenticated with ends the device's
	// open sessions; a rename or a metadata edit does not. A credential that is DISABLED
	// re-asks on every update, so repeating the disable after a failed kick is the retry.
	if authorityChanged := !updated.Enabled || request.CredentialType.Set || request.CredentialId.Set ||
		request.CredentialValue.Set || request.ExpiresAt.Set || repoint; authorityChanged {
		if kerr := api.endDeviceSessions(ctx, updated.TenantId, messaging.SessionKickCredentialChanged, currentDeviceToken, repointTo); kerr != nil {
			return updated, kerr
		}
	}
	if len(assignments) == 0 {
		return updated, nil
	}
	matches, err := api.DeviceCredentialsById(ctx, []uint{updated.ID})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	// Preserve the one response that shows a newly issued access token.
	if request.CredentialId.Set {
		matches[0].IssuedCredentialId = updated.IssuedCredentialId
	}
	return matches[0], nil
}

// legacySecretOf reads the credential's legacy plaintext column, which the model can write but not read.
func (api *Api) legacySecretOf(db *gorm.DB, id uint) (sql.NullString, error) {
	var legacy []sql.NullString
	if err := db.Unscoped().Model(&DeviceCredential{}).Where("id = ?", id).
		Pluck("credential_value", &legacy).Error; err != nil {
		return sql.NullString{}, err
	}
	if len(legacy) != 1 {
		return sql.NullString{}, nil
	}
	return legacy[0], nil
}

// Get device credentials by id.
func (api *Api) DeviceCredentialsById(ctx context.Context, ids []uint) ([]*DeviceCredential, error) {
	found, err := rdb.FindByIds[DeviceCredential](api.RDB.DB(ctx).Preload("Device"), ids)
	if err != nil {
		return nil, err
	}
	return api.credentialsWithESIM(ctx, found)
}

// Get device credentials by token.
func (api *Api) DeviceCredentialsByToken(ctx context.Context, tokens []string) ([]*DeviceCredential, error) {
	found := make([]*DeviceCredential, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx).Preload("Device"), &found, "token", tokens); err != nil {
		return nil, err
	}
	return api.credentialsWithESIM(ctx, found)
}

func (api *Api) credentialsWithESIM(ctx context.Context, found []*DeviceCredential) ([]*DeviceCredential, error) {
	devices := make([]*Device, len(found))
	for i := range found {
		devices[i] = found[i].Device
	}
	if err := loadESIM(api.RDB.DB(ctx), devices...); err != nil {
		return nil, err
	}
	return found, nil
}

// deviceCredentialFilters builds the WHERE clauses for a credential search, shared by
// the paged DeviceCredentials read.
func (api *Api) deviceCredentialFilters(ctx context.Context,
	criteria DeviceCredentialSearchCriteria) func(result *gorm.DB) *gorm.DB {
	return func(result *gorm.DB) *gorm.DB {
		if criteria.Device != nil {
			result = result.Where("device_id = (?)",
				api.RDB.DB(ctx).Model(&Device{}).Select("id").Where("token = ?", criteria.Device))
		}
		if criteria.CredentialType != nil {
			result = result.Where("credential_type = ?", criteria.CredentialType)
		}
		if criteria.CredentialId != nil {
			result = result.Where("credential_id IN ?", api.searchCredentialIds(ctx, criteria.CredentialType, *criteria.CredentialId))
		}
		if criteria.Enabled != nil {
			result = result.Where("enabled = ?", criteria.Enabled)
		}
		return result.Preload("Device")
	}
}

// searchCredentialIds are the stored values a credentialId filter matches: the id as sent
// (an MQTT username, or the fingerprint a read of an ACCESS_TOKEN returns) and, unless the
// search is narrowed to another type, the digest of the id as an access token, so an
// operator holding a token can still find its credential.
func (api *Api) searchCredentialIds(ctx context.Context, ctype *string, id string) []string {
	ids := []string{id}
	if ctype != nil && !accessTokenCredential(*ctype) {
		return ids
	}
	if tenant, err := ctxTenant(ctx); err == nil {
		if digest, err := storedCredentialId(api.DeviceSecretKey, tenant, string(CredentialAccessToken), id); err == nil {
			ids = append(ids, digest)
		}
	}
	return ids
}

// Search for device credentials that meet criteria, ONE PAGE at a time.
//
// This is the GraphQL-facing read and it is always bounded.
func (api *Api) DeviceCredentials(ctx context.Context, criteria DeviceCredentialSearchCriteria) (*DeviceCredentialSearchResults, error) {
	results := make([]DeviceCredential, 0)
	db, pag := api.RDB.ListOf(ctx, &DeviceCredential{},
		api.deviceCredentialFilters(ctx, criteria), criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}

	devices := make([]*Device, len(results))
	for i := range results {
		devices[i] = results[i].Device
	}
	if err := loadESIM(api.RDB.DB(ctx), devices...); err != nil {
		return nil, err
	}
	return &DeviceCredentialSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// Resolve a presented credential (type + id) to its owning device credential, in ONE
// statement: the owning device comes back on the same SELECT through a LEFT JOIN, which
// carries the device's soft-delete predicate in its ON clause, so a soft-deleted device
// leaves Device nil rather than dropping the credential row. Only enabled credentials
// match. Returns gorm.ErrRecordNotFound if none. This finder reads both rows in full.
// The event resolver and access-token MQTT connects use the narrower projection in
// deviceCredentialForAuth. MQTT password connects use deviceCredentialForConnect.
func (api *Api) DeviceCredentialByCredentialId(ctx context.Context, credentialType string, credentialId string) (*DeviceCredential, error) {
	lookupId, err := api.presentedCredentialLookupId(ctx, credentialType, credentialId)
	if err != nil {
		return nil, err
	}
	found, result := api.presentedCredentials(ctx, credentialType, lookupId, nil)
	return oneLiveCredential(result, found, credentialType, lookupId)
}

// presentedCredentialLookupId is the stored credential_id a presented (type, id) is matched
// against: storedCredentialId under the context's tenant. A missing tenant or key is an
// error, never a lookup that matches nothing quietly. An access token longer than any
// stored one (credential.MaxStoredAccessTokenBytes) matches nothing and is not digested.
func (api *Api) presentedCredentialLookupId(ctx context.Context, ctype, id string) (string, error) {
	if !accessTokenCredential(ctype) {
		return id, nil
	}
	tenant, err := ctxTenant(ctx)
	if err != nil {
		return "", err
	}
	if len(id) > credential.MaxStoredAccessTokenBytes {
		return "", gorm.ErrRecordNotFound
	}
	return storedCredentialId(api.DeviceSecretKey, tenant, ctype, id)
}

// connectCredentialColumns and connectDeviceFields are everything an MQTT password
// connect reads from a resolved credential and its device: what checkExpiry,
// storedSecret and credentialDevice read on the credential, and the device's id, tenant
// and token, and when it was disabled — the callout refuses a disabled device, and a NULL
// here reads as "enabled", so leaving the field out would admit one.
//
// The credential's columns are written table-qualified, as the WHERE clause is: a
// root-statement Select by FIELD name renders an unqualified column, and id, tenant_id,
// created_at and deleted_at exist in both joined tables, so the statement would be
// refused as ambiguous, and every password connect with it. It is an allowlist on
// purpose: a column added to either model later is not read here until it is added here.
//
// The device's fields go by field name, which gorm qualifies with the join's alias.
// "ID" must stay in the set: it is NOT NULL, and it is the column gorm reads to decide
// whether the joined device is there at all (a soft-deleted device leaves Device nil).
var (
	connectCredentialColumns = []string{
		"device_credentials.id",
		"device_credentials.tenant_id",
		"device_credentials.device_id",
		"device_credentials.secret_digest",
		"device_credentials.expires_at",
	}
	connectDeviceFields = []string{"ID", "TenantId", "Token", "DisabledAt"}
)

// deviceCredentialForConnect is DeviceCredentialByCredentialId reading only
// connectCredentialColumns and connectDeviceFields: the lookup of an MQTT password
// connect, through ResolveDeviceCredential.
//
// A row read here fills only the fields the password check reads. Every other field, the
// device's and the credential's metadata, name, description and external id included, is
// left at its zero value. That is the point: a username that exists costs one row of a
// fixed set of columns whose size does not depend on how much the device stores, so the
// time a refusal takes cannot be stretched by metadata (bounded only by the request body
// limit of the API that writes it) into a signal that the username exists. The empty
// result an unknown username gets is still cheaper than that one row; see checkPassword
// in processor/callout.go.
//
// 🔴 A ROW FROM HERE MUST NEVER REACH evaluateCredential. CredentialType is left empty
// and Enabled false, and credentialRequiresSecret decides whether to compare a secret
// from CredentialType: on a row read here it sees no secret-bearing type and SKIPS the
// compare, so any password would authenticate. Only the password connect, which
// compares the secret itself, may read through this finder.
func (api *Api) deviceCredentialForConnect(ctx context.Context, credentialType string, credentialId string) (*DeviceCredential, error) {
	device := api.RDB.Database.Session(&gorm.Session{NewDB: true}).Select(connectDeviceFields)
	found, result := api.presentedCredentials(ctx, credentialType, credentialId, connectCredentialColumns, device)
	markMetadataUnread(found)
	return oneLiveCredential(result, found, credentialType, credentialId)
}

// authCredentialColumns and authDeviceFields are everything the per-event credential
// check and the access-token connect read from a resolved credential and its device.
// On the credential: evaluateCredential and credentialDevice (id, tenant, device id, type,
// stored secret, expiry), the enabled flag and type CredentialCache.fill requires before it
// keeps a row. On the device: what the event resolver reads of the authenticated device
// (id, tenant, token, device type, external id), what the callout reads (token), and when
// the device was disabled, which both refuse.
//
// The credential's columns are table-qualified for the reason connectCredentialColumns
// states. An allowlist on purpose: a column added to either model later is not read, and
// not copied into the credential cache, until it is added here; the golden test
// TestTheEventLookupResolvesWhatTheFullReadResolves fails if the resolver starts reading a
// device field this set leaves out.
var (
	authCredentialColumns = []string{
		"device_credentials.id",
		"device_credentials.credential_id",
		"device_credentials.tenant_id",
		"device_credentials.device_id",
		"device_credentials.credential_type",
		"device_credentials.secret_digest",
		"device_credentials.enabled",
		"device_credentials.expires_at",
	}
	authDeviceFields = []string{"ID", "TenantId", "Token", "DeviceTypeId", "ExternalId", "DisabledAt"}
)

// deviceCredentialForAuth is DeviceCredentialByCredentialId reading only
// authCredentialColumns and authDeviceFields: the lookup behind authenticateCredential,
// which is to say every cache miss of the per-event credential check and every access-token
// connect. Metadata, name and description of both rows are not read, so a miss costs the
// same however much the device stores, and the row the credential cache keeps is smaller.
//
// It is the same statement as the full finder, tenant-scoped by the same callback on the
// credential's own table and with the same soft-delete predicate on the device join.
func (api *Api) deviceCredentialForAuth(ctx context.Context, credentialType string, credentialId string) (*DeviceCredential, error) {
	device := api.RDB.Database.Session(&gorm.Session{NewDB: true}).Select(authDeviceFields)
	found, result := api.presentedCredentials(ctx, credentialType, credentialId, authCredentialColumns, device)
	markMetadataUnread(found)
	return oneLiveCredential(result, found, credentialType, credentialId)
}

// ConnectReplacement is the legacy report hint when replacement admission is off. It is the
// id of the latest hardware replacement of the device, as the
// credential that authenticated its connect sees it (Device.ConnectCredentialID), for the grant
// of the session it opens (natsauth.WithReplacement): zero for a device never replaced, for a
// credential of earlier hardware, for a device no connect lookup returned, and when the read fails.
//
// 🔴 THE CALLOUT CALLS IT ONLY AFTER AUTHENTICATION SUCCEEDED, just before it signs. A lookup does
// not run it, so a refused connect (a wrong password above all) costs the same single statement
// whether or not the username exists, and the event and decoder paths that share the lookups
// never pay for it.
//
// 🔑 ONE SNAPSHOT DECIDES. The statement reads the credential's own PriorUnit and the journal
// together, and the trigger that marks a replaced unit's credentials (PriorUnit) runs in the
// transaction that writes the journal row. So the swap is either visible with its mark or not at
// all: a credential of the outgoing unit is never paired with the incoming unit's id, even when
// the swap commits between the lookup that found the credential and this read.
//
// 🔴 A CREDENTIAL OF EARLIER HARDWARE GETS ZERO. An operator may enable a credential a replacement
// retired, and its unit then connects as before, but it must not be granted the topic of the unit
// that took its place. What decides is whether the credential existed at the swap (PriorUnit), not
// whether the swap retired it: one that was already disabled is the outgoing unit's as well.
//
// 🔴 IT IS NOT A COLUMN OF THE CREDENTIAL'S OWN LOOKUP, though that would save the round trip: a
// gorm field the lookup could select is listed by every joined read of credentials that names no
// columns, and Postgres refuses those reads. It is one primary-key read with one index probe
// ("id + 0" keeps the planner on the device_id index; a bare MAX(id) may walk the primary key
// backwards, which for a device never replaced reads the whole journal).
//
// A failure is zero, never a refusal: the session is granted as if no replacement happened, which
// is everything a device never replaced needs, and a replaced unit is still accepted on its
// ordinary topic once outgoingSessionLimit has passed. It is logged so it is not silent.
func (api *Api) ConnectReplacement(ctx context.Context, device *Device) uint {
	if device == nil || device.ConnectCredentialID == 0 {
		return 0
	}
	column, err := connectReplacementColumn(api.RDB.Database)
	var id uint
	if err == nil {
		err = api.RDB.DB(ctx).Model(&DeviceCredential{}).Select(column).
			Where("device_credentials.id = ? AND device_credentials.device_id = ?", device.ConnectCredentialID, device.ID).
			Scan(&id).Error
	}
	if err != nil {
		// Sampled: in a reconnect storm against a sick database this would otherwise log once
		// per connect.
		connectReplacementLog.Warn().Err(err).Str("tenant", device.TenantId).
			Msg("Device connect could not read the device's latest hardware replacement; the session is granted without a replacement id.")
		return 0
	}
	return id
}

// connectReplacementLog keeps at most one ConnectReplacement failure line a minute.
var connectReplacementLog = log.Sample(&zerolog.BurstSampler{Burst: 1, Period: time.Minute})

// connectReplacementColumn is what connectReplacement selects from the credential's row. The
// journal is matched on the credential's own tenant, which the tenant-scope callback has bound.
func connectReplacementColumn(db *gorm.DB) (string, error) {
	journal, err := journalTable(db, &DeviceReplacement{})
	if err != nil {
		return "", err
	}
	return "CASE WHEN device_credentials.prior_unit THEN 0 ELSE COALESCE((SELECT MAX(swap.id + 0) FROM " +
		(&gorm.Statement{DB: db}).Quote(journal) + " AS swap WHERE swap.device_id = device_credentials.device_id" +
		" AND swap.tenant_id = device_credentials.tenant_id AND swap.deleted_at IS NULL), 0) END", nil
}

// markMetadataUnread marks the device of each row a narrow lookup found as read without
// its metadata (Device.MetadataRead), so a nil Metadata on it is not taken for none stored.
func markMetadataUnread(found []*DeviceCredential) {
	for _, c := range found {
		if c != nil && c.Device != nil {
			c.Device.metadataUnread = true
		}
	}
}

// presentedCredentialStatement is the one statement that resolves a presented
// credential: enabled-only, matched on type and id, tenant-scoped by the callback on the
// credential's own table, with the owning device on a LEFT JOIN carrying the device's
// soft-delete predicate. deviceJoin is passed to Joins("Device", ...) as is: nothing for
// every device column, or a *gorm.DB carrying a Select for fewer. That sub-DB only
// carries clauses and is never executed, so it owes no tenant scope of its own.
//
// 🔴 THE JOINED DEVICE IS NOT TENANT-SCOPED BY THE QUERY. The tenant-scope callback adds
// its predicate to the statement's own table only — the credential's — and nothing to a
// joined one. The credential row is this tenant's; the device it points at is only
// whatever its device_id names. A caller must therefore check the joined device against
// the credential before trusting it, which is what credentialDevice does. The predicates
// are table-qualified so a column the two tables come to share cannot make the statement
// ambiguous.
func (api *Api) presentedCredentials(ctx context.Context, credentialType string, credentialId string,
	columns []string, deviceJoin ...any) ([]*DeviceCredential, *gorm.DB) {
	return api.credentialsWithDevice(ctx, func(db *gorm.DB) *gorm.DB {
		return db.Where("device_credentials.credential_type = ? AND device_credentials.credential_id = ? AND device_credentials.enabled = ?",
			credentialType, credentialId, true)
	}, columns, nil, deviceJoin...)
}

// credentialsWithDevice reads credentials with their owning device, and returns only rows whose
// device has been CHECKED. It is the ONE place a credential lookup joins its device, so the
// join's tenant provenance is stated, allow-listed and enforced once.
//
// The credential table is tenant-scoped by the callback on its own table; the device comes on a
// LEFT JOIN carrying the device's soft-delete predicate, which the callback does not scope. So
// after the read, every row is held to the calling tenant (a row of another tenant is dropped,
// whatever the statement did), and a device that is not the credential's own (its id and its
// tenant) is cleared, which credentialDevice then refuses. A caller never sees an unchecked
// device. where adds the lookup's predicates; columns, when set, narrows the credential's.
func (api *Api) credentialsWithDevice(ctx context.Context, where func(*gorm.DB) *gorm.DB, columns []string,
	generation *uint, deviceJoin ...any) ([]*DeviceCredential, *gorm.DB) {
	found := make([]*DeviceCredential, 0)
	st := where(api.RDB.DB(ctx).Joins("Device", deviceJoin...))
	if len(columns) > 0 {
		st = st.Select(columns)
	}
	var result *gorm.DB
	if generation == nil {
		result = st.Find(&found)
	} else {
		// The X.509 lookup includes the unit_generation projection so renewal
		// completion can recheck the same binding under the device lock.
		var pins []unitCredential
		result = st.Model(&DeviceCredential{}).Find(&pins)
		for i := range pins {
			found = append(found, &pins[i].DeviceCredential)
		}
		if len(pins) == 1 {
			*generation = pins[0].UnitGeneration
		}
	}
	if result.Error != nil {
		return found, result
	}
	tenant, _ := core.TenantFromContext(ctx)
	kept := found[:0]
	for _, c := range found {
		if c == nil || tenant == "" || c.TenantId != tenant {
			continue
		}
		if d := c.Device; d != nil && (d.ID != c.DeviceId || d.TenantId != c.TenantId) {
			c.Device = nil
		}
		kept = append(kept, c)
	}
	return kept, result
}

// oneLiveCredential is what a presentedCredentialStatement found, as one credential: the
// statement's error as is, gorm.ErrRecordNotFound for none, and an error for more than one.
func oneLiveCredential(result *gorm.DB, found []*DeviceCredential, credentialType string, credentialId string) (*DeviceCredential, error) {
	if result.Error != nil {
		return nil, result.Error
	}
	if len(found) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	// The partial unique index guarantees at most one live match. More than one
	// means that invariant was violated (index missing or corrupt) — fail closed
	// rather than silently authenticating against an ambiguous credential.
	if len(found) > 1 {
		return nil, fmt.Errorf("device credential lookup ambiguous: %d live rows for type %q id %q",
			len(found), credentialType, credentialId)
	}
	return found[0], nil
}
