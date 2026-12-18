// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// fflate 0.7 publishes its declarations outside the export map.
declare module 'fflate' {
  export function strToU8(value: string): Uint8Array;
  export function zipSync(files: Record<string, Uint8Array>, options: { level: 0 }): Uint8Array;
}
