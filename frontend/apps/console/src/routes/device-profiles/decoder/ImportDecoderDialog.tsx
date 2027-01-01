// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Paste or choose a whole decoder document and take it into the editor. Nothing is sent to the
// server: the person still saves the draft.

import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Upload } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { FilePicker } from '@/components/ui/file-picker';
import { Notice } from '@/components/ui/notice';
import { Textarea } from '@/components/ui/textarea';
import { MAX_IMPORT_BYTES, importDocument, type Imported, type ImportProblem } from './import';
import { undeclaredKeys, type EditorState } from './model';
import '@/i18n/lazy/deviceProfiles';

interface Props {
  /** The profile's declared, measured metric keys. */
  metrics: string[];
  /** The editor already holds rows, lets or vectors, which an import replaces. */
  replaces: boolean;
  onImport: (state: EditorState) => void;
  onClose: () => void;
}

export default function ImportDecoderDialog({ metrics, replaces, onImport, onClose }: Props) {
  const { t } = useTranslation(['deviceProfiles', 'common']);
  const [source, setSource] = useState('');
  const [fileProblem, setFileProblem] = useState<'tooLarge' | 'unreadable' | null>(null);
  const result: Imported | null = useMemo(() => (source.trim() === '' ? null : importDocument(source)), [source]);

  async function read(file: File) {
    setFileProblem(null);
    setSource('');
    if (file.size > MAX_IMPORT_BYTES) {
      setFileProblem('tooLarge');
      return;
    }
    try {
      setSource(await file.text());
    } catch {
      setFileProblem('unreadable');
    }
  }

  const says = (p: ImportProblem) =>
    t(`decImport.problem.${p.code}`, 'path' in p ? { path: p.path } : 'kind' in p ? { kind: p.kind } : {});
  const problem = fileProblem ? t(`decImport.problem.${fileProblem}`) : result && !result.ok ? says(result.problem) : null;
  const missing = result?.ok ? undeclaredKeys(result.state, metrics) : [];

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-w-2xl grid-cols-[minmax(0,1fr)]">
        <DialogTitle className="pr-8 text-lg font-semibold">{t('decImport.title')}</DialogTitle>
        <DialogDescription className="text-sm text-muted-foreground">{t('decImport.description')}</DialogDescription>
        {replaces && <Notice>{t('decImport.replaces')}</Notice>}
        <div className="space-y-2">
          <div className="flex flex-wrap items-end justify-between gap-2">
            <label htmlFor="dec-import-text" className="text-sm font-medium">{t('decImport.document')}</label>
            <FilePicker accept=".json,application/json" onPick={(file) => void read(file)}>
              <Upload size={14} /> {t('decImport.chooseFile')}
            </FilePicker>
          </div>
          <Textarea
            code
            id="dec-import-text"
            rows={10}
            spellCheck={false}
            value={source}
            onChange={(e) => {
              setFileProblem(null);
              setSource(e.target.value);
            }}
          />
        </div>
        <div aria-live="polite" className="space-y-2 empty:hidden">
          {problem && <Notice tone="error" role="alert">{problem}</Notice>}
          {result?.ok && (
            <p className="text-sm text-muted-foreground" data-testid="import-summary">
              {t('decImport.sections', { count: result.state.sections.length })}
              {' · '}
              {t('decImport.vectors', { count: result.state.vectors.length })}
            </p>
          )}
          {missing.length > 0 && (
            <Notice data-testid="import-missing">
              <p>{t('decImport.missing', { keys: missing.join(', ') })}</p>
              <p>{t('decImport.declareFirst')}</p>
            </Notice>
          )}
        </div>
        <div className="flex flex-wrap justify-end gap-2">
          <DialogClose asChild>
            <Button variant="outline">{t('common:cancel')}</Button>
          </DialogClose>
          <Button disabled={!result?.ok} onClick={() => result?.ok && onImport(result.state)}>
            {t('decImport.apply')}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
