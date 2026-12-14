// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rsa"
	"errors"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
)

const delegatedAckProofAudience = "devicechain:delegated-alarm-ack:review"

// This attestation has its own audience and carries no API credential type.
// Persist it with the proposal, along with the original binding and expiry.
type delegatedAckProof struct {
	jwt.RegisteredClaims
	DelegatedAlarmAckBinding
	Tenant   string `json:"tenant"`
	Protocol string `json:"protocol"`
}

func (m *Manager) signDelegatedAckProof(tenant string, binding DelegatedAlarmAckBinding) (string, error) {
	m.mu.RLock()
	key, kid := m.activeKey, m.activeKid
	m.mu.RUnlock()
	if key == nil {
		return "", errors.New("delegated alarm ACK proof signer unavailable")
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, delegatedAckProof{
		RegisteredClaims: jwt.RegisteredClaims{
			Audience:  jwt.ClaimStrings{delegatedAckProofAudience},
			ExpiresAt: jwt.NewNumericDate(m.clock().Add(delegatedAckTTL)),
		},
		DelegatedAlarmAckBinding: binding,
		Tenant:                   tenant, Protocol: delegatedAlarmAckProtocol,
	})
	token.Header["kid"] = kid
	return token.SignedString(key)
}

func (m *Manager) verifyDelegatedAckProof(ctx context.Context, tenant string, binding DelegatedAlarmAckBinding, raw string) error {
	if len(raw) == 0 || len(raw) > 4096 || binding.PolicyVersion != delegatedAckPolicyVersion {
		return auth.ErrForbidden
	}
	var proof delegatedAckProof
	token, err := jwt.ParseWithClaims(raw, &proof, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		if key := m.delegatedAckVerificationKey(kid); key != nil {
			return key, nil
		}
		if kid != "" {
			if _, err := m.followSigningKeys(ctx); err == nil {
				if key := m.delegatedAckVerificationKey(kid); key != nil {
					return key, nil
				}
			}
		}
		return nil, auth.ErrForbidden
	}, jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithAudience(delegatedAckProofAudience), jwt.WithExpirationRequired(), jwt.WithTimeFunc(m.clock))
	if err != nil || !token.Valid || proof.Protocol != delegatedAlarmAckProtocol ||
		proof.Tenant != tenant || proof.DelegatedAlarmAckBinding != binding {
		return auth.ErrForbidden
	}
	return nil
}

func (m *Manager) delegatedAckVerificationKey(kid string) *rsa.PublicKey {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, key := range m.publicKeys {
		if auth.Thumbprint(key) == kid {
			return key
		}
	}
	return nil
}
