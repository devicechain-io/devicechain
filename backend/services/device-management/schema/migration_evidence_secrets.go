// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import "github.com/devicechain-io/dc-microservice/secrets"

// EvidenceSecretsID appends the existing dual-scope secret store. Tenant purge
// recognizes tenant_id and leaves the instance sentinel untouched.
const EvidenceSecretsID = "20270210000000"

var _ = MigrationChain.Register(secrets.NewSecretStoreSchemaAt(EvidenceSecretsID))
