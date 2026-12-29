// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Puts devices on the published plan. Each change is live at once, unlike the plan itself.
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AsyncCombobox } from '@/components/ui/async-combobox';
import { Button } from '@/components/ui/button';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { ToggleButton } from '@/components/ui/toggle-button';
import { placeDevice, readBuilding, unplaceDevice, type Building, type BuildingPlan, type FloorPicture, type Session, type WriteProblem } from '@/lib/api/buildings';
import { searchDevices } from '@/lib/api/pickers';
import { useQuery } from '@/lib/hooks/use-query';
import { recordName } from '@/lib/record-name';
import '@/i18n/lazy/buildings';
import { groundOf } from './floor-selection';
import { useDeviceNames } from './live';
import { PlanCanvas } from './PlanCanvas';
import { PlaceFields, isPlace, type OpenPlace } from './PointFields';
import { holds } from './rings';
import { mm } from './transform';
import { useFloorPicture } from './useFloorPicture';

export function PlaceDevices({ building, session }: { building: Building; session: Session }) {
  const { t } = useTranslation('buildings');
  const query = useQuery(() => readBuilding(building.token, session), [building.token, session]);
  const [fresh, setFresh] = useState<BuildingPlan>();
  const data = fresh ?? query.data;
  if (!data) return query.error ? <ErrorState description={query.error} onRetry={query.refetch} /> : <LoadingState />;
  if (typeof data === 'string') return <EmptyState description={t(data)} />;
  const picture = 'building' in data && groundOf(data.floors).picture;
  if (!('building' in data) || !picture) return <EmptyState description={t('publishFirst')} />;
  return <Placing plan={data} picture={picture} session={session} onChanged={setFresh} />;
}

const ANY_STEP = 'any';
const NEW_PLACE = { at: ['', ''] as OpenPlace, up: '1' };

/** Where the plan has a device, as the fields show it. */
function placeOf({ placements }: BuildingPlan, device: string) {
  const known = placements.find((p) => p.deviceToken === device)?.point;
  return known ? { at: [mm(known.x), mm(known.y)] as OpenPlace, up: String(known.z) } : NEW_PLACE;
}
const samePlace = (a: typeof NEW_PLACE, b: typeof NEW_PLACE) => a.at[0] === b.at[0] && a.at[1] === b.at[1] && a.up !== '' && Number(a.up) === Number(b.up);

