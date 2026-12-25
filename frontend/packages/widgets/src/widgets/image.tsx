// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type ReactNode } from 'react';

import {
  css,
  defineWidget,
  fontVar,
  optString,
  useElementSize,
  useWidgetScale,
  WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';

import { builtinWidgetDescriptors } from '../builtin-descriptors';
import { sharedStrings } from '../shared-strings';
import { HotspotMarker, readHotspots, useHotspotActivation, type HotspotLabelRect, type ImageHotspot } from './image-hotspots';

type Fit = 'contain' | 'cover' | 'fill';
type Size = { width: number; height: number };
type ActivateHotspot = ReturnType<typeof useHotspotActivation>;

export function Image({ widget }: WidgetProps<null>) {
  const url = optString(widget.options, 'url');
  const alt = optString(widget.options, 'alt') ?? '';
  const fitOption = optString(widget.options, 'fit');
  const fit = fitOption === 'cover' || fitOption === 'fill' ? fitOption : 'contain';
  const hotspots = readHotspots(widget.options?.hotspots, widget.options?.thresholds);
  const activate = useHotspotActivation(
    optString(widget.options, 'selectionTarget')?.trim(),
    optString(widget.options, 'openBoardSlot')?.trim(),
  );

  return (
    <WidgetFrame title={optString(widget.options, 'title')} flush>
      {url ? (
        <ImageBody key={url} url={url} alt={alt} fit={fit} hotspots={hotspots} activate={activate} />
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

function ImageBody({ url, alt, fit, hotspots, activate }: {
  url: string; alt: string; fit: Fit; hotspots: ImageHotspot[]; activate: ActivateHotspot;
}) {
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
  return <ImageOverlay fit={fit} naturalSize={naturalSize} hotspots={hotspots} activate={activate}>{img}</ImageOverlay>;
}

function ImageOverlay({ fit, naturalSize, hotspots, activate, children }: {
  fit: Fit;
  naturalSize: Size | undefined;
  hotspots: ImageHotspot[];
  activate: ActivateHotspot;
  children: ReactNode;
}) {
  // The content box has no padding and is the same untransformed box object-fit uses.
  const [box, viewport] = useElementSize<HTMLDivElement>();
  const { scale } = useWidgetScale();
  const image = naturalSize && imageRect(viewport, naturalSize, fit);
  const radius = Math.max(12, 8 * scale) + 3;
  const points = image ? hotspots.map((hotspot) => {
    const left = image.left + hotspot.x * image.width;
    const top = image.top + hotspot.y * image.height;
    const visible = left >= 0 && left <= viewport.width && top >= 0 && top <= viewport.height;
    if (hotspot.labelMode && visible && viewport.width >= 2 * radius && viewport.height >= 2 * radius) {
      // Give opted-in edge markers room for the dot and its focus ring.
      return {
        hotspot, visible,
        left: Math.max(radius, Math.min(viewport.width - radius, left)),
        top: Math.max(radius, Math.min(viewport.height - radius, top)),
      };
    }
    return { hotspot, left, top, visible };
  }) : [];
  const occupied: HotspotLabelRect[] = points.filter((point) => point.visible).map(({ left, top }) => ({
    left: left - radius, top: top - radius, width: radius * 2, height: radius * 2,
  }));
  return (
    <div ref={box} style={{ position: 'relative', width: '100%', height: '100%', overflow: 'clip' }}>
      {children}
      {points.map((point, i) => {
        const { hotspot, left, top, visible } = point;
        const caption = visible && hotspot.labelMode
          ? placeLabel(left, top, viewport, occupied, radius, scale, hotspot.labelMode)
          : undefined;
        if (caption) occupied.push(caption);
        return <HotspotMarker key={i} {...point} caption={caption} activate={activate(hotspot.action)} />;
      })}
    </div>
  );
}

// Keep nearby labels clear of the dots and each other. In a crowded or tiny image, leave
// the dot's tooltip and accessible name available if there is no free space beside it.
function placeLabel(
  x: number, y: number, viewport: Size, occupied: HotspotLabelRect[],
  radius: number, scale: number, mode: NonNullable<ImageHotspot['labelMode']>,
): HotspotLabelRect | undefined {
  const inset = 3;
  const clearance = 3;
  const preferredWidth = Math.min((mode === 'value' ? 96 : mode === 'name' ? 144 : 184) * scale, viewport.width - 2 * inset);
  const height = 25 * scale;
  if (preferredWidth < 44 || viewport.height < height + 2 * inset) return undefined;
  const gap = radius + 4;
  const clampY = (top: number) => Math.max(inset, Math.min(viewport.height - height - inset, top));
  for (const width of [preferredWidth, Math.max(44, preferredWidth * 0.8)]) {
    const right = x + gap;
    const left = x - gap - width;
    const centered = x - width / 2;
    const above = y - gap - height;
    const below = y + gap;
    const candidates = [
      [right, y - height / 2], [left, y - height / 2],
      [centered, above], [centered, below],
      [right, above], [left, above], [right, below], [left, below],
      [centered, above - height - clearance], [centered, below + height + clearance],
    ];
    for (const [left, top] of candidates) {
      const clampedLeft = Math.max(inset, Math.min(viewport.width - width - inset, left));
      const rect = { left: clampedLeft, top: clampY(top), width, height };
      if (occupied.every((other) =>
        rect.left + width + clearance <= other.left || other.left + other.width + clearance <= rect.left ||
        rect.top + height + clearance <= other.top || other.top + other.height + clearance <= rect.top)) return rect;
    }
  }
  return undefined;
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
