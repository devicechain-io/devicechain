// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import "time"

const (
	// IssuerDownloadWindow bounds admission through the last response write.
	IssuerDownloadWindow = 2 * time.Minute
	// IssuerDownloadDrainWindow includes both ends of the issuer clock allowance.
	IssuerDownloadDrainWindow = IssuerDownloadWindow + 2*OwnerClockSkew
	// DownloadWorkPrefix distinguishes bounded HTTP work from publish tickets.
	DownloadWorkPrefix = "download:"
)
