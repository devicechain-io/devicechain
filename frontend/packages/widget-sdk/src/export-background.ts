// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The first opaque background at or above the card, or white on an unthemed page.
export function opaqueBackground(el: Element | null): string {
  for (let node: Element | null = el; node; node = node.parentElement) {
    const color = getComputedStyle(node).backgroundColor;
    if (color && color !== 'transparent' && !/^rgba\(.*,\s*0\)$/.test(color) && !/\/\s*0\)$/.test(color)) return color;
  }
  return '#ffffff';
}
