// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The words of the dialog that writes a chart note (note-dialog.tsx), in its lazy chunk.

import { viewerLocale } from '@devicechain/widget-sdk';

export interface NoteDialogStrings {
  add: string;
  edit: string;
  remove: string;
  text: string;
  about: string;
  board: string;
  device: (token: string) => string;
  start: string;
  range: string;
  end: string;
  zone: (zone: string, offset: string) => string;
  visible: string;
  cancel: string;
  save: string;
  removeConfirm: string;
  invalidTime: string;
  endBeforeStart: string;
  failed: (reason: string) => string;
}

export const NOTE_DIALOG_STRINGS: Record<'en' | 'es' | 'zh-CN', NoteDialogStrings> = {
  en: {
    add: 'Add a note', edit: 'Edit note', remove: 'Delete note', text: 'Note',
    about: 'About', board: 'The whole dashboard', device: (d) => `Only ${d}`,
    start: 'Time', range: 'It lasts for a time range', end: 'End',
    zone: (zone, offset) => `Times are in ${zone} (${offset}).`,
    visible: 'Everyone who can open this dashboard can read the note.',
    cancel: 'Cancel', save: 'Save', removeConfirm: 'Delete this note for everyone?',
    invalidTime: 'Enter a date and time, for example 2027-06-01 08:30.',
    endBeforeStart: 'The end must be later than the start.',
    failed: (reason) => `The change was not confirmed: ${reason}`,
  },
  es: {
    add: 'Añadir una nota', edit: 'Editar la nota', remove: 'Eliminar la nota', text: 'Nota',
    about: 'Sobre', board: 'Todo el panel', device: (d) => `Solo ${d}`,
    start: 'Hora', range: 'Abarca un intervalo de tiempo', end: 'Fin',
    zone: (zone, offset) => `Las horas están en ${zone} (${offset}).`,
    visible: 'Todas las personas que pueden abrir este panel pueden leer la nota.',
    cancel: 'Cancelar', save: 'Guardar', removeConfirm: '¿Eliminar esta nota para todos?',
    invalidTime: 'Escribe una fecha y una hora, por ejemplo 2027-06-01 08:30.',
    endBeforeStart: 'El fin debe ser posterior al inicio.',
    failed: (reason) => `No se confirmó el cambio: ${reason}`,
  },
  'zh-CN': {
    add: '添加备注', edit: '编辑备注', remove: '删除备注', text: '备注',
    about: '针对', board: '整个仪表板', device: (d) => `仅 ${d}`,
    start: '时间', range: '持续一段时间', end: '结束时间',
    zone: (zone, offset) => `时间采用 ${zone}（${offset}）。`,
    visible: '所有能打开此仪表板的人都能看到这条备注。',
    cancel: '取消', save: '保存', removeConfirm: '要为所有人删除这条备注吗？',
    invalidTime: '请输入日期和时间，例如 2027-06-01 08:30。',
    endBeforeStart: '结束时间必须晚于开始时间。',
    failed: (reason) => `更改未得到确认：${reason}`,
  },
};

export function noteDialogStrings(locale: string | undefined = viewerLocale()): NoteDialogStrings {
  const language = locale?.toLowerCase().split('-')[0];
  return NOTE_DIALOG_STRINGS[language === 'es' ? 'es' : language === 'zh' ? 'zh-CN' : 'en'];
}
