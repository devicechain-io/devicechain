// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"database/sql"
	"reflect"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/control"
)

// withOriginClass is the ONE helper every test fixture that inserts a Command, CommandBatch or
// CampaignElement directly goes through: the create hooks refuse a row with no origin class, and
// a fixture is not a stamp site. It stamps MANUAL on each such row (or slice of rows) that does
// not already carry a class, and passes anything else through unchanged. A fixture that is ABOUT
// the class sets it itself, or (for a NULL row) inserts with SkipHooks.
func withOriginClass[T any](v T) T {
	stampFixtureOriginClass(reflect.ValueOf(v))
	return v
}

func stampFixtureOriginClass(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			stampFixtureOriginClass(v.Elem())
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			stampFixtureOriginClass(v.Index(i))
		}
	case reflect.Struct:
		switch v.Type() {
		case reflect.TypeOf(model.Command{}), reflect.TypeOf(model.CommandBatch{}), reflect.TypeOf(model.CampaignElement{}):
			f := v.FieldByName("OriginClass")
			if f.CanSet() && !f.Interface().(sql.NullString).Valid {
				f.Set(reflect.ValueOf(sql.NullString{String: string(control.ClassManual), Valid: true}))
			}
		}
	}
}
