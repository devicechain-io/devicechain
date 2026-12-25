// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  deleteWidget, storedDefinition, stripDefaultBindings, stripUnknownDefinitionFields, UNKNOWN_WIDGET_TYPE,
  type DashboardDefinition, type WidgetCatalog,
} from '@devicechain/dashboards';
import { stripUnknownOptions } from '@devicechain/widgets';
import { defaultWidgetRegistry } from './widgetRegistry';

// The JSON a dashboard exports as, and the only form the import flow is specified against.
//
// Ordinary export uses the same stored JSON as Save, including opaque fields.
export function exportDefinitionJson(definition: DashboardDefinition, template: boolean): string {
  if (template) return exportTemplate(definition, defaultWidgetRegistry().catalog).json;
  return JSON.stringify(storedDefinition(definition), null, 2);
}

export function exportTemplate(definition: DashboardDefinition, catalog: WidgetCatalog): { json: string; omittedUnknown: boolean } {
  const omitUnknown = (layout: DashboardDefinition) => {
    let known = layout;
    for (const widget of layout.widgets) {
      if (widget.type === UNKNOWN_WIDGET_TYPE) known = deleteWidget(known, widget.id);
    }
    return known;
  };
  let template = omitUnknown(definition);
  if (definition.states?.length) {
    const states = definition.states.map((state) => {
      const widgets = omitUnknown({ ...definition, widgets: state.widgets }).widgets;
      return widgets === state.widgets ? state : { ...state, widgets };
    });
    if (states.some((state, index) => state !== definition.states?.[index])) template = { ...template, states };
  }
  template = stripUnknownDefinitionFields(stripUnknownOptions(template, { catalog }));
  return {
    json: JSON.stringify(storedDefinition(stripDefaultBindings(template)), null, 2),
    omittedUnknown: template !== definition,
  };
}
