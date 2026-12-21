// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isForbiddenError } from '@devicechain/client';
import type { DashboardInventory, InventoryGroup, InventoryPage, InventoryRow, SlotDefinition } from '@devicechain/dashboards';
import { css, fontVar, useWidgetSelect, viewerLocale } from '@devicechain/widget-sdk';
import { useCallback, useEffect, useId, useMemo, useRef, useState, type CSSProperties } from 'react';

import { Button } from './controls/base';
import { Select } from './controls/select';
import { inventoryStrings } from './inventory-strings';

type Mode = 'devices' | 'assets' | 'groups';
type Cursor = string | number | null;
type PageReader<Row extends InventoryRow> = (cursor: Cursor, signal: AbortSignal) => Promise<InventoryPage<Row, Cursor>>;

const rowStyle: CSSProperties = { width: '100%', textAlign: 'start', overflowWrap: 'anywhere', minHeight: 34 };
const labelOf = (row: InventoryRow) => row.name?.trim() || row.token;

function Pages<Row extends InventoryRow>({ read, first = 1, label, selected, onPick }: {
  read: PageReader<Row>;
  first?: Cursor;
  label: string;
  selected?: string;
  onPick: (row: Row) => void;
}) {
  const text = inventoryStrings();
  const [cursors, setCursors] = useState<Cursor[]>([first]);
  const cursor = cursors[cursors.length - 1];
  const [attempt, setAttempt] = useState(0);
  const request = useMemo(() => ({ read, cursor, attempt }), [read, cursor, attempt]);
  const [result, setResult] = useState<{ request: typeof request; page?: InventoryPage<Row, Cursor>; error?: string }>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    void request.read(request.cursor, signal).then(
      (page) => { if (!signal.aborted) setResult({ request, page }); },
      (error: unknown) => {
        if (!signal.aborted) setResult({ request, error: isForbiddenError(error) ? 'denied' : 'failed' });
      },
    );
    return () => controller.abort();
  }, [request]);
  const current = result?.request === request ? result : undefined;
  const page = current?.page;
  const next = page?.next ?? null;
  const number = new Intl.NumberFormat(viewerLocale()).format(cursors.length);
  const id = useId();
  return (
    <section aria-labelledby={id} aria-busy={!current} style={{ minWidth: 0 }}>
      <h3 id={id} style={{ margin: '0 0 6px', fontSize: fontVar('sm'), overflowWrap: 'anywhere' }}>{label}</h3>
      {page && page.rows.length > 0 ? (
        <ul style={{ display: 'grid', gap: 4, listStyle: 'none', padding: 0, margin: 0 }}>
          {page.rows.map((row) => (
            <li key={row.token}>
              <Button aria-pressed={selected === undefined ? undefined : selected === row.token}
                style={selected === row.token ? { ...rowStyle, background: css('primary'), color: css('primary-foreground') } : rowStyle}
                onClick={() => onPick(row)}>{labelOf(row)}</Button>
            </li>
          ))}
        </ul>
      ) : (
        <p role="status" style={{ color: css('muted-foreground') }}>
          {!current ? text.loading : current.error === 'denied' ? text.denied : current.error ? text.failed : text.empty}
        </p>
      )}
      {current?.error === 'failed' && <Button onClick={() => setAttempt((a) => a + 1)}>{text.retry}</Button>}
      <div role="group" aria-label={label} style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 6, marginTop: 6 }}>
        <Button aria-disabled={cursors.length === 1} style={{ opacity: cursors.length === 1 ? 0.6 : undefined }}
          onClick={() => cursors.length > 1 && setCursors(cursors.slice(0, -1))}>
          {text.previous}
        </Button>
        <span aria-live="polite">{text.page(number)}</span>
        <Button aria-disabled={next === null} style={{ opacity: next === null ? 0.6 : undefined }}
          onClick={() => next !== null && setCursors([...cursors, next])}>
          {text.next}
        </Button>
      </div>
    </section>
  );
}

