// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Rooms from an IFC file: it is read in this browser, looked at, and only then taken into the draft. The
// file is never sent anywhere, and nothing here writes to the server: that is what Save does.
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { FileBox } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { FilePicker } from '@/components/ui/file-picker';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import { Spinner } from '@/components/ui/spinner';
import '@/i18n/lazy/buildings';
import { readFile, type FileAnswer, type FileProblem } from './ifc/read-file';
import type { FileWork } from './plan-document';

const PROBLEMS = { large: 'ifcLarge', slow: 'ifcSlow', unavailable: 'ifcUnavailable', failed: 'ifcFailed' } as const;

/** `waits`: a new picture has no scale yet, so nobody can say where rooms lie on it. */
export function ChooseFile({ waits, onRead }: { waits: boolean; onRead: (work: FileWork) => void }) {
  const { t } = useTranslation('buildings');
  const [phase, setPhase] = useState<'idle' | 'reading' | Exclude<FileProblem, 'cancelled'>>('idle');
  const stop = useRef<AbortController>(undefined);
  useEffect(() => () => stop.current?.abort(), []);

  function cancel() {
    stop.current?.abort();
    setPhase('idle');
  }
  async function read(file: File) {
    const mine = new AbortController();
    stop.current = mine;
    setPhase('reading');
    const answer: FileAnswer | FileProblem = await readFile(file, mine.signal);
    if (mine.signal.aborted) return;
    if (typeof answer === 'string') return setPhase(answer === 'cancelled' ? 'idle' : answer);
    onRead({ name: file.name, answer, ...(answer.storeys.length === 1 ? { storey: 0, parts: { 0: { turn: 0 } } } : { storey: null, parts: {} }) });
  }

  return (
    <SectionPanel title={t('ifcTitle')} description={t('ifcHelp')}>
      <div className="space-y-3">
        <FilePicker accept=".ifc" disabled={waits || phase === 'reading'} onPick={(file) => void read(file)}><FileBox size={16} />{t('ifcChoose')}</FilePicker>
        {waits && <Notice>{t('scaleNeeded')}</Notice>}
        <div role="status">
          {phase === 'reading' ? (
            <div className="flex items-center gap-3 text-sm"><Spinner />{t('ifcReading')}
              <Button size="sm" variant="outline" onClick={cancel}>{t('common:cancel')}</Button></div>
          ) : phase !== 'idle' && <Notice>{t(PROBLEMS[phase])}</Notice>}
        </div>
      </div>
    </SectionPanel>
  );
}
