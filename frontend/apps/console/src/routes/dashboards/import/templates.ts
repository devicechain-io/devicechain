// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import alarmsBoard from './templates/alarms-board.json';
import coldChain from './templates/cold-chain.json';
import deviceDetail from './templates/device-detail.json';
import energy from './templates/energy.json';
import fleetOverview from './templates/fleet-overview.json';
import indoorAirQuality from './templates/indoor-air-quality.json';
import operationsWallboard from './templates/operations-wallboard.json';
import smartBuilding from './templates/smart-building.json';

export const DASHBOARD_TEMPLATES = [
  { id: 'smart-building', copy: 'SmartBuilding', definition: smartBuilding },
  { id: 'energy', copy: 'Energy', definition: energy },
  { id: 'cold-chain', copy: 'ColdChain', definition: coldChain },
  { id: 'indoor-air-quality', copy: 'IndoorAirQuality', definition: indoorAirQuality },
  { id: 'operations-wallboard', copy: 'OperationsWallboard', definition: operationsWallboard },
  { id: 'fleet-overview', copy: 'FleetOverview', definition: fleetOverview },
  { id: 'device-detail', copy: 'DeviceDetail', definition: deviceDetail },
  { id: 'alarms-board', copy: 'AlarmsBoard', definition: alarmsBoard },
] as const;

export type DashboardTemplate = (typeof DASHBOARD_TEMPLATES)[number];

// Resolve display text before handing ordinary definition JSON to import review.
// Measurement keys and slot IDs are identical in every locale.
export function templateJson(template: DashboardTemplate, translate: (key: string) => string): string {
  const definition = template.definition;
  return JSON.stringify({
    ...definition,
    title: translate(definition.title),
    ...('slots' in definition && {
      slots: Object.fromEntries(Object.entries(definition.slots).map(([id, slot]) => [
        id, { ...slot, label: translate(slot.label) },
      ])),
    }),
    widgets: definition.widgets.map((widget) => ({
      ...widget,
      options: {
        ...widget.options,
        ...('title' in widget.options && { title: translate(widget.options.title!) }),
        ...('text' in widget.options && { text: translate(widget.options.text!) }),
      },
    })),
  });
}