export function BoardInventory({ name, slot, source, selected, clear }: {
  name: string;
  slot: SlotDefinition;
  source: DashboardInventory;
  selected: string | undefined;
  clear: (slot: string) => void;
}) {
  const text = inventoryStrings();
  const select = useWidgetSelect();
  const [open, setOpen] = useState(false);
  const [opened, setOpened] = useState(false);
  const [mode, setMode] = useState<Mode>('devices');
  const [path, setPath] = useState<InventoryRow[]>([]);
  const [group, setGroup] = useState<InventoryGroup>();
  const [pick, setPick] = useState<InventoryRow>();
  const asset = path[path.length - 1];
  const id = useId();
  const depthButton = useRef<HTMLButtonElement>(null);
  const focusDepth = useRef(false);
  useEffect(() => {
    if (focusDepth.current) depthButton.current?.focus();
    focusDepth.current = false;
  }, [path]);

  const clearPick = () => {
    setPick(undefined);
    clear(name);
  };
  const type = slot.candidates?.deviceType;
  const readAssets = useCallback<PageReader<InventoryRow>>((page, signal) => source.assets(asset?.token ?? null, Number(page), signal), [source, asset]);
  const readGroups = useCallback<PageReader<InventoryGroup>>((page, signal) => source.groups(Number(page), signal), [source]);
  const readDevices = useCallback<PageReader<InventoryRow>>((cursor, signal) => {
    if (mode === 'assets' && asset) return source.assetDevices(asset.token, Number(cursor), type, signal);
    if (mode === 'groups' && group) return source.groupDevices(group, cursor === null ? null : String(cursor), type, signal);
    return source.devices(Number(cursor), type, signal);
  }, [source, mode, asset, group, type]);

  // Only an inventory pick made in the current context is marked in a filtered roster.
  const currentPick = pick?.token === selected ? pick : undefined;
  const roster = mode === 'devices' || (mode === 'assets' ? asset : group);
  return (
    <section style={{ fontSize: fontVar('sm'), color: css('foreground'), marginBlockEnd: 8, minWidth: 0 }}>
      <Button aria-expanded={open} aria-controls={id} onClick={() => { setOpened(true); setOpen(!open); }}>
        {text.inventory}
      </Button>
      <div id={id} hidden={!open} style={{ border: `1px solid ${css('border')}`, borderRadius: 6, marginTop: 6, padding: 8, background: css('card') }}>
        {opened && <>
          <Select aria-label={text.browse} value={mode} onValueChange={(value) => {
            if (asset || group) clearPick();
            setPath([]);
            setGroup(undefined);
            setMode(value as Mode);
          }} options={[
            { value: 'devices', label: text.allDevices }, { value: 'assets', label: text.assets }, { value: 'groups', label: text.groups },
          ]} />
          {currentPick && <p role="status" style={{ overflowWrap: 'anywhere' }}>{text.picked(labelOf(currentPick))}</p>}
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 17rem), 1fr))', gap: 12, marginTop: 8 }}>
            {mode === 'assets' && <div style={{ minWidth: 0 }}>
              <Button ref={depthButton} aria-disabled={!asset} style={{ opacity: asset ? undefined : 0.6 }} onClick={() => {
                if (!asset) return;
                clearPick();
                setPath(path.slice(0, -1));
              }}>{text.up}</Button>
              {asset && <p style={{ overflowWrap: 'anywhere' }}>{path.map(labelOf).join(' / ')}</p>}
              <Pages key={asset?.token ?? ''} read={readAssets} label={asset ? text.children : text.roots} onPick={(row) => {
                clearPick();
                focusDepth.current = true;
                setPath([...path, row]);
              }} />
            </div>}
            {mode === 'groups' && <Pages read={readGroups} label={text.groups} selected={group?.token ?? ''} onPick={(row) => {
              if (group?.token === row.token && group.version === row.version) return;
              clearPick();
              setGroup(row);
            }} />}
            {roster ? (
              <Pages key={JSON.stringify([mode, asset?.token, group?.token, group?.version, type])} read={readDevices}
                first={mode === 'groups' ? null : 1} label={text.devices}
                selected={(mode === 'devices' ? selected : currentPick?.token) ?? ''} onPick={(row) => {
                  setPick(row);
                  select?.({ slot: name, binding: { kind: 'device', deviceToken: row.token } });
                }} />
            ) : <p>{mode === 'assets' ? text.pickAsset : text.pickGroup}</p>}
          </div>
        </>}
      </div>
    </section>
  );
}
