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
import { placeDevice, readBuilding, unplaceDevice, type Building, type BuildingPlan, type Session, type WriteProblem } from '@/lib/api/buildings';
import { searchDevices } from '@/lib/api/pickers';
import { useQuery } from '@/lib/hooks/use-query';
import { recordName } from '@/lib/record-name';
import '@/i18n/lazy/buildings';
import { FloorPicker } from './FloorPicker';
import { byElevation, groundOf } from './floor-selection';
import { useDeviceNames } from './live';
import { PlanCanvas } from './PlanCanvas';
import { PlaceFields, isPlace, type OpenPlace } from './PointFields';
import { holds } from './rings';
import { mm } from './transform';
import { useFloorPicture } from './useFloorPicture';

/** `start` is the floor to begin on, when the live plan has it. */
export function PlaceDevices({ building, session, start }: { building: Building; session: Session; start: string }) {
  const { t } = useTranslation('buildings');
  const query = useQuery(() => readBuilding(building.token, session), [building.token, session]);
  const [fresh, setFresh] = useState<BuildingPlan>();
  const data = fresh ?? query.data;
  if (!data) return query.error ? <ErrorState description={query.error} onRetry={query.refetch} /> : <LoadingState />;
  if (typeof data === 'string') return <EmptyState description={t(data)} />;
  if (!('building' in data) || data.floors.some((floor) => !floor.picture)) return <EmptyState description={t('publishFirst')} />;
  return <Placing plan={data} start={start} session={session} onChanged={setFresh} />;
}

const ANY_STEP = 'any';
const NOWHERE: OpenPlace = ['', ''];

/** A place is on a floor: the same numbers upstairs are another place. */
interface Place {
  floor: string;
  at: OpenPlace;
  up: string;
}

/** Where the plan has a device, as the fields show it. One without a place starts on the floor that is shown. */
function placeOf({ placements }: BuildingPlan, device: string, shown: string): Place {
  const known = placements.find((p) => p.deviceToken === device);
  return known?.point && known.floorKey !== null ? { floor: known.floorKey, at: [mm(known.point.x), mm(known.point.y)], up: String(known.point.z) } : { floor: shown, at: NOWHERE, up: '1' };
}
const samePlace = (a: Place, b: Place) => a.floor === b.floor && a.at[0] === b.at[0] && a.at[1] === b.at[1] && a.up !== '' && Number(a.up) === Number(b.up);

