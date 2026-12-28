// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { deleteAiProvider } from '@/lib/api/ai-inference-admin';
import { useConfirmedAction } from '@/lib/hooks/use-confirmed-action';
import { quotedRecord, recordName, type NamedRecord } from '@/lib/record-name';

// The delete question of the list and of the detail page.
export function useRemoveAiProvider() {
  const { t } = useTranslation('aiProviders');
  const confirmed = useConfirmedAction();
  return (record: NamedRecord, after: () => void) =>
    confirmed(
      { title: t('deleteProviderTitle'), description: t('deleteProviderDescription', { token: quotedRecord(record) }), confirmLabel: t('common:delete') },
      () => deleteAiProvider(record.token),
      t('providerDeletedToast', { token: recordName(record) }),
      after,
    );
}
