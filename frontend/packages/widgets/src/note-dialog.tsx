// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The dialog that writes, changes or deletes a chart note. Its own chunk: event-markers-feed.tsx
// loads it when it is first opened. What was typed stays until the server has confirmed the write.

import type { ChartNote, ChartNoteChange, ChartNotesSource } from '@devicechain/dashboards';
import { css, fontVar, spaceVar, viewerLocale } from '@devicechain/widget-sdk';
import { useId, useRef, useState, type ReactNode } from 'react';

import { fromLocalInput, toLocalInput, zoneInfo } from './absolute-range-picker';
import { Button, CheckField, TextField } from './controls/base';
import { DateTimeField, validDateTime } from './controls/date-time-field';
import { Modal } from './controls/modal';
import { Select } from './controls/select';
import { noteDialogStrings } from './note-dialog-strings';

const MAX_TEXT = 500;
const HOUR_MS = 3_600_000;

export interface NoteDialogProps {
  /** The note to change or delete; absent for a new one. */
  note?: ChartNote;
  /** The device whose chart the dialog was opened on. */
  deviceToken: string;
  /** Where a new note starts (epoch ms). */
  at: number;
  source: ChartNotesSource;
  onClose: () => void;
}

const row = { display: 'flex', flexDirection: 'column', gap: 2 } as const;
const buttons = { display: 'flex', flexWrap: 'wrap', justifyContent: 'end', gap: spaceVar(2) } as const;
const primary = { color: css('primary-foreground'), background: css('primary') };

export default function NoteDialog({ note, deviceToken, at, source, onClose }: NoteDialogProps) {
  const words = noteDialogStrings();
  const locale = viewerLocale();
  const id = useId();
  const [opened] = useState(() => {
    const start = note ? Date.parse(note.startsAt) : at;
    return {
      text: note?.text ?? '',
      start: toLocalInput(start),
      end: toLocalInput(note?.endsAt ? Date.parse(note.endsAt) : start + HOUR_MS),
      ranged: note?.endsAt != null,
    };
  });
  const [text, setText] = useState(opened.text);
  const [start, setStart] = useState(opened.start);
  const [end, setEnd] = useState(opened.end);
  const [ranged, setRanged] = useState(opened.ranged);
  const [about, setAbout] = useState('');
  const readOnly = note !== undefined && !note.canEdit;
  const [removing, setRemoving] = useState(readOnly);
  // The button that had the focus goes away with its view, so the next view's button takes it.
  const [kept, setKept] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const sending = useRef(false);

  const send = async (write: () => Promise<void>) => {
    if (sending.current) return;
    sending.current = true;
    setBusy(true);
    setProblem(null);
    try {
      await write();
      onClose();
    } catch (err) {
      sending.current = false;
      setBusy(false);
      setProblem(words.failed(err instanceof Error ? err.message : String(err)));
    }
  };

  const save = () => {
    if (!text.trim()) return;
    if (!validDateTime(start) || (ranged && !validDateTime(end))) return setProblem(words.invalidTime);
    const instant = (value: string) => new Date(fromLocalInput(value)).toISOString();
    // The fields hold whole minutes: a time nobody touched keeps the seconds it was stored with.
    const startsAt = note && start === opened.start ? note.startsAt : instant(start);
    const endsAt = !ranged ? null : note?.endsAt && end === opened.end ? note.endsAt : instant(end);
    if (endsAt !== null && Date.parse(endsAt) <= Date.parse(startsAt)) return setProblem(words.endBeforeStart);
    if (!note) {
      return void send(() => source.create({ text, startsAt, endsAt: endsAt ?? undefined, deviceToken: about || undefined }));
    }
    const change: ChartNoteChange = {
      ...(text === note.text ? {} : { text }),
      ...(startsAt === note.startsAt ? {} : { startsAt }),
      ...(endsAt === note.endsAt ? {} : { endsAt }),
    };
    if (Object.keys(change).length === 0) return onClose();
    void send(() => source.update(note.id, change));
  };

  const field = (name: string, label: string, control: ReactNode) => (
    <div style={row}>
      <label htmlFor={`${id}-${name}`}>{label}</label>
      {control}
    </div>
  );
  const alert = problem && <div role="alert" style={{ color: css('destructive') }}>{problem}</div>;
  const cancel = <Button autoFocus={removing && !readOnly} onClick={() => {
    if (!removing || readOnly) return onClose();
    setKept(true);
    setRemoving(false);
  }}>{words.cancel}</Button>;

  return (
    <Modal
      aria-labelledby={`${id}-title`}
      data-chart-note-dialog=""
      onDismiss={onClose}
      style={{
        width: 'min(26rem, calc(100vw - 2rem))', boxSizing: 'border-box', overflowWrap: 'anywhere',
        padding: spaceVar(4), borderRadius: 8, border: `1px solid ${css('border')}`,
        color: css('foreground'), background: css('card'), fontSize: fontVar('md'),
      }}
    >
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          if (!removing) save();
        }}
        style={{ display: 'flex', flexDirection: 'column', gap: spaceVar(3) }}
      >
        <h2 id={`${id}-title`} style={{ margin: 0 }}>{removing ? words.remove : note ? words.edit : words.add}</h2>
        {removing && note ? (
          <>
            <p style={{ margin: 0 }}>{words.removeConfirm}</p>
            <blockquote style={{ margin: 0 }}>{note.text}</blockquote>
            {alert}
            <div style={buttons}>
              {cancel}
              <Button disabled={busy} style={primary} onClick={() => void send(() => source.remove(note.id))}>{words.remove}</Button>
            </div>
          </>
        ) : (
          <>
            {field('text', words.text, <TextField id={`${id}-text`} value={text} maxLength={MAX_TEXT} autoComplete="off" onChange={(e) => setText(e.target.value)} />)}
            {!note && field('about', words.about, (
              <Select
                id={`${id}-about`}
                aria-label={words.about}
                value={about}
                onValueChange={setAbout}
                options={[{ value: '', label: words.board }, { value: deviceToken, label: words.device(deviceToken) }]}
              />
            ))}
            {field('start', words.start, <DateTimeField id={`${id}-start`} locale={locale} value={start} onValueChange={setStart} />)}
            <label style={{ display: 'flex', alignItems: 'center', gap: spaceVar(2) }}>
              <CheckField checked={ranged} onChange={(e) => setRanged(e.target.checked)} style={{ width: 16, height: 16, flex: 'none' }} />
              {words.range}
            </label>
            {ranged && field('end', words.end, <DateTimeField id={`${id}-end`} locale={locale} value={end} onValueChange={setEnd} />)}
            <div style={{ color: css('muted-foreground'), fontSize: fontVar('sm') }}>
              {words.zone(zoneInfo().zone, zoneInfo(fromLocalInput(start) || undefined).offset)} {words.visible}
            </div>
            {alert}
            <div style={buttons}>
              {note?.canDelete && <Button autoFocus={kept} onClick={() => { setProblem(null); setRemoving(true); }} style={{ marginInlineEnd: 'auto' }}>{words.remove}</Button>}
              {cancel}
              <Button type="submit" disabled={busy || !text.trim()} style={primary}>{words.save}</Button>
            </div>
          </>
        )}
      </form>
    </Modal>
  );
}
