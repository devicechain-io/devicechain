// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Changes the plan of a building: its picture, then the rooms over it.
import { useEffect, useState } from 'react';
import { useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority, type DecodedClaims } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { Badge } from '@/components/ui/badge';
import { CopyToken } from '@/components/ui/copy-token';
import { EmptyState } from '@/components/ui/empty-state';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { NotFoundState, PendingRecord } from '@/components/ui/pending-page';
import { SectionPanel } from '@/components/ui/section-panel';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { readEditor, thisSession, type Session } from '@/lib/api/buildings';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';
import { mayReadBuildings } from './BuildingsPage';
import { PictureImport } from './PictureImport';
import { RoomTracer } from './RoomTracer';
import { NO_PICTURE_YET, isDirty, keepWork, keptWork, lieOf, parsePlan, withFloor, type PlanWork } from './plan-document';
import { useFloorPicture } from './useFloorPicture';

export const mayEditBuildings = (claims: DecodedClaims | null) => mayReadBuildings(claims) && hasAuthority(claims, 'device:write');
export const mayReadPlaces = (claims: DecodedClaims | null) => hasAuthority(claims, 'location:installed:read') || hasAuthority(claims, 'location:read');

export default function BuildingEditorPage() {
  const { t } = useTranslation('buildings');
  const { token = '' } = useParams();
  const { claims } = useAuth();
  const session = useTenantSession();
  if (!mayEditBuildings(claims)) return <PageShell title={token}><EmptyState description={t('notEditable')} /></PageShell>;
  return <Loader key={`${session} ${token}`} token={token} />;
}

function Loader({ token }: { token: string }) {
  const { t } = useTranslation('buildings');
  const [session] = useState(thisSession);
  const [before] = useState(() => keptWork(token));
  const query = useQuery(async () => (before ? null : readEditor(token, session)), [token, session]);
  const { data } = query;
  if (before) return <Editor session={session} start={before} />;
  if (data && typeof data === 'object') {
    const plan = parsePlan(data.draft);
    if (plan) return <Editor session={session} start={{ building: data.building, plan, saved: plan }} />;
  }
  return (
    <PageShell title={token}>
      {typeof data === 'string' ? <EmptyState description={t(data)} />
        : data ? <EmptyState description={t('newerPlan')} />
          : query.current === null ? <NotFoundState id={token} /> : <PendingRecord id={token} query={query} />}
    </PageShell>
  );
}

function Editor({ session, start }: { session: Session; start: PlanWork }) {
  const { t } = useTranslation('buildings');
  const { claims } = useAuth();
  const [work, setWork] = useState(start);
  const { building, plan } = work;
  const [floor] = plan.floors;
  const dirty = isDirty(work);
  useEffect(() => keepWork(session, dirty ? work : null), [session, work, dirty]);
  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [dirty]);

  const hasPicture = floor.backdrop.pictureToken !== NO_PICTURE_YET;
  const mayLook = mayReadPlaces(claims);
  const shown = useFloorPicture(building.token, mayLook && hasPicture ? floor.backdrop.pictureToken : undefined, session);
  const picture = { url: typeof shown === 'object' ? shown.url : null, widthPx: floor.backdrop.widthPx, heightPx: floor.backdrop.heightPx };

  return (
    <PageShell
      title={building.name}
      titleAdornment={<><CopyToken value={building.token} /><Badge variant="secondary">{t('preview')}</Badge></>}
      description={t(dirty ? 'unsaved' : 'allSaved')}
    >
      {!mayLook && <Notice>{t('pictureHidden')}</Notice>}
      {shown === 'failed' && <Notice role="status">{t('pictureFailed')}</Notice>}
      <Tabs defaultValue={hasPicture ? 'rooms' : 'picture'}>
        <TabsList>
          <TabsTrigger value="picture">{t('tabPicture')}</TabsTrigger>
          <TabsTrigger value="rooms" disabled={!hasPicture}>{t('rooms')}</TabsTrigger>
        </TabsList>
        <TabsContent value="picture">
          <SectionPanel title={t('picture')}>
            <PictureImport building={building.token} session={session} replaces={hasPicture} onStored={(stored) => setWork((now) => ({ ...now, picture: stored }))} />
          </SectionPanel>
        </TabsContent>
        <TabsContent value="rooms">
          <RoomTracer picture={picture} lie={lieOf(floor)} rooms={floor.rooms} onChange={(rooms) => setWork((now) => ({ ...now, plan: withFloor(now.plan, { rooms }) }))} />
        </TabsContent>
      </Tabs>
    </PageShell>
  );
}
