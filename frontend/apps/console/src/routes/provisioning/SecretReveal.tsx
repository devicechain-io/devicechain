// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The reveal-once dialog for a provisioning profile's secret.
//
// 🔴 THE SECRET LIVES IN EXACTLY ONE PLACE: the `secret` prop of this dialog, which its owner
// holds in component state for as long as the dialog is open. The server keeps only a digest,
// so there is nothing to refetch; this component never asks for one, never writes the value to
// storage, a URL, a toast or a log, and keeps no copy of its own (the copy button reads the prop).
//
// The owner clears the state in `onClose`, and because that state is component state it is
// also gone when the owner unmounts, so leaving the page drops it. Closing is deliberately an
// explicit act: a click outside the dialog or an Esc does NOT dismiss it, because a secret
// that cannot be read again should not be lost to a stray click. The Close button always works.

import { useTranslation } from 'react-i18next';
import { CopyField } from '@/components/CopyField';
import { RevealOnceDialog } from '@/components/RevealOnceDialog';

const KEY_INPUT_ID = 'pp-reveal-key';
const SECRET_INPUT_ID = 'pp-reveal-secret';

/** What the dialog shows. `secret` is the value that can never be read again. */
export interface RevealedSecret {
  profileToken: string;
  provisionKey: string;
  secret: string;
  /** True when the secret replaces an earlier one (rotation), which changes the wording. */
  rotated: boolean;
}

export function SecretReveal({
  revealed,
  onClose,
}: {
  /** Null while nothing is being shown. */
  revealed: RevealedSecret | null;
  onClose: () => void;
}) {
  const { t } = useTranslation('provisioning');
  if (!revealed) return null;
  return (
    <RevealOnceDialog
      shot="provisioning-secret"
      title={revealed.rotated ? t('revealRotatedTitle') : t('revealCreatedTitle')}
      description={revealed.rotated ? t('revealRotatedBody', { token: revealed.profileToken }) : t('revealCreatedBody', { token: revealed.profileToken })}
      onDone={onClose}
      doneLabel={t('revealClose')}
      warning={t('revealShownOnce')}
    >
      <CopyField id={KEY_INPUT_ID} label={t('revealKeyLabel')} value={revealed.provisionKey} copyLabel={t('revealCopyKey')} />
      <CopyField id={SECRET_INPUT_ID} label={t('revealSecretLabel')} value={revealed.secret} copyLabel={t('revealCopySecret')} secret />
    </RevealOnceDialog>
  );
}
