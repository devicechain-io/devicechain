// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { deleteConnector } from '@/lib/api/connectors';
import { useConfirmedAction } from '@/lib/hooks/use-confirmed-action';
import { quotedRecord, recordName, type NamedRecord } from '@/lib/record-name';

// The delete question of the list and of the detail page.
export function useRemoveConnector() {
  const { t } = useTranslation('connectors');
  const confirmed = useConfirmedAction();
  return (record: NamedRecord, after: () => void) =>
    confirmed(
      { title: t('deleteTitle'), description: t('deleteConfirm', { token: quotedRecord(record) }), confirmLabel: t('delete') },
      () => deleteConnector(record.token),
      t('deleted', { token: recordName(record) }),
      after,
    );
}
