// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Display only. Pass metric codes here, never a widget author's suffix.
export function formatUnit(code: string | null | undefined): string {
  switch (code) {
    case 'Cel': return '°C';
    case '[degF]': return '°F';
    case 'deg': return '°';
    case 'Ohm': return 'Ω';
    case '[ppm]': return 'ppm';
    case '[psi]': return 'psi';
    case 'm2': return 'm²';
    case 'm3': return 'm³';
    default: return code ?? '';
  }
}
