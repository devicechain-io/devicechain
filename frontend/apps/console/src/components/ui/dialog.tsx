// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as React from 'react';
import * as DialogPrimitive from '@radix-ui/react-dialog';
import { X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useDialogFocus } from '@/components/ui/dialog-focus';
import { cn } from '@/lib/utils';

const DIALOG_OVERLAY_SLOT = 'dialog-overlay';

export const Dialog = DialogPrimitive.Root;
export const DialogTrigger = DialogPrimitive.Trigger;
export const DialogClose = DialogPrimitive.Close;
export const DialogTitle = DialogPrimitive.Title;
export const DialogDescription = DialogPrimitive.Description;

type DialogContentProps = React.ComponentPropsWithoutRef<typeof DialogPrimitive.Content> & {
  /** Reveal-once values must survive Escape and outside interactions. */
  dismissible?: boolean;
  overlayClassName?: string;
};

export const DialogContent = React.forwardRef<
  React.ElementRef<typeof DialogPrimitive.Content>, DialogContentProps
>(({ dismissible = true, className, overlayClassName, children, onEscapeKeyDown, onInteractOutside, onOpenAutoFocus, onCloseAutoFocus, ...props }, ref) => {
  const { t } = useTranslation('common');
  const focus = useDialogFocus(onOpenAutoFocus, onCloseAutoFocus);
  return (
    <DialogPrimitive.Portal>
      <DialogPrimitive.Overlay data-slot={DIALOG_OVERLAY_SLOT} className={cn('fixed inset-0 z-50 bg-black/80', overlayClassName)} />
      <DialogPrimitive.Content
        {...props}
        {...focus}
        ref={ref}
        className={cn(
          'fixed left-1/2 top-1/2 z-50 grid max-h-[90vh] w-[calc(100%-2rem)] max-w-lg -translate-x-1/2 -translate-y-1/2 gap-4 overflow-y-auto rounded-lg border bg-background p-6 shadow-lg',
          'max-sm:max-h-[calc(100dvh-2rem)] max-sm:grid-cols-[minmax(0,1fr)] max-sm:overscroll-y-contain',
          className,
        )}
        onEscapeKeyDown={(event) => {
          onEscapeKeyDown?.(event);
          if (!dismissible) event.preventDefault();
        }}
        onInteractOutside={(event) => {
          onInteractOutside?.(event);
          if (!dismissible) event.preventDefault();
        }}
      >
        {children}
        {dismissible && (
          <DialogPrimitive.Close className="absolute right-4 top-4 rounded-sm opacity-70 hover:opacity-100 focus:outline-none focus:ring-2 focus:ring-ring max-sm:right-2 max-sm:top-2 max-sm:grid max-sm:min-h-10 max-sm:min-w-10 max-sm:place-items-center">
            <X className="h-4 w-4" />
            <span className="sr-only">{t('close')}</span>
          </DialogPrimitive.Close>
        )}
      </DialogPrimitive.Content>
    </DialogPrimitive.Portal>
  );
});
DialogContent.displayName = 'DialogContent';
