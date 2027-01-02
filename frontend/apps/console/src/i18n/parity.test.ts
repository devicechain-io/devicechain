import { describe, expect, it } from 'vitest';

import i18n, { DEFAULT_LOCALE, NAMESPACES, SUPPORTED_LOCALES } from './config';
import { DEFERRED } from './catalogLoaders';
import esCatalogs from './locales/es';

// The locale JSON as it sits ON DISK, which is what a translator edits and what a reviewer
// reads in a diff. Going through the registry in config.ts instead would test the imports
// rather than the files, and would be blind to a namespace file that exists and was never
// registered — see the last test below, which is the half that catches exactly that.
const files = import.meta.glob('./locales/*/*.json', { eager: true }) as Record<
  string,
  { default: Record<string, unknown> }
>;

function bundle(locale: string, ns: string): Record<string, unknown> | undefined {
  return files[`./locales/${locale}/${ns}.json`]?.default;
}

/**
 * 🔴 EVERY LOCALE MUST CARRY EVERY KEY, and until this test nothing checked it.
 *
 * The console's locales are exactly 1:1 by convention, and the convention held — but it held
 * because people remembered, which is not the same as being true. The lint gate that exists
 * (`i18next/no-literal-string`) catches a HARDCODED string in JSX; it cannot see a key added
 * to `en` and forgotten in `es`.
 *
 * The failure that omission produces is quiet and bad: i18next falls back to the key's own
 * name, so a Spanish operator gets `deletionSummaryTokenHold` rendered as literal text in the
 * middle of a sentence. Nothing errors, nothing logs, and the screen looks broken in a way
 * that reads as a bug in the feature rather than a missing translation.
 *
 * It is a test rather than a shell script because the resource registry is TypeScript: the
 * script would have to re-derive which files are namespaces and which locales exist, and a
 * gate that maintains its own copy of the list is a gate that drifts off the real one.
 */
describe('locale parity', () => {
  const locales = SUPPORTED_LOCALES.map((l) => l.code);

  it('has a directory for every supported locale', () => {
    expect(locales.length).toBeGreaterThan(1);
    for (const code of locales) {
      const owned = Object.keys(files).filter((f) => f.startsWith(`./locales/${code}/`));
      expect(owned.length, `locale ${code} has no translation files`).toBeGreaterThan(0);
    }
  });

  it.each(NAMESPACES)('namespace %s has identical keys in every locale', (ns) => {
    // Scoped locales must carry every key in each namespace they ship; other screens use English.
    const translatedLocales = SUPPORTED_LOCALES.filter((l) => !l.namespaces || l.namespaces.includes(ns));
    const bundles = translatedLocales.map(({ code }) => {
      const b = bundle(code, ns);
      expect(b, `${code}/${ns}.json is missing entirely`).toBeDefined();
      return { code, keys: new Set(Object.keys(b as object)) };
    });

    // Compared against the FIRST locale rather than a union, so the failure message names a
    // concrete pair. A union would report "these keys are missing somewhere", which is the
    // question rather than the answer.
    const [base, ...rest] = bundles;
    for (const other of rest) {
      const missing = [...base.keys].filter((k) => !other.keys.has(k));
      const extra = [...other.keys].filter((k) => !base.keys.has(k));

      expect(
        missing,
        `${other.code}/${ns} is missing keys present in ${base.code} — a screen in ${other.code} ` +
          `will render these key NAMES as literal text`,
      ).toEqual([]);
      expect(
        extra,
        `${other.code}/${ns} carries keys ${base.code} does not — either ${base.code} lost a ` +
          `translation or these are dead`,
      ).toEqual([]);
    }
  });

  // Text saved through a shell in the wrong encoding comes back as question marks, one per
  // character, and the screen then shows "??" or "Acci?n" where a word was.
  const garbled = /\?\?|(^|\p{L})\?\p{L}/u;
  it.each(NAMESPACES)('namespace %s has no translation turned into question marks', (ns) => {
    const english = bundle('en', ns) as Record<string, string>;
    for (const { code } of SUPPORTED_LOCALES) {
      const broken = Object.entries((bundle(code, ns) ?? {}) as Record<string, string>)
        .filter(([key, text]) => garbled.test(text) && !garbled.test(english[key] ?? ''))
        .map(([key]) => key);
      expect(broken, `${code}/${ns}`).toEqual([]);
    }
  });

  // The control. Without it the parity assertions above would pass just as well over an empty
  // namespace list or empty bundles — reporting perfect agreement about nothing.
  it('is checking a non-trivial number of keys', () => {
    expect(NAMESPACES.length).toBeGreaterThan(5);
    const total = NAMESPACES.reduce(
      (n, ns) => n + Object.keys(bundle(locales[0], ns) ?? {}).length,
      0,
    );
    expect(total).toBeGreaterThan(100);
  });

  // The other direction, and the reason this test reads files rather than the registry: a
  // namespace file can exist, be translated in both locales, and be reachable by nothing
  // because it was never added to NAMESPACES. It would then be perfectly parallel and
  // perfectly dead, and every assertion above would be happy.
  it('registers every namespace file that exists', () => {
    const onDisk = new Set(
      Object.keys(files)
        .filter((f) => f.startsWith(`./locales/${locales[0]}/`))
        .map((f) => f.split('/').pop()!.replace(/\.json$/, '')),
    );
    const registered = new Set<string>(NAMESPACES);
    const unregistered = [...onDisk].filter((ns) => !registered.has(ns));
    expect(unregistered, 'these namespace files exist but are not in NAMESPACES, so nothing ' +
      'can load them').toEqual([]);
  });
});

