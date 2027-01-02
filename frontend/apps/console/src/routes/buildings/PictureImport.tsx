// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Chooses the picture of a floor, cleans it in the browser and stores it with the building.
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ImageUp } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { FilePicker } from '@/components/ui/file-picker';
import { Notice } from '@/components/ui/notice';
import { Spinner } from '@/components/ui/spinner';
import { uploadPicture, type Session, type StoredPicture, type UploadProblem } from '@/lib/api/buildings';
import '@/i18n/lazy/buildings';
import type { CleanPicture, PictureProblem } from './clean-picture';
import type { WorkerAnswer } from './picture.worker';

const LONGEST_MS = 60_000;

/** Runs the worker once. It is ended when it is done, too slow or no longer wanted. */
export function clean(file: Blob, signal: AbortSignal): Promise<CleanPicture | PictureProblem | 'slow'> {
  return new Promise((resolve) => {
    if (signal.aborted) return resolve('unreadable');
    const worker = new Worker(new URL('./picture.worker.ts', import.meta.url), { type: 'module' });
    const end = (with_: CleanPicture | PictureProblem | 'slow') => {
      worker.terminate();
      window.clearTimeout(timer);
      resolve(with_);
    };
    const timer = window.setTimeout(() => end('slow'), LONGEST_MS);
    signal.addEventListener('abort', () => end('unreadable'), { once: true });
    worker.onmessage = ({ data }: MessageEvent<WorkerAnswer>) => end('picture' in data ? data.picture : data.problem);
    worker.onerror = () => end('unreadable');
    worker.postMessage(file);
  });
}

type Phase = { is: 'idle' | 'cleaning' | 'sending' } | { is: 'refused'; why: PictureProblem | 'slow' } | { is: 'failed'; why: UploadProblem; picture: CleanPicture };

export function PictureImport({ building, session, replaces, onStored }: { building: string; session: Session; replaces: boolean; onStored: (picture: StoredPicture) => void }) {
  const { t } = useTranslation('buildings');
  const [phase, setPhase] = useState<Phase>({ is: 'idle' });
  const stop = useRef<AbortController>(undefined);
  useEffect(() => () => stop.current?.abort(), []);
  const busy = phase.is === 'cleaning' || phase.is === 'sending';

  /** Whatever answers after a newer choice, on another page or in another session is dropped. */
  async function run(what: File | CleanPicture) {
    stop.current?.abort();
    const mine = new AbortController();
    stop.current = mine;
    const signal = AbortSignal.any([mine.signal, session.signal]);
    let picture: CleanPicture | PictureProblem | 'slow';
    if (what instanceof File) {
      setPhase({ is: 'cleaning' });
      picture = await clean(what, signal);
      if (signal.aborted) return;
      if (typeof picture === 'string') return setPhase({ is: 'refused', why: picture });
    } else picture = what;
    setPhase({ is: 'sending' });
    const answer = await uploadPicture(building, picture, session, signal);
    if (signal.aborted) return;
    if (typeof answer === 'string') return setPhase({ is: 'failed', why: answer, picture });
    setPhase({ is: 'idle' });
    onStored(answer);
  }

  return (
    <div className="space-y-3">
      <FilePicker accept="image/png,image/jpeg" disabled={busy} onPick={(file) => void run(file)}>
        <ImageUp size={16} />{t(replaces ? 'replacePicture' : 'choosePicture')}
      </FilePicker>
      <p className="text-sm text-muted-foreground">{t('pictureHelp')}</p>
      <div role="status">
        {busy && <div className="flex items-center gap-2 text-sm"><Spinner />{t(phase.is === 'cleaning' ? 'cleaning' : 'sending')}</div>}
        {phase.is === 'refused' && <Notice>{t(`refused_${phase.why}`)}</Notice>}
        {phase.is === 'failed' && (
          <Notice action={phase.why !== 'refused' && <Button size="sm" variant="outline" onClick={() => void run(phase.picture)}>{t('common:retry')}</Button>}>{t(`upload_${phase.why}`)}</Notice>
        )}
      </div>
    </div>
  );
}
