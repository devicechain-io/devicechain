// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type ReactNode } from 'react';

import {
  css,
  defineWidget,
  fontVar,
  optString,
  useElementSize,
  WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';

import { builtinWidgetDescriptors } from '../builtin-descriptors';
import { sharedStrings } from '../shared-strings';
import { HotspotMarker, readHotspots, type ImageHotspot } from './image-hotspots';

type Fit = 'contain' | 'cover' | 'fill';
type Size = { width: number; height: number };

export function Image({ widget }: WidgetProps<null>) {
  const url = optString(widget.options, 'url');
  const alt = optString(widget.options, 'alt') ?? '';
  const fitOption = optString(widget.options, 'fit');
  const fit = fitOption === 'cover' || fitOption === 'fill' ? fitOption : 'contain';
  const hotspots = readHotspots(widget.options?.hotspots);

  return (
    <WidgetFrame title={optString(widget.options, 'title')} flush>
      {url ? (
        <ImageBody key={url} url={url} alt={alt} fit={fit} hotspots={hotspots} />
      ) : (
        <ImageNotice>{sharedStrings().noImage}</ImageNotice>
      )}
    </WidgetFrame>
  );
}

function ImageNotice({ children }: { children: string }) {
  return (
    <div style={{
      display: 'flex',
      alignItems: 'center',
      justifyContent: 'center',
      height: '100%',
      color: css('muted-foreground'),
      fontSize: fontVar('md'),
    }}>
      {children}
    </div>
  );
}

function ImageBody({ url, alt, fit, hotspots }: { url: string; alt: string; fit: Fit; hotspots: ImageHotspot[] }) {
  const [naturalSize, setNaturalSize] = useState<Size>();
  const [failed, setFailed] = useState(false);

  if (failed) return <ImageNotice>{[sharedStrings().imageUnavailable, alt].filter(Boolean).join(' · ')}</ImageNotice>;
  const img = (
    <img
      src={url}
      alt={alt}
      style={{ width: '100%', height: '100%', objectFit: fit, display: 'block' }}
      onError={() => setFailed(true)}
      onLoad={(event) => {
        const { naturalWidth, naturalHeight } = event.currentTarget;
        if (naturalWidth > 0 && naturalHeight > 0) setNaturalSize({ width: naturalWidth, height: naturalHeight });
      }}
    />
  );
  if (hotspots.length === 0) return img;
  return <ImageOverlay fit={fit} naturalSize={naturalSize} hotspots={hotspots}>{img}</ImageOverlay>;
}

function ImageOverlay({ fit, naturalSize, hotspots, children }: {
  fit: Fit;
  naturalSize: Size | undefined;
  hotspots: ImageHotspot[];
  children: ReactNode;
}) {
  // The content box has no padding and is the same untransformed box object-fit uses.
  const [box, viewport] = useElementSize<HTMLDivElement>();
  const image = naturalSize && imageRect(viewport, naturalSize, fit);
  return (
    <div ref={box} style={{ position: 'relative', width: '100%', height: '100%', overflow: 'clip' }}>
      {children}
      {image && hotspots.map((hotspot, i) => {
        const left = image.left + hotspot.x * image.width;
        const top = image.top + hotspot.y * image.height;
        const visible = left >= 0 && left <= viewport.width && top >= 0 && top <= viewport.height;
        return <HotspotMarker key={i} hotspot={hotspot} left={left} top={top} visible={visible} />;
      })}
    </div>
  );
}

function imageRect(box: Size, natural: Size, fit: Fit) {
  if (box.width <= 0 || box.height <= 0) return undefined;
  if (fit === 'fill') return { ...box, left: 0, top: 0 };
  const scale = (fit === 'cover' ? Math.max : Math.min)(box.width / natural.width, box.height / natural.height);
  const width = natural.width * scale;
  const height = natural.height * scale;
  return { width, height, left: (box.width - width) / 2, top: (box.height - height) / 2 };
}

// The registration: this widget's portable descriptor paired with its component, declared
// through the same public `defineWidget` a third-party package uses.
export const imageWidget = defineWidget({
  descriptor: builtinWidgetDescriptors['image'],
  implementation: { kind: 'trusted-react', component: Image },
});
