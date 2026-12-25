// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useId, useRef, useState, type ComponentPropsWithRef, type KeyboardEvent } from 'react';

import { Button, colors } from './base';
import { Popup } from './popup';

interface Option { value: string; label: string }

export function Select({ options, value, onValueChange, placeholder, disabled, style, ...props }: {
  options: readonly Option[];
  value: string;
  onValueChange: (value: string) => void;
  placeholder?: string;
} & Omit<ComponentPropsWithRef<'button'>, 'value' | 'ref'>) {
  const id = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [position, setPosition] = useState(0);
  const search = useRef({ at: 0, text: '' });
  const selected = options.findIndex((option) => option.value === value);
  const active = Math.min(position, options.length - 1);

  useEffect(() => {
    if (!open) return;
    const button = trigger.current!;
    const closeOutside = (event: Event) => {
      if (event.composedPath().includes(button) || (panel.current && event.composedPath().includes(panel.current))) return;
      setOpen(false);
    };
    const root = button.getRootNode();
    root.addEventListener('pointerdown', closeOutside);
    root.addEventListener('focusin', closeOutside);
    const close = () => setOpen(false);
    button.ownerDocument.addEventListener('fullscreenchange', close);
    return () => {
      root.removeEventListener('pointerdown', closeOutside);
      root.removeEventListener('focusin', closeOutside);
      button.ownerDocument.removeEventListener('fullscreenchange', close);
    };
  }, [open]);

  useEffect(() => {
    if (open) panel.current?.querySelector('[data-active]')?.scrollIntoView?.({ block: 'nearest' });
  }, [open, active]);

  const show = (index: number) => {
    if (!options.length) return;
    setPosition(Math.max(0, index));
    setOpen(true);
  };

  const choose = (index: number) => {
    setOpen(false);
    const option = options[index];
    if (option && value !== option.value) onValueChange(option.value);
  };

  function keyboard(event: KeyboardEvent<HTMLButtonElement>) {
    switch (event.key) {
      case 'ArrowDown':
      case 'ArrowUp': {
        const delta = event.key === 'ArrowDown' ? 1 : -1;
        if (!open) show(selected < 0 && delta < 0 ? options.length - 1 : selected);
        else setPosition(Math.max(0, Math.min(options.length - 1, active + delta)));
        break;
      }
      case 'Home': show(0); break;
      case 'End': show(options.length - 1); break;
      case 'Enter':
      case ' ': if (open) choose(active); else show(selected); break;
      case 'Escape':
        if (!open) return;
        event.stopPropagation();
        setOpen(false);
        break;
      case 'Tab': setOpen(false); return;
      default: {
        if (event.key.length !== 1 || event.ctrlKey || event.metaKey || event.altKey) return;
        const at = Date.now();
        const char = event.key.toLocaleLowerCase();
        const previous = at - search.current.at < 700 ? search.current.text : '';
        const prefix = previous === char ? char : previous + char;
        search.current = { at, text: prefix };
        const start = prefix.length > 1 ? 0 : (open ? active : selected) + 1;
        const matches = options.map((option) => option.label.toLocaleLowerCase().startsWith(prefix));
        const index = matches.findIndex((matches, index) => matches && index >= start);
        const next = index < 0 ? matches.indexOf(true) : index;
        if (next >= 0) show(next);
      }
    }
    event.preventDefault();
  }

  return <>
    <Button {...props} id={props.id ?? `${id}-trigger`} value={value} ref={trigger} role="combobox" disabled={disabled} aria-expanded={open}
      aria-controls={open ? id : undefined} aria-activedescendant={open && active >= 0 ? `${id}-${active}` : undefined}
      onKeyDown={keyboard} onClick={() => open ? setOpen(false) : show(selected)}
      style={{ display: 'inline-flex', alignItems: 'center', gap: 8, justifyContent: 'space-between', textAlign: 'start', ...style }}>
      <span style={{ overflowWrap: 'anywhere' }}>{options[selected]?.label ?? placeholder ?? ''}</span>
      <span aria-hidden="true" style={{ fontSize: '0.75em' }}>⌄</span>
    </Button>
    {open && !disabled && trigger.current && <Popup anchor={trigger.current} popupRef={panel} style={{
      minWidth: Math.min(trigger.current.offsetWidth, 280), maxHeight: 'min(18rem, 65dvh)', padding: 3,
    }}>
      <div id={id} role="listbox" aria-labelledby={props['aria-label'] ? undefined : props.id ?? `${id}-trigger`} aria-label={props['aria-label']}>
        {options.map((option, index) => <div
          key={option.value} id={`${id}-${index}`} role="option" aria-selected={index === selected}
          data-active={active === index ? '' : undefined}
          onPointerMove={(event) => { if (event.pointerType === 'mouse') setPosition(index); }}
          onMouseDown={(event) => event.preventDefault()} onClick={() => choose(index)}
          style={{
            padding: '6px 10px', borderRadius: 4, cursor: 'pointer', overflowWrap: 'anywhere',
            background: active === index ? colors.primary : undefined,
            color: active === index ? colors.primaryForeground : undefined,
            fontWeight: index === selected ? 600 : undefined,
          }}>{option.label}</div>)}
      </div>
    </Popup>}
  </>;
}
