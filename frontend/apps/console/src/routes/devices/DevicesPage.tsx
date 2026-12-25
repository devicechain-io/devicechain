// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { listAll } from '@/lib/api/list-all';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Plus, Layers, Search, Upload, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/deviceEsim';
import { cn } from '@/lib/utils';
import { formatDate } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { ESIMFiltersUnavailable, getDeviceRows, listDevices, type DeviceESIMFilters as ESIMCriteria, type DeviceSearchResults } from '@/lib/api/device-management';
import { isoTime, type CsvColumn } from '@/lib/csv';
import { ExportCsvButton } from '@/components/ExportCsvButton';
import { getDeviceStates, listDeviceStates, PresenceFilterUnavailable, type PresenceFilter } from '@/lib/api/device-state';
import { presenceKind, type PresenceFacts } from '@/lib/presence';
import { ListFilters } from '@/components/ui/list-filters';
import { PageShell } from '@/components/ui/page-shell';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import { TypeCapsule, appearanceOf } from '@/components/TypeCapsule';
import { Pagination } from '@/components/ui/pagination';
import { useToast } from '@/components/ui/toast';
import { useReload } from '@/routes/common';
import { useAuth } from '@/auth/AuthProvider';
import { GraphQLRequestError, hasAuthority, isScoped } from '@devicechain/client';
import { getDeviceEarmarks, listProvisioningProfiles, type ProfileRef } from '@/lib/api/provisioning';
import { Combobox, type ComboboxOption } from '@/components/ui/combobox';
import { AsyncCombobox } from '@/components/ui/async-combobox';
import { Input } from '@/components/ui/input';
import { Select, SelectItem } from '@/components/ui/select';
import { resolveDeviceType, searchDeviceTypes } from '@/lib/api/pickers';
import { FormDrawer } from '@/components/registry';
import { DeviceForm } from '@/routes/devices/DeviceForm';
import { NEW_ALIAS_PARAM, NEW_TYPE_PARAM, rowFromParam } from '@/routes/devices/deviceAliases';
import { DeviceBulkForm } from '@/routes/devices/DeviceBulkForm';
import { DeviceImportForm } from '@/routes/devices/DeviceImportForm';
import { DeviceESIMFilters } from './DeviceESIMFilters';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableLink,
  DataTableRow,
  dataTableLinkedRow,
} from '@/components/ui/data-table';

const pageSize = 20;
// The URL parameters (and criteria fields) the provisioning filters ride on.
const REGISTERED_PARAM = 'provisioningProfile';
const EXPECTED_PARAM = 'expectedProvisioningProfile';
// The search box and the device-type filter ride the URL too, so a filtered list can be linked
// to and survives a reload.
const SEARCH_PARAM = 'q';
const TYPE_PARAM = 'type';
// The presence filter rides the URL too (the Home totals link to it). Presence is held by the
// device-state service and everything else here by device-management, so the two cannot be
// combined without a join across services: choosing one drops the other (see fetchPage).
const PRESENCE_PARAM = 'presence';
const PRESENCE_VALUES: readonly PresenceFilter[] = ['online', 'offline', 'disconnected'];
const SEARCH_DEBOUNCE_MS = 300;
const EXPORT_STEM = 'devices';
// The import maps columns and lists per-row outcomes, so its drawer is wider than a form's.
const IMPORT_DRAWER_WIDTH = 'sm:max-w-2xl';

type DeviceRow = DeviceSearchResults['results'][number];

// StatusDot shows a device's connectivity at a glance. It is handed the whole state
// row rather than its `active` flag, because the flag alone cannot tell a REPORTED
// disconnect from silence and the column now says which one it is. `undefined` means
// no state is known (no state:read authority, or the device has never reported) —
// rendered as a neutral dash so the list stays useful without it.
//
// 🔴 The inferred rendering is byte-identical to what shipped before the split: same
// dot, same muted text, same "Offline". Only the ASSERTED case gains new wording —
// nothing an operator already recognises moved, and the dot is deliberately NOT split
// as well, because a colour is not where a distinction this specific belongs. The
// detail view is where the difference is spelled out.
function StatusDot({ state }: { state: PresenceFacts | undefined }) {
  const { t } = useTranslation('devices');
  const kind = presenceKind(state);
  if (kind === 'unknown') return <span className="text-muted-foreground">—</span>;
  const online = kind === 'online';
  return (
    <span className="inline-flex items-center gap-1.5 text-sm" data-shot-mask>
      <span className={cn('inline-block size-2 rounded-full', online ? 'bg-success' : 'bg-muted-foreground/40')} />
      <span className={online ? 'text-foreground' : 'text-muted-foreground'}>
        {online ? t('online') : kind === 'disconnected' ? t('disconnected') : t('offline')}
      </span>
    </span>
  );
}

