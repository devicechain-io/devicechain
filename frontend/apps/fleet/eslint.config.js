// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18next from 'eslint-plugin-i18next';
import defaults from 'eslint-plugin-i18next/lib/options/defaults.js';
import library from '../../eslint.library.config.js';

export default [
  ...library,
  {
    files: ['src/**/*.tsx'],
    ignores: ['**/*.test.tsx'],
    plugins: { i18next },
    rules: {
      'i18next/no-literal-string': ['error', {
        mode: 'jsx-only',
        'jsx-attributes': {
          exclude: [...defaults['jsx-attributes'].exclude, 'type', 'role', 'to', 'name', 'method', 'variant', 'dateTime'],
        },
        words: { exclude: [...defaults.words.exclude, '^DeviceChain$'] },
      }],
    },
  },
];
