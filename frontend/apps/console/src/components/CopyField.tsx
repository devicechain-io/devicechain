// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, Copy } from 'lucide-react';
import { FormField } from '@/components/ui/form-field';
import { IconButton } from '@/components/ui/icon-button';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';
import { useToast } from '@/components/ui/toast';

/**
 * A value to take away: read only, selected on focus, with a copy button. The value never goes
 * into a tooltip, an aria-label or a toast. Where the async clipboard is missing (an http://
 * origin) it copies the selected field, and failing that leaves the field selected.
 */
export function CopyField({
  id,
  label,
  value,
  copyLabel,
  secret,
  multiline,
}: {
  id: string;
  label: string;
  value: string;
  copyLabel: string;
  /** Masked in guide screenshots. */
  secret?: boolean;
  multiline?: boolean;
}) {
  const { t } = useTranslation('common');
  const { toast } = useToast();
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);

  const copy = async () => {
    let ok = false;
    try {
      if (navigator.clipboard) {
        await navigator.clipboard.writeText(value);
        ok = true;
      }
    } catch {
      ok = false;
    }
    if (!ok) {
      const field = document.getElementById(id) as HTMLInputElement | HTMLTextAreaElement | null;
      field?.focus();
      field?.select();
      try {
        ok = typeof document.execCommand === 'function' && document.execCommand('copy');
      } catch {
        ok = false;
      }
    }
    if (!ok) {
      toast(t('copyFailed'), 'error');
      return;
    }
    setCopied(true);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setCopied(false), 1500);
  };

  const field = {
    id,
    value,
    readOnly: true,
    onFocus: (e: React.FocusEvent<HTMLInputElement | HTMLTextAreaElement>) => e.currentTarget.select(),
    'data-shot-mask': secret || undefined,
  };
  return (
    <FormField label={label} htmlFor={id}>
      <div className="flex items-start gap-2">
        {multiline ? (
          <Textarea code rows={value.split('\n').length} {...field} />
        ) : (
          <Input className="font-mono text-xs" {...field} />
        )}
        <IconButton label={copyLabel} size="sm" onClick={() => void copy()}>
          {copied ? <Check size={14} className="text-success" /> : <Copy size={14} />}
        </IconButton>
      </div>
    </FormField>
  );
}
