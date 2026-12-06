// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/semantic/capability"
)

type profileCapabilityBindingInput struct {
	Capability  string
	Role        string
	EndpointKey string
	Unit        *string
}

func (r *SchemaResolver) SetDeviceProfileCapabilityBindings(ctx context.Context, args struct {
	Token            string
	ExpectedRevision int32
	Bindings         []profileCapabilityBindingInput
}) (*DeviceProfileResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	inputs := make([]model.ProfileCapabilityBindingInput, 0, len(args.Bindings))
	for _, in := range args.Bindings {
		inputs = append(inputs, model.ProfileCapabilityBindingInput{
			Capability:  in.Capability,
			Role:        capability.Role(strings.ToLower(in.Role)),
			EndpointKey: in.EndpointKey,
			Unit:        in.Unit,
		})
	}
	profile, err := r.GetApi(ctx).SetDeviceProfileCapabilityBindings(ctx, args.Token, args.ExpectedRevision, inputs)
	if err != nil {
		return nil, err
	}
	return &DeviceProfileResolver{M: *profile, S: r, C: ctx}, nil
}

func (r *DeviceProfileResolver) CapabilityBindingRevision() (int32, error) {
	draft, err := r.M.CapabilityDraft()
	return draft.Revision, err
}

func (r *DeviceProfileResolver) CapabilityBindings() ([]*ProfileCapabilityBindingResolver, error) {
	draft, err := r.M.CapabilityDraft()
	if err != nil {
		return nil, err
	}
	return profileCapabilityBindingResolvers(draft.Bindings), nil
}

func (r *DeviceProfileVersionResolver) CapabilityBindings() ([]*ProfileCapabilityBindingResolver, error) {
	bindings, err := model.PublishedCapabilityBindings(r.M.Snapshot)
	if err != nil {
		return nil, err
	}
	return profileCapabilityBindingResolvers(bindings), nil
}

func (r *SchemaResolver) DeviceCapabilityDiscovery(ctx context.Context, args struct {
	DeviceToken string
}) (*DeviceCapabilityDiscoveryResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	result, err := r.GetApi(ctx).DiscoverDeviceCapabilities(ctx, args.DeviceToken)
	if err != nil || result == nil {
		return nil, err
	}
	return &DeviceCapabilityDiscoveryResolver{m: result}, nil
}

type DeviceCapabilityDiscoveryResolver struct {
	m *model.DeviceCapabilityDiscovery
}

func (r *DeviceCapabilityDiscoveryResolver) ProfileToken() string {
	return r.m.ProfileToken
}
func (r *DeviceCapabilityDiscoveryResolver) ProfileVersion() int32 {
	return r.m.ProfileVersion
}
func (r *DeviceCapabilityDiscoveryResolver) CapabilityBindings() []*ProfileCapabilityBindingResolver {
	return profileCapabilityBindingResolvers(r.m.Bindings)
}

type ProfileCapabilityBindingResolver struct {
	m model.ProfileCapabilityBinding
}

func (r *ProfileCapabilityBindingResolver) CapabilityIRI() string {
	return r.m.CapabilityIRI
}
func (r *ProfileCapabilityBindingResolver) Role() string {
	return strings.ToUpper(string(r.m.Role))
}
func (r *ProfileCapabilityBindingResolver) EndpointKey() string {
	return r.m.EndpointKey
}
func (r *ProfileCapabilityBindingResolver) EndpointKind() string {
	return r.m.EndpointKind
}
func (r *ProfileCapabilityBindingResolver) ValueType() string {
	return r.m.ValueType
}
func (r *ProfileCapabilityBindingResolver) Unit() string {
	return r.m.Unit
}
func (r *ProfileCapabilityBindingResolver) PackID() string {
	return r.m.PackID
}
func (r *ProfileCapabilityBindingResolver) PackVersion() string {
	return r.m.PackVersion
}

func profileCapabilityBindingResolvers(bindings []model.ProfileCapabilityBinding) []*ProfileCapabilityBindingResolver {
	out := make([]*ProfileCapabilityBindingResolver, 0, len(bindings))
	for _, binding := range bindings {
		out = append(out, &ProfileCapabilityBindingResolver{m: binding})
	}
	return out
}
