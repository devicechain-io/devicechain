// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"testing"
	"time"
)

func TestMemberVerifyIsReservedForServiceMint(t *testing.T) {
	if ValidAuthority(string(MemberVerify)) || !ValidServiceAuthority(string(MemberVerify)) {
		t.Fatal("member:verify must be mintable for services and unavailable to roles")
	}
}

func TestMembershipGrantRoundTripsOnTenantAccess(t *testing.T) {
	key := mustKey(t)
	issuer := NewIssuer(key, "test", time.Minute, time.Hour)
	validator := NewValidator(&key.PublicKey)
	grant := MembershipGrant{ID: 5, Generation: 8}
	option := WithMembershipGrant(grant)
	token, err := issuer.IssueTenantAccess("tenant-a", "admin@example.com", nil, nil, false, "access", option)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := validator.Validate(token.Token)
	if err != nil || claims.MembershipGrant == nil || *claims.MembershipGrant != grant {
		t.Fatalf("signed access membership grant: %v, %v", claims, err)
	}
	identity, err := issuer.IssueIdentity("admin@example.com", "epoch", "sid", nil, nil, "identity", option)
	if err != nil {
		t.Fatal(err)
	}
	claims, err = validator.ValidateIdentity(identity.Token)
	if err != nil || claims.MembershipGrant != nil {
		t.Fatalf("identity membership grant: %v, %v", claims, err)
	}
}
