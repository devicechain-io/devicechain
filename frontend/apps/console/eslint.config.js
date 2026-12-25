// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// ESLint flat config for the console. Its string rule implements the ADR-066
// sub-workstream (b) string-externalization sweep: eslint-plugin-i18next's
// `no-literal-string` rule enumerates every user-facing string literal still
// hard-coded in JSX so none is missed (the AdminUser popover slipping through the
// #524 chrome sweep is exactly the miss this rule prevents). It is deliberately
// NOT a general lint config — no style/correctness rules — so it never competes
// with tsc as the type/quality gate.
//
// Parser: @babel/eslint-parser, NOT typescript-eslint. typescript-eslint hard
// refuses to load against the repo's TypeScript 7 (the Go-based tsc) — its
// typescript-estree throws a version guard at import. Babel strips types and
// emits an ESTree AST with no dependency on the installed tsc, so it parses our
// TSX regardless of the TS version. The i18next rule only walks JSX text /
// attribute / literal nodes, so a type-free parse is sufficient.
import i18next from 'eslint-plugin-i18next';
import i18nextDefaults from 'eslint-plugin-i18next/lib/options/defaults.js';
import reactHooks from 'eslint-plugin-react-hooks';
import babelParser from '@babel/eslint-parser';
import { browserDialogs, nativeElements, nativeInputTypes, nativeTitles } from '../../eslint.native-controls.js';

// The rule REPLACES (does not merge) any option list it is given, so we extend
// the plugin's own defaults rather than hand-copy them — this keeps the built-in
// excludes (htmlEntities, emoji, all-caps enum words, the i18n callees) intact
// and drift-free, and layers this codebase's non-text noise on top.
//
//  - jsx-attributes: shadcn/radix/lucide structural + enum props (variant, size,
//    side, …) are API values, never user text. Real user-text attributes
//    (placeholder/title/alt/label/aria-label/description) are deliberately NOT
//    excluded, so they stay in the worklist.
//  - callees: classname builders (cn/cva/clsx/…) carry tailwind fragments, and
//    navigate()/act() carry route paths / enum tokens — none are user text.
//  - words: the brand name is a proper noun, never localized.
// 🔴 One asymmetry in this rule is worth knowing before reading the exclusions: it
// walks literals inside the attribute EXPRESSIONS of a capitalized component
// (`<Foo onClick={() => go('x')}>`) but NOT of a native lowercase element
// (`<div onClick={() => go('x')}>`). JSX text and plain attribute strings are caught on
// both. So replacing native elements with kit components WIDENS this rule's reach —
// the native-control sweep surfaced a dozen technical literals that had been sitting
// inside `<button onClick=…>` unseen. None were user-facing text (they are enum
// discriminants and route paths), but that is a fact about this codebase, not a
// guarantee: a real string can hide there too.
const EXTRA_ATTRS = [
  'variant', 'size', 'side', 'sideOffset', 'align', 'alignOffset',
  // SegmentedControl's `tone` — an enum picking a look ('inset'/'joined'/'loose'/
  // 'bare'), never display text.
  'tone',
  'triggerClassName', 'contentClassName',
  'mode', 'kind', 'axis', 'orientation', 'position', 'collapsible', 'banner',
  'color', 'fill', 'stroke', 'deviceColor', 'defaultTheme',
  // `back` (PendingPage/NotFoundState) is a route, and Link's `relative` an enum.
  'to', 'href', 'back', 'relative', 'target', 'rel', 'role', 'name', 'htmlFor',
  'autoComplete', 'inputMode', 'dir', 'slot', 'data-testid', 'aria-live', 'aria-current',
  // User-guide capture anchors (CONVENTIONS.md, hack/guide-capture): stable kebab-case ids, never text.
  'data-shot', 'data-shot-tab', 'data-shot-drawer', 'shot',
  // FilePicker's `accept` is a MIME-type list ('image/png,image/jpeg'), never text.
  'accept',
  // radix/shadcn discriminants — Tabs/Select/RadioGroup `value`/`defaultValue`
  // are enum tokens that pick a pane/option, never display text (the visible
  // label is the element's children). Excluding them avoids forcing every such
  // literal to be hoisted into a named const just to dodge the rule.
  'value', 'defaultValue',
  // TokenField's `entityType` is the entity-kind key it resolves a token mask
  // from ('connector', 'role', 'metric-definition', …) — a technical
  // discriminant, never user text.
  'entityType',
  // shadcn structural / API props, never display text:
  //  - data-sidebar / data-mobile: the sidebar primitive's internal state hooks
  //    (styling + query selectors), not rendered anywhere.
  //  - theme: Sonner's 'dark' | 'light' | 'system' enum.
  //  - fallback: ColorField's default hex swatch ('#1f2937'), a color code.
  'data-sidebar', 'data-mobile', 'data-state', 'theme', 'fallback',
  // Registry-kit i18n/technical discriminants, never display text:
  //  - i18nKey: a catalog key. On a RegistryResource it's the family prefix
  //    ('deviceType'); on react-i18next's <Trans> it's the message key. A key,
  //    not prose — the resolved text is what the user sees.
  //  - memberI18nKey / groupType / memberType: MembershipPanel's family prefix
  //    and backend entity-type tokens ('group', 'asset').
  'i18nKey', 'memberI18nKey', 'groupType', 'memberType',
  // React Router `<Route path="devices/:token">` — a URL route pattern, never
  // display text. The visible label lives in the nav/page chrome, not here.
  'path',
];
// `e` is the registry engine's per-resource key resolver (`e('New')` →
// t(`entities:${i18nKey}New`)); its argument is a key suffix, never user text —
// the same reason `t` itself is excluded. No other `e('literal')` call exists.
// leaveGuarded is the dashboard workspace's navigate — it takes a route path through
// the unsaved-changes prompt — so it is excluded for the same reason navigate is.
const EXTRA_CALLEES = [
  'cn', 'cva', 'clsx', 'cx', 'twMerge', 'tv', 'navigate', 'leaveGuarded', 'act', 'e',
];
const EXTRA_WORDS = ['^DeviceChain$'];

