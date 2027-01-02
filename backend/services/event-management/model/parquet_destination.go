// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"
)

type ParquetTarget struct {
	Endpoint string
	Region   string
	Bucket   string
}

type ParquetDestination struct {
	TenantId         string `gorm:"primaryKey;size:128"`
	Incarnation      time.Time
	DestinationID    string
	ParquetTarget    `gorm:"embedded"`
	Prefix           string
	Generation       int64
	CredentialRef    string
	ProbedGeneration int64
	ProbedAt         *time.Time
}
