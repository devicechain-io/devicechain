// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"fmt"

	"gorm.io/gorm"
)

const (
	relayLeases      = `"device-state".projection_affinity_relay_leases`
	relayWindows     = `"device-state".projection_affinity_relay_progress`
	relayDisposition = `"device-state".projection_affinity_source_dispositions`
)

type relayStore struct {
	db    *gorm.DB
	owner string
}

// Every transaction holds the source lock through commit. A second transaction
// confirms the saved window before publishing. The SQL clock governs takeover.
func (s relayStore) transact(ctx context.Context, physical string, run func(relayTx) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked bool
		err := tx.Raw(`SELECT pg_try_advisory_xact_lock(hashtextextended(current_database()::text || '/device-state/relay/' || ?, 0))`,
			physical).Scan(&locked).Error
		if err != nil {
			return err
		}
		if !locked {
			return ErrRelayBusy
		}
		result := tx.Exec(`INSERT INTO `+relayLeases+` AS old (source_stream, owner_id, generation, expires_at)
			VALUES (?, ?, 1, clock_timestamp() + interval '30 seconds')
			ON CONFLICT (source_stream) DO UPDATE SET owner_id = EXCLUDED.owner_id,
			generation = old.generation + CASE WHEN old.owner_id = EXCLUDED.owner_id AND
				old.expires_at > clock_timestamp() THEN 0 ELSE 1 END,
			expires_at = clock_timestamp() + interval '30 seconds', updated_at = clock_timestamp()
			WHERE old.owner_id = EXCLUDED.owner_id OR old.expires_at IS NULL OR old.expires_at <= clock_timestamp()`,
			physical, s.owner)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRelayBusy
		}
		return run(sqlRelayTx{tx})
	})
}

type sqlRelayTx struct{ db *gorm.DB }

func (t sqlRelayTx) progress(physical, identity string) (relayProgress, error) {
	var rows []relayProgress
	if err := t.db.Raw(`SELECT source_stream, window_first_seq, window_last_seq, committed_seq FROM `+
		relayWindows+` WHERE split_part(source_stream, '@', 1) = ?`, physical).Scan(&rows).Error; err != nil {
		return relayProgress{}, err
	}
	if len(rows) == 0 {
		return relayProgress{}, nil
	}
	if len(rows) != 1 || rows[0].Source != identity {
		return relayProgress{}, fmt.Errorf("%w: source stream %s was replaced", ErrRelayGap, physical)
	}
	return rows[0], nil
}

func (t sqlRelayTx) reserve(identity string, seq uint64) error {
	return t.db.Exec(`INSERT INTO `+relayWindows+` (source_stream, window_first_seq, window_last_seq, committed_seq)
		VALUES (?, ?, ?, 0) ON CONFLICT (source_stream) DO UPDATE SET window_first_seq = EXCLUDED.window_first_seq,
		window_last_seq = EXCLUDED.window_last_seq, updated_at = clock_timestamp()`, identity, seq, seq).Error
}

func (t sqlRelayTx) dispose(member RelayMember, tenant, reason string) error {
	return t.db.Exec(`INSERT INTO `+relayDisposition+` (source_stream, source_seq, member_index, tenant_id, disposition)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (source_stream, source_seq, member_index) DO NOTHING`,
		member.Source, member.Seq, member.Index, tenant, reason).Error
}

func (t sqlRelayTx) commit(identity string, seq uint64) error {
	result := t.db.Exec(`UPDATE `+relayWindows+` SET committed_seq = ?, updated_at = clock_timestamp()
		WHERE source_stream = ? AND window_first_seq = ? AND window_last_seq = ? AND committed_seq = ?`,
		seq, identity, seq, seq, seq-1)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("%w: failed to commit %s/%d", ErrRelayGap, identity, seq)
	}
	return nil
}
