// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package config is the automation area's typed configuration. It is FIXED configuration (a mounted
// file, refused at startup when it holds a key this area does not define), not a dynamic setting.
package config

import (
	"github.com/devicechain-io/dc-microservice/config"
)

// AutomationConfiguration is the automation area's configuration. The area's skeleton reads
// nothing but its relational datastore; every setting the intent layer adds arrives with the slice
// that reads it, so a key accepted here is never a key nothing reads.
type AutomationConfiguration struct {
	RdbConfiguration config.MicroserviceDatastoreConfiguration
}
