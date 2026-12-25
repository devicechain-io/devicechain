// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n from 'i18next';
import LanguageDetector from 'i18next-browser-languagedetector';
import { initReactI18next } from 'react-i18next';
import de from './locales/de/fleet.json';
import en from './locales/en/fleet.json';
import es from './locales/es/fleet.json';
import zh from './locales/zh-CN/fleet.json';

export const locales = { en: 'English', es: 'Español', de: 'Deutsch', 'zh-CN': '简体中文' };
const storageKey = 'dc.locale';

void i18n.use(LanguageDetector).use(initReactI18next).init({
  resources: { de: { fleet: de }, en: { fleet: en }, es: { fleet: es }, 'zh-CN': { fleet: zh }, zh: { fleet: zh } },
  ns: ['fleet'],
  defaultNS: 'fleet',
  fallbackLng: 'en',
  supportedLngs: [...Object.keys(locales), 'zh'],
  detection: { order: ['localStorage', 'navigator'], lookupLocalStorage: storageKey, caches: [] },
  interpolation: { escapeValue: false },
});

function syncLanguage() {
  const language = i18n.resolvedLanguage ?? 'en';
  document.documentElement.lang = language === 'zh' ? 'zh-CN' : language;
  document.title = 'DeviceChain · ' + i18n.t('title');
}

i18n.on('languageChanged', syncLanguage);
syncLanguage();

export function setLocale(value: string) {
  try {
    localStorage.setItem(storageKey, value);
  } catch {
    // Explicit changes still work in browsers with storage disabled.
  }
  void i18n.changeLanguage(value);
}
