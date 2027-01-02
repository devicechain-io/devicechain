// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/assistant';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { useToast } from '@/components/ui/toast';
import { getAssistantStatus, setAssistantEnabled } from '@/lib/api/assistant-status';
import { AREA, useAreaPresent } from '@/lib/capabilities';
import { useQuery } from '@/lib/hooks/use-query';
import { errMessage, useReload } from '@/routes/common';

/**
 * The tenant's own switch for the assistant, with what leaves the tenant when it is on. Where the
 * instance does not offer the assistant there is only a switch to turn off, for a tenant that had it
 * on. Otherwise the panel is left out, or says so when it is all the page has (`alone`).
 */
export function AssistantSetting({ alone }: { alone: boolean }) {
  const { t } = useTranslation('assistant');
  const present = useAreaPresent(AREA.aiInference);
  const confirm = useConfirm();
  const { toast } = useToast();
  const [version, reload] = useReload();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const { data: status, loading, error: loadError, refetch } =
    useQuery(() => present ? getAssistantStatus() : Promise.resolve(null), [present, version]);

  if (!status && loadError) return <ErrorState description={loadError} onRetry={refetch} />;
  if (!status && loading) return null;
  if (!status || (!status.instanceEnabled && !status.tenantEnabled)) return alone ? <p className="text-sm text-muted-foreground">{t('settingNotOffered')}</p> : null;

  const change = async (next: boolean) => {
    setError(null);
    if (next && !(await confirm({ title: t('settingConfirmTitle'), description: t('settingDisclosure'), confirmLabel: t('settingConfirm'), destructive: false }))) return;
    setBusy(true);
    try {
      await setAssistantEnabled(next);
      toast(t(next ? 'settingOnToast' : 'settingOffToast'));
      reload();
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
      <SectionPanel title={t('settingTitle')}>
        <CheckboxField label={t('settingLabel')} hint={t(status.instanceEnabled ? 'settingHint' : 'settingNotOffered')} checked={status.tenantEnabled} disabled={busy || loading} onChange={(v) => void change(v)} />
        <p className="mt-4 text-sm">{t('settingDisclosure')}</p>
        <p className="mt-2 text-sm text-muted-foreground">{t('settingExternal')}</p>
      </SectionPanel>
    </>
  );
}
