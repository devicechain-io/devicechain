// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/relay"
)

const memberVerifySchema = `
	type Query {
		verifyMembership(tenant: String!, membership: ID!, generation: String!): MembershipVerification!
	}
	type MembershipVerification {
		active: Boolean!
		generation: String!
	}
`

type membershipGrantVerifier interface {
	VerifyMembershipGrant(context.Context, string, auth.MembershipGrant) (bool, int64, error)
}

type memberVerifyResolver struct{ verifier membershipGrantVerifier }

type memberVerifyResult struct {
	Active     bool
	Generation string
}

func (r *memberVerifyResolver) VerifyMembership(ctx context.Context, args struct {
	Tenant     string
	Membership gql.ID
	Generation string
}) (*memberVerifyResult, error) {
	id, idErr := strconv.ParseUint(string(args.Membership), 10, strconv.IntSize)
	generation, genErr := strconv.ParseInt(args.Generation, 10, 64)
	if core.ValidateToken(args.Tenant) != nil || idErr != nil || genErr != nil || id == 0 || generation <= 0 {
		return &memberVerifyResult{Generation: "0"}, nil
	}
	active, current, err := r.verifier.VerifyMembershipGrant(ctx, args.Tenant, auth.MembershipGrant{
		ID: uint(id), Generation: generation,
	})
	if err != nil {
		return nil, err
	}
	return &memberVerifyResult{Active: active, Generation: strconv.FormatInt(current, 10)}, nil
}

// MemberVerifyHandler authenticates the service before executing membership verification.
func MemberVerifyHandler(validate func(string) (*auth.Claims, error), verifier membershipGrantVerifier) http.Handler {
	schema := gql.MustParseSchema(memberVerifySchema, &memberVerifyResolver{verifier: verifier}, gql.UseFieldResolvers())
	handler := &relay.Handler{Schema: schema}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		token, ok := auth.BearerToken(r.Header)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		claims, err := validate(token)
		if err != nil || claims == nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if claims.TokenType != auth.TokenTypeService || claims.Subject != "dashboard-management" ||
			!slices.Contains(claims.Authorities, string(auth.MemberVerify)) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		handler.ServeHTTP(w, r)
	})
}
