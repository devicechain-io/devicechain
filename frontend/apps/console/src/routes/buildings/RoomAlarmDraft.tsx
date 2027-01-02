// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { FormDrawer } from '@/components/registry';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { LoadingState } from '@/components/ui/loading-state';
import { useToast } from '@/components/ui/toast';
import { listDeviceProfiles } from '@/lib/api/device-management';
import { listAll } from '@/lib/api/list-all';
import type { RoomFence } from '@/lib/api/room-fences';
import { useQuery } from '@/lib/hooks/use-query';
import { recordLabel } from '@/lib/record-name';
import { DetectionRuleForm } from '@/routes/device-profiles/DetectionRuleForm';
import { roomAlarmDefinition } from '@/routes/device-profiles/rule-presets';
import '@/i18n/lazy/automationPackages';
import '@/i18n/lazy/buildings';

// Choosing a profile replaces the focused button. Enter the form at the name of that profile.
const focusProfile = (line: HTMLParagraphElement | null) => { line?.focus(); };

// Stay in the editor so opening a rule never costs an unpublished change to the plan.
export default function RoomAlarmDraft({ fence, close, onClosed }: {
  fence: RoomFence;
  close: () => void;
  onClosed: (event: Event) => void;
}) {
  const { t } = useTranslation(['buildings', 'automationPackages']);
  const { toast } = useToast();
  const { current, error, refetch } = useQuery(() => listAll(listDeviceProfiles));
  const [profile, select] = useState('');
  const [writing, write] = useState(false);
  const target = current?.results.find((p) => p.token === profile);
  return (
    <FormDrawer open onCloseAutoFocus={onClosed} onOpenChange={(open) => { if (!open) close(); }} contentClassName="sm:max-w-4xl"
      title={t('ruleNewFor', { name: fence.roomName })} description={t('ruleDraftHelp')}>
      {error ? <ErrorState description={error} onRetry={refetch} />
        : !current ? <LoadingState description={t('automationPackages:loadingProfiles')} />
          : writing && target ? (
            <div className="space-y-4">
              <p tabIndex={-1} ref={focusProfile} className="font-medium">{recordLabel(target)}</p>
              <DetectionRuleForm
                profileToken={target.token}
                initialDefinition={roomAlarmDefinition(fence.fenceToken, t('ruleInside'))}
                onDone={(message) => { toast(message); close(); }}
              />
            </div>
          ) : (
            <div className="space-y-4">
              <FormField label={t('automationPackages:profile')} description={t('automationPackages:profileHelp')}>
                <Combobox
                  allowClear={false} value={profile} onChange={select}
                  placeholder={t('automationPackages:chooseProfile')}
                  options={current.results.map((p) => ({ value: p.token, label: recordLabel(p) }))}
                />
              </FormField>
              <Button disabled={!target} onClick={() => write(true)}>{t('ruleNew')}</Button>
            </div>
          )}
    </FormDrawer>
  );
}
