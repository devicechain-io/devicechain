// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useLayoutEffect, useRef, useState, type ComponentPropsWithoutRef, type KeyboardEvent } from 'react';
import { createPortal } from 'react-dom';

import { inheritTheme, popupStyle, rootFor } from './popup';

const FOCUSABLE = [
  'a[href]', 'button:not([disabled])', 'input:not([disabled]):not([type="hidden"])',
  'textarea:not([disabled])', '[contenteditable="true"]', '[tabindex]:not([tabindex="-1"])',
].join(',');

function focusables(panel: HTMLElement): HTMLElement[] {
  return [...panel.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((el) => !el.closest('[hidden]'));
}

// Modal is the library's modal dialog, built rather than borrowed from the browser's <dialog>:
// showModal() is missing in some embedded browsers (opening the review would throw and leave the
// operator nothing to confirm), and the rest of the library draws its own surfaces too. It owns
// what the native element gave: role="dialog" with aria-modal, focus moved inside on open and
// kept there (Tab and Shift+Tab wrap; focus that escapes is pulled back), Escape to dismiss, a
// backdrop that takes the presses meant for the board beneath, and focus returned on close. Like
// Popup, the surface is portalled to the document (or the embedding shadow root, or the
// fullscreen element) so no widget's clipping cuts it off, and it carries the board's theme.
export function Modal({ onDismiss, style, children, ...props }: ComponentPropsWithoutRef<'div'> & { onDismiss: () => void }) {
  // An inline marker, so the surface knows which document, shadow tree and theme it belongs to.
  const [anchor, setAnchor] = useState<HTMLSpanElement | null>(null);
  return <>
    <span ref={setAnchor} hidden data-modal-anchor="" />
    {anchor && <ModalSurface anchor={anchor} onDismiss={onDismiss} style={style} {...props}>{children}</ModalSurface>}
  </>;
}

function ModalSurface({ anchor, onDismiss, style, children, ...props }: ComponentPropsWithoutRef<'div'> & {
  anchor: HTMLElement;
  onDismiss: () => void;
}) {
  const panelRef = useRef<HTMLDivElement>(null);
  const backdropRef = useRef<HTMLDivElement>(null);
  const [host] = useState(() => {
    const node = anchor.ownerDocument.createElement('div');
    node.style.display = 'contents';
    return node;
  });

  useLayoutEffect(() => {
    const panel = panelRef.current!;
    const doc = anchor.ownerDocument;
    const tree = anchor.getRootNode() as Document | ShadowRoot;
    const returnTo = tree.activeElement instanceof HTMLElement ? tree.activeElement : null;
    inheritTheme(anchor, backdropRef.current!);
    const place = () => {
      const root = rootFor(anchor);
      if (host.parentNode !== root) root.appendChild(host);
    };
    place();
    const focusFirst = () => (focusables(panel)[0] ?? panel).focus({ preventScroll: true });
    focusFirst();
    // Focus that lands outside the dialog (a script, a click the backdrop did not catch) is
    // brought back, so the board beneath cannot be operated while the dialog is open.
    const keepFocus = (event: FocusEvent) => {
      const target = event.composedPath()[0];
      if (target instanceof Node && !panel.contains(target)) focusFirst();
    };
    doc.addEventListener('focusin', keepFocus, true);
    doc.addEventListener('fullscreenchange', place);
    return () => {
      doc.removeEventListener('focusin', keepFocus, true);
      doc.removeEventListener('fullscreenchange', place);
      host.remove();
      if (returnTo?.isConnected) returnTo.focus({ preventScroll: true });
    };
  }, [anchor, host]);

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      onDismiss();
      return;
    }
    if (event.key !== 'Tab') return;
    const panel = panelRef.current!;
    const items = focusables(panel);
    const active = (panel.getRootNode() as Document | ShadowRoot).activeElement;
    if (items.length === 0) {
      event.preventDefault();
      panel.focus({ preventScroll: true });
    } else if (event.shiftKey && (active === items[0] || active === panel)) {
      event.preventDefault();
      items[items.length - 1].focus({ preventScroll: true });
    } else if (!event.shiftKey && active === items[items.length - 1]) {
      event.preventDefault();
      items[0].focus({ preventScroll: true });
    }
  };

  return createPortal(
    <div
      ref={backdropRef}
      data-modal-backdrop=""
      // A press on the backdrop neither reaches the board nor moves focus out of the dialog.
      onMouseDown={(event) => { if (event.target === event.currentTarget) event.preventDefault(); }}
      style={{
        position: 'fixed', inset: 0, zIndex: 1000, display: 'flex', alignItems: 'center', justifyContent: 'center',
        padding: 16, boxSizing: 'border-box', background: '#0007',
      }}
    >
      <div
        {...props}
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        tabIndex={-1}
        onKeyDown={onKeyDown}
        style={{ ...popupStyle, maxHeight: 'calc(100dvh - 32px)', overflow: 'auto', outline: 'none', ...style }}
      >
        {children}
      </div>
    </div>,
    host,
  );
}
