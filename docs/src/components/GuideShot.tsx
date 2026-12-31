// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import React, {useEffect, useRef, useState} from 'react';
import {translate} from '@docusaurus/Translate';
import styles from './GuideShot.module.css';
import useBaseUrl from '@docusaurus/useBaseUrl';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import {useDocsVersion} from '@docusaurus/plugin-content-docs/client';
// Written by scripts/fetch-guide-assets.mjs from the guide-assets commit pinned for each
// docs version. A missing file fails the webpack build, which is the point.
import indexJson from '@site/static/img/guide/index.json';

interface Shot {
  locales: string[];
  width: number;
  height: number;
}
interface Index {
  /** Docs version ("current", "2.0") to the folder of its pictures. */
  versions: Record<string, string>;
  /** Folder to its shots. */
  shots: Record<string, Record<string, Shot>>;
}

const index = indexJson as unknown as Index;
const FALLBACK_LOCALE = 'en';

export interface GuideShotProps {
  /** Capture id, e.g. "devices-list"; must exist in the fetched manifest. */
  id: string;
  /** Describes the screen for a reader who cannot see it. Required. */
  alt: string;
}

/**
 * A console screenshot from the guide-assets set of the page's docs version. Uses the current locale's
 * capture, or English when that locale has none (zh-CN always does today).
 * An unknown id throws, which fails the docs build.
 */
export default function GuideShot({id, alt}: GuideShotProps): React.JSX.Element {
  const {i18n} = useDocusaurusContext();
  const {version} = useDocsVersion();
  const folder = index.versions[version];
  const shots = index.shots[folder];
  const shot = shots && Object.prototype.hasOwnProperty.call(shots, id) ? shots[id] : undefined;
  if (!shot) {
    throw new Error(`GuideShot: unknown id "${id}" (not in the guide-assets manifest of docs version ${version})`);
  }
  if (!alt || !alt.trim()) {
    throw new Error(`GuideShot: "${id}" needs alt text`);
  }
  const locale = shot.locales.includes(i18n.currentLocale) ? i18n.currentLocale : FALLBACK_LOCALE;
  if (!shot.locales.includes(locale)) {
    throw new Error(`GuideShot: "${id}" has no "${locale}" capture`);
  }
  const src = useBaseUrl(`/img/guide/${folder}/${id}.${locale}.webp`);
  return <Zoomable src={src} alt={alt} width={shot.width} height={shot.height} />;
}

/**
 * A native <dialog> lightbox (no dependency). showModal() gives the focus trap, inert
 * background, Escape-to-close and focus return to the trigger. The capture is served as a
 * single full-resolution file, so the enlarged view uses the same src. Nothing here touches
 * the DOM until an event or effect runs, so server rendering is unaffected.
 */
function Zoomable({src, alt, width, height}: {src: string; alt: string; width: number; height: number}): React.JSX.Element {
  const [open, setOpen] = useState(false);
  const [actual, setActual] = useState(false);
  const dialogRef = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const dlg = dialogRef.current;
    if (open && dlg && !dlg.open) {
      dlg.showModal();
    }
  }, [open]);

  const close = () => {
    dialogRef.current?.close();
  };
  const onClosed = () => {
    setOpen(false);
    setActual(false);
  };

  const enlarge = translate({id: 'guideShot.enlarge', message: 'Enlarge image', description: 'Prefix of the accessible name of a guide screenshot button; the image description follows'});
  const closeLabel = translate({id: 'guideShot.close', message: 'Close', description: 'Button that closes the enlarged guide screenshot'});
  const toggleLabel = translate({id: 'guideShot.toggleSize', message: 'Toggle between fitted and full size', description: 'Accessible hint on the enlarged guide screenshot'});

  return (
    <>
      <button type="button" className={styles.trigger} aria-label={`${enlarge}: ${alt}`} aria-haspopup="dialog" onClick={() => setOpen(true)}>
        <img src={src} alt="" aria-hidden="true" width={width} height={height} loading="lazy" decoding="async" className={styles.thumb} />
        <span className={styles.badge} aria-hidden="true">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round">
            <circle cx="11" cy="11" r="7" />
            <path d="M21 21l-4.3-4.3M11 8v6M8 11h6" />
          </svg>
        </span>
      </button>
      {open && (
        <dialog
          ref={dialogRef}
          className={styles.dialog}
          aria-label={alt}
          onClose={onClosed}
          onClick={(e) => {
            if (e.target === e.currentTarget) close();
          }}
        >
          <button type="button" className={styles.close} onClick={close}>
            {closeLabel}
          </button>
          <div
            className={styles.stage}
            onClick={(e) => {
              if (e.target === e.currentTarget) close();
            }}
          >
            <img
              src={src}
              alt={alt}
              width={width}
              height={height}
              title={toggleLabel}
              className={actual ? `${styles.image} ${styles.imageActual}` : styles.image}
              onClick={() => setActual((v) => !v)}
            />
          </div>
        </dialog>
      )}
    </>
  );
}
