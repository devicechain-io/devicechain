// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Searchable stored-event history: a time range, event types and what the events were recorded
// against, over count-free pages. One device's tab passes its deviceToken; the tenant-wide page
// passes whichever device the viewer typed, or none.
//
// A member limited to some customers sees exactly what the server returns for them: the reads
// apply the caller's scope, so nothing here filters, hides or second-guesses a row.
import '@/i18n/lazy/devices';
import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { RefreshCw } from 'lucide-react';
import { formatTime } from '@/lib/utils';
import { useQuery } from '@/lib/hooks/use-query';
import { useDebouncedValue } from '@/lib/hooks/use-debounced-value';
import { listEvents } from '@/lib/api/event-management';
import {
  ANCHOR_TYPES,
  EVENT_HISTORY_PAGE_SIZE,
  EVENT_TYPES,
  RANGE_KEYS,
  narrowsBeyondTime,
  planEventSearch,
  type AnchorType,
  type RangeKey,
} from '@/lib/eventHistory';
import { EventTypeLabel, eventTypeLabelKey } from '@/components/EventTypeLabel';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { DateTimePicker } from '@/components/ui/date-time-field';
import { FormField } from '@/components/ui/form-field';
import { ToggleButton } from '@/components/ui/toggle-button';
import { SegmentedControl } from '@/components/ui/segmented-control';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import { Pagination } from '@/components/ui/pagination';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
} from '@/components/ui/data-table';

const RANGE_LABEL_KEYS: Record<RangeKey, string> = {
  '1h': 'eventHistoryRange1h',
  '24h': 'eventHistoryRange24h',
  '7d': 'eventHistoryRange7d',
  '30d': 'eventHistoryRange30d',
  all: 'eventHistoryRangeAll',
  custom: 'eventHistoryRangeCustom',
};

// 'any' is the segmented control's spelling of "no anchor filter": a radio cannot carry ''.
const ANCHOR_LABEL_KEYS: Record<AnchorType | 'any', string> = {
  any: 'eventHistoryAnchorAny',
  asset: 'eventHistoryAnchorAsset',
  area: 'eventHistoryAnchorArea',
  customer: 'eventHistoryAnchorCustomer',
  group: 'eventHistoryAnchorGroup',
};

export interface EventHistoryProps {
  /** Only this device's events. Omitted: every device the caller may read. */
  deviceToken?: string;
  /** Show a Device column (the tenant-wide view; one device's tab already says which). */
  showDevice?: boolean;
  defaultRange?: RangeKey;
}

