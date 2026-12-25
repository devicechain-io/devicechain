// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { viewerLocale } from '@devicechain/widget-sdk';

const STRINGS = {
  en: {
    title: 'Review command', device: 'Device', command: 'Command', values: 'Values',
    noValues: 'No parameters', cancel: 'Cancel', confirm: 'Confirm and send',
    actual: 'Actual state', unavailable: 'No reading available', observed: 'Observed',
    sliderHint: 'Use the arrow keys to choose a value, then press Enter to review.',
    stepperHint: 'Use the arrow keys to adjust the value, then press Enter to review.',
    unsent: 'Not sent yet. Press Enter to review.',
    stepperUnsent: 'Not sent yet. Select Review or press Enter.',
    review: 'Review',
    permissionLost: 'You no longer have permission to send this command. Nothing was sent. Cancel the review.',
  },
  es: {
    title: 'Revisar comando', device: 'Dispositivo', command: 'Comando', values: 'Valores',
    noValues: 'Sin parámetros', cancel: 'Cancelar', confirm: 'Confirmar y enviar',
    actual: 'Estado real', unavailable: 'Sin lectura disponible', observed: 'Observado',
    sliderHint: 'Usa las flechas para elegir un valor y pulsa Intro para revisarlo.',
    stepperHint: 'Usa las flechas para ajustar el valor y pulsa Intro para revisarlo.',
    unsent: 'Sin enviar. Pulsa Intro para revisar.',
    stepperUnsent: 'Sin enviar. Selecciona Revisar o pulsa Intro.',
    review: 'Revisar',
    permissionLost: 'Ya no tienes permiso para enviar este comando. No se envió nada. Cancela la revisión.',
  },
  zh: {
    title: '审核命令', device: '设备', command: '命令', values: '参数值',
    noValues: '无参数', cancel: '取消', confirm: '确认并发送',
    actual: '实际状态', unavailable: '暂无读数', observed: '观测时间',
    sliderHint: '使用方向键选择数值，然后按 Enter 键审核。',
    stepperHint: '使用方向键调整数值，然后按 Enter 键审核。',
    unsent: '尚未发送。请按 Enter 键审核。',
    stepperUnsent: '尚未发送。请选择“审核”或按 Enter 键。',
    review: '审核',
    permissionLost: '你已无权发送此命令，未发送任何内容。请取消审核。',
  },
  de: {
    title: 'Befehl prüfen', device: 'Gerät', command: 'Befehl', values: 'Werte',
    noValues: 'Keine Parameter', cancel: 'Abbrechen', confirm: 'Bestätigen und senden',
    actual: 'Istzustand', unavailable: 'Kein Messwert verfügbar', observed: 'Erfasst',
    sliderHint: 'Wählen Sie mit den Pfeiltasten einen Wert und drücken Sie zum Prüfen die Eingabetaste.',
    stepperHint: 'Ändern Sie den Wert mit den Pfeiltasten und drücken Sie zum Prüfen die Eingabetaste.',
    unsent: 'Noch nicht gesendet. Drücken Sie zum Prüfen die Eingabetaste.',
    stepperUnsent: 'Noch nicht gesendet. Wählen Sie „Prüfen“ oder drücken Sie die Eingabetaste.',
    review: 'Prüfen',
    permissionLost: 'Sie dürfen diesen Befehl nicht mehr senden. Es wurde nichts gesendet. Brechen Sie die Prüfung ab.',
  },
};

export function commandReviewStrings() {
  const lang = viewerLocale()?.toLowerCase().split('-')[0];
  return lang === 'es' || lang === 'zh' || lang === 'de' ? STRINGS[lang] : STRINGS.en;
}
