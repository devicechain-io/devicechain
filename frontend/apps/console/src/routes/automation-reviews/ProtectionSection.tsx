// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { NumberField } from '@/components/ui/number-field';
import '@/i18n/lazy/automationReview';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { hasAuthority, isScoped } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { getAutomationReviewPolicy, setAutomationReviewPolicy, listAutomationReviewBreakGlass } from '@/lib/api/automation-reviews';
import { useQuery } from '@/lib/hooks/use-query';
import { formatTime } from '@/lib/utils';
import { useReload } from '@/routes/common';
import { StepUpPrompt } from '@/routes/approvals/shared';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { SectionPanel } from '@/components/ui/section-panel';
import { ErrorState } from '@/components/ui/error-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { PolicyChangeReview, SettingsSummary, policyNotice, protectionPath, useReviewAction, type Settings } from './PolicyChangeReview';

const ANY_STEP = 'any';
export function ProtectionSection({ profileToken }: { profileToken: string }) {
  const { t } = useTranslation('automationReview');
  const { claims } = useAuth();
  const write = hasAuthority(claims, 'device:write') && !isScoped(claims);
  const [revision, reload] = useReload();
  const { current: policy, error, refetch } = useQuery(() => getAutomationReviewPolicy(profileToken), [profileToken, revision]);
  const { current: records, error: recordError, refetch: refetchRecords } = useQuery(() => listAutomationReviewBreakGlass(profileToken), [profileToken, revision]);
  const [editing, setEditing] = useState(false);
  const [settings, setSettings] = useState<Settings | null>(null);
  const action = useReviewAction();
  const [message, setMessage] = useState('');
  const { busy, failure } = action;
  const save = () => action.run(async () => {
    if (!settings) return;
    const result = await setAutomationReviewPolicy(profileToken, settings);
    if (!result?.policy) throw new Error(t('noResult'));
    setMessage(result.applied ? t('policyApplied') : policyNotice(t, result.policy)); setEditing(false);
    reload();
  });
  return <SectionPanel title={t('protection')}>
    {error && <ErrorState description={error} onRetry={refetch} />}{failure && <ErrorBanner message={failure} />}
    {message && <p role="status">{message}</p>}
    {action.stepUp && <StepUpPrompt path={protectionPath(profileToken)} />}
    {policy && <div className="space-y-3">
      <p>{t(policy.effective.required ? 'protected' : 'notProtected')}</p>
      <SettingsSummary settings={policy.effective} />
      <p>{t('policyRevision', { revision: policy.revision })} · {policy.updatedBy} · {formatTime(policy.updatedAt)}</p>
      {write && <Button disabled={busy} onClick={() => { setSettings({ ...policy.effective }); setEditing(true); }}>{t('editProtection')}</Button>}
      {write && editing && settings && <form className="space-y-3" onSubmit={e => { e.preventDefault(); void save(); }}>
        <CheckboxField label={t('requireReview')} checked={settings.required} onChange={(checked) => setSettings({ ...settings, required: checked })} />
        <label className="block">{t('requiredApprovals')}<NumberField min={1} max={2} required value={settings.requiredApprovals}
          onValueChange={(raw) => setSettings({ ...settings, requiredApprovals: Number(raw) })} /></label>
        <CheckboxField label={t('allowSelfApproval')} checked={settings.allowSelfApproval} onChange={(checked) => setSettings({ ...settings, allowSelfApproval: checked })} />
        <label className="block">{t('approvalHours')}<NumberField min={0.25} max={168} step={ANY_STEP} required value={settings.approvalTtlSeconds / 3600}
          onValueChange={(raw) => setSettings({ ...settings, approvalTtlSeconds: Math.round(Number(raw) * 3600) })} /></label>
        <label className="block">{t('factorMinutes')}<NumberField min={1} max={60} step={ANY_STEP} required value={settings.stepUpMaxAgeSeconds / 60}
          onValueChange={(raw) => setSettings({ ...settings, stepUpMaxAgeSeconds: Math.round(Number(raw) * 60) })} /></label>
        <Button type="submit" disabled={busy}>{t('saveProtection')}</Button>
        <Button type="button" variant="outline" disabled={busy} onClick={() => setEditing(false)}>{t('cancel')}</Button>
      </form>}
      {policy.pendingChange?.state === 'PENDING' && <div className="rounded-md border p-3">
        <PolicyChangeReview policy={policy} onDone={text => { setMessage(text); reload(); }} />
      </div>}
    </div>}
    <h3 className="mt-4 font-medium">{t('breakGlassRecord')}</h3>
    {recordError && <ErrorState description={recordError} onRetry={refetchRecords} />}
    {records && !records.length && <p>{t('noBreakGlass')}</p>}
    <ul>{records?.slice(0, 10).map((r, i) => <li key={i} className="border-b py-2">
      {t(r.action)} · {r.target} · {r.reason} · {r.actor} · {formatTime(r.at)}
    </li>)}</ul>
  </SectionPanel>;
}
