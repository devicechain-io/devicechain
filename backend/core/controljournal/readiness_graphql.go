// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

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

type routeResolver struct{ evidence RouteEvidence }

func (r *routeResolver) Route() string   { return r.evidence.Route }
func (r *routeResolver) Subject() string { return r.evidence.Subject }
func (r *routeResolver) Excluded() bool  { return r.evidence.Excluded }
func (r *ReadinessEvidenceResolver) Routes() []*routeResolver {
	out := make([]*routeResolver, len(r.Evidence.Routes))
	for i, e := range r.Evidence.Routes {
		out[i] = &routeResolver{e}
	}
	return out
}
