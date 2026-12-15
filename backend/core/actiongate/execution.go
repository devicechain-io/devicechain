// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package actiongate

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// ErrConcurrentApproval asks the approver to reload the proposal after a race.
var ErrConcurrentApproval = Refusal(CodeConcurrentApproval,
	"another decision on this proposal landed at the same time; reload it and try again", false)

// SetExecutionTimeouts bounds lock waits and statements in this transaction.
func SetExecutionTimeouts(tx *gorm.DB, lock, stmt time.Duration) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	// Zero disables the timeout in Postgres. Never truncate a bound to zero.
	if lock < time.Millisecond || stmt < time.Millisecond {
		return errors.New("execution timeouts must be at least one millisecond")
	}
	if err := tx.Exec("SELECT set_config('lock_timeout', ?, true)", fmt.Sprintf("%dms", lock.Milliseconds())).Error; err != nil {
		return err
	}
	return tx.Exec("SELECT set_config('statement_timeout', ?, true)", fmt.Sprintf("%dms", stmt.Milliseconds())).Error
}

// ExecutionLockError maps only a lock timeout to a concurrent approval refusal.
func ExecutionLockError(err error) error {
	if rdb.IsLockNotAvailable(err) {
		return ErrConcurrentApproval
	}
	return err
}

// ConnectionLost recognizes transport loss at the commit point. The batching
// predicate rdb.IsConnectionFailure also accepts context cancellation, deadlines
// and server errors, which alone do not establish a lost transport here.
func ConnectionLost(err error) bool {
	for _, cause := range []error{driver.ErrBadConn, io.EOF, io.ErrUnexpectedEOF, net.ErrClosed, syscall.ECONNRESET, syscall.EPIPE, pgconn.ErrConnClosed} {
		if errors.Is(err, cause) {
			return true
		}
	}
	return false
}
