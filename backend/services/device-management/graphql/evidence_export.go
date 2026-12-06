// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-device-management/evidenceexport"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
)

func (r *SchemaResolver) BulkChangeEvidenceExport(ctx context.Context, args struct{ Token string }) (*evidenceExportResolver, error) {
	meta, err := r.EvidenceExport.Metadata(ctx, args.Token)
	if err != nil || meta == nil {
		return nil, err
	}
	return &evidenceExportResolver{meta: meta}, nil
}

type evidenceExportResolver struct {
	meta *evidenceexport.Metadata
}

func (r *evidenceExportResolver) Ready() bool             { return r.meta.Code == nil }
func (r *evidenceExportResolver) FormatVersions() []int32 { return []int32{bulkevidence.Version} }
func (r *evidenceExportResolver) EvidenceState() string   { return r.meta.EvidenceState }
func (r *evidenceExportResolver) DownloadRoute() *string  { return r.meta.DownloadRoute }
func (r *evidenceExportResolver) Code() *string           { return r.meta.Code }
