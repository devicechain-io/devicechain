// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cloneElement, useEffect, useLayoutEffect, useRef, useState, type ComponentProps, type ComponentPropsWithoutRef, type DOMAttributes, type ReactElement } from 'react';

import { Button } from './base';
import { Popup } from './popup';

type Trigger = DOMAttributes<Element> & { 'aria-description'?: string };

export function Tooltip({ children, text, clipped }: {
  children: ReactElement<Trigger>;
  text?: string | null;
  clipped?: boolean;
}) {
  const [anchor, setAnchor] = useState<Element | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const over = useRef(false);
  const focused = useRef(false);
  useEffect(() => () => clearTimeout(timer.current), []);

  const hide = () => {
    clearTimeout(timer.current);
    setAnchor(null);
  };
  if (!text) return children;

  return <>
    {cloneElement(children, {
      'aria-description': clipped ? children.props['aria-description'] : children.props['aria-description'] ?? text,
      onPointerEnter: (event) => {
        children.props.onPointerEnter?.(event);
        if (event.pointerType === 'touch' || (clipped && !isClipped(event.currentTarget))) return;
        over.current = true;
        const target = event.currentTarget;
        clearTimeout(timer.current);
        timer.current = setTimeout(() => setAnchor(target), 350);
      },
      onPointerLeave: (event) => {
        children.props.onPointerLeave?.(event);
        over.current = false;
        if (!focused.current) hide();
      },
      onFocus: (event) => {
        children.props.onFocus?.(event);
        focused.current = true;
        if (!clipped || isClipped(event.currentTarget)) setAnchor(event.currentTarget);
      },
      onBlur: (event) => {
        children.props.onBlur?.(event);
        focused.current = false;
        if (!over.current) hide();
      },
      onKeyDown: (event) => {
        children.props.onKeyDown?.(event);
        if (event.key === 'Escape' && anchor) {
          event.stopPropagation();
          hide();
        }
      },
    })}
    {anchor?.isConnected && <Bubble anchor={anchor} text={text} onDismiss={hide} />}
  </>;
}

function Bubble({ anchor, text, onDismiss }: { anchor: Element; text: string; onDismiss: () => void }) {
  // A pointer can open the tooltip while keyboard focus is elsewhere in the document.
  useEffect(() => {
    const document = anchor.ownerDocument;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !event.defaultPrevented) onDismiss();
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [anchor, onDismiss]);
  return <Popup anchor={anchor} tooltip style={{
    padding: '5px 8px', width: 'max-content', maxWidth: 'min(20rem, calc(100vw - 16px))',
    whiteSpace: 'pre-line', overflowWrap: 'anywhere', fontSize: 'max(12px, var(--dc-font-floor, 0px))', pointerEvents: 'none',
  }}><span role="tooltip" aria-hidden="true">{text}</span></Popup>;
}

// Boards and dense tables share one tooltip for each group of controls.
export function TooltipScope({ children, attribute = 'data-widget-tooltip' }: {
  children: ReactElement<Trigger>;
  attribute?: 'data-widget-tooltip' | 'data-widget-frame-tooltip';
}) {
  const [anchor, setAnchor] = useState<Element | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);

  const trigger = (target: EventTarget | null) => target instanceof Element ? target.closest(`[${attribute}]`) : null;
  const clear = () => {
    clearTimeout(timer.current);
    setAnchor(null);
  };
  const text = anchor?.getAttribute(attribute) || anchor?.getAttribute('aria-description');
  return <>
    {cloneElement(children, {
      onPointerOver: (event) => {
        if (event.pointerType === 'touch') return;
        const target = trigger(event.target);
        if (!target || target === trigger(event.relatedTarget)) return;
        clearTimeout(timer.current);
        timer.current = setTimeout(() => setAnchor(target), 350);
      },
      onPointerOut: (event) => {
        const target = trigger(event.target);
        if (target && target !== trigger(event.relatedTarget) && !target.matches(':focus-visible')) clear();
      },
      onFocus: (event) => {
        clearTimeout(timer.current);
        setAnchor(trigger(event.target));
      },
      onBlur: clear,
      onKeyDown: (event) => {
        if (event.key === 'Escape' && anchor) {
          event.stopPropagation();
          clear();
        }
      },
    })}
    {anchor?.isConnected && text && <Bubble anchor={anchor} text={text} onDismiss={clear} />}
  </>;
}

function isClipped(node: Element) {
  return node.scrollWidth > node.clientWidth || node.scrollHeight > node.clientHeight;
}

const watch = new WeakMap<Element, () => void>();
let observer: ResizeObserver | undefined;

export function TruncatedText({ children, style, ...props }: ComponentPropsWithoutRef<'span'> & { children: string }) {
  const ref = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const node = ref.current!;
    const measure = () => {
      if (isClipped(node)) node.tabIndex = 0;
      else node.removeAttribute('tabindex');
    };
    if (typeof ResizeObserver === 'undefined') return;
    // One observer batches layout reads even for hundreds of cells.
    observer ??= new ResizeObserver((entries) => {
      for (const entry of entries) watch.get(entry.target)?.();
    });
    watch.set(node, measure);
    observer.observe(node);
    return () => {
      observer?.unobserve(node);
      watch.delete(node);
    };
  }, []);
  useLayoutEffect(() => {
    // ResizeObserver detects box changes, but a changed string may keep the same box.
    const node = ref.current!;
    const view = node.ownerDocument.defaultView;
    const frame = view?.requestAnimationFrame(() => watch.get(node)?.());
    return () => { if (frame !== undefined) view?.cancelAnimationFrame(frame); };
  }, [children]);
  return <Tooltip text={children} clipped><span {...props} ref={ref} style={{
    display: 'block', minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', ...style,
  }}>{children}</span></Tooltip>;
}

export function TooltipButton({ tip, ...props }: ComponentProps<typeof Button> & { tip?: string }) {
  return <Tooltip text={tip}><Button {...props} /></Tooltip>;
}
