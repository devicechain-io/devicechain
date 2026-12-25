// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import "errors"

// SQLState returns the first SQLSTATE in the error chain, or "" if none is present.
// Match the driver method so callers can also inspect wrapped application-defined states.
func SQLState(err error) string {
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		return state.SQLState()
	}
	return ""
}

// IsInvalidPassword reports invalid_password. A general authorization
// failure cannot prove that a retired password was rejected.
func IsInvalidPassword(err error) bool { return SQLState(err) == "28P01" }

// IsLockNotAvailable reports lock_not_available, including lock_timeout.
func IsLockNotAvailable(err error) bool { return SQLState(err) == "55P03" }

// IsStatementCanceled reports query_canceled, including statement_timeout.
func IsStatementCanceled(err error) bool { return SQLState(err) == "57014" }

// IsLockTableFull recognizes the out_of_memory state used for lock table
// exhaustion. Other allocation failures can report the same state.
func IsLockTableFull(err error) bool { return SQLState(err) == "53200" }

// IsTooManyConnections reports too_many_connections: the server, or the role's
// connection limit, has no slot left for a new session.
func IsTooManyConnections(err error) bool { return SQLState(err) == "53300" }

// IsDeadlock reports deadlock_detected.
func IsDeadlock(err error) bool { return SQLState(err) == "40P01" }

// IsSerializationFailure reports serialization_failure.
func IsSerializationFailure(err error) bool { return SQLState(err) == "40001" }

// IsIdleInTransactionTimeout reports idle_in_transaction_session_timeout.
func IsIdleInTransactionTimeout(err error) bool { return SQLState(err) == "25P03" }

// IsUndefinedTable reports undefined_table.
func IsUndefinedTable(err error) bool { return SQLState(err) == "42P01" }

// IsInsufficientPrivilege reports insufficient_privilege.
func IsInsufficientPrivilege(err error) bool { return SQLState(err) == "42501" }

// IsDuplicateSchema reports duplicate_schema.
func IsDuplicateSchema(err error) bool { return SQLState(err) == "42P06" }

// IsServerUnavailable reports admin_shutdown, crash_shutdown or cannot_connect_now.
func IsServerUnavailable(err error) bool {
	switch SQLState(err) {
	case "57P01", "57P02", "57P03":
		return true
	}
	return false
}

// IsLockContention includes lock timeouts, deadlocks and serialization failures.
// Callers choose which of these they can retry.
func IsLockContention(err error) bool {
	return IsLockNotAvailable(err) || IsDeadlock(err) || IsSerializationFailure(err)
}
