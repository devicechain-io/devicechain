// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The typed device-state document behind a fleet total, hand-authored (packages carry no
// graphql-codegen; see measurement-doc).
//
// `fleetLatestMeasurement` totals ONE latest numeric reading per device over the devices of one
// group, device type or customer that the caller may see. It needs state:read and device:read, and
// answers one total per tenant at a time (FLEET_BUSY otherwise). The refusal codes are in
// ../fleet-latest.ts, which is what reads them.

import type { TypedDocument } from '@devicechain/client';

export interface FleetLatestMeasurementResult {
  fleetLatestMeasurement: {
    sum: number | null;
    average: number | null;
    min: number | null;
    max: number | null;
    count: number;
    unit: string | null;
    asOf: string;
    coverage: { visibleMembers: number; contributing: number; stale: number; missing: number };
  } | null;
}

export interface FleetLatestMeasurementVariables {
  target: { groupToken?: string; deviceTypeToken?: string; customerToken?: string };
  name: string;
  maxAgeSeconds: number;
}

export const FLEET_LATEST_MEASUREMENT_QUERY = `
  query DashboardFleetLatestMeasurement($target: FleetLatestMeasurementTargetInput!, $name: String!, $maxAgeSeconds: Int!) {
    fleetLatestMeasurement(target: $target, name: $name, maxAgeSeconds: $maxAgeSeconds) {
      sum
      average
      min
      max
      count
      unit
      asOf
      coverage {
        visibleMembers
        contributing
        stale
        missing
      }
    }
  }
` as unknown as TypedDocument<FleetLatestMeasurementResult, FleetLatestMeasurementVariables>;
