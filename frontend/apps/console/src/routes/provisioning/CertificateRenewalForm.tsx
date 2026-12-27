// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { SectionPanel } from '@/components/ui/section-panel';
import { SelectContent, SelectItem, SelectRoot, SelectTrigger, SelectValue } from '@/components/ui/select';
import { useToast } from '@/components/ui/toast';
import { useQuery } from '@/lib/hooks/use-query';
import {
  getRenewalKeyChange,
  setProvisioningProfileRenewal,
  type ProvisioningProfileDetail,
  type X509RenewalPolicyInput,
} from '@/lib/api/provisioning';
import { errMessage, useReload } from '@/routes/common';

const MAX_GRACE_SECONDS = 604_800;
const GRACE_HELP_ID = 'pp-renewal-grace-help';
const KEY_CHANGE_HELP_ID = 'pp-renewal-key-change-help';
const UNIT_SECONDS = { hours: 3_600, days: 86_400 } as const;
type Unit = keyof typeof UNIT_SECONDS;

// The stored value is whole seconds; the form shows it in the largest unit that holds it
// exactly (days, then hours) and falls back to a decimal number of hours otherwise.
const unitFor = (seconds: number): Unit => (seconds > 0 && seconds % UNIT_SECONDS.days === 0 ? 'days' : 'hours');
const show = (seconds: number, unit: Unit) => String(seconds / UNIT_SECONDS[unit]);
// null when the text is not a plain non-negative number that comes to whole seconds in range.
function toSeconds(text: string, unit: Unit): number | null {
  if (!/^\d+(\.\d+)?$/.test(text.trim())) return null;
  const seconds = Number(text) * UNIT_SECONDS[unit];
  const whole = Math.round(seconds);
  if (Math.abs(seconds - whole) > 1e-6 || whole > MAX_GRACE_SECONDS) return null;
  return whole;
}

export function CertificateRenewalForm({ profile, canWrite }: { profile: ProvisioningProfileDetail; canWrite: boolean }) {
  const { t } = useTranslation('provisioning');
  const { toast } = useToast();
  const [saved, setSaved] = useState<Awaited<ReturnType<typeof setProvisioningProfileRenewal>>>(profile);
  const [draft, setDraft] = useState<{ enabled?: boolean; grace?: string; unit?: Unit; retireOnFirstUse?: boolean; allowKeyChange?: boolean }>({});
  const [version, reload] = useReload();
  // Read apart from the profile, so the page still opens on a server that does not have the
  // setting yet (null), and then does not offer it.
  const keyChange = useQuery(() => getRenewalKeyChange(profile.token), [version], [profile.token]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const enabled = draft.enabled ?? saved.x509RenewalEnabled;
  const unit = draft.unit ?? unitFor(saved.x509RenewalGraceSeconds);
  const grace = draft.grace ?? show(saved.x509RenewalGraceSeconds, unit);
  const retireOnFirstUse = draft.retireOnFirstUse ?? saved.x509RetireOnFirstUse;
  const allowKeyChange = draft.allowKeyChange ?? keyChange.data ?? false;
  const parsed = toSeconds(grace, unit);
  const validGrace = parsed !== null;
  const graceSeconds = parsed ?? saved.x509RenewalGraceSeconds;

  const input: X509RenewalPolicyInput = {};
  if (enabled !== saved.x509RenewalEnabled) input.enabled = enabled;
  if (graceSeconds !== saved.x509RenewalGraceSeconds) input.graceSeconds = graceSeconds;
  if (retireOnFirstUse !== saved.x509RetireOnFirstUse) input.retireOnFirstUse = retireOnFirstUse;
  if (draft.allowKeyChange !== undefined && allowKeyChange !== keyChange.data) input.allowKeyChange = allowKeyChange;

  const disabled = !canWrite || busy;
  const canSave = !disabled && validGrace && Object.keys(input).length > 0;

  const save = async () => {
    if (!canSave) return;
    setError(null);
    setBusy(true);
    try {
      setSaved(await setProvisioningProfileRenewal(profile.token, input));
      setDraft({});
      if (input.allowKeyChange !== undefined) reload();
      toast(t('renewalSaved'));
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SectionPanel title={t('renewalTitle')}>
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
          <div className="flex items-start gap-2">
            <Input
              id="pp-renewal-grace"
              type="text"
              inputMode="decimal"
              autoComplete="off"
              className="w-24 min-w-0 shrink"
              value={grace}
              disabled={disabled}
              aria-describedby={GRACE_HELP_ID}
              aria-invalid={!validGrace}
              onChange={(event) => {
                const value = event.target.value;
                setDraft((current) => ({ ...current, grace: value }));
              }}
            />
            <div className="w-48 min-w-0 shrink">
              <SelectRoot
                value={unit}
                disabled={disabled}
                onValueChange={(next) => {
                  const nextUnit = next as Unit;
                  // Keep the same length of time when the unit changes, if it fits the new one.
                  const shown = parsed === null ? grace : show(parsed, nextUnit);
                  setDraft((current) => ({ ...current, unit: nextUnit, grace: shown }));
                }}
              >
                <SelectTrigger
                  aria-label={t('renewalGraceUnit')}
                  className="h-auto min-h-9 gap-2 [&>span]:min-w-0 [&>span]:line-clamp-none [&>span]:wrap-anywhere"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent className="max-w-[var(--radix-select-content-available-width)] wrap-anywhere">
                  <SelectItem value="hours" className="[&>span:first-child]:min-w-0">{t('renewalUnitHours')}</SelectItem>
                  <SelectItem value="days" className="[&>span:first-child]:min-w-0">{t('renewalUnitDays')}</SelectItem>
                </SelectContent>
              </SelectRoot>
            </div>
          </div>
          <p id={GRACE_HELP_ID} className="mt-1 text-sm text-muted-foreground">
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
        {typeof keyChange.data === 'boolean' && (
          <div className="flex items-start gap-2">
            <Checkbox
              id="pp-renewal-key-change"
              className="mt-0.5"
              checked={allowKeyChange}
              disabled={disabled}
              aria-describedby={KEY_CHANGE_HELP_ID}
              onCheckedChange={(value) => setDraft((current) => ({ ...current, allowKeyChange: value === true }))}
            />
            <div>
              <label htmlFor="pp-renewal-key-change" className="text-sm font-medium">{t('renewalKeyChange')}</label>
              <p id={KEY_CHANGE_HELP_ID} className="mt-1 text-sm text-muted-foreground">{t('renewalKeyChangeHelp')}</p>
            </div>
          </div>
        )}
        {canWrite && <Button disabled={!canSave} onClick={save}>{t('renewalSave')}</Button>}
      </div>
    </SectionPanel>
  );
}
