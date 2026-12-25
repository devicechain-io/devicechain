// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { ChevronDown } from 'lucide-react';
import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';
import { HiddenField } from './fields';

interface SelectProps {
  label: string;
  options: { value: string; label: string }[];
  value?: string;
  defaultValue?: string;
  onValueChange?: (value: string) => void;
  name?: string;
  compact?: boolean;
}

export function Select({ label, options, value, defaultValue = '', onValueChange, name, compact }: SelectProps) {
  const id = useId();
  const listId = `${id}-list`;
  const [uncontrolledValue, setUncontrolledValue] = useState(defaultValue);
  const selectedIndex = Math.max(0, options.findIndex(option => option.value === (value ?? uncontrolledValue)));
  const selected = options[selectedIndex];
  const [active, setActive] = useState<number | null>(null);
  const activeOption = useRef<HTMLLIElement>(null);
  const search = useRef({ text: '', time: 0 });
  const open = active !== null;

  useEffect(() => {
    activeOption.current?.scrollIntoView?.({ block: 'nearest' });
  }, [active]);

  function choose(index: number) {
    setActive(null);
    const option = options[index];
    if (!option) return;
    if (value === undefined) setUncontrolledValue(option.value);
    onValueChange?.(option.value);
  }

  function onKeyDown(event: KeyboardEvent<HTMLButtonElement>) {
    switch (event.key) {
      case 'ArrowDown':
      case 'ArrowUp':
        event.preventDefault();
        setActive(active === null ? selectedIndex : Math.max(0, Math.min(
          options.length - 1, active + (event.key === 'ArrowDown' ? 1 : -1),
        )));
        return;
      case 'Home':
      case 'End':
        event.preventDefault();
        setActive(event.key === 'Home' ? 0 : options.length - 1);
        return;
      case 'Enter':
      case ' ':
        event.preventDefault();
        if (active === null) setActive(selectedIndex);
        else choose(active);
        return;
      case 'Escape':
        if (open) {
          event.preventDefault();
          event.stopPropagation();
          setActive(null);
        }
        return;
      case 'Tab':
        setActive(null);
        return;
    }

    if (event.key.length !== 1 || event.altKey || event.ctrlKey || event.metaKey) return;
    const now = Date.now();
    const key = event.key.toLocaleLowerCase();
    const previous = now - search.current.time < 600 ? search.current.text : '';
    const text = previous === key ? key : previous + key;
    search.current = { text, time: now };
    const start = (active ?? selectedIndex) + (text.length === 1 ? 1 : 0);
    const ordered = options.slice(start).concat(options.slice(0, start));
    const match = ordered.find(option => option.label.toLocaleLowerCase().startsWith(text));
    if (!match) return;
    event.preventDefault();
    if (open) setActive(options.indexOf(match));
    else choose(options.indexOf(match));
  }

  return (
    <div className={compact ? 'relative' : 'relative grid gap-2'}>
      <label id={`${id}-label`} htmlFor={id} className={compact ? 'sr-only' : undefined}>{label}</label>
      <button id={id} type="button" role="combobox" aria-labelledby={`${id}-label`}
        aria-expanded={open} aria-controls={listId} aria-activedescendant={open ? `${listId}-${active}` : undefined}
        className={compact ? 'flex h-10 items-center gap-2 rounded-md px-2 text-sm hover:bg-muted' : 'field items-center justify-between gap-3'}
        onClick={() => setActive(open ? null : selectedIndex)} onKeyDown={onKeyDown} onBlur={() => setActive(null)}>
        {selected?.label}<ChevronDown size={14} aria-hidden />
      </button>
      <ul id={listId} role="listbox" aria-labelledby={`${id}-label`} hidden={!open}
        className={`absolute top-full z-10 mt-1 max-h-60 w-max min-w-full overflow-y-auto rounded-md border bg-card p-1 text-sm shadow-lg ${compact ? 'end-0' : 'start-0'}`}>
        {options.map((option, index) => (
          <li key={option.value} id={`${listId}-${index}`} role="option" aria-selected={index === selectedIndex}
            ref={index === active ? activeOption : null}
            className="cursor-pointer rounded px-3 py-2 hover:bg-muted data-active:bg-muted aria-selected:font-semibold"
            data-active={index === active ? '' : undefined}
            onMouseDown={event => event.preventDefault()} onClick={() => choose(index)}>
            {option.label}
          </li>
        ))}
      </ul>
      {name && selected && <HiddenField name={name} value={selected.value} />}
    </div>
  );
}
