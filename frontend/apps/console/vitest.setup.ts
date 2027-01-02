// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Test setup: install a deterministic in-memory Web Storage.
//
// Newer Node (>=22) ships an EXPERIMENTAL native `localStorage` global that is
// unavailable without the `--localstorage-file` flag and, crucially, SHADOWS the
// working `localStorage` jsdom installs — so under CI's Node the bare
// `localStorage` binding that browser code (and these tests) use resolves to an
// undefined value and throws (older Node, which does not define the global at
// all, lets jsdom's win, which is why this only bit in CI). Rather than depend on
// a Node flag or on jsdom's storage-origin quirks, install our own implementation
// on both globalThis and window AFTER the environment is set up. This runs only
// under vitest (setupFiles) — production browser code uses the real localStorage.

class MemoryStorage implements Storage {
  private store = new Map<string, string>();
  get length(): number {
    return this.store.size;
  }
  clear(): void {
    this.store.clear();
  }
  getItem(key: string): string | null {
    return this.store.has(key) ? (this.store.get(key) as string) : null;
  }
  setItem(key: string, value: string): void {
    this.store.set(key, String(value));
  }
  removeItem(key: string): void {
    this.store.delete(key);
  }
  key(index: number): string | null {
    return Array.from(this.store.keys())[index] ?? null;
  }
}

const storage = new MemoryStorage();
for (const target of [globalThis, typeof window !== 'undefined' ? window : undefined]) {
  if (!target) continue;
  try {
    // Node's experimental global is defined configurable, so this replaces it;
    // fall back to assignment if some environment defines it otherwise.
    Object.defineProperty(target, 'localStorage', {
      configurable: true,
      writable: true,
      value: storage,
    });
  } catch {
    (target as unknown as { localStorage: Storage }).localStorage = storage;
  }
}

// jsdom implements no `matchMedia`, and two things the console renders constantly call
// it: ThemeProvider (`prefers-color-scheme`) and the sidebar's mobile breakpoint hook.
// Without a stub, any test that renders a layout dies on `window.matchMedia is not a
// function` — which reads as a bug in the component rather than a missing browser API.
//
// It reports `matches: false` for everything, which resolves to the desktop, light
// defaults. 🔴 That is a CHOICE, not a neutral value: a test that needs the mobile
// sidebar or the dark theme must override this explicitly rather than assume the
// environment will produce it.
if (typeof window !== 'undefined' && typeof window.matchMedia !== 'function') {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    writable: true,
    value: (query: string): MediaQueryList =>
      ({
        media: query,
        matches: false,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        // Deprecated but still called by some libraries; present so they do not throw.
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList,
  });
}

// Radix's overlay primitives (Select, DropdownMenu, Popover) use Pointer Events and
// scrollIntoView, neither of which jsdom implements. Without these a Select never
// opens and the failure reads as "the component did not respond" rather than "the
// environment cannot express a click".
//
// 🔴 These are STUBS, not implementations. hasPointerCapture reporting false is what
// Radix expects for a mouse that has not captured, which is the case a test drives;
// scrollIntoView doing nothing is fine because jsdom has no layout to scroll. Nothing
// here makes a positioning or scroll assertion meaningful — those need a real browser.
if (typeof Element !== 'undefined') {
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.setPointerCapture ??= () => {};
  Element.prototype.releasePointerCapture ??= () => {};
  Element.prototype.scrollIntoView ??= () => {};
}

// Tests keep every catalog resident and synchronous. In production only English is bundled and the
// other locales load on demand (src/i18n/config.ts); here every shipped locale is registered up
// front so `changeLanguage('es')` has nothing to fetch and the suites that switch language assert
// synchronously, exactly as they did when every catalog was bundled. Dynamic imports, not static
// ones: config.ts reads localStorage while initializing, so it has to run after the storage
// install above (static imports are hoisted above it).
{
  const { default: i18n, DEFAULT_LOCALE, SUPPORTED_LOCALES } = await import('@/i18n/config');
  const { DEFERRED, LOADERS } = await import('@/i18n/catalogLoaders');
  for (const { code } of SUPPORTED_LOCALES) {
    if (code === DEFAULT_LOCALE) continue;
    const catalogs = await LOADERS[code]();
    if (!catalogs) throw new Error(`No test catalogs loaded for ${code}`);
    for (const [ns, catalog] of Object.entries(catalogs.default)) {
      i18n.addResourceBundle(code, ns, catalog, true, true);
    }
    for (const [ns, load] of Object.entries(DEFERRED)) i18n.addResourceBundle(code, ns, (await load[code]())!.default, true, true);
  }
}