export default function DevicesPage() {
  const { t } = useTranslation('devices');
  const { toast } = useToast();
  const [pageNumber, setPageNumber] = useState(1);
  const [params, setParams] = useSearchParams();
  // An integration's unregistered list links here with the alias it saw (and the type it can
  // resolve), so the drawer opens ready to create that device.
  const aliasSeed = useMemo(() => rowFromParam(params.get(NEW_ALIAS_PARAM)), [params]);
  const [creating, setCreating] = useState(false);
  const createRequested = params.get('new') === '1';
  const setCreateOpen = (open: boolean) => {
    setCreating(open);
    if (!open && (createRequested || params.has(NEW_ALIAS_PARAM))) {
      const next = new URLSearchParams(params);
      next.delete('new');
      next.delete(NEW_ALIAS_PARAM);
      next.delete(NEW_TYPE_PARAM);
      setParams(next, { replace: true });
    }
  };
  const [bulkCreating, setBulkCreating] = useState(false);
  const [importing, setImporting] = useState(false);
  const [version, reload] = useReload();
  // Self-registration provenance is for members who may see the whole tenant: the server
  // refuses the profile fields to one limited to part of it, so a scoped member's page never
  // names them (no filter, no column, no extra request).
  const { claims } = useAuth();
  const scoped = isScoped(claims);
  // Creating, importing and bulk-creating are device:write, which the server refuses to a
  // member limited to part of the tenant whatever their role names.
  const canWrite = !scoped && hasAuthority(claims, 'device:write');
  const canReadESIM = hasAuthority(claims, 'device:read');
  const canReadIdentifiers = canReadESIM && hasAuthority(claims, 'device:esim:identifiers:read');
  // Exact identifiers live only in this mounted list and the GraphQL POST variables.
  const [esimCriteria, setESIMCriteria] = useState<ESIMCriteria>({});
  const [esimRevision, bumpESIMRevision] = useReload();
  const [esimReset, resetESIMForm] = useReload();
  useEffect(() => {
    if (!canReadIdentifiers) setESIMCriteria(({ hasEsim, esimProvider }) => ({ hasEsim, esimProvider }));
  }, [canReadIdentifiers]);
  const { hasEsim, esimProvider } = canReadESIM ? esimCriteria : {};
  const { eid, iccid } = canReadIdentifiers ? esimCriteria : {};
  const esimFiltered = hasEsim != null || !!esimProvider || !!eid || !!iccid;
  const provisioningProfile = scoped ? '' : (params.get(REGISTERED_PARAM) ?? '');
  const expectedProvisioningProfile = scoped ? '' : (params.get(EXPECTED_PARAM) ?? '');
  const nameContains = params.get(SEARCH_PARAM) ?? '';
  const deviceType = params.get(TYPE_PARAM) ?? '';
  const canReadState = hasAuthority(claims, 'state:read');
  const presenceParam = params.get(PRESENCE_PARAM);
  const presence = canReadState ? PRESENCE_VALUES.find((v) => v === presenceParam) ?? '' : '';
  const filtered = presence !== '' || esimFiltered ||
    provisioningProfile !== '' || expectedProvisioningProfile !== '' || nameContains.trim() !== '' || deviceType !== '';
  // The box types freely; the URL (and so the query) follows after a pause.
  const [searchText, setSearchText] = useState(nameContains);
  const latestParams = useRef(params);
  latestParams.current = params;
  useEffect(() => {
    if (searchText === nameContains) return;
    const timer = setTimeout(() => {
      setFilter(SEARCH_PARAM, searchText);
    }, SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [searchText]);
  // The URL changed from outside (back button, clear): the box follows it.
  useEffect(() => {
    setSearchText(nameContains);
  }, [nameContains]);
  const setFilter = (key: typeof REGISTERED_PARAM | typeof EXPECTED_PARAM | typeof SEARCH_PARAM | typeof TYPE_PARAM | typeof PRESENCE_PARAM, value: string) => {
    // The newest address, not the one this render closed over: the search box calls this after
    // its pause, by which time another filter may have been picked, and writing the older
    // parameters back would silently undo that pick.
    const next = new URLSearchParams(latestParams.current);
    // Presence and the device filters are exclusive: whichever is chosen last wins.
    if (key === PRESENCE_PARAM && value) {
      for (const other of [SEARCH_PARAM, TYPE_PARAM, REGISTERED_PARAM, EXPECTED_PARAM]) next.delete(other);
      setSearchText('');
      setESIMCriteria({});
      resetESIMForm();
      bumpESIMRevision();
    } else if (key !== PRESENCE_PARAM && value) {
      next.delete(PRESENCE_PARAM);
    }
    if (value) next.set(key, value);
    else next.delete(key);
    latestParams.current = next;
    setParams(next, { replace: true });
    setPageNumber(1);
  };
  const fetchPage = async (pageNumber: number, pageSize: number): Promise<DeviceSearchResults> => {
    if (presence) {
      // The page and its total come from device-state, which holds presence, so they are right at
      // every page; the device records are then read for just that page's tokens.
      try {
        const states = await listDeviceStates({ pageNumber, pageSize, presence });
        const byToken = new Map((await getDeviceRows(states.results.map((r) => r.deviceToken))).map((d) => [d.token, d]));
        const results = states.results.flatMap((r) => byToken.get(r.deviceToken) ?? []);
        return { results, pagination: states.pagination };
      } catch (err) {
        if (err instanceof PresenceFilterUnavailable) {
          throw new GraphQLRequestError(t('presenceFilterUnavailable'), 0);
        }
        throw err;
      }
    }
    try {
      return await listDevices({
        pageNumber,
        pageSize,
        nameContains: nameContains || undefined,
        deviceType: deviceType || undefined,
        provisioningProfile: provisioningProfile || undefined,
        expectedProvisioningProfile: expectedProvisioningProfile || undefined,
        esim: esimFiltered ? { hasEsim, esimProvider, eid, iccid } : undefined,
      });
    } catch (err) {
      if (err instanceof ESIMFiltersUnavailable) {
        throw new GraphQLRequestError(t('deviceEsim:filtersUnavailable'), 0);
      }
      if (eid || iccid) throw new GraphQLRequestError(t('deviceEsim:exactSearchFailed'), 0);
      throw err;
    }
  };
  const { data, loading, error, refetch } = useQuery(
    () => fetchPage(pageNumber, pageSize),
    [pageNumber, version, nameContains, deviceType, provisioningProfile, expectedProvisioningProfile, esimRevision, presence],
    [canReadESIM, canReadIdentifiers],
  );
  const { current: profileList, error: profilesError } = useQuery(
    () => (scoped ? Promise.resolve(null) : listAll(page => listProvisioningProfiles({ ...page }))),
    [scoped],
  );
  const profileOptions: ComboboxOption[] = (profileList?.results ?? []).map((p) => ({
    value: p.token,
    label: p.name || p.token,
    description: p.name ? p.token : undefined,
  }));

  // The export mirrors the list's columns (status is a live projection, so it is left out)
  // plus the type's token; timestamps are ISO-8601.
  const exportColumns: CsvColumn<DeviceRow>[] = [
    { header: t('common:colToken'), value: (d) => d.token },
    { header: t('common:colName'), value: (d) => d.name },
    { header: t('common:colType'), value: (d) => d.deviceType?.name },
    { header: t('exportColTypeToken'), value: (d) => d.deviceType?.token },
    { header: t('common:colDescription'), value: (d) => d.description },
    { header: t('common:colCreated'), value: (d) => isoTime(d.createdAt) },
  ];

  const results = data?.results ?? [];
  const tokens = results.map((d) => d.token);
  // Status is best-effort and loaded separately: if state:read is missing or no
  // state exists yet, this query just yields nothing and the list is unaffected.
  const { data: states } = useQuery(() => getDeviceStates(tokens), [tokens.join(',')]);
  const stateByToken = new Map((states ?? []).map((s) => [s.deviceToken, s]));
  // The profile each listed device is earmarked for, loaded separately for the same reason.
  const { data: earmarks } = useQuery(
    () => (scoped ? Promise.resolve<Record<string, ProfileRef>>({}) : getDeviceEarmarks(tokens)),
    [tokens.join(','), scoped],
  );
  const profileLabel = (token: string) => {
    const p = profileList?.results.find((r) => r.token === token);
    return p?.name || token;
  };

  return (
    <PageShell
      title={t('title')}
      description={t('description')}
      banner="devices"
      action={
        <div className="flex flex-wrap gap-2">
          <ExportCsvButton
            fileStem={EXPORT_STEM}
            columns={exportColumns}
            fetchPage={fetchPage}
            scopeKey={JSON.stringify([nameContains, deviceType, provisioningProfile, expectedProvisioningProfile, presence,
              esimRevision, canReadESIM, canReadIdentifiers])}
            disabled={esimFiltered && (loading || !!error)}
          />
          {canWrite && (
            <>
              <Button variant="outline" onClick={() => setImporting(true)} data-shot="device-import-button">
                <Upload size={16} /> {t('importDevices')}
              </Button>
              <Button variant="outline" onClick={() => setBulkCreating(true)} data-shot="device-bulk-button">
                <Layers size={16} /> {t('bulkCreate')}
              </Button>
              <Button onClick={() => setCreating(true)} data-shot="device-new-button">
                <Plus size={16} /> {t('newDevice')}
              </Button>
            </>
          )}
        </div>
      }
    >
      <FormDrawer
        shot="device-new"
        open={canWrite && (creating || createRequested || aliasSeed != null)}
        onOpenChange={setCreateOpen}
        title={t('newDevice')}
      >
        <DeviceForm
          offerEarmark={!scoped}
          offerAliases={!scoped}
          initialAliases={aliasSeed ? [aliasSeed] : undefined}
          initialTypeToken={params.get(NEW_TYPE_PARAM) ?? undefined}
          onDone={(m) => {
            toast(m);
            setCreateOpen(false);
            reload();
          }}
        />
      </FormDrawer>
      <FormDrawer shot="device-bulk" open={bulkCreating} onOpenChange={setBulkCreating} title={t('bulkCreateTitle')}>
        <DeviceBulkForm
          onDone={(m) => {
            toast(m);
            setBulkCreating(false);
            reload();
          }}
        />
      </FormDrawer>
      <FormDrawer
        shot="device-import"
        open={importing}
        onOpenChange={setImporting}
        title={t('importTitle')}
        contentClassName={IMPORT_DRAWER_WIDTH}
      >
        <DeviceImportForm
          onDone={(m) => {
            toast(m);
            setImporting(false);
            reload();
          }}
        />
      </FormDrawer>
      {presence && <p className="mb-2 text-xs text-muted-foreground">{t('presenceFilterAlone')}</p>}
      <div className="mb-4 flex flex-wrap items-end gap-4 max-sm:gap-2" data-shot="device-filters">
        <div className="w-64 max-sm:min-w-0 max-sm:flex-[1_1_9rem]">
          <label htmlFor="dev-search" className="mb-1 block text-xs font-medium text-muted-foreground">
            {t('searchLabel')}
          </label>
          <div className="relative">
            <Search size={14} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" />
            <Input
              id="dev-search"
              type="search"
              className="pl-9"
              value={searchText}
              onChange={(e) => setSearchText(e.target.value)}
              placeholder={t('searchPlaceholder')}
            />
          </div>
        </div>
        <ListFilters values={[presence, deviceType, provisioningProfile, expectedProvisioningProfile, hasEsim, esimProvider, eid, iccid]}>
          {canReadState && (
            <div className="w-48">
              <label htmlFor="dev-filter-presence" className="mb-1 block text-xs font-medium text-muted-foreground">
                {t('filterPresence')}
              </label>
              <Select
                id="dev-filter-presence"
                value={presence}
                onChange={(v) => setFilter(PRESENCE_PARAM, v)}
                placeholder={t('filterAnyPresence')}
              >
                <SelectItem value="">{t('filterAnyPresence')}</SelectItem>
                <SelectItem value="online">{t('online')}</SelectItem>
                <SelectItem value="offline">{t('offline')}</SelectItem>
                <SelectItem value="disconnected">{t('disconnected')}</SelectItem>
              </Select>
            </div>
          )}
          <div className="w-64">
            <label htmlFor="dev-filter-type" className="mb-1 block text-xs font-medium text-muted-foreground">
              {t('filterDeviceType')}
            </label>
            <AsyncCombobox
              id="dev-filter-type"
              value={deviceType}
              onChange={(v) => setFilter(TYPE_PARAM, v)}
              search={searchDeviceTypes}
              resolve={resolveDeviceType}
              placeholder={t('filterAnyType')}
            />
          </div>
          {!scoped && profilesError && <p role="alert" className="text-sm text-destructive">{profilesError}</p>}
          {!scoped && profileOptions.length > 0 && (
            <>
              <div className="w-64">
                <label htmlFor="dev-filter-registered" className="mb-1 block text-xs font-medium text-muted-foreground">
                  {t('filterRegisteredBy')}
                </label>
                <Combobox
                  id="dev-filter-registered"
                  value={provisioningProfile}
                  onChange={(v) => setFilter(REGISTERED_PARAM, v)}
                  options={profileOptions}
                  placeholder={t('filterAnyProfile')}
                />
              </div>
              <div className="w-64">
                <label htmlFor="dev-filter-expected" className="mb-1 block text-xs font-medium text-muted-foreground">
                  {t('filterExpectedProfile')}
                </label>
                <Combobox
                  id="dev-filter-expected"
                  value={expectedProvisioningProfile}
                  onChange={(v) => setFilter(EXPECTED_PARAM, v)}
                  options={profileOptions}
                  placeholder={t('filterAnyProfile')}
                />
              </div>
            </>
          )}
          {canReadESIM && <DeviceESIMFilters key={`${canReadIdentifiers}:${esimReset}`}
            canReadIdentifiers={canReadIdentifiers}
            onApply={(criteria) => {
              if (Object.values(criteria).some((v) => v != null && v !== '') && presence) {
                const next = new URLSearchParams(latestParams.current);
                next.delete(PRESENCE_PARAM);
                latestParams.current = next;
                setParams(next, { replace: true });
              }
              setESIMCriteria(criteria);
              bumpESIMRevision();
              setPageNumber(1);
            }} />}
          {filtered && (
            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                setParams(new URLSearchParams(), { replace: true });
                setESIMCriteria({});
                resetESIMForm();
                bumpESIMRevision();
                setPageNumber(1);
              }}
            >
              <X size={14} /> {t('filterClear')}
            </Button>
          )}
        </ListFilters>
      </div>
      {loading ? (
        <LoadingState description={t('loading')} />
      ) : error ? (
        <ErrorState description={error} onRetry={refetch} />
      ) : results.length === 0 ? (
        <EmptyState description={t('empty')} onClearFilters={filtered ? () => setParams({}, { replace: true }) : undefined} create={{ label: t('newDevice'), onClick: () => setCreating(true) }} />
      ) : (
        <>
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('common:colStatus')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colToken')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colName')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colType')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colDescription')}</DataTableHeaderCell>
              {!scoped && <DataTableHeaderCell>{t('colProvisioning')}</DataTableHeaderCell>}
              <DataTableHeaderCell>{t('common:colCreated')}</DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {results.map((device) => (
                <DataTableRow key={device.id} {...dataTableLinkedRow}>
                  <DataTableCell>
                    <StatusDot state={stateByToken.get(device.token)} />
                  </DataTableCell>
                  <DataTableCell>
                    <DataTableLink to={`/devices/${encodeURIComponent(device.token)}`} className="font-mono text-xs text-foreground">
                      {device.token}
                    </DataTableLink>
                  </DataTableCell>
                  <DataTableCell className="font-medium text-foreground">
                    <span className="inline-flex items-center gap-2">
                      {device.name || '—'}
                      {!device.enabled && <Badge variant="warning">{t('deviceDisabledBadge')}</Badge>}
                    </span>
                  </DataTableCell>
                  <DataTableCell>
                    <TypeCapsule appearance={appearanceOf(device.deviceType)} />
                  </DataTableCell>
                  <DataTableCell className="max-w-xs truncate text-muted-foreground">
                    {device.description || '—'}
                  </DataTableCell>
                  {!scoped && (
                    <DataTableCell data-shot-mask>
                      <ProvisioningCell
                        registeredBy={provisioningProfile ? profileLabel(provisioningProfile) : null}
                        expected={
                          earmarks?.[device.token]
                            ? earmarks[device.token].name || earmarks[device.token].token
                            : null
                        }
                      />
                    </DataTableCell>
                  )}
                  <DataTableCell className="text-muted-foreground">
                    {formatDate(device.createdAt)}
                  </DataTableCell>
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
          <Pagination
            pageNumber={pageNumber}
            pageSize={pageSize}
            pagination={data!.pagination}
            onPageChange={setPageNumber}
            className="mt-4"
          />
        </>
      )}
    </PageShell>
  );
}

// What the list can say about a device's self-registration without a query per row. The
// earmark is loaded for the whole page; the profile that REGISTERED the device is known only
// when the list is filtered by it (every row then holds a credential that profile issued), so
// the unfiltered list does not claim a provenance it has not read. The device's page has both.
function ProvisioningCell({ registeredBy, expected }: { registeredBy: string | null; expected: string | null }) {
  const { t } = useTranslation('devices');
  if (!registeredBy && !expected) return <span className="text-muted-foreground">—</span>;
  return (
    <span className="flex flex-col gap-0.5 text-xs">
      {registeredBy && <span className="text-foreground">{t('provisionedBy', { profile: registeredBy })}</span>}
      {expected && <span className="text-muted-foreground">{t('expectedProfile', { profile: expected })}</span>}
    </span>
  );
}
