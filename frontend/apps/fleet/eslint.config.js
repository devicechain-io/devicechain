// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18next from 'eslint-plugin-i18next';
import defaults from 'eslint-plugin-i18next/lib/options/defaults.js';
import library from '../../eslint.library.config.js';
import { nativeControlRules } from '../../eslint.native-controls.js';

export default [
  ...library,
  ...nativeControlRules(['src/**/*.{ts,tsx}'], { components: ['src/components/ui/**/*.{ts,tsx}'] }),
  {
    files: ['src/**/*.tsx'],
    ignores: ['**/*.test.tsx'],
    plugins: { i18next },
    rules: {
      'i18next/no-literal-string': ['error', {
        mode: 'jsx-only',
        'jsx-attributes': {
          exclude: [...defaults['jsx-attributes'].exclude, 'type', 'role', 'to', 'relative', 'name', 'method', 'variant', 'dateTime'],
        },
        words: { exclude: [...defaults.words.exclude, '^DeviceChain$'] },
      }],
    },
  },
];
