// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Cleans one picture away from the page, which can end it when it takes too long.
import { PictureRefused, cleanPicture, type CleanPicture, type Decoded, type PictureProblem } from './clean-picture';

export type WorkerAnswer = { picture: CleanPicture } | { problem: PictureProblem };

async function decode(file: Blob): Promise<Decoded> {
  const upright = await createImageBitmap(file, { imageOrientation: 'from-image' });
  return {
    width: upright.width,
    height: upright.height,
    redraw: (width, height) => {
      const canvas = new OffscreenCanvas(width, height);
      const pen = canvas.getContext('2d')!;
      pen.fillStyle = '#fff';
      pen.fillRect(0, 0, width, height);
      pen.imageSmoothingQuality = 'high';
      pen.drawImage(upright, 0, 0, width, height);
      return canvas.convertToBlob({ type: 'image/png' });
    },
  };
}

self.onmessage = async ({ data }: MessageEvent<Blob>) => {
  const answer: WorkerAnswer = await cleanPicture(data, decode).then(
    (picture) => ({ picture }),
    (err: unknown) => ({ problem: err instanceof PictureRefused ? err.problem : 'unreadable' }),
  );
  self.postMessage(answer);
};
