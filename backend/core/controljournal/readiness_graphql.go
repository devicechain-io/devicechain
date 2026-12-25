// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"encoding/base64"
	"strconv"
)

type ReadinessEvidenceResolver struct{ Evidence ReadinessEvidence }

func (r *ReadinessEvidenceResolver) Tenant() string         { return r.Evidence.Tenant }
func (r *ReadinessEvidenceResolver) WriterUID() string      { return r.Evidence.WriterUID }
func (r *ReadinessEvidenceResolver) WriterProtocol() int32  { return r.Evidence.WriterProtocol }
func (r *ReadinessEvidenceResolver) CanEnforce() bool       { return r.Evidence.CanEnforce }
func (r *ReadinessEvidenceResolver) Transports() []string   { return r.Evidence.Transports }
func (r *ReadinessEvidenceResolver) Guard() string          { return r.Evidence.Guard }
func (r *ReadinessEvidenceResolver) Paths() []string        { return r.Evidence.Paths }
func (r *ReadinessEvidenceResolver) PolicyRevision() string { return r.Evidence.PolicyRevision }
func (r *ReadinessEvidenceResolver) Floor() string          { return r.Evidence.Floor }
func (r *ReadinessEvidenceResolver) FloorCurrent() bool     { return r.Evidence.FloorCurrent }
func (r *ReadinessEvidenceResolver) VerdictsCurrent() bool  { return r.Evidence.VerdictsCurrent }

func (r *ReadinessEvidenceResolver) WriterFloorRaised() bool {
	return r.Evidence.WriterFloorRaised
}

type routeResolver struct{ evidence RouteEvidence }

func (r *routeResolver) Route() string   { return r.evidence.Route }
func (r *routeResolver) Subject() string { return r.evidence.Subject }
func (r *routeResolver) Excluded() bool  { return r.evidence.Excluded }

type routeComponentResolver struct{ evidence RouteComponentEvidence }

func (r *routeComponentResolver) Route() string { return r.evidence.Route }
func (r *routeComponentResolver) Part() string  { return r.evidence.Part }
func (r *routeComponentResolver) Generation() string {
	return strconv.FormatInt(r.evidence.Generation, 10)
}
func (r *routeComponentResolver) Digest() string {
	return base64.StdEncoding.EncodeToString(r.evidence.Digest)
}
func (r *routeComponentResolver) AdmissionGeneration() string {
	return strconv.FormatInt(r.evidence.AdmissionGeneration, 10)
}

func (r *ReadinessEvidenceResolver) RouteComponents() []*routeComponentResolver {
	out := make([]*routeComponentResolver, len(r.Evidence.RouteComponents))
	for i, e := range r.Evidence.RouteComponents {
		out[i] = &routeComponentResolver{e}
	}
	return out
}

func (r *ReadinessEvidenceResolver) Routes() []*routeResolver {
	out := make([]*routeResolver, len(r.Evidence.Routes))
	for i, e := range r.Evidence.Routes {
		out[i] = &routeResolver{e}
	}
	return out
}
