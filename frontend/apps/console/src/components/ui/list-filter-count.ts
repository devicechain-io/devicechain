// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

export type FilterValue = string | boolean | null | undefined;

/** Pass a boolean for filters with a nonempty default or several selected values. */
export function countActiveFilters(values: readonly FilterValue[]): number {
  return values.filter((value) => typeof value === 'string' ? value.trim() !== '' : value === true).length;
}
