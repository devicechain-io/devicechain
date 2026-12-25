// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, useState, type ComponentProps } from 'react';

export function Button({ note, onKeyDown, ...props }: Omit<ComponentProps<'button'>, 'type' | 'className' | 'title'> & {
  note?: string;
}) {
  const tooltipId = useId();
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const showNote = Boolean(note && (hovered || focused));
  const button = (
    <button {...props} type="button" className="replay-button" aria-describedby={showNote ? tooltipId : props['aria-describedby']}
      onKeyDown={event => {
        if (showNote && event.key === 'Escape') {
          setHovered(false);
          setFocused(false);
        }
        onKeyDown?.(event);
      }} />
  );
  if (!note) return button;
  return (
    <span className="replay-tooltip-anchor" onPointerEnter={() => setHovered(true)} onPointerLeave={() => setHovered(false)}
      onFocus={event => setFocused(event.target.matches(':focus-visible'))} onBlur={() => setFocused(false)}>
      {button}
      {showNote && <span className="replay-tooltip" id={tooltipId} role="tooltip">{note}</span>}
    </span>
  );
}

export function Slider(props: Omit<ComponentProps<'input'>, 'type' | 'className'>) {
  return (
    <input {...props} className="replay-slider"
      // Keep range semantics and keyboard events. The track and thumb are both drawn in theme.css.
      // eslint-disable-next-line no-restricted-syntax
      type="range" />
  );
}
