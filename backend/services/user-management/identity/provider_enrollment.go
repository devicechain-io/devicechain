// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// RegisterProviderEnrollment belongs only on the dedicated UM HTTPS mux.
// There is no session or bearer issued here. The second POST proves the
// same temporary credential plus possession of the pending authenticator.
func (m *Manager) RegisterProviderEnrollment(mux *http.ServeMux) error {
	if !m.providerOnly || m.credentials == nil || m.secrets == nil || m.db == nil || m.issuerUrl == "" || m.issuerUrl != m.issuerName {
		return errRealm
	}
	mux.HandleFunc("POST /provider/enroll", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		var in struct{ Email, Temporary, Password, Code string }
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if r.TLS == nil || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result, err := m.providerEnroll(credential.WithRequestBudget(r.Context(), 1), in.Email, in.Temporary, in.Password, in.Code)
		if err != nil {
			if enrollmentRefused(err) {
				w.WriteHeader(http.StatusForbidden)
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	})
	return nil
}

// enrollmentRefused tells a refusal from a failure of the service.
func enrollmentRefused(err error) bool {
	var throttled *credential.ThrottledError
	return errors.Is(err, errRealm) || errors.Is(err, ErrInvalidCredentials) || errors.As(err, &throttled) ||
		errors.Is(err, iam.ErrMfaAlreadyEnrolled) || errors.Is(err, iam.ErrMfaEnrollmentNotPending)
}

type enrollmentReply struct {
	Seed     string   `json:"seed,omitempty"`
	Recovery []string `json:"recovery,omitempty"`
}

func (m *Manager) providerEnroll(ctx context.Context, email, temp, password, code string) (enrollmentReply, error) {
	var reply enrollmentReply
	canonical, err := iam.CanonicalEmail(email)
	begin := password == "" && code == ""
	if err != nil || canonical != email || len(temp) < 24 || len(temp) > 72 || !begin && (len(password) < 12 || len(password) > 72 || password == temp || !credential.IsTOTPCodeShape(code)) {
		return reply, errRealm
	}
	refuseBeforePasswordCheck := func() (enrollmentReply, error) {
		if m.credentials != nil {
			m.credentials.CompareDummyIdentityPassword(ctx, temp)
		}
		return enrollmentReply{}, errRealm
	}
	id, err := m.iam.IdentityByEmail(ctx, email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return refuseBeforePasswordCheck()
	}
	if err != nil {
		return reply, err
	}
	if id.Enabled || id.Email != email {
		return refuseBeforePasswordCheck()
	}
	// A failed code spends the pending factor's durable budget even though
	// confirmation is refused. A storage error rolls everything back.
	var refused bool
	// Until the temporary password has matched, failures here are reported as refusals.
	var verified bool
	err = m.db.DB(core.WithSystemContext(ctx)).Transaction(func(tx *gorm.DB) error {
		live, err := rdb.LockPinned[iam.Identity](tx, id.ID, "UPDATE")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errRealm
		}
		if err != nil {
			return err
		}
		if live.Enabled || live.SessionEpoch == "" || live.SessionEpoch != id.SessionEpoch || live.Email != email {
			return errRealm
		}
		var pending providerEnrollment
		if err := tx.Where("identity_id = ?", id.ID).Take(&pending).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errRealm
			}
			return err
		}
		if pending.Incarnation != identityIncarnation(live.SessionEpoch) {
			return errRealm
		}
		now, err := rdb.WallNow(tx, m.clock)
		if err != nil {
			return err
		}
		if !now.Before(pending.ExpiresAt) {
			return errRealm
		}
		store := iam.NewStore(&rdb.RdbManager{Database: tx})
		if begin {
			if err = m.checkPassword(ctx, live, temp); err != nil {
				return err
			}
			verified = true
			seed, err := credential.NewTOTPSeed()
			if err != nil {
				return err
			}
			defer zero(seed)
			if _, err = store.BeginMfaEnrollment(ctx, m.secrets, id.ID, seed); err != nil {
				return err
			}
			reply.Seed = credential.EncodeTOTPSeed(seed)
			return nil
		}
		codes, digests, err := newRecoveryCodes(id)
		if err != nil {
			return err
		}
		err = m.reauthenticate(ctx, live, temp, func(ctx context.Context, ot credential.OneTime) error {
			verified = true // reauthenticate checks the password first
			confirmation := store.ConfirmMfaEnrollment(ctx, m.secrets, id.ID, func(seed []byte) (int64, bool, error) {
				step, ok := ot.VerifyTOTP(seed, code, now, MfaTOTPSkew)
				return step, ok, nil
			}, digests, now)
			if errors.Is(confirmation, iam.ErrMfaCodeInvalid) || errors.Is(confirmation, iam.ErrMfaEnrollmentVoid) {
				return credential.ErrMismatch
			}
			return confirmation
		})
		if errors.Is(err, errCodeNotAccepted) {
			refused = true
			return nil
		}
		if err != nil {
			return err
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		if err = store.SetPasswordHash(ctx, live, string(hash)); err != nil {
			return err
		}
		if err = store.SetIdentityEnabled(ctx, live, true); err != nil {
			return err
		}
		res := tx.Where("identity_id = ?", id.ID).Delete(&providerEnrollment{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errRealm
		}
		reply.Recovery = codes
		return nil
	})
	if !verified && errors.Is(err, errRealm) {
		return refuseBeforePasswordCheck()
	}
	// A throttled account was refused before any compare. Only an account that exists can be throttled,
	// so without this the refusal would be the one answer that skips the work and tells the caller so.
	var throttled *credential.ThrottledError
	if !verified && errors.As(err, &throttled) && m.credentials != nil {
		m.credentials.CompareDummyIdentityPasswordAfterThrottle(temp)
	}
	if err != nil && !verified && !enrollmentRefused(err) {
		log.Error().Err(err).Msg("Provider enrollment failed before the temporary password was checked. The caller was refused.")
		return enrollmentReply{}, errRealm
	}
	if err != nil {
		return enrollmentReply{}, err
	}
	if refused {
		return enrollmentReply{}, errRealm
	}
	return reply, nil
}
