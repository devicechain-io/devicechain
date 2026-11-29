// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config_test

import (
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
)

// config cannot import auth, so the areas that load a reduced document are restated there. They
// must be exactly the area-bound callers: an area-bound area left out would have no document it
// can load, and an area listed here that is not area-bound would be refused its own mint path.
func TestAreaDocumentAreasAreTheAreaBoundCallers(t *testing.T) {
	if got, want := config.AreaDocumentAreas(), auth.AreaBoundCallerNames(); !slices.Equal(got, want) {
		t.Errorf("config.AreaDocumentAreas() = %v, auth.AreaBoundCallerNames() = %v", got, want)
	}
}