function Placing({ plan, picture, session, onChanged }: { plan: BuildingPlan; picture: FloorPicture; session: Session; onChanged: (plan: BuildingPlan) => void }) {
  const { t } = useTranslation('buildings');
  const [device, setDevice] = useState('');
  const [{ at, up }, setPlace] = useState(NEW_PLACE);
  const [busy, setBusy] = useState(false);
  /** The plan shown here is from before a change, and the one after it could not be read. */
  const [stale, setStale] = useState(false);
  const [said, say] = useState<{ problem: WriteProblem } | { done: string } | null>(null);
  const shown = useFloorPicture(plan.building.token, picture.token, session);

  const names = useDeviceNames(plan, device);
  const nameOf = (token: string) => recordName({ token, name: names.get(token) });
  const rooms = groundOf(plan.floors).rooms.map((room) => ({ key: room.key, name: room.name, polygon: room.polygon.map(({ x, y }) => [x, y] as const) }));
  const room = isPlace(at) ? rooms.find((r) => holds(r.polygon, at)) : undefined;
  const placed = plan.placements.find((p) => p.deviceToken === device);
  const name = nameOf(device);

  function choose(token: string) {
    setDevice(token);
    setPlace(placeOf(plan, token));
    say(null);
  }
  async function change(write: Promise<{ problem?: WriteProblem }>, done: string) {
    setBusy(true);
    say(null);
    const { problem } = await write;
    if (!session.ownsSession()) return;
    // Whatever came of it, the next change needs the plan as it is now.
    await reread();
    say(problem ? { problem } : { done });
  }
  async function reread() {
    setBusy(true);
    const fresh = await readBuilding(plan.building.token, session).catch(() => null);
    if (!session.ownsSession()) return;
    const read = fresh && typeof fresh === 'object' && 'building' in fresh ? fresh : null;
    if (read) {
      // A place that is not the one shown before is shown first: nobody moves a device over a place they did not see.
      if (!samePlace(placeOf(read, device), placeOf(plan, device))) setPlace(placeOf(read, device));
      onChanged(read);
    }
    setStale(!read);
    setBusy(false);
  }
  const target = { building: plan.building.token, version: plan.building.publishedVersion!, expectedEpoch: plan.building.placementEpoch, deviceToken: device };

  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <PlanCanvas
        label={t('drawing')}
        picture={{ ...picture, url: typeof shown === 'object' ? shown.url : null }}
        lie={picture}
        rooms={rooms}
        snap={false}
        chosen={room?.key}
        marks={[
          ...plan.placements.flatMap((p) => (p.point && p.deviceToken !== device ? [{ key: p.deviceToken, label: nameOf(p.deviceToken), point: [p.point.x, p.point.y] as const }] : [])),
          ...(device && isPlace(at) ? [{ key: device, label: name, point: at, chosen: true }] : []),
        ]}
        onPoint={device && !busy ? (point) => setPlace({ at: point, up }) : undefined}
      />
      <div className="space-y-4 text-sm">
        <p className="text-muted-foreground">{t('placeHelp', { version: plan.building.publishedVersion })}</p>
        <FormField label={t('device')}>
          <AsyncCombobox value={device} onChange={choose} search={searchDevices} resolve={async (value) => ({ value, label: nameOf(value) })} disabled={busy} />
        </FormField>
        {device && (
          <>
            <fieldset disabled={busy} className="grid min-w-0 grid-cols-3 gap-2">
              <PlaceFields name={name} point={at} onChange={(next) => setPlace({ at: next, up })} />
              <NumberField aria-label={t('metres_2', { name })} value={up} min={0} step={ANY_STEP} emptyOnInvalid className="h-9" onValueChange={(next) => setPlace({ at, up: next })} />
              <span className="text-xs text-muted-foreground">{t('right')}</span><span className="text-xs text-muted-foreground">{t('ahead')}</span><span className="text-xs text-muted-foreground">{t('up')}</span>
            </fieldset>
            <p role="status">{room ? t('inRoom', { name: room.name }) : t(isPlace(at) ? 'inNoRoom' : 'choosePlace')}</p>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" loading={busy} disabled={busy || stale || !room || up === '' || (!!placed?.point && samePlace({ at, up }, placeOf(plan, device)))} onClick={() => {
                if (room && isPlace(at)) void change(placeDevice({ ...target, roomKey: room.key, point: { x: at[0], y: at[1], z: mm(Number(up)) } }, session), t('placed', { name, room: room.name }));
              }}>{t(placed?.roomKey ? 'moveHere' : 'placeHere')}</Button>
              {placed && <Button size="sm" variant="outline" disabled={busy || stale} onClick={() => void change(unplaceDevice(target, session), t('unplaced', { name }))}>{t('unplace')}</Button>}
            </div>
          </>
        )}
        {stale && <Notice role="alert" action={<Button size="sm" variant="outline" disabled={busy} onClick={() => { say(null); void reread(); }}>{t('common:retry')}</Button>}>{t('placeStale')}</Notice>}
        <div role="status">
          {said && ('done' in said ? <p>{said.done}</p> : <Notice>{t(said.problem.is === 'conflict' && !stale ? 'placeConflict' : said.problem.is === 'room' ? 'write_refused' : `write_${said.problem.is}`)}</Notice>)}
        </div>
        {plan.placements.length > 0 && (
          <ul aria-label={t('pins')} className="max-h-72 space-y-1 overflow-y-auto">
            {plan.placements.map((p) => (
              <li key={p.deviceToken}>
                <ToggleButton pressed={p.deviceToken === device} disabled={busy} onClick={() => choose(p.deviceToken)} className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-start hover:bg-accent max-sm:justify-between">
                  <span className="min-w-0 wrap-anywhere">{nameOf(p.deviceToken)}</span>
                  <span className="shrink-0 text-xs text-muted-foreground">{rooms.find((r) => r.key === p.roomKey)?.name ?? t('needsPlace')}</span>
                </ToggleButton>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}
