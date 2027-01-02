// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import {
  DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow,
} from '@/components/ui/data-table';
import { ErrorBanner } from '@/components/ui/error-banner';
import { LoadingState } from '@/components/ui/loading-state';
import { listGateCrossings, type GateCrossing } from '@/lib/api/event-processing';
import type { GeoFence } from '@/lib/api/geofences';
import { formatNumber } from '@/lib/format';
import { errMessage } from '@/routes/common';
import { formatInstant, formatLap, sincePrevious } from './crossings';
import { BOX_3D } from './geometry';
import '@/i18n/lazy/entities';

// Passages are kept for 90 days, so this span holds every one of them.
const KEPT_MS = 90 * 24 * 3600 * 1000;
const NONE = '—';

/** The passages through one gate, newest first, with the time since the device's previous one. */
export function CrossingsPanel({ entity }: { entity: GeoFence }) {
  const { t } = useTranslation(['entities', 'common']);
  const isGate = entity.kind === BOX_3D;
  const [rows, setRows] = useState<GateCrossing[] | null>(null);
  const [cursor, setCursor] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // One span for every page: a cursor belongs to the span it was made for.
  const [span, setSpan] = useState(newSpan);

  const load = async (over: Span, after: string | null) => {
    setBusy(true);
    setError(null);
    try {
      const page = await listGateCrossings({ gateToken: entity.token, ...over, after });
      setSpan(over);
      setRows((old) => (after ? [...(old ?? []), ...page.crossings] : page.crossings));
      setCursor(page.hasMore ? (page.endCursor ?? null) : null);
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };
  useEffect(() => {
    if (isGate) void load(span, null);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once; the panel is keyed on its fence.
  }, []);

  if (!isGate) return <p className="text-sm text-muted-foreground">{t('entities:geofenceCrossingsNotGate')}</p>;
  if (rows === null && !error) return <LoadingState description={t('common:loading')} />;
  const laps = sincePrevious(rows ?? []);

  return (
    <div className="space-y-3">
      {error && <ErrorBanner message={error} />}
      <div className="flex items-start justify-between gap-3">
        <p className="text-sm text-muted-foreground">{t('entities:geofenceCrossingsHelp')}</p>
        <Button size="sm" variant="outline" loading={busy} disabled={busy} onClick={() => load(newSpan(), null)}>
          {t('entities:geofenceCrossingsRefresh')}
        </Button>
      </div>
      {rows?.length === 0 && <p className="text-sm">{t('entities:geofenceCrossingsNone')}</p>}
      {rows != null && rows.length > 0 && (
        <DataTable>
          <DataTableHead>
            <DataTableHeaderCell>{t('entities:geofenceCrossingsAt')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('entities:geofenceCrossingsDevice')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('entities:geofenceCrossingsDirection')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('entities:geofenceCrossingsSince')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('entities:geofenceCrossingsSpeed')}</DataTableHeaderCell>
          </DataTableHead>
          <DataTableBody>
            {rows.map((c, i) => {
              const lap = laps[i];
              return (
                <DataTableRow key={`${c.crossedAt} ${c.deviceToken} ${c.direction}`}>
                  <DataTableCell className="tabular-nums">{formatInstant(c.crossedAt)}</DataTableCell>
                  <DataTableCell>
                    <Link to={`/devices/${encodeURIComponent(c.deviceToken)}`} className="text-primary hover:underline">
                      {c.deviceToken}
                    </Link>
                  </DataTableCell>
                  <DataTableCell>
                    {c.direction === 'FORWARD' ? t('entities:geofenceCrossingsForward') : t('entities:geofenceCrossingsReverse')}
                  </DataTableCell>
                  <DataTableCell className="tabular-nums">{lap === null ? NONE : formatLap(lap)}</DataTableCell>
                  <DataTableCell className="tabular-nums">
                    {t('entities:geofenceCrossingsSpeedValue', { speed: formatNumber(Math.round(c.speed * 10) / 10) })}
                  </DataTableCell>
                </DataTableRow>
              );
            })}
          </DataTableBody>
        </DataTable>
      )}
      {cursor && (
        <Button size="sm" variant="outline" disabled={busy} onClick={() => load(span, cursor)}>
          {t('entities:geofenceCrossingsOlder')}
        </Button>
      )}
    </div>
  );
}

interface Span {
  startTime: string;
  endTime: string;
}

function newSpan(): Span {
  const now = Date.now();
  return { startTime: new Date(now - KEPT_MS).toISOString(), endTime: new Date(now).toISOString() };
}
