// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A searchable single-select dropdown (a "combobox"). Use it wherever a field is
// really a choice from a known set — a tenant token, a role token — instead of a
// free-text Input the user has to type exactly. Built on the Popover primitive;
// no extra dependency beyond @radix-ui/react-popover.

import { isClipped, TextTooltip } from '@/components/ui/tooltip';
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, ChevronsUpDown, X } from 'lucide-react';
import { cn } from '@/lib/utils';
import { FIELD_POPOVER_WIDTH } from './popover-width';
import { useFormFieldId, useFormFieldLabelId } from './form-field-context';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { IconButton } from '@/components/ui/icon-button';

export interface ComboboxOption {
  value: string;
  // Display label; falls back to the value when omitted.
  label?: string;
  // Optional muted secondary line (e.g. an authority pattern or tenant name).
  description?: string;
  // Show the label in full, wrapping onto further lines, instead of truncating it with an
  // ellipsis. For a label whose tail is the point (a token named in a message).
  wrap?: boolean;
}

export const optionLabel = (o: ComboboxOption) => o.label ?? o.value;

// filterOptions keeps options whose value/label/description contains the query
// (case-insensitive). Shared with MultiSelect.
export function filterOptions(options: ComboboxOption[], query: string): ComboboxOption[] {
  const q = query.trim().toLowerCase();
  if (!q) return options;
  return options.filter(
    (o) =>
      o.value.toLowerCase().includes(q) ||
      (o.label?.toLowerCase().includes(q) ?? false) ||
      (o.description?.toLowerCase().includes(q) ?? false),
  );
}

const triggerClasses =
  'flex h-10 w-full items-center justify-between gap-2 rounded-md border border-input bg-background px-3 py-2 text-sm ring-offset-background placeholder:text-muted-foreground focus:outline-none focus:ring-2 focus:ring-ring focus:ring-offset-2 disabled:cursor-not-allowed disabled:opacity-50';

export function ComboboxClear({ triggerId, onClear }: { triggerId: string; onClear: () => void }) {
  const { t } = useTranslation('common');
  return (
    <IconButton label={t('clear')} variant="quiet" className="absolute end-1 top-1/2 -translate-y-1/2" onClick={() => {
      document.getElementById(triggerId)?.focus();
      onClear();
    }}>
      <X size={14} aria-hidden />
    </IconButton>
  );
}

interface ComboboxProps {
  options: ComboboxOption[];
  value: string;
  onChange: (value: string) => void;
  id?: string;
  placeholder?: string;
  searchPlaceholder?: string;
  emptyMessage?: string;
  disabled?: boolean;
  // When true (default), a clear button appears once a value is selected.
  allowClear?: boolean;
  // The control's accessible name, for a combobox with no visible <label> — one
  // of a repeated row of them, say. The trigger renders the SELECTED VALUE as its
  // content, so without this a screen reader announces the current choice and
  // nothing about what is being chosen.
  //
  // 🔴 Applied as aria-labelledby pointing at BOTH a hidden label and the trigger
  // value text, not as a plain aria-label. aria-label REPLACES an element's content
  // as its accessible name, so naming the control that way would trade one half
  // of the announcement for the other: "Entity type" with no indication of what
  // is currently selected. Referencing the value's span keeps both, even when a
  // native label also names the trigger.
  ariaLabel?: string;
  /** A filter in the row above a list: as wide as its longest choice, and the row's height. */
  filter?: boolean;
  className?: string;
}