const nativeDateTime = nativeInputTypes(
  ['date', 'datetime-local', 'time'],
  'Use DatePicker, DateTimePicker or TimeField from the component library.',
);
// An error a query reported can be tried again; only an error with its own fixed text may go without.
const errorStateRetry = {
  selector: "JSXOpeningElement[name.name='ErrorState']:has(JSXAttribute[name.name='description'] > JSXExpressionContainer > Identifier[name=/[eE]rror$/]):not(:has(JSXAttribute[name.name='onRetry']))",
  message: 'Pass onRetry={refetch}: every failed load can be tried again (CONVENTIONS.md).',
};
const labelledCheckbox = {
  selector: "JSXElement[openingElement.name.name='label'] JSXOpeningElement[name.name='Checkbox']",
  message: 'Use CheckboxField: the label beside the box, its help under the label (CONVENTIONS.md).',
};
const visibleNativeControls = [
  ...nativeTitles,
  nativeDateTime,
  nativeInputTypes(['number'], 'Use NumberField from the component library.'),
  ...nativeElements(['details', 'summary', 'progress', 'meter']),
];

export default [
  {
    // Nothing here needs linting for bare strings:
    //  - gql/**            graphql-codegen output (regenerated, no UI text)
    //  - i18n/**           the catalogs + config ARE the translations
    //  - *.test.*          test doubles may use literal strings and raw controls
    //  - build/tool config not shipped to users
    ignores: [
      'dist/**',
      'src/gql/**',
      'src/i18n/**',
      '**/*.test.ts',
      '**/*.test.tsx',
      'vite.config.ts',
      'vitest.setup.ts',
      'codegen.ts',
      'i18next-parser.config.js',
      'eslint.config.js',
    ],
  },
  {
    files: ['src/**/*.{ts,tsx}'],
    // The react-hooks/exhaustive-deps directives (see the plugins note below) are
    // inert here because that rule is off, so eslint would flag every one as an
    // "unused disable directive". This config lints for bare strings only — leave
    // those suppressions untouched.
    linterOptions: { reportUnusedDisableDirectives: 'off' },
    languageOptions: {
      parser: babelParser,
      parserOptions: {
        // No .babelrc in this workspace — presets are supplied inline. Babel
        // reads the per-file name ESLint passes to pick .ts vs .tsx mode.
        requireConfigFile: false,
        babelOptions: {
          presets: ['@babel/preset-typescript', '@babel/preset-react'],
        },
      },
    },
    // react-hooks is registered ONLY so the pre-existing
    // `// eslint-disable-next-line react-hooks/exhaustive-deps` directives across
    // the source resolve to a known rule instead of erroring "rule not found" —
    // which would fail the gate on non-i18n grounds. Its rules stay OFF: this
    // config lints for bare strings only.
    plugins: { i18next, 'react-hooks': reactHooks },
    rules: {
      // jsx-only flags both JSX text nodes and user-facing string-literal
      // attributes — the whole worklist for (b). Once the sweep is done this
      // reaches a true zero, so it can gate CI without false positives.
      'i18next/no-literal-string': [
        'error',
        {
          mode: 'jsx-only',
          'jsx-attributes': {
            exclude: [...i18nextDefaults['jsx-attributes'].exclude, ...EXTRA_ATTRS],
          },
          callees: {
            exclude: [...i18nextDefaults.callees.exclude, ...EXTRA_CALLEES],
          },
          words: {
            exclude: [...i18nextDefaults.words.exclude, ...EXTRA_WORDS],
          },
        },
      ],

      'no-restricted-syntax': [
        'error',
        ...visibleNativeControls,
        ...nativeElements(['select', 'input', 'textarea', 'button']),
        errorStateRetry,
        labelledCheckbox,
      ],
    },
  },

  {
    // Being changed on another branch; drop this block when they pass onRetry and use CheckboxField.
    files: ['src/routes/approvals/**/*.tsx', 'src/routes/automation-reviews/**/*.tsx', 'src/routes/bulk-changes/**/*.tsx', 'src/routes/devices/DeviceReplacementPanel.tsx'],
    rules: {
      'no-restricted-syntax': [
        'error', ...visibleNativeControls, ...nativeElements(['select', 'input', 'textarea', 'button']),
      ],
    },
  },

  { ...browserDialogs, files: ['src/**/*.{ts,tsx}'] },
  {
    // The component library can use semantic elements. The visible native UI
    // from the restricted input types, elements and titles is still forbidden here.
    files: ['src/components/ui/**/*.{ts,tsx}'],
    rules: { 'no-restricted-syntax': ['error', ...visibleNativeControls] },
  },
];