export function EventHistory({ deviceToken, showDevice = false, defaultRange = 'all' }: EventHistoryProps) {
  const { t } = useTranslation('devices');
  const [range, setRange] = useState<RangeKey>(defaultRange);
  const [now, setNow] = useState(() => new Date());
  const [from, setFrom] = useState('');
  const [to, setTo] = useState('');
  const [fromInvalid, setFromInvalid] = useState(false);
  const [toInvalid, setToInvalid] = useState(false);
  const [eventTypes, setEventTypes] = useState<number[]>([]);
  const [anchorType, setAnchorType] = useState<AnchorType | ''>('');
  const [anchorInput, setAnchorInput] = useState('');
  const anchorToken = useDebouncedValue(anchorInput, 300);

  const filters = { deviceToken, range, now, from, to, eventTypes, anchorType, anchorToken };
  const plan = range === 'custom' && (fromInvalid || toInvalid)
    ? { problem: 'invalid' as const }
    : planEventSearch(filters);
  // Everything that defines WHICH history is shown. A change to any of it starts again at
  // page 1: page 3 of one search is not a page of another.
  const searchKey = JSON.stringify(plan);
  const [paging, setPaging] = useState({ key: searchKey, page: 1 });
  const pageNumber = paging.key === searchKey ? paging.page : 1;
  const setPage = (page: number) => setPaging({ key: searchKey, page });

  const { data, loading, error, refetch } = useQuery(
    () =>
      plan.search
        ? listEvents({ ...plan.search, pageNumber, pageSize: EVENT_HISTORY_PAGE_SIZE })
        : Promise.resolve(null),
    [searchKey, pageNumber],
    // Rows of another search are never shown under this one's filters.
    [searchKey],
  );

  const chooseRange = (next: RangeKey) => {
    setRange(next);
    setNow(new Date());
  };
  const refresh = () => {
    // A preset range is re-read up to this moment; a custom one names its own end.
    if (range === 'custom') refetch();
    else setNow(new Date());
  };
  const toggleType = (type: number) =>
    setEventTypes((current) =>
      current.includes(type) ? current.filter((x) => x !== type) : [...current, type],
    );

  const rangeOptions = RANGE_KEYS.map((key) => ({ value: key, label: t(RANGE_LABEL_KEYS[key]) }));
  const anchorOptions = (['any', ...ANCHOR_TYPES] as const).map((key) => ({
    value: key,
    label: t(ANCHOR_LABEL_KEYS[key]),
  }));

  const results = data?.results ?? [];
  const narrowed = narrowsBeyondTime(filters);

  let body: ReactNode;
  if (plan.problem) {
    body = (
      <p role="alert" className="text-sm text-destructive">
        {t('eventHistoryRangeProblem')}
      </p>
    );
  } else if (error) {
    body = <ErrorState description={error} onRetry={refetch} />;
  } else if (loading && !data) {
    body = <LoadingState description={t('loadingEvents')} />;
  } else if (results.length === 0 && pageNumber === 1) {
    body = (
      <EmptyState
        description={t(narrowed || range !== 'all' || !deviceToken ? 'eventHistoryNoMatches' : 'noEvents')}
      />
    );
  } else {
    body = (
      <>
        {results.length === 0 ? (
          // A later page can come back empty: events aged out, or the filters were narrowed
          // elsewhere, between one page and the next. Say so, and keep the way back.
          <p className="text-sm text-muted-foreground">{t('eventHistoryEmptyPage')}</p>
        ) : (
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('occurredColumn')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colType')}</DataTableHeaderCell>
              {showDevice && <DataTableHeaderCell>{t('eventHistoryDeviceColumn')}</DataTableHeaderCell>}
              <DataTableHeaderCell>{t('sourceColumn')}</DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {results.map((event) => (
                <DataTableRow key={event.id}>
                  <DataTableCell className="whitespace-nowrap text-muted-foreground" data-shot-mask>
                    {formatTime(event.occurredTime)}
                  </DataTableCell>
                  <DataTableCell className="text-foreground">
                    <EventTypeLabel eventType={event.eventType} />
                  </DataTableCell>
                  {showDevice && (
                    <DataTableCell className="font-mono text-xs">
                      <Link
                        to={`/devices/${encodeURIComponent(event.deviceToken)}?tab=events`}
                        className="text-primary hover:underline"
                      >
                        {event.deviceToken}
                      </Link>
                    </DataTableCell>
                  )}
                  <DataTableCell className="text-muted-foreground">{event.source}</DataTableCell>
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
        )}
        <Pagination
          pageNumber={pageNumber}
          pageSize={EVENT_HISTORY_PAGE_SIZE}
          pagination={{
            pageStart: data?.pagination.pageStart ?? null,
            pageEnd: data?.pagination.pageEnd ?? null,
            totalRecords: data?.pagination.totalRecords ?? null,
            hasMore: data?.pagination.hasMore ?? false,
          }}
          onPageChange={setPage}
        />
      </>
    );
  }

  return (
    <div className="space-y-3" data-testid="event-history">
      <div className="flex flex-wrap items-end gap-3">
        <SegmentedControl
          ariaLabel={t('eventHistoryRangeLabel')}
          options={rangeOptions}
          value={range}
          onValueChange={chooseRange}
          size="sm"
        />
        <Button variant="outline" size="sm" onClick={refresh}>
          <RefreshCw />
          {t('eventHistoryRefresh')}
        </Button>
      </div>
      {range === 'custom' && (
        <div className="flex flex-wrap items-end gap-3">
          <FormField label={t('eventHistoryFrom')}>
            <DateTimePicker className="h-9 w-64" value={from} onChange={setFrom} onInvalidChange={setFromInvalid} />
          </FormField>
          <FormField label={t('eventHistoryTo')}>
            <DateTimePicker className="h-9 w-64" value={to} onChange={setTo} onInvalidChange={setToInvalid} />
          </FormField>
        </div>
      )}
      <div className="flex flex-wrap gap-2" role="group" aria-label={t('eventHistoryTypesLabel')}>
        <ToggleButton
          pressed={eventTypes.length === 0}
          onClick={() => setEventTypes([])}
          className="rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Badge variant={eventTypes.length === 0 ? 'default' : 'outline'}>{t('eventHistoryAllTypes')}</Badge>
        </ToggleButton>
        {EVENT_TYPES.map((type) => (
          <ToggleButton
            key={type}
            pressed={eventTypes.includes(type)}
            onClick={() => toggleType(type)}
            className="rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Badge variant={eventTypes.includes(type) ? 'default' : 'outline'}>
              {t(`common:${eventTypeLabelKey(type)}`)}
            </Badge>
          </ToggleButton>
        ))}
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <SegmentedControl
          ariaLabel={t('eventHistoryAnchorLabel')}
          leading={<span className="px-1 text-xs text-muted-foreground">{t('eventHistoryAnchorLabel')}</span>}
          options={anchorOptions}
          value={anchorType || 'any'}
          onValueChange={(next) => setAnchorType(next === 'any' ? '' : next)}
          size="sm"
        />
        <Input
          className="h-9 w-64"
          aria-label={t('eventHistoryAnchorTokenPlaceholder')}
          placeholder={t('eventHistoryAnchorTokenPlaceholder')}
          disabled={anchorType === ''}
          value={anchorInput}
          onChange={(e) => setAnchorInput(e.target.value)}
        />
      </div>
      {body}
    </div>
  );
}
