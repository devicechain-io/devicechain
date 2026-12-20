// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import library from '../../eslint.library.config.js';
import { nativeControlRules } from '../../eslint.native-controls.js';

export default [
  ...library,
  ...nativeControlRules(['src/**/*.{ts,tsx}'], {
    harnesses: [
      // Local widget development harness for previewing data states and sizes.
      'src/Lab.tsx',
      // Separate scene bench for exercising the opt-in 3D prototype with sample data.
      'src/scene.tsx',
    ],
  }),
];
