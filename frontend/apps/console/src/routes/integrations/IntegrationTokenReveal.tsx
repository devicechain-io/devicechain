// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The reveal-once dialog for an integration's bearer token, with the connect instructions
// filled in around it.
//
// 🔴 THE TOKEN LIVES IN EXACTLY ONE PLACE: the `revealed` prop of this dialog, which its owner
// holds in component state for as long as the dialog is open. The server keeps only a digest, so
// there is nothing to refetch; this component never asks for one, never writes the value to
// storage, a URL, a toast or a log, and keeps no copy of its own (the copy buttons read the
// prop). The owner clears the state in `onClose`, and because that state is component state it is
// gone when the owner unmounts too. Closing is an explicit act: a click outside or Esc does NOT
// dismiss it, because a token that cannot be read again should not be lost to a stray click.

import { useTranslation } from 'react-i18next';
import { CopyField } from '@/components/CopyField';
import { RevealOnceDialog } from '@/components/RevealOnceDialog';
import { useAuth } from '@/auth/AuthProvider';
import type { Integration } from '@/lib/api/integrations';
import { ConnectSnippet } from './ConnectSnippet';
import '@/i18n/lazy/integrations';
import { recordName } from '@/lib/record-name';

const ID_PREFIX = 'ig-reveal';
const TOKEN_INPUT_ID = 'ig-reveal-token';

/** What the dialog shows. `token` is the value that can never be read again. */
export interface RevealedToken {
  integration: Pick<Integration, 'token' | 'type' | 'generic'>;
  token: string;
  /** True when the token replaces an earlier one (rotation), which changes the wording. */
  rotated: boolean;
}

export function IntegrationTokenReveal({
  revealed,
  onClose,
}: {
  /** Null while nothing is being shown. */
  revealed: RevealedToken | null;
  onClose: () => void;
}) {
  const { t } = useTranslation('integrations');
  const { claims } = useAuth();
  if (!revealed) return null;
  return (
    <RevealOnceDialog
      shot="integration-token"
      title={revealed.rotated ? t('revealRotatedTitle') : t('revealCreatedTitle')}
      description={revealed.rotated ? t('revealRotatedBody', { token: recordName(revealed.integration) }) : t('revealCreatedBody', { token: recordName(revealed.integration) })}
      onDone={onClose}
      doneLabel={t('revealClose')}
      warning={t('revealShownOnce')}
      className="max-w-2xl"
    >
      <CopyField id={TOKEN_INPUT_ID} label={t('revealTokenLabel')} value={revealed.token} copyLabel={t('revealCopyToken')} secret />
      <ConnectSnippet
        idPrefix={ID_PREFIX}
        integration={revealed.integration}
        input={{
          tenant: claims?.tenant ?? '',
          integrationToken: revealed.integration.token,
          bearerToken: revealed.token,
        }}
      />
    </RevealOnceDialog>
  );
}