/**
 * 🔴 THE FILES ARE NOT WHAT SHIPS — the registries are. English is bundled through the
 * `enResources` map in config.ts and Spanish through the one-module index in locales/es/index.ts,
 * each a hand-written list of imports. A namespace left out of either (or wired to the wrong
 * file) passes every parity check above, because those read the disk. What it does instead:
 *  - missing from the es index: that screen silently renders in ENGLISH for a Spanish operator
 *    (the backend answers an error, i18next falls back) — no raw keys, nothing logged;
 *  - missing from the English bundle: i18next goes to the backend for it, which has no English
 *    loader, and the screen renders raw KEY NAMES for everyone.
 */
describe('the shipped registries carry every namespace', () => {
  const sorted = (xs: Iterable<string>) => [...xs].sort();

  // Namespaces whose English catalog ships with a lazy route (see lazyEnglish.ts) and its catalog
  // module, which registers it; they are deliberately not in config.ts's first-download bundle.
  const LAZY_ENGLISH: Record<string, () => Promise<unknown>> = {
    trustAnchors: () => import('@/routes/trust-anchors/catalog'),
    adminNav: () => import('@/routes/admin/catalog'),
    adminSettings: () => import('@/i18n/lazy/adminSettings'),
    aiProviders: () => import('@/routes/admin/ai-providers/catalog'),
    approvalsInbox: () => import('@/i18n/lazy/approvalsInbox'),
    automationPackages: () => import('@/i18n/lazy/automationPackages'),
    automationReview: () => import('@/i18n/lazy/automationReview'),
    buildings: () => import('@/i18n/lazy/buildings'),
    bulkChanges: () => import('@/i18n/lazy/bulkChanges'),
    outcomeIntents: () => import('@/i18n/lazy/outcomeIntents'),
    commandBatches: () => import('@/i18n/lazy/commandBatches'),
    consoleSearch: () => import('@/i18n/lazy/consoleSearch'),
    dashboards: () => import('@/i18n/lazy/dashboards'),
    deviceProfiles: () => import('@/i18n/lazy/deviceProfiles'),
    identityProviders: () => import('@/i18n/lazy/identityProviders'),
    zones: () => import('@/i18n/lazy/zones'),
    ingestFailures: () => import('@/i18n/lazy/ingestFailures'),
    explorer: () => import('@/i18n/lazy/explorer'),
    home: () => import('@/i18n/lazy/home'),
    assistant: () => import('@/i18n/lazy/assistant'),
    boardReports: () => import('@/i18n/lazy/boardReports'),
    edgeAgents: () => import('@/i18n/lazy/edgeAgents'),
    integrations: () => import('@/i18n/lazy/integrations'),
    parquet: () => import('@/i18n/lazy/parquet'),
    tiers: () => import('@/i18n/lazy/tiers'),
    solutionSetup: () => import('@/i18n/lazy/solutionSetup'),
    updates: () => import('@/i18n/lazy/updates'),
    deviceEsim: () => import('@/i18n/lazy/deviceEsim'),
    deviceSilence: () => import('@/i18n/lazy/deviceSilence'),
    devices: () => import('@/i18n/lazy/devices'),
    entities: () => import('@/i18n/lazy/entities'),
    alarmOwners: () => import('@/i18n/lazy/alarmOwners'),
    alarmMaintenance: () => import('@/i18n/lazy/alarmMaintenance'),
  };

  it('the English bundle registers every namespace, each wired to its own file', async () => {
    for (const [ns, load] of Object.entries(LAZY_ENGLISH)) {
      expect(NAMESPACES as readonly string[], `${ns} is lazy but not a namespace`).toContain(ns);
      await load();
    }
    for (const ns of NAMESPACES) {
      expect(i18n.hasResourceBundle(DEFAULT_LOCALE, ns), `en/${ns} is not bundled`).toBe(true);
      expect(i18n.getResourceBundle(DEFAULT_LOCALE, ns), `en/${ns} is wired to another file`).toEqual(
        bundle(DEFAULT_LOCALE, ns),
      );
    }
  });

  it('the Spanish chunk carries exactly the namespaces, each wired to its own file', () => {
    const startup = NAMESPACES.filter((ns) => !(ns in DEFERRED));
    expect(sorted(Object.keys(esCatalogs))).toEqual(sorted(startup));
    for (const ns of startup) {
      expect((esCatalogs as Record<string, unknown>)[ns], `es/${ns} is wired to another file`).toEqual(
        bundle('es', ns),
      );
    }
  });

  it('a deferred namespace has a loader for every other locale, each for its own file', async () => {
    expect(Object.keys(DEFERRED)).toEqual(['alarmOwners', 'buildings']);
    for (const [ns, loaders] of Object.entries(DEFERRED)) {
      expect(sorted(Object.keys(loaders))).toEqual(sorted([...SUPPORTED_LOCALES.map(({ code }) => code).filter((code) => code !== DEFAULT_LOCALE), 'zh']));
      for (const [code, load] of Object.entries(loaders)) expect((await load())!.default, `${code}/${ns}`).toEqual(bundle(code === 'zh' ? 'zh-CN' : code, ns));
    }
  });
});
