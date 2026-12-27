// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/emailaddr"
)

// ErrEmailNotCanonical refuses storing an identity whose email is not already in canonical
// form: the store is the last line, so a caller that forgot emailaddr.Canonical fails loudly
// instead of creating a second spelling of an existing identity.
var ErrEmailNotCanonical = errors.New("identity email is not in canonical form")

// requireCanonicalEmail is the store's guard on every path that inserts an identity.
func requireCanonicalEmail(email string) error {
	c, err := emailaddr.Canonical(email)
	if err != nil {
		return err
	}
	if c != email {
		return fmt.Errorf("%w: %q", ErrEmailNotCanonical, email)
	}
	return nil
}
