// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { SectionPanel } from '@/components/ui/section-panel';
import { useToast } from '@/components/ui/toast';
import {
  setProvisioningProfileRenewal,
  type ProvisioningProfileDetail,
  type X509RenewalPolicyInput,
} from '@/lib/api/provisioning';
import { errMessage } from '@/routes/common';

const MAX_GRACE_SECONDS = 604_800;

export function CertificateRenewalForm({ profile, canWrite }: { profile: ProvisioningProfileDetail; canWrite: boolean }) {
  const { t } = useTranslation('provisioning');
  const { toast } = useToast();
  const [saved, setSaved] = useState<Awaited<ReturnType<typeof setProvisioningProfileRenewal>>>(profile);
  const [draft, setDraft] = useState<{ enabled?: boolean; grace?: string; retireOnFirstUse?: boolean }>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const enabled = draft.enabled ?? saved.x509RenewalEnabled;
  const grace = draft.grace ?? String(saved.x509RenewalGraceSeconds);
  const retireOnFirstUse = draft.retireOnFirstUse ?? saved.x509RetireOnFirstUse;
  const graceSeconds = Number(grace);
  const validGrace = grace !== '' && Number.isInteger(graceSeconds) && graceSeconds >= 0 && graceSeconds <= MAX_GRACE_SECONDS;

  const input: X509RenewalPolicyInput = {};
  if (enabled !== saved.x509RenewalEnabled) input.enabled = enabled;
  if (graceSeconds !== saved.x509RenewalGraceSeconds) input.graceSeconds = graceSeconds;
  if (retireOnFirstUse !== saved.x509RetireOnFirstUse) input.retireOnFirstUse = retireOnFirstUse;

  const disabled = !canWrite || busy;
  const canSave = !disabled && validGrace && Object.keys(input).length > 0;

  const save = async () => {
    if (!canSave) return;
    setError(null);
    setBusy(true);
    try {
      setSaved(await setProvisioningProfileRenewal(profile.token, input));
      setDraft({});
      toast(t('renewalSaved'));
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SectionPanel title={t('renewalTitle')} action={<Badge variant="secondary">{t('renewalPreview')}</Badge>}>
      <div className="space-y-4">
        {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
        <p className="text-sm text-muted-foreground">{t('renewalDefaults')}</p>
        <div className="flex items-start gap-2">
          <Checkbox
            id="pp-renewal-enabled"
            className="mt-0.5"
            checked={enabled}
            disabled={disabled}
            onCheckedChange={(value) => setDraft((current) => ({ ...current, enabled: value === true }))}
          />
          <label htmlFor="pp-renewal-enabled" className="text-sm font-medium">{t('renewalEnabled')}</label>
        </div>
        <FormField label={t('renewalGrace')} htmlFor="pp-renewal-grace">
          <Input
            id="pp-renewal-grace"
            type="number"
            min={0}
            max={MAX_GRACE_SECONDS}
            step={1}
            className="w-full max-w-40"
            value={grace}
            disabled={disabled}
            aria-describedby="pp-renewal-grace-help"
            aria-invalid={!validGrace}
            onChange={(event) => {
              const value = event.target.value;
              setDraft((current) => ({ ...current, grace: value }));
            }}
          />
          <p id="pp-renewal-grace-help" className="mt-1 text-sm text-muted-foreground">
            {t('renewalGraceHelp')} {t('renewalGraceAuthentication')}
          </p>
          {!validGrace && <p role="alert" className="mt-1 text-sm text-destructive">{t('renewalGraceInvalid')}</p>}
        </FormField>
        <div className="flex items-start gap-2">
          <Checkbox
            id="pp-renewal-retire"
            className="mt-0.5"
            checked={retireOnFirstUse}
            disabled={disabled}
            onCheckedChange={(value) => setDraft((current) => ({ ...current, retireOnFirstUse: value === true }))}
          />
          <label htmlFor="pp-renewal-retire" className="text-sm font-medium">{t('renewalRetire')}</label>
        </div>
        {canWrite && <Button disabled={!canSave} onClick={save}>{t('renewalSave')}</Button>}
      </div>
    </SectionPanel>
  );
}
