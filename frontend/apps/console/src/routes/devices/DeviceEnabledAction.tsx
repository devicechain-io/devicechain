// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/devices';
import { useTranslation } from 'react-i18next';
import { Ban, CircleCheck } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { useConfirmedAction } from '@/lib/hooks/use-confirmed-action';
import { setDeviceEnabled } from '@/lib/api/device-management';
import { recordName, quotedRecord } from '@/lib/record-name';

// DeviceEnabledAction disables an enabled device, or enables a disabled one, after the
// operator confirms. Disabling is reversible but immediate: the device's events stop
// being stored and commands to it are refused, so both directions ask first.
export function DeviceEnabledAction({
  device,
  onChanged,
}: {
  device: { token: string; enabled: boolean };
  onChanged: () => void;
}) {
  const { t } = useTranslation('devices');
  const confirmed = useConfirmedAction();
  const enable = !device.enabled;

  const run = () =>
    confirmed(
      {
        title: t(enable ? 'enableDeviceTitle' : 'disableDeviceTitle'),
        description: t(enable ? 'enableDeviceConfirm' : 'disableDeviceConfirm', { token: quotedRecord(device) }),
        confirmLabel: t(enable ? 'enableDevice' : 'disableDevice'),
        destructive: !enable,
      },
      () => setDeviceEnabled(device.token, enable),
      t(enable ? 'deviceEnabledToast' : 'deviceDisabledToast', { token: recordName(device) }),
      () => onChanged(),
    );

  return (
    <Button variant="outline" size="sm" onClick={run}>
      {enable ? <CircleCheck size={14} /> : <Ban size={14} />} {t(enable ? 'enableDevice' : 'disableDevice')}
    </Button>
  );
}