function Placing({ plan, start, session, onChanged }: { plan: BuildingPlan; start: string; session: Session; onChanged: (plan: BuildingPlan) => void }) {
  const { t } = useTranslation('buildings');
  const [device, setDevice] = useState('');
  const floors = byElevation(plan.floors);
  const several = floors.length > 1;
  const [shownFloor, setShownFloor] = useState(start);
  const floor = floors.find(({ key }) => key === shownFloor) ?? groundOf(floors);
  /** By floor: where the chosen device would go. What was entered stays while someone looks at another floor. */
  const [entered, setEntered] = useState<Readonly<Record<string, Place>>>({});
  const place = entered[floor.key] ?? { floor: floor.key, at: NOWHERE, up: '1' };
  const { at, up } = place;
  const setPlace = (next: Place) => setEntered((all) => ({ ...all, [next.floor]: next }));
  /** Shows this place alone: whatever else was entered is over. */
  const startAt = (next: Place) => { setEntered({ [next.floor]: next }); setShownFloor(next.floor); };
  const picture = floor.picture!;
  const [busy, setBusy] = useState(false);
  /** The plan shown here is from before a change, and the one after it could not be read. */
  const [stale, setStale] = useState(false);
  const [said, say] = useState<{ problem: WriteProblem } | { done: string } | null>(null);
  const shown = useFloorPicture(plan.building.token, picture.token, session);

  const names = useDeviceNames(plan, device);
  const nameOf = (token: string) => recordName({ token, name: names.get(token) });
  const rooms = floor.rooms.map((room) => ({ key: room.key, name: room.name, polygon: room.polygon.map(({ x, y }) => [x, y] as const) }));
  const room = isPlace(at) ? rooms.find((r) => holds(r.polygon, at)) : undefined;
  const placed = plan.placements.find((p) => p.deviceToken === device);
  const name = nameOf(device);

  function choose(token: string) {
    setDevice(token);
    startAt(placeOf(plan, token, floor.key));
    say(null);
  }
  /** On another floor the device has no place yet: it is set there anew, never taken over from below or above. */
  function showFloor(key: string) {
    const known = placeOf(plan, device, key);
    if (!entered[key]) setPlace(known.floor === key ? known : { floor: key, at: NOWHERE, up });
    setShownFloor(key);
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
      // Nor over to another floor: a place on a floor that is gone would be one on the floor that is shown instead.
      const now = placeOf(read, device, read.floors.some(({ key }) => key === floor.key) ? floor.key : groundOf(read.floors).key);
      if (!samePlace(now, placeOf(plan, device, floor.key))) startAt(now);
      onChanged(read);
    }
    setStale(!read);
    setBusy(false);
  }
  const target = { building: plan.building.token, version: plan.building.publishedVersion!, expectedEpoch: plan.building.placementEpoch, deviceToken: device };

  const nameOfPlace = ({ floorKey, roomKey }: BuildingPlan['placements'][number]) => {
    const on = floors.find(({ key }) => key === floorKey);
    const inside = on?.rooms.find(({ key }) => key === roomKey)?.name;
    return !inside ? t('needsPlace') : several ? `${inside}, ${on!.name}` : inside;
  };

  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <div>
        {several && <fieldset disabled={busy} className="min-w-0"><FloorPicker floors={floors} value={floor.key} onChange={showFloor} /></fieldset>}
        <PlanCanvas
          key={floor.key}
          label={t('drawing')}
          picture={{ ...picture, url: typeof shown === 'object' ? shown.url : null }}
          lie={picture}
          rooms={rooms}
          snap={false}
          chosen={room?.key}
          marks={[
            ...plan.placements.flatMap((p) => (p.point && p.floorKey === floor.key && p.deviceToken !== device ? [{ key: p.deviceToken, label: nameOf(p.deviceToken), point: [p.point.x, p.point.y] as const }] : [])),
            ...(device && isPlace(at) ? [{ key: device, label: name, point: at, chosen: true }] : []),
          ]}
          onPoint={device && !busy ? (point) => setPlace({ ...place, at: point }) : undefined}
        />
      </div>
      <div className="space-y-4 text-sm">
        <p className="text-muted-foreground">{t('placeHelp', { version: plan.building.publishedVersion })}</p>
        <FormField label={t('device')}>
          <AsyncCombobox value={device} onChange={choose} search={searchDevices} resolve={async (value) => ({ value, label: nameOf(value) })} disabled={busy} />
        </FormField>
        {device && (
          <>
            <fieldset disabled={busy} className="grid min-w-0 grid-cols-3 gap-2">
              <PlaceFields name={name} point={at} onChange={(next) => setPlace({ ...place, at: next })} />
              <NumberField aria-label={t('metres_2', { name })} value={up} min={0} step={ANY_STEP} emptyOnInvalid className="h-9" onValueChange={(next) => setPlace({ ...place, up: next })} />
              <span className="text-xs text-muted-foreground">{t('right')}</span><span className="text-xs text-muted-foreground">{t('ahead')}</span><span className="text-xs text-muted-foreground">{t('up')}</span>
            </fieldset>
            <p role="status">{room ? t('inRoom', { name: room.name }) : t(isPlace(at) ? 'inNoRoom' : 'choosePlace')}</p>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" loading={busy} disabled={busy || stale || !room || up === '' || (!!placed?.point && samePlace(place, placeOf(plan, device, floor.key)))} onClick={() => {
                if (room && isPlace(at)) void change(placeDevice({ ...target, roomKey: room.key, point: { x: at[0], y: at[1], z: mm(Number(up)) } }, session), t('placed', { name, room: room.name }));
              }}>{t(placed?.roomKey ? 'moveHere' : 'placeHere')}</Button>
              {placed && <Button size="sm" variant="outline" disabled={busy || stale} onClick={() => void change(unplaceDevice(target, session), t('unplaced', { name }))}>{t('unplace')}</Button>}
            </div>
          </>
        )}
        {stale && <Notice role="alert" action={<Button size="sm" variant="outline" disabled={busy} onClick={() => { say(null); void reread(); }}>{t('common:retry')}</Button>}>{t('placeStale')}</Notice>}
        <div role="status">
          {said && ('done' in said ? <p>{said.done}</p> : <Notice>{said.problem.is === 'invalid' ? t('write_invalid', { reason: said.problem.reason }) : t(said.problem.is === 'conflict' && !stale ? 'placeConflict' : said.problem.is === 'room' ? 'write_refused' : `write_${said.problem.is}`)}</Notice>)}
        </div>
        {plan.placements.length > 0 && (
          <ul aria-label={t('pins')} className="max-h-72 space-y-1 overflow-y-auto">
            {plan.placements.map((p) => (
              <li key={p.deviceToken}>
                <ToggleButton pressed={p.deviceToken === device} disabled={busy} onClick={() => choose(p.deviceToken)} className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-start hover:bg-accent max-sm:justify-between">
                  <span className="min-w-0 wrap-anywhere">{nameOf(p.deviceToken)}</span>
                  <span className="shrink-0 text-xs text-muted-foreground">{nameOfPlace(p)}</span>
                </ToggleButton>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}
