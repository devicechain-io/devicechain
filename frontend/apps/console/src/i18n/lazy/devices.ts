// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The English `devices` catalog, the largest one the first download used to carry: registered when the
// first module that uses it loads (see i18n/lazyEnglish.ts). Import this module, for its side effect,
// from every module that uses the namespace.

import { registerEnglish } from '@/i18n/lazyEnglish';
import en from '@/i18n/locales/en/devices.json';

registerEnglish('devices', en);
