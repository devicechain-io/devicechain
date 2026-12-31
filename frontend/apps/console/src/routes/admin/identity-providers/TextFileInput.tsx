// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The textarea and the file chooser, one control: choosing a file puts its text in the box, so
// the operator sees exactly what will be sent.

import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Upload } from 'lucide-react';
import { FilePicker } from '@/components/ui/file-picker';
import { Textarea } from '@/components/ui/textarea';
import '@/i18n/lazy/identityProviders';

export function TextFileInput({
  value,
  onChange,
  disabled,
  label,
  placeholder,
  accept,
  maxBytes,
  tooLarge,
  problem,
}: {
  value: string;
  onChange: (text: string) => void;
  disabled?: boolean;
  label: string;
  placeholder?: string;
  accept: string;
  maxBytes: number;
  tooLarge: string;
  /** What is wrong with the text, or null. */
  problem?: string | null;
}) {
  const { t } = useTranslation('identityProviders');
  const [fileError, setFileError] = useState<string | null>(null);
  const id = useId();

  const pick = async (file: File) => {
    setFileError(null);
    if (file.size > maxBytes) return setFileError(tooLarge);
    try {
      onChange(await file.text());
    } catch {
      setFileError(t('caBundleUnreadableError'));
    }
  };

  return (
    <div className="space-y-2">
      <Textarea
        code
        id={id}
        aria-label={label}
        value={value}
        rows={6}
        spellCheck={false}
        disabled={disabled}
        placeholder={placeholder}
        onChange={(e) => onChange(e.target.value)}
      />
      <div className="flex items-center gap-2">
        <FilePicker onPick={(f) => void pick(f)} accept={accept} disabled={disabled}>
          <Upload size={14} /> {t('caBundleChooseFile')}
        </FilePicker>
      </div>
      {(fileError || problem) && (
        <p role="alert" className="text-sm text-destructive">
          {fileError ?? problem}
        </p>
      )}
    </div>
  );
}
