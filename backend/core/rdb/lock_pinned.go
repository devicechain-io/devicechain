// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// LockPinned locks the row identified by a previously read uint primary key
// on the caller's scoped transaction. Callers must check any token or other
// mutable fields they relied on against the returned row before writing.
func LockPinned[T any](tx *gorm.DB, id uint, strength string) (*T, error) {
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return nil, gorm.ErrInvalidTransaction
	}
	// GORM emits the strength verbatim in the FOR clause.
	switch strength {
	case "SHARE", "UPDATE", "NO KEY UPDATE":
	default:
		return nil, fmt.Errorf("unsupported row lock strength %q", strength)
	}
	var row T
	if err := tx.Clauses(clause.Locking{Strength: strength}).First(&row, id).Error; err != nil {
		return nil, err
	}
	return &row, nil
}
