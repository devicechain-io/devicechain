// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The API explorer: write a GraphQL document against one area and run it with your own
// sign-in.
//
// Three properties it is built around, each with a test that fails without it:
//  - the schema comes from the PUBLISHED SDL, never from the server (schema.ts) — no
//    introspection query is ever sent, and a document asking for one is refused;
//  - a document goes to the area selected, through the console's own client, so it carries
//    the session every other screen does (the identity token for an operator area);
//  - a document that fails the local checks is never sent (document.ts).
//
// The editor is the kit's textarea plus a suggestion list, not an editor framework: this
// screen is one route few operators open, and it ships in its own lazily loaded chunk.

import { useCallback, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router-dom';
import { GraphQLRequestError, isForbiddenError, type Area } from '@devicechain/client';
import type { GraphQLSchema } from 'graphql';
import '@/i18n/lazy/explorer';
import { PageShell } from '@/components/ui/page-shell';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { Textarea } from '@/components/ui/textarea';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { HintText } from '@/components/ui/hint-text';
import { AreaUnavailableInline } from '@/components/AreaUnavailable';
import { useAreaAbsent } from '@/lib/capabilities';
import { cn } from '@/lib/utils';
import { complete, type Completion } from './completion';
import { checkDocument, parseVariables, type DocumentCheck } from './document';
import { EXPLORER_AREAS, execute, loadPublishedSchema } from './schema';

const DEFAULT_AREA: Area = 'device-management';
// The address parameter naming the area, so a link can open the explorer on one.
const AREA_PARAM = 'area';
const AUTOCOMPLETE_LIST = 'list';

type SchemaState =
  | { status: 'loading' }
  | { status: 'ready'; schema: GraphQLSchema }
  | { status: 'failed' };

type RunResult =
  | { kind: 'data'; json: string }
  | { kind: 'forbidden' | 'unauthenticated' | 'unreachable' | 'failed'; status: number; message: string; details?: string; partial?: string };

/** How a refused or failed request reads: a permission boundary is not an outage. */
export function classify(err: unknown): Exclude<RunResult, { kind: 'data' }> {
  const status = err instanceof GraphQLRequestError ? err.status : 0;
  const message = err instanceof Error ? err.message : String(err);
  const details =
    err instanceof GraphQLRequestError && err.errors?.length ? JSON.stringify(err.errors, null, 2) : undefined;
  // A response can carry data beside its errors (one field failed, another completed); the
  // operator must see what succeeded, or may repeat a write that already happened.
  const partial =
    err instanceof GraphQLRequestError && err.data !== undefined ? JSON.stringify(err.data, null, 2) : undefined;
  if (isForbiddenError(err)) return { kind: 'forbidden', status, message, details, partial };
  if (status === 401) return { kind: 'unauthenticated', status, message, details, partial };
  if (status === 0 || status === 404 || status === 405 || status === 502 || status === 503 || status === 504) {
    return { kind: 'unreachable', status, message, details, partial };
  }
  return { kind: 'failed', status, message, details, partial };
}

/** The guard every dispatch passes through, whatever triggered it. */
export function mayRun(check: DocumentCheck | null, variablesOk: boolean, absent: boolean): check is Extract<DocumentCheck, { ok: true }> {
  return !!check && check.ok && variablesOk && !absent;
}

export default function ExplorerPage() {
  const { t } = useTranslation('explorer');
  const [params, setParams] = useSearchParams();
  const requested = params.get(AREA_PARAM);
  const area: Area = EXPLORER_AREAS.find((a) => a.area === requested)?.area ?? DEFAULT_AREA;
  const plane = EXPLORER_AREAS.find((a) => a.area === area)?.plane ?? 'tenant';
  const absent = useAreaAbsent(area);

  const [schemaState, setSchemaState] = useState<SchemaState>({ status: 'loading' });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let live = true;
    setSchemaState({ status: 'loading' });
    loadPublishedSchema(area).then(
      (schema) => live && setSchemaState({ status: 'ready', schema }),
      () => live && setSchemaState({ status: 'failed' }),
    );
    return () => {
      live = false;
    };
  }, [area, attempt]);

  const [text, setText] = useState('');
  const [variablesText, setVariablesText] = useState('');
  const [result, setResult] = useState<RunResult | null>(null);
  const [running, setRunning] = useState(false);
  // A result belongs to the area that produced it: switching areas clears it, and an answer
  // still in flight from the previous area is dropped when it lands.
  const generation = useRef(0);
  useEffect(() => {
    generation.current++;
    setResult(null);
  }, [area]);

  const schema = schemaState.status === 'ready' ? schemaState.schema : null;
  const check = useMemo(() => (schema ? checkDocument(schema, text) : null), [schema, text]);
  const variables = useMemo(() => parseVariables(variablesText), [variablesText]);

  const run = useCallback(async () => {
    if (running || !mayRun(check, variables.ok, absent) || !variables.ok) return;
    const mine = generation.current;
    setRunning(true);
    setResult(null);
    try {
      const data = await execute(area, text, variables.value);
      if (mine === generation.current) setResult({ kind: 'data', json: JSON.stringify(data, null, 2) });
    } catch (err) {
      if (mine === generation.current) setResult(classify(err));
    } finally {
      setRunning(false);
    }
  }, [running, check, variables, absent, area, text]);

  // ---- completion ---------------------------------------------------------
  // The kit's Textarea takes no ref, so the editor is reached through its wrapper.
  const editorRef = useRef<HTMLDivElement>(null);
  const listId = useId();
  const [completion, setCompletion] = useState<Completion | null>(null);
  const [active, setActive] = useState(0);
  const pendingCursor = useRef<number | null>(null);

  const suggest = useCallback(
    (value: string, cursor: number, force: boolean) => {
      if (!schema) return setCompletion(null);
      const c = complete(schema, value, cursor);
      if (!c || c.items.length === 0 || (!force && c.from === cursor)) return setCompletion(null);
      setCompletion(c);
      setActive(0);
    },
    [schema],
  );

  const accept = (index: number) => {
    if (!completion) return;
    const item = completion.items[index];
    if (!item) return;
    const next = text.slice(0, completion.from) + item.label + text.slice(completion.to);
    pendingCursor.current = completion.from + item.label.length;
    setText(next);
    setCompletion(null);
  };

  useEffect(() => {
    const el = editorRef.current?.querySelector('textarea');
    if (el && pendingCursor.current !== null) {
      el.setSelectionRange(pendingCursor.current, pendingCursor.current);
      el.focus();
      pendingCursor.current = null;
    }
  }, [text]);

  const onEditorKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
      e.preventDefault();
      void run();
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key === ' ') {
      e.preventDefault();
      suggest(e.currentTarget.value, e.currentTarget.selectionStart, true);
      return;
    }
    if (!completion) return;
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setActive((i) => Math.min(i + 1, completion.items.length - 1));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setActive((i) => Math.max(i - 1, 0));
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault();
      accept(active);
    } else if (e.key === 'Escape') {
      e.preventDefault();
      setCompletion(null);
    }
  };

  const areaOptions = EXPLORER_AREAS.map((a) => ({
    value: a.area,
    label: a.area,
    description: a.plane === 'identity' ? t('planeIdentity') : t('planeTenant'),
  }));

  const runnable = mayRun(check, variables.ok, absent);

  return (
    <PageShell
      title={t('title')}
      description={t('description')}
      action={
        <Button onClick={() => void run()} disabled={!runnable || running} loading={running} data-testid="explorer-run">
          {running ? t('running') : t('run')}
        </Button>
      }
    >
      <div className="space-y-4">
        <div className="grid gap-4 md:grid-cols-[minmax(0,20rem)_1fr]">
          <FormField label={t('areaLabel')} description={plane === 'identity' ? t('planeIdentityHint') : t('planeTenantHint')}>
            <Combobox
              options={areaOptions}
              value={area}
              allowClear={false}
              onChange={(v) => setParams((p) => {
                const next = new URLSearchParams(p);
                next.set(AREA_PARAM, v);
                return next;
              }, { replace: true })}
            />
          </FormField>
          <HintText size="md" className="self-end">{t('shortcutsHint')}</HintText>
        </div>

        {absent && <AreaUnavailableInline area={area} />}

        {schemaState.status === 'loading' && <LoadingState description={t('schemaLoading')} />}
        {schemaState.status === 'failed' && (
          <ErrorState description={t('schemaFailed', { area })} onRetry={() => setAttempt((n) => n + 1)} />
        )}

        {schema && (
          <>
            <div className="grid gap-4 lg:grid-cols-2">
              <div className="space-y-2">
                <FormField label={t('documentLabel')}>
                  <div className="relative" ref={editorRef}>
                    <Textarea code
                      data-testid="explorer-editor"
                      className="min-h-72"
                      spellCheck={false}
                      placeholder={t('documentPlaceholder')}
                      value={text}
                      role="combobox"
                      aria-autocomplete={AUTOCOMPLETE_LIST}
                      aria-expanded={!!completion}
                      aria-controls={listId}
                      aria-activedescendant={completion ? `${listId}-${active}` : undefined}
                      onChange={(e) => {
                        setText(e.target.value);
                        suggest(e.target.value, e.target.selectionStart, false);
                      }}
                      onKeyDown={onEditorKeyDown}
                      onBlur={() => setCompletion(null)}
                    />
                    {completion && (
                      <ul
                        id={listId}
                        role="listbox"
                        aria-label={t('suggestionsLabel')}
                        data-testid="explorer-suggestions"
                        className="absolute inset-x-2 bottom-2 z-10 max-h-56 overflow-auto rounded-md border border-border bg-popover p-1 text-sm shadow-md"
                      >
                        {completion.items.map((s, i) => (
                          <li
                            key={`${s.kind}:${s.label}`}
                            id={`${listId}-${i}`}
                            role="option"
                            aria-selected={i === active}
                            className={cn(
                              'flex cursor-pointer items-baseline justify-between gap-3 rounded-sm px-2 py-1 font-mono',
                              i === active && 'bg-accent text-accent-foreground',
                            )}
                            onMouseDown={(e) => {
                              e.preventDefault();
                              accept(i);
                            }}
                          >
                            <span>{s.label}</span>
                            {s.detail && <span className="truncate text-xs text-muted-foreground">{s.detail}</span>}
                          </li>
                        ))}
                      </ul>
                    )}
                  </div>
                </FormField>
                <CheckStatus check={check} area={area} />
              </div>
              <div className="space-y-2">
                <FormField label={t('variablesLabel')}>
                  <Textarea code
                    data-testid="explorer-variables"
                    className="min-h-24"
                    spellCheck={false}
                    value={variablesText}
                    onChange={(e) => setVariablesText(e.target.value)}
                  />
                </FormField>
                {!variables.ok && (
                  <p className="text-sm text-destructive" data-testid="explorer-variables-invalid">
                    {t('variablesInvalid')}
                  </p>
                )}
                <ResultView result={result} area={area} />
              </div>
            </div>
          </>
        )}
      </div>
    </PageShell>
  );
}

