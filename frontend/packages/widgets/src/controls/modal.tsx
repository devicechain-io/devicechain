// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useLayoutEffect, useRef, useState, type ComponentPropsWithoutRef, type KeyboardEvent } from 'react';
import { createPortal } from 'react-dom';

import { inheritTheme, ModalPopups, popupStyle, rootFor } from './popup';

const FOCUSABLE = [
  'a[href]', 'button:not([disabled])', 'input:not([disabled]):not([type="hidden"])',
  'textarea:not([disabled])', '[contenteditable="true"]', '[tabindex]:not([tabindex="-1"])',
].join(',');

// Whether the browser can put focus on el: nothing between it and the document is display:none,
// and it is not itself visibility:hidden (visibility is inherited, so its computed value says).
function rendered(el: HTMLElement): boolean {
  const view = el.ownerDocument.defaultView;
  if (!view) return true;
  if (view.getComputedStyle(el).visibility === 'hidden') return false;
  for (let node: HTMLElement | null = el; node; node = node.parentElement) {
    if (view.getComputedStyle(node).display === 'none') return false;
  }
  return true;
}

function focusables(panel: HTMLElement): HTMLElement[] {
  return [...panel.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((el) =>
    !el.closest('[hidden]') && !el.matches(':disabled') && (!el.hasAttribute('tabindex') || el.tabIndex >= 0) && rendered(el),
  );
}

// Open modals, innermost last. Only the topmost owns the focus trap and the keys: a modal opened
// from inside another is a descendant in React's tree, so its events also reach the outer one.
const openModals: HTMLElement[] = [];

// Put focus back on the element that had it when the modal opened. If that element is disabled
// right now (a send in flight disables its button) focus goes there as soon as it is enabled,
// unless the user has moved focus somewhere else in the meantime.
function restoreFocus(target: HTMLElement) {
  const usable = () => target.isConnected && !target.matches(':disabled') && rendered(target);
  if (usable()) target.focus({ preventScroll: true });
  // The opener may be disabled by the same update that closed the modal, after this ran: a
  // browser then drops focus to the body. Look again once that update has landed.
  queueMicrotask(() => {
    if (!target.isConnected) return;
    const doc = target.ownerDocument;
    const root = target.getRootNode() as Document | ShadowRoot;
    const focusIsFree = () => root.activeElement === target || !doc.activeElement || doc.activeElement === doc.body;
    if (!focusIsFree() || (usable() && root.activeElement === target)) return;
    const finish = () => {
      observer.disconnect();
      doc.removeEventListener('focusin', finish, true);
    };
    const check = () => {
      if (!target.isConnected || !focusIsFree()) return finish();
      if (usable()) {
        finish();
        target.focus({ preventScroll: true });
        return;
      }
      // Watch the opener's ancestry as well as its own disabled attribute. A child
      // list change can detach it or move it under a different fieldset or root.
      observer.disconnect();
      for (let node: Node | null = target; node; node = node.parentNode ?? (node instanceof ShadowRoot ? node.host : null)) {
        observer.observe(node, { childList: true, attributes: true, attributeFilter: ['disabled', 'style', 'hidden', 'class'] });
      }
    };
    const observer = new MutationObserver(check);
    doc.addEventListener('focusin', finish, true);
    check();
  });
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
  const [popups] = useState(() => new Set<HTMLElement>());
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
    openModals.push(panel);
    const topmost = () => openModals[openModals.length - 1] === panel;
    focusFirst();
    // Focus that lands outside the dialog (a script, a click the backdrop did not catch) is
    // brought back, so the board beneath cannot be operated while the dialog is open.
    const keepFocus = (event: FocusEvent) => {
      if (!topmost()) return;
      const path = event.composedPath();
      if (!path.includes(panel) && ![...popups].some((popup) => path.includes(popup))) focusFirst();
    };
    doc.addEventListener('focusin', keepFocus, true);
    doc.addEventListener('fullscreenchange', place);
    return () => {
      doc.removeEventListener('focusin', keepFocus, true);
      doc.removeEventListener('fullscreenchange', place);
      host.remove();
      openModals.splice(openModals.indexOf(panel), 1);
      if (returnTo && returnTo !== doc.body) restoreFocus(returnTo);
    };
  }, [anchor, host, popups]);

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.defaultPrevented || openModals[openModals.length - 1] !== panelRef.current) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      onDismiss();
      return;
    }
    if (event.key !== 'Tab') return;
    const panel = panelRef.current!;
    // The portal roots can have board controls between them in DOM order. Step through
    // the dialog and its popups explicitly so native Tab never leaves this focus scope.
    const items = [panel, ...popups].flatMap(focusables);
    const index = items.findIndex((item) => item === event.target);
    const next = event.shiftKey
      ? (index > 0 ? items[index - 1] : items[items.length - 1])
      : (items[index + 1] ?? items[0]);
    event.preventDefault();
    (next ?? panel).focus({ preventScroll: true });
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
        <ModalPopups.Provider value={popups}>{children}</ModalPopups.Provider>
      </div>
    </div>,
    host,
  );
}
