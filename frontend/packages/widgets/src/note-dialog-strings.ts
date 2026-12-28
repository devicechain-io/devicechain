// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The words of the dialog that writes a chart note (note-dialog.tsx), in its lazy chunk.

import { inLanguage, type ByLanguage } from './in-language';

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

export const NOTE_DIALOG_STRINGS: ByLanguage<NoteDialogStrings> = {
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
  de: {
    add: 'Notiz hinzufügen', edit: 'Notiz bearbeiten', remove: 'Notiz löschen', text: 'Notiz',
    about: 'Bezug', board: 'Das ganze Dashboard', device: (d) => `Nur ${d}`,
    start: 'Zeit', range: 'Sie gilt für einen Zeitraum', end: 'Ende',
    zone: (zone, offset) => `Zeiten in ${zone} (${offset}).`,
    visible: 'Alle, die dieses Dashboard öffnen können, können die Notiz lesen.',
    cancel: 'Abbrechen', save: 'Speichern', removeConfirm: 'Diese Notiz für alle löschen?',
    invalidTime: 'Geben Sie Datum und Uhrzeit ein, zum Beispiel 2027-06-01 08:30.',
    endBeforeStart: 'Das Ende muss nach dem Beginn liegen.',
    failed: (reason) => `Die Änderung wurde nicht bestätigt: ${reason}`,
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

export const noteDialogStrings = (): NoteDialogStrings => inLanguage(NOTE_DIALOG_STRINGS);
