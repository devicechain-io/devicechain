// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/devicechain-io/dc-microservice/auth"
)

// serviceDocumentKey carries the one document an admitted service caller may send.
type serviceDocumentKey struct{}

// WithServiceDocument admits ONE service caller's service token on the admin plane, for ONE
// document. The admin plane otherwise admits identity tokens only, and every admin resolver
// gates on an authority alone, so a service token admitted wholesale would reach every admin
// operation whose authority it carried. This admission is narrower on three counts, each
// checked before anything is executed:
//
//   - the token must be a service token whose subject is caller, not an agent-origin one;
//   - every authority it carries must be in caller's service ceiling (auth.ServiceCeiling),
//     and the super-authority is refused outright, so a token minted with more than the
//     ceiling (the shared-secret mint only observes the ceiling) is refused here;
//   - the request's query must be exactly document. Anything else, a schema discovery request
//     included, is refused with 403 before it is parsed. The variables and the operation name
//     are not constrained; the document fixes which operation runs.
//
// It applies to the HTTP path only: a GraphQL-over-WebSocket connection keeps the admin
// plane's identity-only rule. It panics when used on any other plane or with a caller that is
// not in the ceiling table, which is a wiring mistake to be caught at start-up.
func WithServiceDocument(caller, document string) HandlerOption {
	return func(h *HttpHandler) {
		// The plane is checked once every option has run (newHandler), so no option order
		// can carry this onto another plane.
		if _, ok := auth.ServiceCeiling(caller); !ok || document == "" {
			panic(fmt.Sprintf("graphql: WithServiceDocument needs a known service caller and a document (caller %q)", caller))
		}
		if h.serviceDocuments == nil {
			h.serviceDocuments = map[string]string{}
		}
		h.serviceDocuments[caller] = document
	}
}

var errServiceCallerRefused = errors.New("auth: this service token is not admitted on this plane")

// admitServiceDocuments wraps base so it also admits a service token of a caller in docs,
// under the rules WithServiceDocument names. Every other token goes to base unchanged.
func admitServiceDocuments(base authPolicy, docs map[string]string) authPolicy {
	return authPolicy{required: base.required, authenticate: func(v *auth.Validator, token string, header func(string) string) (*auth.Claims, string, error) {
		parsed, err := v.Parse(token)
		if err != nil {
			return nil, "", err
		}
		if parsed.TokenType != auth.TokenTypeService {
			return base.authenticate(v, token, header)
		}
		claims, err := v.ValidateService(token)
		if err != nil {
			return nil, "", err
		}
		if _, ok := docs[claims.Subject]; !ok || auth.IsAgentOrigin(claims) || !withinServiceCeiling(claims) {
			return nil, "", errServiceCallerRefused
		}
		return claims, "", nil
	}}
}

// withinServiceCeiling reports whether every authority claims carries is in its subject's
// ceiling. A token carrying none, or the super-authority, is not.
func withinServiceCeiling(claims *auth.Claims) bool {
	ceiling, ok := auth.ServiceCeiling(claims.Subject)
	if !ok || len(claims.Authorities) == 0 {
		return false
	}
	allowed := make(map[string]bool, len(ceiling))
	for _, a := range ceiling {
		allowed[string(a)] = true
	}
	for _, a := range claims.Authorities {
		if auth.Authority(a) == auth.AuthorityAll || !allowed[a] {
			return false
		}
	}
	return true
}

// withServiceDocument records the one document the admitted service caller may send. Called
// only for a service token admitted by admitServiceDocuments.
func (h *HttpHandler) withServiceDocument(ctx context.Context, claims *auth.Claims) context.Context {
	if claims == nil || claims.TokenType != auth.TokenTypeService || h.serviceDocuments == nil {
		return ctx
	}
	doc, ok := h.serviceDocuments[claims.Subject]
	if !ok {
		// Unreachable: admission refused it. Pin it to a document no query equals.
		doc = "\x00"
	}
	return context.WithValue(ctx, serviceDocumentKey{}, doc)
}

// serviceDocument returns the one document this request may send, when it is restricted.
func serviceDocument(ctx context.Context) (string, bool) {
	doc, ok := ctx.Value(serviceDocumentKey{}).(string)
	return doc, ok
}

func refuseServiceDocument(w http.ResponseWriter) {
	http.Error(w, "this caller may send only its own document", http.StatusForbidden)
}
