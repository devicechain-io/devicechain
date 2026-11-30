// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
)

// Every profile's instance document, as dcctl composes it, reduces to a runtime document that an
// area-bound area loads (decode, defaults and Validate) and a migrate document that carries the
// database credential. core has no profile fixtures; the profiles are rendered here, so the
// allow-list cannot omit a key the loader needs without some profile going red.
func TestEveryProfileReducesToALoadableAreaDocument(t *testing.T) {
	t.Parallel()
	ch := chartForTest(t)
	for i, p := range renderProfiles {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			_, doc, err := releaseValues(t.Context(), ch, p.st(profileInstance(i)), nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, area := range config.AreaDocumentAreas() {
				// Control: the profile's own document is refused, so the load below is the
				// reducer's doing.
				refused, err := config.CheckAreaDocument(doc, area, config.PurposeRuntime)
				if err != nil {
					t.Fatal(err)
				}
				if len(refused) == 0 {
					t.Errorf("%s: the instance document passes the runtime check unreduced", area)
				}

				runtime, err := config.AreaDocument(doc, area, config.PurposeRuntime)
				if err != nil {
					t.Fatalf("%s: %v", area, err)
				}
				cfg, err := config.AreaBoundInstanceConfiguration(runtime, area, config.PurposeRuntime)
				if err != nil {
					t.Fatalf("%s: the reduced document does not load: %v", area, err)
				}
				full := &config.InstanceConfiguration{}
				if err := json.Unmarshal(doc, full); err != nil {
					t.Fatal(err)
				}
				if cfg.Infrastructure.Nats.Hostname != full.Infrastructure.Nats.Hostname ||
					cfg.Infrastructure.Nats.Tls != full.Infrastructure.Nats.Tls ||
					cfg.Infrastructure.UserManagement != full.Infrastructure.UserManagement {
					t.Errorf("%s: the reduced document lost an endpoint the area needs", area)
				}

				migrate, err := config.AreaDocument(doc, area, config.PurposeMigrate)
				if err != nil {
					t.Fatalf("%s: %v", area, err)
				}
				if refused, err := config.CheckAreaDocument(migrate, area, config.PurposeMigrate); err != nil || len(refused) != 0 {
					t.Errorf("%s: the migrate document is refused: %v %v", area, refused, err)
				}
				var m config.InstanceConfiguration
				if err := json.Unmarshal(migrate, &m); err != nil {
					t.Fatal(err)
				}
				// The whole database configuration, credential included where the profile's
				// document carries one. A profile state here has no live credential, so the
				// credential itself is pinned by the core tests.
				if len(full.Persistence.Rdb.Configuration) == 0 {
					t.Fatalf("%s: the profile's document has no database configuration", area)
				}
				if !reflect.DeepEqual(m.Persistence.Rdb, full.Persistence.Rdb) {
					t.Errorf("%s: the migrate document's database configuration differs from the instance's", area)
				}
			}
		})
	}
}
