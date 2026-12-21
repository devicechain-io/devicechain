// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { BoardRecording } from '@devicechain/dashboards';
import { useTranslation } from 'react-i18next';

import { formatRunDate } from './format';
import { Button } from './components/ui/controls';

// The permanent label. It renders in EVERY state (loading, error, playing, paused,
// seeking, ended) and sits outside the board's scroll area, so there is no moment at which
// the page shows recorded values without saying that they are a recording.
//
// Before the recording has loaded (or when it fails to) the date and run id are unknown, so
// only the fixed phrase shows; once it is parsed the date comes from its own header, never
// from the clock of the machine viewing it.
export function ReplayHeader({
  recording,
  provenanceOpen,
  onToggleProvenance,
}: {
  recording: BoardRecording | null;
  provenanceOpen: boolean;
  onToggleProvenance: () => void;
}) {
  const { t, i18n } = useTranslation();
  const label = recording
    ? t('replayLabel', { date: formatRunDate(recording, i18n.language), runId: recording.runId })
    : t('replayBadge');
  return (
    <header
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: 12,
        padding: '8px 16px',
        borderBottom: '1px solid hsl(var(--border))',
        flex: '0 0 auto',
      }}
    >
      <div data-testid="replay-label" style={{ flex: '1 1 auto', fontWeight: 600 }}>
        {label}
      </div>
      {recording && (
        <Button
          onClick={onToggleProvenance}
          aria-expanded={provenanceOpen}
        >
          {provenanceOpen ? t('provenanceHide') : t('provenanceShow')}
        </Button>
      )}
    </header>
  );
}