export function Combobox({
  options,
  value,
  onChange,
  id,
  // Defaults resolve to the shared `common` strings below (a default parameter
  // can't call the hook), so an unset placeholder is localized, not English.
  placeholder,
  searchPlaceholder,
  emptyMessage,
  disabled,
  allowClear = true,
  ariaLabel,
  filter,
  className,
}: ComboboxProps) {
  const { t } = useTranslation('common');
  const generatedId = useId();
  const triggerId = useFormFieldId(id) ?? `combobox-${generatedId}`;
  const fieldLabelId = useFormFieldLabelId(triggerId);
  const valueId = `${triggerId}-value`;
  const labelId = `${triggerId}-label`;
  const placeholderText = placeholder ?? t('select');
  const searchPlaceholderText = searchPlaceholder ?? t('search');
  const emptyMessageText = emptyMessage ?? t('noMatches');
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const activeRef = useRef<HTMLButtonElement>(null);
  const valueRef = useRef<HTMLSpanElement>(null);

  const filtered = useMemo(() => filterOptions(options, query), [options, query]);
  const selected = options.find((o) => o.value === value) ?? null;
  const longest = filter
    ? options.map(optionLabel).reduce((a, b) => (b.length > a.length ? b : a), placeholderText)
    : undefined;
  const showClear = allowClear && !!selected && !disabled;

  // Reset the search and highlight each time the popover opens.
  useEffect(() => {
    if (open) {
      setQuery('');
      setActive(0);
    }
  }, [open]);

  useEffect(() => {
    activeRef.current?.scrollIntoView({ block: 'nearest' });
  }, [active]);

  const choose = (v: string) => {
    onChange(v);
    setOpen(false);
  };

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (!(e.target instanceof HTMLInputElement)) return;
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setActive((i) => Math.min(i + 1, filtered.length - 1));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setActive((i) => Math.max(i - 1, 0));
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (filtered[active]) choose(filtered[active].value);
    }
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      {ariaLabel && (
        <span id={labelId} className="sr-only">
          {ariaLabel}
        </span>
      )}
      <div className="relative min-w-0">
        <TextTooltip
          text={selected ? optionLabel(selected) : undefined}
          canOpen={() => !open && isClipped(valueRef.current)}
        >
          <PopoverTrigger
            id={triggerId}
            data-shot="combobox"
            type="button"
            aria-labelledby={ariaLabel ? `${labelId} ${valueId}` : fieldLabelId ? `${fieldLabelId} ${valueId}` : undefined}
            disabled={disabled}
            data-state={open ? 'open' : 'closed'}
            className={cn(triggerClasses, 'max-sm:min-h-10 max-sm:max-w-full [@media(hover:none)]:h-auto [@media(hover:none)]:min-h-10', selected?.wrap && 'h-auto min-h-10', filter && 'h-9 sm:w-auto sm:max-w-72', showClear && 'pe-8 max-sm:pe-11', className)}
          >
            <span
              id={valueId}
              ref={valueRef}
              // The longest choice sits in the box unseen, so picking another one does not move the row.
              data-longest={longest}
              className={cn(filter && 'text-left after:invisible after:block after:h-0 after:overflow-hidden after:content-[attr(data-longest)]', selected?.wrap ? 'min-w-0 break-all text-left' : 'truncate [@media(hover:none)]:whitespace-normal [@media(hover:none)]:wrap-anywhere', !selected && 'text-muted-foreground')}
            >
              {selected ? optionLabel(selected) : placeholderText}
            </span>
            {!showClear && <ChevronsUpDown size={14} className="shrink-0 opacity-50" aria-hidden />}
          </PopoverTrigger>
        </TextTooltip>
        {showClear && <ComboboxClear triggerId={triggerId} onClear={() => onChange('')} />}
      </div>
      <PopoverContent aria-label={placeholderText} className={cn(FIELD_POPOVER_WIDTH, 'p-0')} onKeyDown={onKeyDown}>
        <input
          autoFocus
          aria-label={searchPlaceholderText}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
          }}
          placeholder={searchPlaceholderText}
          className="w-full border-b border-border bg-transparent px-3 py-2 text-sm outline-none placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
        />
        <div className="max-h-60 overflow-auto p-1">
          {filtered.length === 0 ? (
            <p className="px-2 py-3 text-center text-sm text-muted-foreground">{emptyMessageText}</p>
          ) : (
            filtered.map((o, i) => {
              const isSelected = o.value === value;
              return (
                <button
                  key={o.value}
                  ref={i === active ? activeRef : undefined}
                  data-shot="combobox-option"
                  data-shot-value={o.value}
                  type="button"
                  onMouseEnter={() => setActive(i)}
                  onClick={() => choose(o.value)}
                  className={cn(
                    'flex w-full items-start gap-2 rounded-sm px-2 py-1.5 text-left text-sm max-sm:min-h-10',
                    i === active ? 'bg-accent text-accent-foreground' : 'text-foreground',
                  )}
                >
                  <Check size={14} className={cn('mt-0.5 shrink-0', isSelected ? 'opacity-100' : 'opacity-0')} />
                  <span className="min-w-0">
                    <span className={cn('block', o.wrap ? 'break-all' : 'wrap-anywhere')}>{optionLabel(o)}</span>
                    {o.description && (
                      <span className="block wrap-anywhere text-xs text-muted-foreground">{o.description}</span>
                    )}
                  </span>
                </button>
              );
            })
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}
