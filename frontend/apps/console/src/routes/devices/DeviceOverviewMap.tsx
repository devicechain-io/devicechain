// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { loadLandStyle, rasterStyleFor } from '@devicechain/widgets';
import { renderableBasemap } from '@devicechain/client';
import type { Map as MapLibreMap, Marker } from 'maplibre-gl';
import { useTenantBasemap } from '@/auth/TenantProvider';
import { loadMapLibre } from '@/map-runtime';

export default function DeviceOverviewMap({ latitude, longitude }: { latitude: number; longitude: number }) {
  const { t } = useTranslation('devices');
  const basemap = renderableBasemap(useTenantBasemap());
  const tileUrl = basemap?.tileUrl;
  const attribution = basemap?.attribution;
  const container = useRef<HTMLDivElement>(null);
  const map = useRef<MapLibreMap | null>(null);
  const marker = useRef<Marker | null>(null);
  const [status, setStatus] = useState<'loading' | 'ready' | 'failed'>('loading');

  useEffect(() => {
    let cancelled = false;
    setStatus('loading');
    Promise.all([
      loadMapLibre(),
      tileUrl && attribution ? rasterStyleFor(tileUrl, attribution) : loadLandStyle(),
    ]).then(([maplibre, style]) => {
      if (cancelled || !container.current) return;
      map.current = new maplibre.Map({
        container: container.current,
        style: style as never,
        interactive: false,
        zoom: tileUrl ? 12 : 3,
      });
      marker.current = new maplibre.Marker({ color: '#2563eb' });
      setStatus('ready');
    }).catch(() => {
      if (!cancelled) setStatus('failed');
    });
    return () => {
      cancelled = true;
      marker.current?.remove();
      map.current?.remove();
      marker.current = null;
      map.current = null;
    };
  }, [tileUrl, attribution]);

  useEffect(() => {
    if (status !== 'ready' || !map.current || !marker.current) return;
    map.current.setCenter([longitude, latitude]);
    marker.current.setLngLat([longitude, latitude]).addTo(map.current);
  }, [latitude, longitude, status]);

  return (
    <div className="relative h-36 overflow-hidden rounded-md border border-border bg-muted">
      <div className="size-full" ref={container} />
      {status !== 'ready' && (
        <p className="absolute inset-0 grid place-items-center p-3 text-sm text-muted-foreground" role="status">
          {t(status === 'failed' ? 'overviewMapUnavailable' : 'overviewMapLoading')}
        </p>
      )}
    </div>
  );
}
