// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
)

// The ORIGIN CLASS of a command, a batch and a campaign element (ADR-088 C1): how the effect
// arrived at the platform. Every row this build inserts carries one, and the stamp sites are a
// closed list (TestOriginClassWriteSites):
//
//	CreateCommand            control.FromClaims(claims, request.Cause != nil)
//	CreateCommandBatch       control.FromClaims(claims, false), on the batch and every command
//	RetryCommandBatch        the retrying caller's class, uncapped (a ruling: the caller holds
//	                         command:write and could issue the same batch as new)
//	a campaign's cycle       SCHEDULE on every element, its batch and that batch's commands
//	an approved proposal     OPTIMIZATION, never derived from the approver
//
// 🔴 IT IS RECORDED, NEVER ENFORCED, AND NO CALLER CAN SET IT. Nothing in this service reads it
// to decide anything; it is served, and an admission rule built later reads it.

// errMissingOriginClass is wrapped by every create-hook refusal. It is an internal error, not a
// RejectionCode: a row without a class is a defect in this build, never the caller's fault.
var errMissingOriginClass = errors.New("origin class missing")

// callerClaims is the verified token the request carries, nil when it carries none. A nil token
// derives OPTIMIZATION.
func callerClaims(ctx context.Context) *auth.Claims {
	claims, _ := auth.ClaimsFromContext(ctx)
	return claims
}

// originClassOf is the stored form of a class every stamp site writes.
func originClassOf(c control.Class) sql.NullString {
	return sql.NullString{String: string(c), Valid: true}
}

// requireOriginClass refuses a stored class that does not parse as a recorded one.
func requireOriginClass(table string, stored sql.NullString) error {
	if _, recorded := control.Parse(stored); !recorded {
		return fmt.Errorf("%w: refusing to insert a %s row with origin class %q (valid=%v)",
			errMissingOriginClass, table, stored.String, stored.Valid)
	}
	return nil
}

// BeforeCreate makes "every command is stamped" hold for an insert site added later: one that
// forgets the class fails loudly at its first insert instead of writing a NULL that reads as a
// previous-release row.
func (c *Command) BeforeCreate(*gorm.DB) error { return requireOriginClass("commands", c.OriginClass) }

// BeforeCreate: see Command.BeforeCreate.
func (b *CommandBatch) BeforeCreate(*gorm.DB) error {
	return requireOriginClass("command_batches", b.OriginClass)
}

// BeforeCreate: see Command.BeforeCreate.
func (e *CampaignElement) BeforeCreate(*gorm.DB) error {
	return requireOriginClass("campaign_elements", e.OriginClass)
}
