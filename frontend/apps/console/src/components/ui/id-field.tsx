// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The "ID" row of every create and edit form. The ID is the entity's token: what the API,
// device topics and other records refer to it by. It follows the name on a new entity, is
// filled in from it, and is fixed once saved.

import { useTranslation } from 'react-i18next';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { TokenField, type TokenFieldProps } from '@/components/ui/token-field';

interface IdFieldProps extends Pick<TokenFieldProps, 'entityType' | 'value' | 'onChange' | 'seed' | 'checkAvailability' | 'besideCreatePage'> {
  id: string;
  /** The entity exists already, so its ID can only be read. */
  locked?: boolean;
  /** What this particular ID ends up in, when that is worth knowing before choosing it. */
  description?: string;
}

export function IdField({ locked, description, ...field }: IdFieldProps) {
  const { t } = useTranslation('common');
  return (
    <FormField label={t('colToken')} htmlFor={field.id} description={locked ? t('idFixed') : description}>
      {locked ? <Input id={field.id} value={field.value} disabled /> : <TokenField {...field} />}
    </FormField>
  );
}
