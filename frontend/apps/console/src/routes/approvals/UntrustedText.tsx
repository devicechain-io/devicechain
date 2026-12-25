// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';
import { revealInvisible } from './invisible';

/** Text with its whitespace kept, every invisible format character made visible, and a warning when there was any. */
export function Revealed({ value, pre, paragraph, className }: { value: string; pre?: boolean; paragraph?: boolean; className?: string }) {
  const Tag = pre ? 'pre' : paragraph ? 'p' : 'span';
  const { t } = useTranslation('approvals');
  const shown = revealInvisible(value);
  return <>{shown.found && <Badge variant="warning">{t('invisibleCharacters')}</Badge>}<Tag className={cn('whitespace-pre-wrap', className)}>{shown.text}</Tag></>;
}

/** What the proposer wrote: quoted, never rendered as markup, never mistaken for the platform's own words. */
export function UntrustedText({ value }: { value: string }) {
  return <blockquote className="border-s-2 border-warning ps-3">
    <Revealed paragraph className="break-words" value={value} />
  </blockquote>;
}
