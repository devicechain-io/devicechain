// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The "Add widget" menu: one entry per descriptor the REGISTRY holds, grouped by category,
// each showing its title and which widget (and which release of it) it would add. The menu
// owns no list of widgets — a package composed into the host's registry appears here with no
// change to this file, and a registered widget cannot be missing from it.
//
// Text follows the same rule as the settings fields: the console's message for the id the
// descriptor declares, else the text the package shipped.

import { getAuthSessionGeneration, subscribeAuthSession } from '@devicechain/client';
import { FALLBACK_DEFAULT_SPAN, fleetHistoryAvailable, formatSpan, type WidgetDescriptor } from '@devicechain/dashboards';
import { Plus } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useSyncExternalStore, type Ref } from 'react';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';

import { useBuildingsHere } from '@/lib/buildings-here';
import { useQuery } from '@/lib/hooks/use-query';
import { resolveText, useMessageLookup } from './optionWording';
import { BUILDING_CONTROL, HISTORY_GROUP_CONTROL } from './widgetOptionFields';
import type { EditorWidgetRegistry } from './widgetRegistry';
import '@/i18n/lazy/dashboards';

// Descriptors without a category share one group, listed last, so an uncategorized
// extension is still reachable and never hidden behind a heading it did not choose.
const UNCATEGORIZED = '';

// The span addWidget gives the widget: its declared default, else the fallback.
const footprintOf = (descriptor: WidgetDescriptor) => descriptor.layout?.defaultSpan ?? FALLBACK_DEFAULT_SPAN;

// A widget that shows a building is offered only where there are buildings. One already on a board stays.
const showsBuilding = ({ options }: WidgetDescriptor) =>
  Object.values(options).some((spec) => spec.kind === 'string' && spec.control === BUILDING_CONTROL);

const needsHistory = ({ options }: WidgetDescriptor) =>
  Object.values(options).some((spec) => spec.kind === 'string' && spec.control === HISTORY_GROUP_CONTROL);

export function AddWidgetMenu({
  registry,
  onAdd,
  triggerRef,
}: {
  registry: EditorWidgetRegistry;
  onAdd: (descriptor: WidgetDescriptor) => void;
  triggerRef?: Ref<HTMLButtonElement>;
}) {
  const { t } = useTranslation('dashboards');
  const lookup = useMessageLookup();
  const buildings = useBuildingsHere();

  const session = useSyncExternalStore(subscribeAuthSession, getAuthSessionGeneration, getAuthSessionGeneration);
  const probe = registry.list().some(({ descriptor }) => needsHistory(descriptor));
  const history = useQuery(() => probe ? fleetHistoryAvailable(session) : Promise.resolve(false), [session, probe]);

  const groups = new Map<string, WidgetDescriptor[]>();
  for (const { descriptor } of registry.list()) {
    if (buildings !== 'on' && showsBuilding(descriptor)) continue;
    if (!history.current && needsHistory(descriptor)) continue;
    const category = resolveText(lookup, descriptor.display.categoryId, descriptor.display.category) ?? UNCATEGORIZED;
    groups.set(category, [...(groups.get(category) ?? []), descriptor]);
  }
  const ordered = [...groups.entries()].sort(([a], [b]) =>
    a === b ? 0 : a === UNCATEGORIZED ? 1 : b === UNCATEGORIZED ? -1 : 0,
  );

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button ref={triggerRef} variant="outline" size="sm" data-shot="dashboard-add-widget">
          <Plus size={14} /> {t('workspaceAddWidget')}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {ordered.map(([category, descriptors]) => (
          <DropdownMenuGroup key={category} data-testid="add-widget-group">
            {category !== UNCATEGORIZED && <DropdownMenuLabel>{category}</DropdownMenuLabel>}
            {descriptors.map((descriptor) => (
              <DropdownMenuItem
                key={descriptor.id}
                data-testid={`add-widget-${descriptor.id}`}
                onSelect={() => onAdd(descriptor)}
              >
                <span className="flex flex-1 flex-col">
                  <span>{resolveText(lookup, descriptor.display.titleId, descriptor.display.title)}</span>
                  {/* Which widget and release this adds: the id is what the stored
                      definition records, and the version is provenance for an author
                      choosing between a built-in and a package's widget. */}
                  <span className="text-xs text-muted-foreground">
                    {t('widgetMenuDetail', { id: descriptor.id, version: descriptor.version })}
                  </span>
                </span>
                {/* The footprint it lands with, so the author knows what space it will take
                    before choosing (addWidget places exactly this span). */}
                <span
                  className="ml-4 whitespace-nowrap text-xs tabular-nums text-muted-foreground"
                  data-testid={`add-widget-footprint-${descriptor.id}`}
                  aria-label={t('widgetMenuFootprint', { size: formatSpan(footprintOf(descriptor)) })}
                >
                  {formatSpan(footprintOf(descriptor))}
                </span>
              </DropdownMenuItem>
            ))}
          </DropdownMenuGroup>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
