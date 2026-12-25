// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { AnchorTarget, BoardTarget, DashboardDefinition } from '@devicechain/dashboards';
import type { WidgetSelect } from '@devicechain/widget-sdk';
import { createContext } from 'react';

export type ImageHotspotAction =
  | { kind: 'device'; deviceToken: string }
  | { kind: 'board'; boardToken: string; deviceToken?: string }
  | { kind: 'anchor'; anchor: AnchorTarget };

// A provider can explicitly disable actions by supplying undefined.
export const DEFAULT_HOTSPOT_HANDLER = () => undefined;
export const ImageHotspotActions = createContext<((action: ImageHotspotAction) => void) | undefined>(DEFAULT_HOTSPOT_HANDLER);

/** Supply a handler to override the renderer's hotspot actions. The host owns routing and access checks. */
export const ImageHotspotActionsProvider = ImageHotspotActions.Provider;

// The fallback carries capabilities separately so a marker can determine whether its particular
// action is available. A host handler takes precedence over these capabilities.
export const DefaultImageHotspotActions = createContext<{
  select?: WidgetSelect;
  navigate?: (target: BoardTarget) => void;
  slots?: DashboardDefinition['slots'];
}>({});
