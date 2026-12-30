// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';
import { downloadPicture, type Session } from '@/lib/api/buildings';

export type ShownPicture = { url: string } | 'loading' | 'failed';

/** The picture as an address only this page can use. It is given back when another one is shown, on leaving and on sign-out. Another `turn` asks again for the same one. */
export function useFloorPicture(building: string, picture: string | undefined, session: Session, turn = 0): ShownPicture {
  const [shown, setShown] = useState<{ of: string; is: ShownPicture }>();
  const of = JSON.stringify([building, picture, turn]);
  useEffect(() => {
    if (!picture) return;
    const stop = new AbortController();
    let url: string | undefined;
    const release = () => {
      stop.abort();
      if (url) URL.revokeObjectURL(url);
      url = undefined;
    };
    session.signal.addEventListener('abort', release);
    downloadPicture(building, picture, session, stop.signal).then((blob) => {
      if (stop.signal.aborted || !session.ownsSession()) return;
      url = URL.createObjectURL(blob);
      setShown({ of, is: { url } });
    }).catch(() => {
      if (!stop.signal.aborted) setShown({ of, is: 'failed' });
    });
    return () => {
      session.signal.removeEventListener('abort', release);
      release();
    };
  }, [of, building, picture, session]);
  return shown?.of === of ? shown.is : 'loading';
}
