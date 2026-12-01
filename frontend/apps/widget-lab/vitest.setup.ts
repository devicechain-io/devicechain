// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// jsdom has no ResizeObserver; the renderer measures its container with one. A no-op leaves it
// drawing the authored layout, which is what the tests assert on.
class NoopResizeObserver {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}
if (typeof globalThis.ResizeObserver === 'undefined') {
  globalThis.ResizeObserver = NoopResizeObserver as unknown as typeof ResizeObserver;
}
