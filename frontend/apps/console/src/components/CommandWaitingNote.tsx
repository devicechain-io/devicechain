// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The "waiting for maintenance window" line under a command row. Renders nothing for a
// command that is not waiting (see lib/command-waiting.ts for the rule).

import { TextTooltip } from '@/components/ui/tooltip';
import { useTranslation } from 'react-i18next';
import { Clock } from 'lucide-react';
import { commandWait } from '@/lib/command-waiting';
import { formatDateTime } from '@/lib/format';

export function CommandWaitingNote({
  command,
}: {
  command: { status: string; dispatchAfter?: string | null; maintenanceWindowToken?: string | null };
}) {
  const { t } = useTranslation('common');
  const wait = commandWait(command);
  if (!wait) return null;
  return (
    <TextTooltip text={wait.windowToken ? t('commandWaitingWindowTitle', { token: wait.windowToken }) : undefined} showOnTouch>
      <span
        className="mt-0.5 flex w-fit items-center gap-1 text-xs font-normal text-muted-foreground"
        tabIndex={wait.windowToken ? 0 : undefined}
        data-testid="command-waiting"
      >
        <Clock size={12} />
        {t('commandWaitingForWindow', { until: formatDateTime(wait.until) })}
      </span>
    </TextTooltip>
  );
}
