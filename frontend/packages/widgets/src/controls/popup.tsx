// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useContext, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from 'react';
import { createPortal } from 'react-dom';

import { colors } from './base';

// Portals keep the modal's React context even when their DOM is outside the dialog.
export const ModalPopups = createContext<Set<HTMLElement> | null>(null);

export const popupStyle: CSSProperties = {
  boxSizing: 'border-box', color: colors.foreground, background: colors.card,
  border: `1px solid ${colors.border}`, borderRadius: 7, boxShadow: '0 6px 24px #0004',
  font: 'inherit',
};

export function rootFor(anchor: Element) {
  const root = anchor.getRootNode();
  // Keep overlays under the fullscreen element and within the embedding shadow tree.
  if (root instanceof ShadowRoot) return root.fullscreenElement ?? root;
  const { body, fullscreenElement } = anchor.ownerDocument;
  return fullscreenElement && !fullscreenElement.contains(body) ? fullscreenElement : body;
}

// An overlay portalled out of the board loses the board's theme variables and font; copy them
// from the element it belongs to.
export function inheritTheme(anchor: Element, panel: HTMLElement) {
  const inherited = anchor.ownerDocument.defaultView!.getComputedStyle(anchor);
  for (const name of ['foreground', 'muted-foreground', 'background', 'card', 'border', 'input', 'primary', 'primary-foreground']) {
    const value = inherited.getPropertyValue(`--${name}`);
    if (value) panel.style.setProperty(`--${name}`, value);
  }
  panel.style.fontFamily = inherited.fontFamily;
  panel.style.direction = inherited.direction;
}

export function Popup({ anchor, children, tooltip = false, style, popupRef }: {
  anchor: Element;
  children: ReactNode;
  tooltip?: boolean;
  style?: CSSProperties;
  popupRef?: RefObject<HTMLDivElement | null>;
}) {
  const ownRef = useRef<HTMLDivElement>(null);
  const ref = popupRef ?? ownRef;
  const modalPopups = useContext(ModalPopups);
  // Move the portal host across fullscreen changes so an open form keeps its state.
  const [host] = useState(() => {
    const node = anchor.ownerDocument.createElement('div');
    node.style.display = 'contents';
    return node;
  });
  useLayoutEffect(() => {
    const panel = ref.current!;
    modalPopups?.add(panel);
    const doc = anchor.ownerDocument;
    const view = doc.defaultView!;
    inheritTheme(anchor, panel);
    const place = () => {
      const rect = anchor.getBoundingClientRect();
      const width = panel.offsetWidth;
      const height = panel.offsetHeight;
      const left = tooltip ? rect.left + (rect.width - width) / 2 : rect.left;
      const top = rect.bottom + 5 + height > view.innerHeight - 8 && rect.top - 5 - height >= 8
        ? rect.top - 5 - height : rect.bottom + 5;
      panel.style.left = `${Math.max(8, Math.min(left, view.innerWidth - width - 8))}px`;
      panel.style.top = `${Math.max(8, Math.min(top, view.innerHeight - height - 8))}px`;
    };
    const syncRoot = () => {
      const root = rootFor(anchor);
      if (host.parentNode !== root) {
        // Moving a node drops focus and the caret from a field inside it. Put both back.
        const focused = (anchor.getRootNode() as Document | ShadowRoot).activeElement;
        const field = focused instanceof HTMLElement && host.contains(focused) ? focused : undefined;
        const selection = field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement
          ? [field.selectionStart, field.selectionEnd, field.selectionDirection] as const : undefined;
        root.appendChild(host);
        if (field && field.isConnected) {
          field.focus({ preventScroll: true });
          if (selection && selection[0] !== null && selection[1] !== null) {
            (field as HTMLInputElement).setSelectionRange(selection[0], selection[1], selection[2] ?? undefined);
          }
        }
      }
      place();
    };
    syncRoot();
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(place);
    observer?.observe(panel);
    doc.addEventListener('fullscreenchange', syncRoot);
    view.addEventListener('resize', place);
    // Scroll events inside a shadow tree don't cross its boundary.
    const tree = anchor.getRootNode();
    tree.addEventListener('scroll', place, true);
    view.addEventListener('scroll', place, true);
    return () => {
      modalPopups?.delete(panel);
      observer?.disconnect();
      doc.removeEventListener('fullscreenchange', syncRoot);
      tree.removeEventListener('scroll', place, true);
      view.removeEventListener('scroll', place, true);
      view.removeEventListener('resize', place);
      host.remove();
    };
  }, [anchor, host, modalPopups, ref, tooltip]);

  return createPortal(<div ref={ref} style={{
    ...popupStyle, position: 'fixed', inset: 'auto', margin: 0, zIndex: tooltip ? 1100 : 1000,
    maxWidth: 'calc(100vw - 16px)', maxHeight: 'calc(100dvh - 16px)', overflow: 'auto', ...style,
  }}>{children}</div>, host);
}
