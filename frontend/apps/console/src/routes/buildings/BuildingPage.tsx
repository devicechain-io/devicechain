// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One building: its floor as a drawing, and the same rooms and devices as text beside it.
import { useMemo, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { Pencil } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { CopyToken } from '@/components/ui/copy-token';
import { EmptyState } from '@/components/ui/empty-state';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { NotFoundState, PendingRecord } from '@/components/ui/pending-page';
import { SectionPanel } from '@/components/ui/section-panel';
import { ToggleButton } from '@/components/ui/toggle-button';
import { readBuilding, thisSession, type BuildingPlan, type Session } from '@/lib/api/buildings';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';
import { mayEditBuildings, mayReadBuildings } from './BuildingsPage';
import { MAX_READ, deviceState, useActiveAlarms, useReadings, useRefresh } from './live';
import { PlanView } from './PlanView';
import { RoomDeviceList } from './RoomDeviceList';
import type { PlanDevice, Selection } from './plan-device';
import { useFloorPicture } from './useFloorPicture';

export default function BuildingPage() {
  const { t } = useTranslation('buildings');
  const { token = '' } = useParams();
  const { claims } = useAuth();
  const session = useTenantSession();
  if (!mayReadBuildings(claims)) return <PageShell title={token}><EmptyState description={t('notAllowed')} /></PageShell>;
  return <Building key={`${session} ${token}`} token={token} />;
}

function Building({ token }: { token: string }) {
  const { t } = useTranslation('buildings');
  const { claims } = useAuth();
  const [session] = useState(thisSession);
  const query = useQuery(() => readBuilding(token, session), [token, session]);
  useRefresh(query.refetch);
  const { data } = query;
  const building = data && typeof data === 'object' ? ('building' in data ? data.building : data) : null;
  return (
    <PageShell
      title={building?.name ?? token}
      titleAdornment={<>{building && <CopyToken value={token} />}<Badge variant="secondary">{t('preview')}</Badge></>}
      action={building && mayEditBuildings(claims) && <Button variant="outline" asChild><Link to={`/buildings/${encodeURIComponent(token)}/edit`}><Pencil />{t('edit')}</Link></Button>}
      description={building?.publishedVersion ? t('version', { version: building.publishedVersion }) : undefined}
    >
      {typeof data === 'string' ? <EmptyState description={t(data)} />
        : !data ? (query.current === null ? <NotFoundState id={token} /> : <PendingRecord id={token} query={query} />)
          : 'building' in data ? <Floor plan={data} stale={query.refreshError !== null} session={session} />
            : <EmptyState description={t('noVersion')} />}
    </PageShell>
  );
}

function Floor({ plan, stale, session }: { plan: BuildingPlan; stale: boolean; session: Session }) {
  const { t } = useTranslation('buildings');
  const { claims } = useAuth();
  const [chosen, choose] = useState<Selection>({});
  const [pictureOn, setPictureOn] = useState(true);
  const { floor, positionWithheld } = plan;
  const picture = useFloorPicture(plan.building.token, floor.picture?.token, session);

  const mayReadState = hasAuthority(claims, 'state:read');
  const mayReadAlarms = hasAuthority(claims, 'alarm:read');
  const tokens = useMemo(() => plan.placements.map((p) => p.deviceToken).sort(), [plan]);
  const crowded = tokens.length > MAX_READ;
  const roomTokens = crowded ? plan.placements.filter((p) => p.roomKey !== null && p.roomKey === chosen.room).map((p) => p.deviceToken).sort() : tokens;
  const readings = useReadings(roomTokens, mayReadState, session);
  const alarms = useActiveAlarms(mayReadAlarms, session);

  const devices = useMemo<PlanDevice[]>(() => {
    const names = new Map(floor.rooms.flatMap((room) => room.devices.map((d) => [d.token, d.name] as const)));
    return plan.placements.map(({ deviceToken: token, roomKey, point }) => ({
      token, name: names.get(token) ?? null, room: roomKey, point,
      readings: readings.get(token), alarms: alarms.data?.of.get(token) ?? [],
      state: deviceState(alarms.data?.of.get(token), readings.get(token)),
    }));
  }, [plan, floor, readings, alarms.data]);

  return (
    <div className="space-y-4">
      {stale && <Notice role="status">{t('stale')}</Notice>}
      {positionWithheld && <Notice>{t('withheld')}</Notice>}
      {!mayReadState && <Notice>{t('noReadingRight')}</Notice>}
      {!mayReadAlarms ? <Notice>{t('noAlarmRight')}</Notice>
        : alarms.error ? <Notice role="status">{t('alarmsFailed')}</Notice>
          : alarms.data?.complete === false && <Notice role="status">{t('alarmsPartial')}</Notice>}
      {crowded && mayReadState && <Notice>{t('crowded', { count: MAX_READ })}</Notice>}
      <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_23rem]">
        <SectionPanel
          title={floor.name}
          action={floor.picture && picture !== 'failed' && (
            <ToggleButton pressed={pictureOn} onClick={() => setPictureOn((on) => !on)} className="rounded-full">
              <Badge variant={pictureOn ? 'default' : 'outline'}>{t('picture')}</Badge>
            </ToggleButton>
          )}
        >
          {floor.picture && picture === 'failed' && <Notice role="status" className="mb-3">{t('pictureFailed')}</Notice>}
          <PlanView
            rooms={floor.rooms}
            devices={devices}
            picture={floor.picture && typeof picture === 'object' && pictureOn ? { ...floor.picture, url: picture.url } : null}
            backdrop={floor.picture}
            chosen={chosen}
            onChoose={choose}
          />
        </SectionPanel>
        <RoomDeviceList rooms={floor.rooms} devices={devices} chosen={chosen} onChoose={choose} />
      </div>
    </div>
  );
}