function CheckStatus({ check, area }: { check: DocumentCheck | null; area: Area }) {
  const { t } = useTranslation('explorer');
  if (!check) return null;
  return (
    <div aria-live="polite" data-testid="explorer-check">
      {check.ok ? (
        <HintText size="md">{t('checkOk')}</HintText>
      ) : (
        <div className="space-y-1 text-sm">
          <p className={check.refusal === 'empty' ? 'text-muted-foreground' : 'text-destructive'}>
            {t(`refusal_${check.refusal}`, { area })}
          </p>
          {check.problems.length > 0 && check.refusal !== 'introspection' && (
            <ul className="list-disc space-y-0.5 ps-5 font-mono text-xs text-destructive">
              {check.problems.map((p, i) => (
                <li key={i}>
                  {p.line !== undefined
                    ? t('problemAt', { line: p.line, column: p.column ?? 1, message: p.message })
                    : p.message}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}

function ResultView({ result, area }: { result: RunResult | null; area: Area }) {
  const { t } = useTranslation('explorer');
  if (!result) return null;
  if (result.kind === 'data') {
    return (
      <FormField label={t('resultLabel')}>
        <pre
          data-testid="explorer-result"
          className="max-h-[32rem] overflow-auto rounded-md border border-border bg-muted/40 p-3 font-mono text-xs"
        >
          {result.json}
        </pre>
      </FormField>
    );
  }
  const message =
    result.kind === 'forbidden'
      ? t('errorForbidden', { area })
      : result.kind === 'unauthenticated'
        ? t('errorUnauthenticated', { area })
        : result.kind === 'unreachable'
          ? t('errorUnreachable', { area, status: result.status })
          : t('errorFailed', { area, message: result.message });
  return (
    <div data-testid={`explorer-error-${result.kind}`} className="space-y-2">
      <ErrorBanner message={message} />
      {result.details && (
        <pre className="max-h-64 overflow-auto rounded-md border border-border bg-muted/40 p-3 font-mono text-xs">
          {result.details}
        </pre>
      )}
      {result.partial !== undefined && (
        <FormField label={t('resultLabel')}>
          <pre
            data-testid="explorer-result-partial"
            className="max-h-[32rem] overflow-auto rounded-md border border-border bg-muted/40 p-3 font-mono text-xs"
          >
            {result.partial}
          </pre>
        </FormField>
      )}
    </div>
  );
}
