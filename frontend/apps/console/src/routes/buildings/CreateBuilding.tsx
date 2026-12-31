// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { IdField } from '@/components/ui/id-field';
import { Input } from '@/components/ui/input';
import { createBuilding, thisSession } from '@/lib/api/buildings';
import { listLocalFrames } from '@/lib/api/local-frames';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';
import { newPlan } from './plan-document';

/** A name, an ID and where the building stands. Everything else is drawn in the editor. */
export function CreateBuilding() {
  const { t } = useTranslation('buildings');
  const navigate = useNavigate();
  const [session] = useState(thisSession);
  const frames = useQuery(() => listLocalFrames({ pageNumber: 1, pageSize: 1000 }), []);
  const known = frames.data?.results ?? [];
  const [name, setName] = useState('');
  const [token, setToken] = useState('');
  const [chosen, setChosen] = useState('');
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState('');
  const frame = known.find((f) => f.token === chosen);

  async function create() {
    if (!frame) return;
    setBusy(true);
    setFailed('');
    const { problem } = await createBuilding({ token: token.trim(), name: name.trim(), document: JSON.stringify(newPlan(frame, t('groundFloor'))) }, session);
    if (!session.ownsSession()) return;
    if (!problem) return navigate(`/buildings/${encodeURIComponent(token.trim())}/edit`);
    setBusy(false);
    setFailed(problem.is === 'invalid' ? t('write_invalid', { reason: problem.reason }) : t(problem.is === 'conflict' ? 'frameMoved' : problem.is === 'refused' ? 'createRefused' : problem.is === 'unknown' ? 'createUnknown' : problem.is === 'upgrading' || problem.is === 'off' || problem.is === 'forbidden' ? `write_${problem.is}` : 'write_refused'));
    if (problem.is === 'conflict') frames.refetch();
  }

  return (
    <div className="space-y-4">
      {(failed || frames.error) && <ErrorBanner message={failed || frames.error!} />}
      <FormField label={t('name')} htmlFor="building-name"><Input id="building-name" value={name} maxLength={128} onChange={(event) => setName(event.target.value)} /></FormField>
      <IdField id="building-token" entityType="building" value={token} onChange={setToken} seed={name} />
      <FormField label={t('frame')} description={frames.data && known.length === 0 ? t('noFrames') : t('frameHelp')}>
        <Combobox value={chosen} onChange={setChosen} allowClear={false}
          options={known.map((f) => ({ value: f.token, label: f.name || f.token, description: f.name ? f.token : undefined }))} />
      </FormField>
      {frames.data && known.length === 0 && <Link to="/local-frames" className="text-sm font-medium text-primary underline-offset-4 hover:underline">{t('openFrames')}</Link>}
      <Button loading={busy} disabled={busy || !frame || !name.trim() || !token.trim()} onClick={() => void create()}>{t('createNow')}</Button>
    </div>
  );
}
