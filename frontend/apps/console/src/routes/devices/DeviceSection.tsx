// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useContext, useState, type ReactNode } from 'react';
import { SectionPanel } from '@/components/ui/section-panel';

/** The tabs of the device page and the sections in each. An address (`?tab=`) names a section. */
export const DEVICE_TABS = {
  overview: ['overview'],
  events: ['events'],
  alarms: ['alarms'],
  commands: ['commands', 'configuration', 'updates'],
  connection: ['connectivity', 'credentials', 'connect', 'gateway', 'esim', 'replacement'],
  details: ['basic', 'assignment', 'facets'],
} as const satisfies Record<string, readonly string[]>;

export type DeviceTab = keyof typeof DEVICE_TABS;
export type DeviceSectionId = (typeof DEVICE_TABS)[DeviceTab][number];

export const tabOf = (section: DeviceSectionId) =>
  (Object.keys(DEVICE_TABS) as DeviceTab[]).find((tab) => (DEVICE_TABS[tab] as readonly string[]).includes(section))!;

export const DeviceSections = createContext<{
  visible: Record<DeviceSectionId, boolean>;
  /** The section the address names, and the visit that named it: a second link to it opens it again. */
  section: DeviceSectionId;
  visit: string;
  onOpen: (section: DeviceSectionId) => void;
} | null>(null);

/** One section of a tab. It loads when it is first opened, and keeps what was typed when it is closed. */
export function DeviceSection({ id, title, children }: { id: DeviceSectionId; title: string; children: ReactNode }) {
  const { visible, section, visit, onOpen } = useContext(DeviceSections)!;
  const request = section === id ? visit : null;
  const [seen, setSeen] = useState(request);
  const [open, setOpen] = useState(request !== null);
  if (request !== seen) {
    setSeen(request);
    if (request !== null) setOpen(true);
  }
  if (!visible[id]) return null;
  return (
    // The Commands section has the name of its tab, which already carries that capture anchor.
    <SectionPanel title={title} collapsible keepMounted open={open} shot={id in DEVICE_TABS ? undefined : id} onOpenChange={(next) => {
      setOpen(next);
      if (next) onOpen(id);
    }}>
      {children}
    </SectionPanel>
  );
}
