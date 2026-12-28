// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useId, useMemo, useRef, useState } from 'react';
import { HintText } from '@/components/ui/hint-text';
import { FormFieldContext } from './form-field-context';

interface FormFieldProps {
  /** HTML `<label>` text for the wrapped control (canonical — HTML-label semantics). */
  label: string;
  htmlFor?: string;
  /** Muted helper copy rendered under the control. */
  description?: string;
  children: React.ReactNode;
}

export function FormField({ label, htmlFor, description, children }: FormFieldProps) {
  const generatedId = useId();
  const controls = useRef(new Set<string>());
  const [controlId, setControlId] = useState<string>();
  const register = useCallback((id: string) => {
    controls.current.add(id);
    setControlId(controls.current.values().next().value);
    return () => {
      controls.current.delete(id);
      setControlId(controls.current.values().next().value);
    };
  }, []);
  const field = useMemo(
    () => ({ id: generatedId, labelId: `${generatedId}-label`, controlId: htmlFor ?? controlId,
      descriptionId: description ? `${generatedId}-description` : undefined, register }),
    [generatedId, htmlFor, controlId, description, register],
  );
  // Preserve explicit associations; otherwise label the first mounted control.
  const id = htmlFor ?? controlId ?? generatedId;
  return (
    <div data-form-field="" className="min-w-0 space-y-1.5">
      <label id={field.labelId} htmlFor={id} className="block text-sm font-medium text-foreground">
        {label}
      </label>
      <FormFieldContext.Provider value={field}>
        <div className="space-y-1.5">{children}</div>
      </FormFieldContext.Provider>
      {description && (
        <HintText id={field.descriptionId} size="md" className="wrap-anywhere">
          {description}
        </HintText>
      )}
    </div>
  );
}
