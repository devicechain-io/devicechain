// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	_ "embed"
	"errors"

	"github.com/devicechain-io/dc-device-management/evidenceexport"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
)

var errEvidenceExportUnavailable = errors.New("EVIDENCE_UNAVAILABLE")

// BulkChangeEvidenceExport is the advisory metadata of one bulk change's signed evidence. Its
// authorization is the download's own (evidenceexport.Service.authorize): a refused caller
// gets an error, a token that names no bulk change in the caller's tenant gets null, and an
// ineligible one gets ready=false with a stable code.
func (r *SchemaResolver) BulkChangeEvidenceExport(ctx context.Context, args struct{ Token string }) (*BulkChangeEvidenceExportResolver, error) {
	if r.EvidenceExport == nil {
		return nil, errEvidenceExportUnavailable
	}
	meta, err := r.EvidenceExport.Metadata(ctx, args.Token)
	if err != nil || meta == nil {
		return nil, err
	}
	return &BulkChangeEvidenceExportResolver{meta: meta}, nil
}

// BulkChangeEvidenceExportResolver resolves the BulkChangeEvidenceExport type.
type BulkChangeEvidenceExportResolver struct {
	meta *evidenceexport.Metadata
}

func (r *BulkChangeEvidenceExportResolver) Ready() bool { return r.meta.Code == nil }
func (r *BulkChangeEvidenceExportResolver) FormatVersions() []int32 {
	return []int32{bulkevidence.Version}
}
func (r *BulkChangeEvidenceExportResolver) EvidenceState() string  { return r.meta.EvidenceState }
func (r *BulkChangeEvidenceExportResolver) DownloadRoute() *string { return r.meta.DownloadRoute }
func (r *BulkChangeEvidenceExportResolver) Code() *string          { return r.meta.Code }

//go:embed admin_schema.graphql
var AdminSchemaContent string

// AdminResolver is the root resolver of device-management's ADMIN plane (/admin/graphql,
// identity tokens only). Each operation checks its own system-tier authority as well.
type AdminResolver struct {
	Evidence *evidenceexport.Operator
}

// BulkChangeEvidenceTrust publishes the instance's public evidence trust.
func (r *AdminResolver) BulkChangeEvidenceTrust(ctx context.Context) (*BulkChangeEvidenceTrustResolver, error) {
	issuer, doc, err := r.Evidence.Trust(ctx)
	if err != nil {
		return nil, err
	}
	return &BulkChangeEvidenceTrustResolver{issuer: issuer, document: string(doc)}, nil
}

// InitializeBulkChangeEvidenceIssuer creates the issuer, or returns the existing one.
func (r *AdminResolver) InitializeBulkChangeEvidenceIssuer(ctx context.Context) (string, error) {
	return r.Evidence.Initialize(ctx)
}

// BulkChangeEvidenceTrustResolver resolves the BulkChangeEvidenceTrust type.
type BulkChangeEvidenceTrustResolver struct {
	issuer, document string
}

func (r *BulkChangeEvidenceTrustResolver) IssuerId() string { return r.issuer }
func (r *BulkChangeEvidenceTrustResolver) Document() string { return r.document }
