// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import '@/i18n/lazy/alarmMaintenance';
import { useState } from 'react';
import { Trash2 } from 'lucide-react';
import { useNavigate, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { PageShell } from '@/components/ui/page-shell';
import { PendingPage } from '@/components/ui/pending-page';
import { SectionPanel } from '@/components/ui/section-panel';
import { CopyToken } from '@/components/ui/copy-token';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { useToast } from '@/components/ui/toast';
import { errMessage } from '@/routes/common';
import { useConfirmedAction } from '@/lib/hooks/use-confirmed-action';
import { quotedRecord, recordName } from '@/lib/record-name';
import { useQuery } from '@/lib/hooks/use-query';
import { getWindow, listWindows, endWindow, deleteWindow, type MaintenanceWindow } from '@/lib/api/alarm-maintenance';
import { WindowForm } from './WindowForm';
import { isBroad } from './rules';

export default function WindowPage() {
  const { token } = useParams();
  return <WindowDetail key={token ?? 'new'} token={token} />;
}
function WindowDetail({ token }: { token?: string }) {
  const { t } = useTranslation('alarmMaintenance');
  const { claims } = useAuth();
  const read = hasAuthority(claims, 'alarm:read');
  const navigate = useNavigate();
  const confirmed = useConfirmedAction();
  const { toast } = useToast();
  const [ending, setEnding] = useState(false);
  const query = useQuery(async () => {
    if (!read) return null;
    return token ? getWindow(token) : (await listWindows({ pageNumber: 1, pageSize: 1 })) ? true : null;
  }, [token, read], [token, read]);
  const entity = typeof query.data === 'object' && query.data !== null ? query.data : undefined;
  const alarmWrite = hasAuthority(claims, 'alarm:write');
  // End only restores paging: alarm:write plus visibility. Delete needs what creating the window needed.
  const canEnd = alarmWrite;
  const canDelete = alarmWrite && (!entity || !isBroad(entity) || hasAuthority(claims, 'notification:write'));
  const end = async (window: MaintenanceWindow) => {
    setEnding(true);
    try { await endWindow(window.token); toast(t('ended', { name: recordName(window) })); query.refetch(); }
    catch (err) { toast(errMessage(err), 'error'); }
    finally { setEnding(false); }
  };
  const remove = (window: MaintenanceWindow) => confirmed(
    { title: t('delete'), description: t('deleteConfirm', { name: quotedRecord(window) }), confirmLabel: t('common:delete') },
    () => deleteWindow(window.token), t('deleted', { name: recordName(window) }), () => navigate('/alarm-maintenance'),
  );
  if (!query.data) return <PendingPage id={token ?? t('new')} query={query} />;
  return <PageShell title={entity?.name || token || t('new')} titleAdornment={entity?.name ? <CopyToken value={entity.token} /> : undefined}
    description={entity ? <Badge variant={entity.status === 'ACTIVE' ? 'warning' : 'secondary'}>{t(`status${entity.status}`)}</Badge> : undefined}
    action={entity ? <>
      <Button variant="outline" size="sm" loading={ending} disabled={!canEnd || !query.current || entity.status === 'ENDED'} onClick={() => end(entity)}>{t('end')}</Button>
      <Button variant="destructive" size="sm" disabled={!canDelete || !query.current} onClick={() => remove(entity)}><Trash2 size={14} /> {t('common:delete')}</Button>
    </> : undefined}>
    <SectionPanel><WindowForm entity={entity} onDone={saved => { if (!token) navigate(`/alarm-maintenance/${encodeURIComponent(saved)}`); else query.refetch(); }} /></SectionPanel>
  </PageShell>;
}
