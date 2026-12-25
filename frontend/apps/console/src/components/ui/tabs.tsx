// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Underline-style tabs (ported from the ryft UI kit) over @radix-ui/react-tabs.
// The active tab reads in the brand primary with an underline, matching the
// sidebar's selected-item treatment.

import * as React from 'react';
import * as TabsPrimitive from '@radix-ui/react-tabs';

import { cn } from '@/lib/utils';

const Tabs = TabsPrimitive.Root;

const TabsList = React.forwardRef<
  React.ComponentRef<typeof TabsPrimitive.List>,
  React.ComponentPropsWithoutRef<typeof TabsPrimitive.List>
>(({ className, ...props }, ref) => (
  <TabsPrimitive.List ref={ref} className={cn('flex max-w-full overflow-x-auto border-b border-border', className)} {...props} />
));
TabsList.displayName = TabsPrimitive.List.displayName;

const TabsTrigger = React.forwardRef<
  React.ComponentRef<typeof TabsPrimitive.Trigger>,
  React.ComponentPropsWithoutRef<typeof TabsPrimitive.Trigger>
>(({ className, ...props }, ref) => (
  <TabsPrimitive.Trigger
    ref={ref}
    // data-shot-tab: the user-guide capture anchor (CONVENTIONS.md); the tab key, never the label.
    data-shot-tab={props.value}
    className={cn(
      'min-h-10 shrink-0 whitespace-nowrap border-b-2 border-transparent px-3 py-2 text-sm font-medium transition-colors sm:px-4',
      'focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring',
      'text-muted-foreground hover:text-foreground',
      'data-[state=active]:border-primary data-[state=active]:text-primary',
      className,
    )}
    {...props}
  />
));
TabsTrigger.displayName = TabsPrimitive.Trigger.displayName;

const TabsContent = React.forwardRef<
  React.ComponentRef<typeof TabsPrimitive.Content>,
  React.ComponentPropsWithoutRef<typeof TabsPrimitive.Content>
>(({ className, ...props }, ref) => (
  <TabsPrimitive.Content ref={ref} className={cn('mt-4 focus-visible:outline-none', className)} {...props} />
));
TabsContent.displayName = TabsPrimitive.Content.displayName;

export { Tabs, TabsList, TabsTrigger, TabsContent };
