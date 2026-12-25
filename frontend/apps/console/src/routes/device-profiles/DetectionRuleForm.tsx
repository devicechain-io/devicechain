// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The detection-rule authoring form (ADR-051 / ADR-057, slice 7a): the single
// alarm-authoring path since the 6d cutover retired the AlarmDefinition form. It is a
// type-picker → typed sub-form whose fields map 1:1 onto the flat event-processing
// `rules.Rule` schema; the user never writes CEL on the common path (an advanced raw-CEL
// leaf sits behind a disclosure). The form emits the opaque `rules.Rule` JSON as the
// rule's `definition`; device-management stores it whole, and event-processing performs
// the authoritative type/cost/injection validation when the profile is PUBLISHED (this
// draft save only checks JSON well-formedness) — so a mistyped rule that saves as a draft
// is rejected at publish with the compiler's message. As an authoring aid the form also
// debounce-compiles the rule through event-processing's validateDetectionRules gate
// (slice 7a-2), surfacing the compiler's diagnostics inline before publish; that check is
// advisory and never blocks the draft save.
//
// The per-type field set mirrors the event-processing compiler's per-type contract
// (internal/rules/compile.go): each rule type allows exactly the fields its lowering reads
// and FORBIDS the rest (fail-closed), so the form emits only the fields valid for the
// chosen type — a clean rebuild per type, never a merge that could leave a stale field the
// compiler then rejects.

import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { NumberField } from '@/components/ui/number-field';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation, Trans } from 'react-i18next';
import type { TFunction } from 'i18next';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { FormField } from '@/components/ui/form-field';
import { TokenField } from '@/components/ui/token-field';
import { ENTITY_TYPE } from '@/lib/entity-types';
import { Combobox, type ComboboxOption } from '@/components/ui/combobox';
import { ErrorBanner } from '@/components/ui/error-banner';
import { Checkbox } from '@/components/ui/checkbox';
import { errMessage } from '@/routes/common';
import { AreaUnavailableInline } from '@/components/AreaUnavailable';
import { AREA, useAreaAbsent } from '@/lib/capabilities';
import { ConnectorPicker } from './ConnectorPicker';
import { GateFields } from './GateFields';
import { NotificationCoverage } from './NotificationCoverage';
import { PreviewPanel } from './canvas/PreviewPanel';
import { Textarea } from '@/components/ui/textarea';
import {
  createDetectionRule,
  updateDetectionRule,
  listScopeGroups,
  listEntityGroupVersions,
  RuleDoorUnavailableError,
  type DetectionRule,
  type DetectionRuleCreateRequest,
  type ScopeGroup,
  type ScopeGroupVersion,
} from '@/lib/api/device-management';
import { previewSelector } from '@/lib/api/browse';
import { validateDetectionRule, type ProfileMetric, type RuleWarning } from '@/lib/api/event-processing';
import { ruleWarningText } from '@/lib/ruleWarnings';
import { lostFields, ruleSurvivesRoundTrip, sameLogicalRule } from './rule-equal';
import { useConfirm } from '@/components/ui/confirm-dialog';
import {
  MAX_ACTIONS_PER_RULE,
  MAX_ACTION_TIMEOUT_MS,
  RULE_TYPES,
  malformedHeaderLine,
  actionsForbidden,
  buildDefinition,
  conditionForbidden,
  conditionRequired,
  parseDefinition,
  unmodelledRuleType,
  rebuildFrom,
  ruleTypeKey,
  scopeUnsupported,
  type ActionKind,
  type ActionRow,
  type BoundKind,
  type CondMode,
  type RuleType,
} from './rule-model';
import '@/i18n/lazy/deviceProfiles';


// Option arrays are FUNCTIONS of `t` (called inside the component that renders them), never
// module-scope useTranslation — only the `value` fields are machine discriminants (serialized
// into the rule JSON / compared in logic); `label`/`description` are display text.

export function ruleTypeOptions(t: TFunction): ComboboxOption[] {
  return RULE_TYPES.map((value) => ({
    value,
    label: t(`ruleType${ruleTypeKey(value)}Label`),
    description: t(`ruleType${ruleTypeKey(value)}Description`),
  }));
}

// Severity labels are shared with the alarms area's own vocabulary (already translated there);
// reused here rather than duplicating the catalog entries.
function severityOptions(t: TFunction): ComboboxOption[] {
  return [
    { value: 'critical', label: t('alarms:sevCritical') },
    { value: 'major', label: t('alarms:sevMajor') },
    { value: 'minor', label: t('alarms:sevMinor') },
    { value: 'warning', label: t('alarms:sevWarning') },
    { value: 'indeterminate', label: t('alarms:sevIndeterminate') },
  ];
}

// The structured leaf comparison allows eq/ne (it lowers to CEL, where equality is
// well-defined); the engine-side aggregate/delta comparison is ordered-only.
function allOps(t: TFunction): ComboboxOption[] {
  return [
    { value: 'gt', label: t('ruleOpGt') },
    { value: 'ge', label: t('ruleOpGe') },
    { value: 'lt', label: t('ruleOpLt') },
    { value: 'le', label: t('ruleOpLe') },
    { value: 'eq', label: t('ruleOpEq') },
    { value: 'ne', label: t('ruleOpNe') },
  ];
}
function orderedOps(t: TFunction): ComboboxOption[] {
  return allOps(t).filter((o) => o.value !== 'eq' && o.value !== 'ne');
}

function aggFuncOptions(t: TFunction): ComboboxOption[] {
  return [
    { value: 'count', label: t('ruleAggFuncCount') },
    { value: 'sum', label: t('ruleAggFuncSum') },
    { value: 'avg', label: t('ruleAggFuncAvg') },
    { value: 'min', label: t('ruleAggFuncMin') },
    { value: 'max', label: t('ruleAggFuncMax') },
  ];
}

function windowModeOptions(t: TFunction): ComboboxOption[] {
  return [
    { value: 'tumbling', label: t('ruleWindowModeTumblingLabel'), description: t('ruleWindowModeTumblingDescription') },
    { value: 'sliding', label: t('ruleWindowModeSlidingLabel'), description: t('ruleWindowModeSlidingDescription') },
    { value: 'session', label: t('ruleWindowModeSessionLabel'), description: t('ruleWindowModeSessionDescription') },
    { value: 'count', label: t('ruleWindowModeCountLabel'), description: t('ruleWindowModeCountDescription') },
  ];
}


// ── Small field helpers ────────────────────────────────────────────────────

function DurationField({
  id,
  label,
  value,
  onChange,
  placeholder,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (v: string) => void;
  placeholder: string;
}) {
  const { t } = useTranslation('deviceProfiles');
  return (
    <FormField label={label} htmlFor={id} description={t('ruleDurationFieldDescription')}>
      <Input id={id} value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} />
    </FormField>
  );
}

// The stored-definition paths a Save from this form would drop. Spans, not a list: it is also
// rendered inside the confirm dialog's description, which is a paragraph.
function LostFieldList({ paths }: { paths: string[] }) {
  const { t } = useTranslation('deviceProfiles');
  return (
    <span className="block">
      {t('ruleLossyFieldsLabel')}{' '}
      {paths.map((p, i) => (
        <span key={p}>
          {i > 0 && ', '}
          <code className="font-mono text-xs">{p}</code>
        </span>
      ))}
    </span>
  );
}

// The per-dispatch timeout shared by the webhook and publish actions.
function TimeoutField({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const { t } = useTranslation('deviceProfiles');
  return (
    <FormField label={t('ruleActionTimeoutLabel')} htmlFor={id} description={t('ruleActionTimeoutDescription', { max: MAX_ACTION_TIMEOUT_MS })}>
      <NumberField emptyOnInvalid id={id} min={0} value={value} onValueChange={(raw) => onChange(raw)} placeholder="5000" />
    </FormField>
  );
}

// A structured/CEL/none condition editor bound to one leaf.
function ConditionEditor({
  ruleType,
  mode,
  setMode,
  metric,
  setMetric,
  op,
  setOp,
  boundKind,
  setBoundKind,
  threshold,
  setThreshold,
  thresholdAttr,
  setThresholdAttr,
  cel,
  setCel,
}: {
  ruleType: RuleType;
  mode: CondMode;
  setMode: (m: CondMode) => void;
  metric: string;
  setMetric: (v: string) => void;
  op: string;
  setOp: (v: string) => void;
  boundKind: BoundKind;
  setBoundKind: (v: BoundKind) => void;
  threshold: string;
  setThreshold: (v: string) => void;
  thresholdAttr: string;
  setThresholdAttr: (v: string) => void;
  cel: string;
  setCel: (v: string) => void;
}) {
  const { t } = useTranslation('deviceProfiles');
  if (conditionForbidden(ruleType)) return null;

  const required = conditionRequired(ruleType);
  const modeOptions: ComboboxOption[] = [
    { value: 'structured', label: t('ruleConditionModeStructuredLabel') },
    { value: 'cel', label: t('ruleConditionModeCelLabel') },
    ...(required ? [] : [{ value: 'none', label: t('ruleConditionModeNoneLabel') } as ComboboxOption]),
  ];

  return (
    <div className="space-y-3 rounded-md border p-3">
      <FormField
        label={t('ruleConditionLabel')}
        htmlFor="dr-cond-mode"
        description={required ? t('ruleConditionDescriptionRequired') : t('ruleConditionDescriptionOptional')}
      >
        <Combobox
          id="dr-cond-mode"
          value={mode}
          onChange={(v) => setMode(v as CondMode)}
          options={modeOptions}
          allowClear={false}
        />
      </FormField>

      {mode === 'structured' && (
        <div className="space-y-3">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-[1fr_auto]">
            <FormField label={t('ruleMetricLabel')} htmlFor="dr-cond-metric" description={t('ruleMetricDescription')}>
              <Input
                id="dr-cond-metric"
                value={metric}
                onChange={(e) => setMetric(e.target.value)}
                placeholder={t('ruleMetricPlaceholder')}
              />
            </FormField>
            <FormField label={t('ruleOperatorLabel')} htmlFor="dr-cond-op">
              <Combobox id="dr-cond-op" value={op} onChange={setOp} options={allOps(t)} allowClear={false} />
            </FormField>
          </div>
          <FormField label={t('ruleBoundLabel')} htmlFor="dr-cond-bound-kind" description={t('ruleBoundDescription')}>
            <Combobox
              id="dr-cond-bound-kind"
              value={boundKind}
              onChange={(v) => setBoundKind(v as BoundKind)}
              // 'literal'/'attr' are the BoundKind discriminant, never user text — only the
              // labels (translated above) are display text.
              /* eslint-disable i18next/no-literal-string */
              options={[
                { value: 'literal', label: t('ruleBoundKindLiteralLabel') },
                { value: 'attr', label: t('ruleBoundKindAttrLabel') },
              ]}
              /* eslint-enable i18next/no-literal-string */
              allowClear={false}
            />
          </FormField>
          {boundKind === 'literal' ? (
            <FormField label={t('ruleThresholdLabel')} htmlFor="dr-cond-threshold">
              <NumberField inputMode="decimal" emptyOnInvalid
                id="dr-cond-threshold"
                value={threshold}
                onValueChange={(raw) => setThreshold(raw)}
                placeholder="80"
              />
            </FormField>
          ) : (
            <FormField
              label={t('ruleThresholdAttrLabel')}
              htmlFor="dr-cond-attr"
              description={t('ruleThresholdAttrDescription')}
            >
              <Input
                id="dr-cond-attr"
                value={thresholdAttr}
                onChange={(e) => setThresholdAttr(e.target.value)}
                placeholder={t('ruleThresholdAttrPlaceholder')}
              />
            </FormField>
          )}
        </div>
      )}

      {mode === 'cel' && (
        <FormField
          label={t('ruleCelLabel')}
          htmlFor="dr-cond-cel"
          description={t('ruleCelDescription')}
        >
          <Textarea
            id="dr-cond-cel"
            value={cel}
            onChange={(e) => setCel(e.target.value)}
            // Example CEL syntax, not prose — the metric key + operators here are literal rule
            // grammar, never translated (mirrors the domain-note carve-out for CEL fragments).
            // eslint-disable-next-line i18next/no-literal-string
            placeholder={'"temperature" in m && m["temperature"] > 80'}
            className="min-h-20 font-mono text-xs"
          />
        </FormField>
      )}
    </div>
  );
}

// ── The form ───────────────────────────────────────────────────────────────

export function DetectionRuleForm({
  profileToken,
  profileMetrics,
  entity,
  initialDefinition,
  initialWarnings,
  authoredVia = 'FORM',
  onDone,
}: {
  profileToken: string;
  // The profile's metrics with their data types, sent with the inline check so a rule that names a
  // STRING metric is warned about. Omitted: the check gives no such warning.
  profileMetrics?: ProfileMetric[];
  entity?: DetectionRule;
  // An unsaved rules.Rule definition JSON to pre-fill a NEW rule from — the seam the NL door
  // (ADR-056 slice 1) hands its compiled draft through. Unlike `entity` it does NOT flip the
  // form into edit mode: there is no stored rule yet, so the token stays required/editable and
  // saving runs the create path. Ignored when `entity` is set (editing an existing rule wins).
  initialDefinition?: string;
  // The compiler's advisory warnings on that draft, shown for review until the inline check (which
  // needs a token before it runs) takes over — so a "Describe" draft is reviewed with its warnings
  // from the first render, not only after the author has named it.
  initialWarnings?: RuleWarning[];
  // Keep the Describe origin through human review and edits before the first save.
  authoredVia?: 'FORM' | 'DESCRIBE';
  onDone: (message: string) => void;
}) {
  // A number box holding text that is not a number reads as blank, which would clear the
  // setting. This editor has no form to refuse the submit, so Save waits until it is fixed.
  const numbers = useNumberValidity();
  const { t } = useTranslation('deviceProfiles');
  const confirm = useConfirm();
  const connectorsAbsent = useAreaAbsent(AREA.outboundConnectors);
  const editing = entity != null;
  // Pre-fill precedence: the stored rule when editing, else an NL/handoff draft, else blank.
  // The stored bytes this drawer opened on, if any: the rule being edited, else a handed-off
  // draft. Everything below that asks "what did we open?" reads this rather than re-deriving
  // which of the two it was.
  const source = editing ? entity.definition : (initialDefinition ?? null);
  const initial = useMemo(() => (source == null ? null : parseDefinition(source)), [source]);

  // Header.
  const [token, setToken] = useState(entity?.token ?? '');
  const [name, setName] = useState(entity?.name ?? initial?.name ?? '');
  const [description, setDescription] = useState(entity?.description ?? initial?.description ?? '');
  const [severity, setSeverity] = useState(initial?.severity ?? '');
  const [enabled, setEnabled] = useState(entity?.enabled ?? true);
  // ADR-062 S4 group scope: a rule may be pinned to a published dynamic entity-group version,
  // so it fires only for events whose resolved entity is a member of that group@version.
  const [scoped, setScoped] = useState<boolean>(!!entity?.entityGroupToken);
  const [scopeGroupToken, setScopeGroupToken] = useState<string>(entity?.entityGroupToken ?? '');
  const [scopeGroupVersion, setScopeGroupVersion] = useState<number | null>(entity?.entityGroupVersion ?? null);
  const [scopeGroups, setScopeGroups] = useState<ScopeGroup[]>([]);
  const [scopeGroupsError, setScopeGroupsError] = useState<string | null>(null);
  const [scopeVersions, setScopeVersions] = useState<ScopeGroupVersion[]>([]);
  const [scopeVersionsStatus, setScopeVersionsStatus] = useState<'idle' | 'loading' | 'ok' | 'error'>('idle');
  const [scopeCount, setScopeCount] = useState<
    { status: 'idle' | 'checking' | 'ok' | 'error'; total?: number; message?: string }
  >({ status: 'idle' });
  const [ruleType, setRuleType] = useState<RuleType>(initial?.type ?? 'threshold');

  // Condition.
  const [condMode, setCondMode] = useState<CondMode>(
    initial?.condMode ?? (conditionRequired(initial?.type ?? 'threshold') ? 'structured' : 'none'),
  );
  const [condMetric, setCondMetric] = useState(initial?.condMetric ?? '');
  const [condOp, setCondOp] = useState(initial?.condOp ?? 'gt');
  const [boundKind, setBoundKind] = useState<BoundKind>(initial?.boundKind ?? 'literal');
  const [condThreshold, setCondThreshold] = useState(initial?.condThreshold ?? '');
  const [condAttr, setCondAttr] = useState(initial?.condAttr ?? '');
  const [cel, setCel] = useState(initial?.cel ?? '');

  // Type-specific.
  const [valueMetric, setValueMetric] = useState(initial?.valueMetric ?? '');
  const [aggFunc, setAggFunc] = useState(initial?.aggFunc ?? 'avg');
  const [windowMode, setWindowMode] = useState(initial?.windowMode ?? 'tumbling');
  const [windowStr, setWindowStr] = useState(initial?.window ?? '');
  const [holdStr, setHoldStr] = useState(initial?.hold ?? '');
  const [timeoutStr, setTimeoutStr] = useState(initial?.timeout ?? '');
  const [gapStr, setGapStr] = useState(initial?.gap ?? '');
  const [countStr, setCountStr] = useState(initial?.count ?? '');
  const [rate, setRate] = useState(initial?.rate ?? false);
  const [aggOp, setAggOp] = useState(initial?.aggOp ?? 'gt');
  const [aggThreshold, setAggThreshold] = useState(initial?.aggThreshold ?? '');
  const [anchorType, setAnchorType] = useState(initial?.anchorType ?? '');
  const [memberCapStr, setMemberCapStr] = useState(initial?.memberCap ?? '');
  const [gate, setGate] = useState(initial?.gate ?? '');
  // eslint-disable-next-line i18next/no-literal-string -- the wire value of a new rule's direction.
  const [direction, setDirection] = useState(initial?.direction ?? 'forward');

  // Actions.
  const [actions, setActions] = useState<ActionRow[]>(initial?.actions ?? []);

  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const setActionAt = (i: number, patch: Partial<ActionRow>) =>
    setActions((rows) => rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  const addAction = () =>
    setActions((rows) => [...rows, { type: 'raiseAlarm', alarmKey: '', command: '', payload: '' }]);
  const removeAction = (i: number) => setActions((rows) => rows.filter((_, j) => j !== i));

  const definitionName = name.trim() || token.trim();
  const hasRaiseAlarm = !actionsForbidden(ruleType) && actions.some((a) => a.type === 'raiseAlarm');
  // 🔴 TWO WAYS A STORED RULE FAILS TO SURVIVE THIS FORM, AND ONLY ONE OF THEM USED TO BE
  // CAUGHT.
  //
  //   unparseable  JSON.parse THREW. Loud, rare, and what the original guard checked.
  //   lossy        it parsed FINE and the form does not model all of it. Silent, and the
  //                one that actually happened: a `connectivity` rule — a kind the compiler
  //                has always accepted — hit parseDefinition's fallback and was relabelled a
  //                threshold on screen, with no warning, because JSON.parse never threw.
  //
  // So the check is no longer "did the parse blow up" but "does what we would SAVE still
  // carry what was STORED" — a question about this form's expressive range, asked against
  // the rule in front of it. It covers connectivity today, the ninth rule type the day it
  // lands, and any field this form never learned to model, without anybody remembering to
  // add a case. That is the difference between a comment promising the invariant and code
  // enforcing it.
  //
  // They stay SEPARATE rather than folding into one flag, because they need different
  // sentences: an unparseable rule opens blank, a lossy one opens with everything the form
  // did understand still filled in. One warning covering both would be false about one of
  // them, which is the exact class of defect this slice exists to remove.
  //
  // 🔴 AND THEY APPLY TO THE HANDED-OFF DRAFT TOO, not only to a stored rule being edited.
  // The "Describe" door hands this form a definition the model wrote, through the very same
  // parseDefinition — and it is the surface most likely to produce a shape the form cannot
  // hold, because the prompt teaches kinds and fields without knowing what this form models.
  // Gating the warnings on `editing` meant the one path that most needed them was the one
  // path that never showed them.
  //
  // 🔴 A THIRD, AND IT IS NOT A WARNING: the rule's TYPE is one the form does not model. Every
  // other lossy case still shows what the form understood; this one has nothing to show that
  // would be true, and a form built from it would be a different rule. So no editor renders
  // and nothing can be saved (see the early return below).
  const unmodelledType = source == null ? null : unmodelledRuleType(source);
  const unparseable = source != null && initial == null && unmodelledType == null;
  // 🔴 MEMOIZED ON `source` ALONE, WHICH IS THE POINT AND NOT THE COST. The work is small —
  // a rebuild plus two parses, tens of microseconds — so this is not a performance fix. It is
  // that whether a stored rule survives this form is a property of the STORED BYTES, fixed for
  // the life of the drawer; recomputing it on every keystroke invited the reading that it
  // tracks what the operator is typing, which would be a different and wrong check.
  //
  // `lostOnOpen` is null when nothing is lost, else the paths the form cannot carry (possibly
  // empty when they cannot be named). The banner and the confirm-before-save dialog both read
  // it, so the two never disagree about what Save would drop.
  const lostOnOpen = useMemo<string[] | null>(() => {
    if (source == null || initial == null) return null;
    const rebuilt = rebuildFrom(initial);
    if (ruleSurvivesRoundTrip(source, rebuilt)) return null;
    return lostFields(source, rebuilt).filter((p) => p !== '');
  }, [source, initial]);

  // Client-side guard for the obvious omissions, so the button hints instantly (no round
  // trip) before the inline compiler check or the publish gate rejects. It mirrors only the
  // cheap required-field rules; the compiler remains authoritative.
  const hint = validationHint({
    t,
    editing,
    token,
    definitionName,
    ruleType,
    condMode,
    condMetric,
    condThreshold,
    condAttr,
    boundKind,
    cel,
    valueMetric,
    aggFunc,
    windowMode,
    windowStr,
    holdStr,
    timeoutStr,
    gapStr,
    countStr,
    aggThreshold,
    anchorType,
    gate,
    hasRaiseAlarm,
    severity,
    actions,
  });

  // What the form WOULD emit right now, whether or not it passes the local hint. A hint (a missing
  // token, say) withholds `definition` from the check and from save, but a handed-off draft's
  // warnings need to know whether the author has since changed the rule, hint or no hint.
  const candidate = (() => {
    try {
      return buildDefinition({
        definitionName,
        description,
        severity,
        ruleType,
        condMode,
        condMetric,
        condOp,
        boundKind,
        condThreshold,
        condAttr,
        cel,
        valueMetric,
        aggFunc,
        windowMode,
        windowStr,
        holdStr,
        timeoutStr,
        gapStr,
        countStr,
        rate,
        aggOp,
        aggThreshold,
        anchorType,
        memberCapStr,
        gate,
        direction,
        actions,
      });
    } catch {
      return null;
    }
  })();
  // The emitted rules.Rule JSON, computed only when the form passes the local hint (so an
  // incomplete rule is never sent for validation or save). buildDefinition is a pure
  // object-build + JSON.stringify, so recomputing per render is cheap and the string VALUE
  // is stable across renders when inputs are — which keeps the validation effect below from
  // firing on every render.
  const definition = hint == null && unmodelledType == null && !unparseable ? candidate : null;

  // Inline server-authoritative validation: debounce-compile the emitted rule through
  // event-processing's gate so a type error or cost-over-ceiling the local hint can't see
  // (CEL type-checking, the predicate cost ceiling, semantic constraints like a constant
  // count-over-count aggregate) shows BEFORE publish. Advisory only — it never blocks the
  // draft save (a draft may be a work in progress; publish is the enforcing gate), and a
  // transport/permission error is swallowed rather than surfaced as a rule problem.
  const validateToken = editing ? entity.token : token.trim();
  const [validation, setValidation] = useState<{ status: 'checking' | 'ok' | 'error'; message?: string; warnings?: RuleWarning[] } | null>(null);
  // The warnings to show: the inline check's once it has run, the draft's own until then (the check
  // does not run while a required field such as the token is still empty), none while it is failing.
  // The draft's warnings describe the draft as handed over. Once the rule differs from it they may no
  // longer be true, so they go, and they are not brought back by a failed or timed-out check (which
  // leaves `validation` null again): only a successful check speaks for an edited rule.
  const draftEdited = initial != null && candidate !== rebuildFrom(initial);
  // A rule the form cannot edit (an unmodelled type, an unreadable definition) has no editor to put
  // a warning in front of, and no inline check either, so it shows none.
  const shownWarnings: RuleWarning[] =
    unmodelledType != null || unparseable
      ? []
      : validation?.status === 'ok'
      ? (validation.warnings ?? [])
      : validation == null && !draftEdited
        ? (initialWarnings ?? [])
        : [];
  useEffect(() => {
    if (definition == null) {
      setValidation(null);
      return;
    }
    let cancelled = false;
    setValidation({ status: 'checking' });
    const timer = setTimeout(async () => {
      try {
        // Bound the wait: a hung (accepting-but-not-responding) pod would otherwise leave
        // "Checking…" up until the browser's own network timeout. Racing a 10s timeout clears
        // the advisory feedback instead (Fable LOW); the stray loser timer is a harmless no-op.
        const res = await Promise.race([
          // Pass the actual scoped state (a group is chosen) so the gate rejects a scope on an
          // unsupported kind (absence/correlation) inline, not only at publish (ADR-062 S4).
          // Keyed on the group being chosen, not the checkbox — an empty scope saves unscoped.
          validateDetectionRule(validateToken, definition, scoped && !!scopeGroupToken, profileMetrics),
          new Promise<never>((_, reject) => setTimeout(() => reject(new Error('validate timeout')), 10_000)),
        ]);
        if (cancelled) return;
        setValidation(res.ok ? { status: 'ok', warnings: res.warnings } : { status: 'error', message: res.message ?? undefined });
      } catch {
        if (!cancelled) setValidation(null);
      }
    }, 400);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [definition, validateToken, scoped, scopeGroupToken, profileMetrics]);

  // Load the dynamic groups a rule can scope to, the first time scoping is turned on.
  useEffect(() => {
    if (!scoped || scopeGroups.length > 0) return;
    let cancelled = false;
    setScopeGroupsError(null);
    listScopeGroups()
      .then((gs) => {
        if (!cancelled) setScopeGroups(gs);
      })
      .catch((err) => {
        if (!cancelled) setScopeGroupsError(errMessage(err));
      });
    return () => {
      cancelled = true;
    };
  }, [scoped, scopeGroups.length]);

  // Load the selected group's published versions; default to the newest when none is chosen.
  useEffect(() => {
    if (!scopeGroupToken) {
      setScopeVersions([]);
      setScopeVersionsStatus('idle');
      return;
    }
    let cancelled = false;
    setScopeVersionsStatus('loading');
    listEntityGroupVersions(scopeGroupToken)
      .then((vs) => {
        if (cancelled) return;
        setScopeVersions(vs);
        setScopeVersionsStatus('ok');
        setScopeGroupVersion((cur) =>
          cur != null && vs.some((v) => v.version === cur) ? cur : (vs[0]?.version ?? null),
        );
      })
      .catch(() => {
        if (cancelled) return;
        setScopeVersions([]);
        setScopeVersionsStatus('error');
      });
    return () => {
      cancelled = true;
    };
  }, [scopeGroupToken]);

  // Live "matches N entities" preview for the PINNED version's frozen selector (the exact set
  // the scoped rule will target), mirroring the browse screen's previewSelector count.
  useEffect(() => {
    // Skip the preview for an unsupported kind (the count line is hidden anyway) and any
    // incomplete scope — no wasted selector query.
    if (!scoped || !scopeGroupToken || scopeGroupVersion == null || scopeUnsupported(ruleType)) {
      setScopeCount({ status: 'idle' });
      return;
    }
    const version = scopeVersions.find((v) => v.version === scopeGroupVersion);
    if (!version) {
      setScopeCount({ status: 'idle' });
      return;
    }
    let cancelled = false;
    setScopeCount({ status: 'checking' });
    previewSelector(version.memberType, version.selector, 1)
      .then((preview) => {
        if (cancelled) return;
        if (!preview.valid || !preview.members) {
          setScopeCount({ status: 'error', message: preview.error ?? t('ruleScopeSelectorInvalidFallback') });
          return;
        }
        setScopeCount({ status: 'ok', total: preview.members.pagination.totalRecords ?? 0 });
      })
      .catch(() => {
        if (!cancelled) setScopeCount({ status: 'idle' });
      });
    return () => {
      cancelled = true;
    };
  }, [scoped, scopeGroupToken, scopeGroupVersion, scopeVersions, ruleType]);

  const submit = async () => {
    if (numbers.unreadable) return;
    if (definition == null || unmodelledType != null || unparseable) return; // guarded by the disabled button; satisfies the type narrowing
    // 🔴 A LOSSY SAVE IS CONFIRMED, NOT MERELY WARNED ABOUT. The banner says what this form
    // cannot carry; a Save from here replaces the stored definition with only what it can, so
    // the operator must say so explicitly. Cancel (or any dismissal) writes nothing. A rule the
    // form holds completely never sees this dialog.
    if (lostOnOpen != null) {
      const ok = await confirm({
        title: t('ruleLossySaveTitle'),
        description: (
          <span className="space-y-2">
            <span className="block">{t('ruleLossySaveDescription')}</span>
            {lostOnOpen.length > 0 && <LostFieldList paths={lostOnOpen} />}
          </span>
        ),
        confirmLabel: t('ruleLossySaveConfirm'),
        cancelLabel: t('common:cancel'),
        destructive: true,
      });
      if (!ok) return;
    }
    setFormError(null);
    setBusy(true);
    try {
      // Preserve a canvas-authored rule's AuthoringGraph sidecar across an INCIDENTAL form
      // edit (parking it via Enabled, a metadata change) — anything that leaves the rules.Rule
      // logically unchanged. If the form changed the definition, the stored graph would no
      // longer mirror it, so we drop it (the canvas re-synthesizes a fresh layout via the
      // reverse round-trip). Comparison is logical (parsed, order-independent), because the
      // form re-emits its own key order, not the canvas's canonical bytes. (Fable 9b-1 MED.)
      const keepGraph = editing && entity.authoringGraph != null && sameLogicalRule(definition, entity.definition);
      const edited = {
        authoredVia,
        deviceProfileToken: profileToken,
        name: name.trim() || null,
        description: description.trim() || null,
        definition,
        // 🔴 THE NULLS HERE ARE DELIBERATE CLEARS, NOT OMISSIONS, and under the partial
        // update that distinction is now expressible instead of accidental. An explicit
        // null DROPS the stale canvas sidecar and UN-SCOPES the rule, which is exactly
        // what this form means in both cases; leaving the field out would keep them.
        authoringGraph: keepGraph ? entity!.authoringGraph : null,
        enabled,
        // ADR-062 S4 group scope — sent together or not at all; cleared when un-scoped.
        entityGroupToken: scoped && scopeGroupToken ? scopeGroupToken : null,
        entityGroupVersion:
          scoped && scopeGroupToken && scopeGroupVersion != null ? scopeGroupVersion : null,
      };
      if (editing) {
        // metadata is not named: this form does not edit it, and the update leaves what
        // it does not name alone.
        await updateDetectionRule(entity.token, edited);
        onDone(t('ruleUpdatedToast', { token: entity.token }));
      } else {
        const created: Required<DetectionRuleCreateRequest> = {
          token: token.trim(),
          ...edited,
          metadata: null,
        };
        await createDetectionRule(created);
        onDone(t('ruleCreatedToast', { token: created.token }));
      }
    } catch (err) {
      // Mid-upgrade, an older server cannot record that a rule was drafted with Describe, and
      // the rule is not saved without that mark: say when it can be, not that it failed.
      setFormError(err instanceof RuleDoorUnavailableError ? t('ruleDescribeSaveAfterUpgrade') : errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const showCount = ruleType === 'repeating' || ruleType === 'correlation' || (ruleType === 'aggregate' && windowMode === 'count');
  const aggNeedsValueMetric = ruleType === 'aggregate' && aggFunc !== 'count';

  // ADR-062 S4 scope picker options + the unsupported-kind guard (absence is timer-driven off
  // the roster; correlation is anchor-keyed — a group scope cannot apply to either, and the
  // publish gate rejects it).
  const scopeGroupOptions: ComboboxOption[] = scopeGroups.map((g) => ({
    value: g.token,
    label: t('ruleScopeGroupOptionLabel', { name: g.name ?? g.token, memberType: g.memberType }),
  }));
  const scopeVersionOptions: ComboboxOption[] = scopeVersions.map((v) => ({
    value: String(v.version),
    label: v.label ? `v${v.version} — ${v.label}` : `v${v.version}`,
  }));
  // A scope is only actually applied once a GROUP is chosen — key the advisory refusal + the
  // half-set gate on that, not on the checkbox alone (ticking "scope" without picking a group
  // still saves an UNSCOPED rule, so a refusal warning there would be misleading).
  const scopeChosen = scoped && !!scopeGroupToken;
  const scopeUnsupportedKind = scopeChosen && scopeUnsupported(ruleType);
  // The member family of the selected group, to word the count ("3 areas" not "3 entities").
  const scopeMemberType = scopeGroups.find((g) => g.token === scopeGroupToken)?.memberType ?? 'entity';
  // Block save on a half-set scope (a group with no version chosen — an unpublished group, or a
  // click before the versions fetch resolved); the backend would reject the publish anyway.
  const scopeHint = scopeChosen && scopeGroupVersion == null ? t('ruleScopeHalfSetHint') : null;

  if ((unmodelledType != null || unparseable) && source != null) {
    // Not dismissable and no definition Save: the original stays exactly as stored. The bytes are
    // shown verbatim, read-only, so the operator can see what the rule says. A STORED rule can
    // still be enabled/disabled and renamed — those go as a partial update that never names the
    // definition. A handed-off draft has nothing stored yet, so it gets wording and no controls.
    let pretty = source;
    if (!unparseable) {
      try {
        pretty = JSON.stringify(JSON.parse(source), null, 2);
      } catch {
        // shown as stored
      }
    }
    const draft = !editing;
    const suffix = draft ? 'Draft' : '';
    const message = unparseable
      ? t(`ruleUnparseableWarning${suffix}`)
      : unmodelledType === ''
        ? t(`ruleUnmodelledTypeMissing${suffix}`)
        : t(`ruleUnmodelledType${suffix}`, { type: unmodelledType });
    const saveMeta = async () => {
      setFormError(null);
      setBusy(true);
      try {
        // Partial update: no definition, no authoringGraph, no scope — only what this view edits.
        await updateDetectionRule(entity!.token, {
          authoredVia,
          name: name.trim() || null,
          description: description.trim() || null,
          enabled,
        });
        onDone(t('ruleUpdatedToast', { token: entity!.token }));
      } catch (err) {
        setFormError(errMessage(err));
      } finally {
        setBusy(false);
      }
    };
    return (
      <div className="space-y-4">
        {formError && <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />}
        <div role="alert" className="rounded-md border border-amber-500/50 bg-amber-500/10 px-3 py-2 text-sm text-amber-700 dark:text-amber-400">
          {message}
        </div>
        <FormField label={t(draft ? 'ruleUnmodelledDraftLabel' : 'ruleUnmodelledStoredLabel')} htmlFor="dr-unmodelled-source">
          <Textarea id="dr-unmodelled-source" aria-label={t(draft ? 'ruleUnmodelledDraftLabel' : 'ruleUnmodelledStoredLabel')} readOnly value={pretty} className="min-h-48 font-mono text-xs" />
        </FormField>
        {editing && (
          <>
            <FormField label={t('common:colName')} htmlFor="dr-name">
              <Input id="dr-name" value={name} onChange={(e) => setName(e.target.value)} />
            </FormField>
            <FormField label={t('common:colDescription')} htmlFor="dr-description">
              <Textarea id="dr-description" value={description} onChange={(e) => setDescription(e.target.value)} />
            </FormField>
            <label className="flex items-center gap-2 text-sm">
              <Checkbox checked={enabled} onCheckedChange={(c) => setEnabled(c === true)} />
              {t('ruleEnabledCheckboxLabel')}
            </label>
            <Button onClick={saveMeta} loading={busy} disabled={busy}>
              {t('common:saveChanges')}
            </Button>
          </>
        )}
      </div>
    );
  }

  return (
    <NumberValidityScope validity={numbers}>
      <div className="space-y-4">
        {formError && <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />}
        {lostOnOpen != null && (
          <div className="space-y-1 rounded-md border border-amber-500/50 bg-amber-500/10 px-3 py-2 text-sm text-amber-700 dark:text-amber-400">
            <p>{t('ruleLossyOpenWarning')}</p>
            {lostOnOpen.length > 0 && <LostFieldList paths={lostOnOpen} />}
          </div>
        )}

        <FormField label={t('common:colName')} htmlFor="dr-name" description={t('ruleNameDescription')}>
          <Input id="dr-name" value={name} onChange={(e) => setName(e.target.value)} placeholder={t('ruleNamePlaceholder')} />
        </FormField>
        <FormField label={t('common:colDescription')} htmlFor="dr-description">
          <Textarea
            id="dr-description"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder={t('ruleDescriptionPlaceholder')}
          />
        </FormField>
        <FormField label={t('common:colToken')} htmlFor="dr-token" description={editing ? t('ruleTokenLockedDescription') : undefined}>
          {editing ? (
            <Input id="dr-token" value={token} disabled />
          ) : (
            <TokenField
              id="dr-token"
              entityType={ENTITY_TYPE.detectionRule}
              value={token}
              onChange={setToken}
              seed={name}
              placeholder={t('ruleTokenPlaceholder')}
            />
          )}
        </FormField>

        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <FormField label={t('ruleTypePickerLabel')} htmlFor="dr-type" description={t('ruleTypePickerDescription')}>
            <Combobox
              id="dr-type"
              value={ruleType}
              onChange={(v) => {
                const newType = v as RuleType;
                setRuleType(newType);
                // A required-leaf type has no "match every event" mode; if the previous type
                // left the condition at 'none', coerce it back to structured so the editor
                // reappears (otherwise the leaf silently stays empty — Fable H1).
                // eslint-disable-next-line i18next/no-literal-string -- 'structured' is the CondMode discriminant.
                if (conditionRequired(newType) && condMode === 'none') setCondMode('structured');
                // eslint-disable-next-line i18next/no-literal-string -- a duration as the compiler reads it.
                if (newType === 'crossing' && !gapStr) setGapStr('300ms');
              }}
              options={ruleTypeOptions(t)}
              allowClear={false}
            />
          </FormField>
          <FormField
            label={t('alarms:colSeverity')}
            htmlFor="dr-severity"
            description={hasRaiseAlarm ? t('ruleSeverityDescriptionRequired') : t('ruleSeverityDescriptionOptional')}
          >
            <Combobox
              id="dr-severity"
              value={severity}
              onChange={setSeverity}
              options={severityOptions(t)}
              placeholder={t('ruleSeverityPlaceholder')}
            />
          </FormField>
        </div>

        <label className="flex items-center gap-2 text-sm">
          <Checkbox checked={enabled} onCheckedChange={(c) => setEnabled(c === true)} />
          {t('ruleEnabledCheckboxLabel')}
        </label>

        {/* ADR-062 S4 group scope: pin the rule to a published dynamic entity-group version so it
            fires only for member entities (e.g. an area group for "devices in an arid area"). */}
        <div className="space-y-3 rounded-md border border-border/60 p-3">
          <label className="flex items-center gap-2 text-sm">
            <Checkbox checked={scoped} onCheckedChange={(c) => setScoped((c === true))} />
            {t('ruleScopeCheckboxLabel')}
          </label>
          {scoped && (
            <div className="space-y-3 pl-6">
              <FormField
                label={t('ruleScopeGroupLabel')}
                htmlFor="dr-scope-group"
                description={t('ruleScopeGroupDescription')}
              >
                <Combobox
                  id="dr-scope-group"
                  value={scopeGroupToken}
                  onChange={(v) => {
                    setScopeGroupToken(v);
                    setScopeGroupVersion(null);
                  }}
                  options={scopeGroupOptions}
                  disabled={!!scopeGroupsError}
                  placeholder={scopeGroups.length === 0 ? t('ruleScopeGroupPlaceholderEmpty') : t('ruleScopeGroupPlaceholderSelect')}
                />
                {scopeGroupsError && <p role="alert" className="text-sm text-destructive">{scopeGroupsError}</p>}
              </FormField>
              {scopeGroupToken && (
                <FormField
                  label={t('ruleScopeVersionLabel')}
                  htmlFor="dr-scope-version"
                  description={t('ruleScopeVersionDescription')}
                >
                  <Combobox
                    id="dr-scope-version"
                    value={scopeGroupVersion != null ? String(scopeGroupVersion) : ''}
                    onChange={(v) => setScopeGroupVersion(v ? Number(v) : null)}
                    options={scopeVersionOptions}
                    allowClear={false}
                    placeholder={scopeVersions.length === 0 ? t('ruleScopeVersionPlaceholderEmpty') : t('ruleScopeVersionPlaceholderSelect')}
                  />
                </FormField>
              )}
              {scopeGroupToken && scopeVersionsStatus === 'ok' && scopeVersions.length === 0 && (
                <p className="text-sm text-amber-700 dark:text-amber-400">{t('ruleScopeNoPublishedVersion')}</p>
              )}
              {scopeGroupToken && scopeVersionsStatus === 'error' && (
                <p className="text-sm text-amber-700 dark:text-amber-400">{t('ruleScopeVersionsLoadError')}</p>
              )}
              {scopeUnsupportedKind && (
                <p className="text-sm text-amber-700 dark:text-amber-400">{t('ruleScopeUnsupportedKind', { ruleType })}</p>
              )}
              {scopeGroupToken && scopeGroupVersion != null && !scopeUnsupportedKind && (
                <p className="text-sm text-muted-foreground" aria-live="polite">
                  {scopeCount.status === 'checking' && t('ruleScopeCounting')}
                  {scopeCount.status === 'ok' &&
                    t('ruleScopeMatchCount', { count: scopeCount.total ?? 0, memberType: scopeMemberType })}
                  {scopeCount.status === 'error' && t('ruleScopeSelectorUnavailable', { message: scopeCount.message })}
                </p>
              )}
            </div>
          )}
        </div>

        {/* Condition leaf (structured / CEL / none), hidden for absence. */}
        <ConditionEditor
          ruleType={ruleType}
          mode={condMode}
          setMode={setCondMode}
          metric={condMetric}
          setMetric={setCondMetric}
          op={condOp}
          setOp={setCondOp}
          boundKind={boundKind}
          setBoundKind={setBoundKind}
          threshold={condThreshold}
          setThreshold={setCondThreshold}
          thresholdAttr={condAttr}
          setThresholdAttr={setCondAttr}
          cel={cel}
          setCel={setCel}
        />

        {/* Type-specific temporal / value fields. */}
        {ruleType === 'duration' && (
          <DurationField id="dr-hold" label={t('ruleHoldLabel')} value={holdStr} onChange={setHoldStr} placeholder={t('ruleDurationPlaceholder5m')} />
        )}

        {ruleType === 'absence' && (
          <DurationField id="dr-timeout" label={t('ruleTimeoutLabel')} value={timeoutStr} onChange={setTimeoutStr} placeholder={t('ruleDurationPlaceholder15m')} />
        )}

        {ruleType === 'deltaRate' && (
          <div className="space-y-3">
            <FormField label={t('ruleValueMetricLabel')} htmlFor="dr-value-metric" description={t('ruleValueMetricDescriptionDelta')}>
              <Input
                id="dr-value-metric"
                value={valueMetric}
                onChange={(e) => setValueMetric(e.target.value)}
                placeholder={t('ruleMetricPlaceholder')}
              />
            </FormField>
            <label className="flex items-center gap-2 text-sm">
              <Checkbox checked={rate} onCheckedChange={(c) => setRate(c === true)} />
              {t('ruleRateCheckboxLabel')}
            </label>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-[auto_1fr]">
              <FormField label={t('ruleOperatorLabel')} htmlFor="dr-agg-op">
                <Combobox id="dr-agg-op" value={aggOp} onChange={setAggOp} options={orderedOps(t)} allowClear={false} />
              </FormField>
              <FormField label={t('ruleThresholdLabel')} htmlFor="dr-agg-threshold">
                <NumberField inputMode="decimal" emptyOnInvalid
                  id="dr-agg-threshold"
                  value={aggThreshold}
                  onValueChange={(raw) => setAggThreshold(raw)}
                  placeholder="10"
                />
              </FormField>
            </div>
          </div>
        )}

        {ruleType === 'aggregate' && (
          <div className="space-y-3">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <FormField label={t('ruleAggFuncLabel')} htmlFor="dr-agg-func">
                <Combobox id="dr-agg-func" value={aggFunc} onChange={setAggFunc} options={aggFuncOptions(t)} allowClear={false} />
              </FormField>
              <FormField label={t('ruleWindowModeLabel')} htmlFor="dr-window-mode">
                <Combobox
                  id="dr-window-mode"
                  value={windowMode}
                  onChange={setWindowMode}
                  options={windowModeOptions(t)}
                  allowClear={false}
                />
              </FormField>
            </div>
            {aggNeedsValueMetric && (
              <FormField label={t('ruleValueMetricLabel')} htmlFor="dr-agg-value-metric" description={t('ruleValueMetricDescriptionAgg')}>
                <Input
                  id="dr-agg-value-metric"
                  value={valueMetric}
                  onChange={(e) => setValueMetric(e.target.value)}
                  placeholder={t('ruleMetricPlaceholder')}
                />
              </FormField>
            )}
            {(windowMode === 'tumbling' || windowMode === 'sliding') && (
              <DurationField id="dr-agg-window" label={t('ruleWindowLabel')} value={windowStr} onChange={setWindowStr} placeholder={t('ruleDurationPlaceholder5m')} />
            )}
            {windowMode === 'session' && (
              <DurationField id="dr-agg-gap" label={t('ruleSessionGapLabel')} value={gapStr} onChange={setGapStr} placeholder={t('ruleDurationPlaceholder1m')} />
            )}
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-[auto_1fr]">
              <FormField label={t('ruleOperatorLabel')} htmlFor="dr-agg-op2">
                <Combobox id="dr-agg-op2" value={aggOp} onChange={setAggOp} options={orderedOps(t)} allowClear={false} />
              </FormField>
              <FormField label={t('ruleThresholdLabel')} htmlFor="dr-agg-threshold2">
                <NumberField inputMode="decimal" emptyOnInvalid
                  id="dr-agg-threshold2"
                  value={aggThreshold}
                  onValueChange={(raw) => setAggThreshold(raw)}
                  placeholder="30"
                />
              </FormField>
            </div>
          </div>
        )}

        {ruleType === 'repeating' && (
          <DurationField id="dr-rep-window" label={t('ruleWithinWindowLabel')} value={windowStr} onChange={setWindowStr} placeholder={t('ruleDurationPlaceholder10m')} />
        )}

        {ruleType === 'correlation' && (
          <div className="space-y-3">
            <FormField
              label={t('ruleAnchorTypeLabel')}
              htmlFor="dr-anchor"
              description={t('ruleAnchorTypeDescription')}
            >
              <Input id="dr-anchor" value={anchorType} onChange={(e) => setAnchorType(e.target.value)} placeholder={t('ruleAnchorPlaceholder')} />
            </FormField>
            <DurationField id="dr-corr-window" label={t('ruleWithinWindowLabel')} value={windowStr} onChange={setWindowStr} placeholder={t('ruleDurationPlaceholder5m')} />
            <FormField
              label={t('ruleMemberCapLabel')}
              htmlFor="dr-member-cap"
              description={t('ruleMemberCapDescription')}
            >
              <NumberField emptyOnInvalid
                id="dr-member-cap"
                value={memberCapStr}
                onValueChange={(raw) => setMemberCapStr(raw)}
                placeholder="1024"
              />
            </FormField>
          </div>
        )}

        {ruleType === 'crossing' && (
          <GateFields gate={gate} setGate={setGate} direction={direction} setDirection={setDirection} gap={gapStr} setGap={setGapStr} />
        )}

        {showCount && (
          <FormField
            label={ruleType === 'correlation' ? t('ruleCountLabelCorrelation') : t('ruleCountLabelDefault')}
            htmlFor="dr-count"
            description={
              ruleType === 'correlation'
                ? t('ruleCountDescriptionCorrelation')
                : ruleType === 'repeating'
                  ? t('ruleCountDescriptionRepeating')
                  : t('ruleCountDescriptionAggregate')
            }
          >
            <NumberField emptyOnInvalid
              id="dr-count"
              value={countStr}
              onValueChange={(raw) => setCountStr(raw)}
              placeholder="3"
            />
          </FormField>
        )}

        {/* REACT action chain. */}
        {actionsForbidden(ruleType) ? (
          <p className="rounded-md border border-dashed px-3 py-3 text-sm text-muted-foreground">{t('ruleActionsForbiddenNote')}</p>
        ) : (
          <div className="space-y-3">
            <div className="flex items-center justify-between">
              <div>
                <p className="text-sm font-medium">{t('ruleActionsSectionTitle')}</p>
                <p className="text-sm text-muted-foreground">{t('ruleActionsSectionDescription')}</p>
              </div>
              <Button size="sm" variant="outline" onClick={addAction} disabled={actions.length >= MAX_ACTIONS_PER_RULE}>
                {t('ruleAddActionButton')}
              </Button>
            </div>
            {actions.map((a, i) => (
              <div key={i} className="space-y-3 rounded-md border p-3">
                <div className="flex items-center justify-between gap-2">
                  <FormField label={t('ruleActionNumberLabel', { number: i + 1 })} htmlFor={`dr-action-${i}`}>
                    <Combobox
                      id={`dr-action-${i}`}
                      value={a.type}
                      onChange={(v) => setActionAt(i, { type: v as ActionKind })}
                      // The values are the ActionKind discriminant, never user text — only the
                      // labels (translated above) are display text.
                      /* eslint-disable i18next/no-literal-string */
                      options={[
                        { value: 'raiseAlarm', label: t('ruleActionKindRaiseAlarmLabel') },
                        { value: 'sendCommand', label: t('ruleActionKindSendCommandLabel') },
                        { value: 'httpCall', label: t('ruleActionKindHttpCallLabel') },
                        { value: 'publish', label: t('ruleActionKindPublishLabel') },
                      ]}
                      /* eslint-enable i18next/no-literal-string */
                      allowClear={false}
                    />
                  </FormField>
                  <Button size="sm" variant="ghost" onClick={() => removeAction(i)}>
                    {t('ruleRemoveActionButton')}
                  </Button>
                </div>
                {a.guard && (
                  <p className="rounded-md border border-dashed bg-muted/30 px-2 py-1.5 text-xs text-muted-foreground">
                    <Trans
                      t={t}
                      i18nKey="ruleActionGuardNote"
                      values={{ guard: a.guard }}
                      components={{ mono: <span className="font-mono" /> }}
                    />
                  </p>
                )}
                {a.type === 'httpCall' ? (
                  <div className="space-y-3">
                    <FormField label={t('inspectorUrlLabel')} htmlFor={`dr-http-url-${i}`} description={t('inspectorUrlDescription')}>
                      <Input
                        id={`dr-http-url-${i}`}
                        value={a.url ?? ''}
                        onChange={(e) => setActionAt(i, { url: e.target.value })}
                        placeholder={t('inspectorUrlPlaceholder')}
                      />
                    </FormField>
                    <FormField label={t('inspectorBodyCelLabel')} htmlFor={`dr-http-body-${i}`} description={t('inspectorBodyCelDescription')}>
                      <Textarea
                        id={`dr-http-body-${i}`}
                        value={a.bodyTemplate ?? ''}
                        onChange={(e) => setActionAt(i, { bodyTemplate: e.target.value })}
                        placeholder={t('inspectorBodyCelPlaceholder')}
                        className="min-h-16 font-mono text-xs"
                      />
                    </FormField>
                    <FormField label={t('inspectorHeadersLabel')} htmlFor={`dr-http-headers-${i}`} description={t('inspectorHeadersDescription')}>
                      <Textarea
                        id={`dr-http-headers-${i}`}
                        value={a.headers ?? ''}
                        onChange={(e) => setActionAt(i, { headers: e.target.value })}
                        placeholder={t('inspectorHeadersPlaceholder')}
                        className="min-h-16 font-mono text-xs"
                      />
                    </FormField>
                    <FormField label={t('inspectorSecretHandleLabel')} htmlFor={`dr-http-secret-${i}`} description={t('inspectorSecretHandleDescription')}>
                      <Input
                        id={`dr-http-secret-${i}`}
                        value={a.secretRef ?? ''}
                        onChange={(e) => setActionAt(i, { secretRef: e.target.value })}
                        placeholder={t('inspectorSecretHandlePlaceholder')}
                      />
                    </FormField>
                    <FormField label={t('inspectorSigningHandleLabel')} htmlFor={`dr-http-signing-${i}`} description={t('inspectorSigningHandleDescription')}>
                      <Input
                        id={`dr-http-signing-${i}`}
                        value={a.signingSecretRef ?? ''}
                        onChange={(e) => setActionAt(i, { signingSecretRef: e.target.value })}
                        placeholder={t('inspectorSigningHandlePlaceholder')}
                      />
                    </FormField>
                    <TimeoutField id={`dr-http-timeout-${i}`} value={a.timeoutMs ?? ''} onChange={(v) => setActionAt(i, { timeoutMs: v })} />
                  </div>
                ) : a.type === 'publish' ? (
                  connectorsAbsent ? (
                    // The publish action stays selectable on an instance without outbound-connectors;
                    // say why it cannot work here instead of firing a request that fails.
                    <AreaUnavailableInline area={AREA.outboundConnectors} />
                  ) : (
                    <div className="space-y-3">
                      <FormField label={t('inspectorConnectorLabel')} htmlFor={`dr-connector-${i}`} description={t('inspectorConnectorDescription')}>
                        <ConnectorPicker
                          id={`dr-connector-${i}`}
                          value={a.connectorRef ?? ''}
                          onChange={(v) => setActionAt(i, { connectorRef: v })}
                        />
                      </FormField>
                      <FormField label={t('inspectorPayloadCelLabel')} htmlFor={`dr-publish-payload-${i}`} description={t('inspectorPayloadCelDescription')}>
                        <Textarea
                          id={`dr-publish-payload-${i}`}
                          value={a.payloadTemplate ?? ''}
                          onChange={(e) => setActionAt(i, { payloadTemplate: e.target.value })}
                          placeholder={t('inspectorPayloadCelPlaceholder')}
                          className="min-h-16 font-mono text-xs"
                        />
                      </FormField>
                      <TimeoutField id={`dr-publish-timeout-${i}`} value={a.timeoutMs ?? ''} onChange={(v) => setActionAt(i, { timeoutMs: v })} />
                    </div>
                  )
                ) : a.type === 'raiseAlarm' ? (
                  <FormField
                    label={t('ruleAlarmKeyLabel')}
                    htmlFor={`dr-alarm-key-${i}`}
                    description={t('ruleAlarmKeyDescription')}
                  >
                    <Input
                      id={`dr-alarm-key-${i}`}
                      value={a.alarmKey}
                      onChange={(e) => setActionAt(i, { alarmKey: e.target.value })}
                      placeholder={t('ruleAlarmKeyPlaceholder')}
                    />
                  </FormField>
                ) : (
                  <div className="space-y-3">
                    <FormField label={t('ruleCommandLabel')} htmlFor={`dr-command-${i}`} description={t('ruleCommandDescription')}>
                      <Input
                        id={`dr-command-${i}`}
                        value={a.command}
                        onChange={(e) => setActionAt(i, { command: e.target.value })}
                        placeholder={t('ruleCommandPlaceholder')}
                      />
                    </FormField>
                    <FormField
                      label={t('rulePayloadLabel')}
                      htmlFor={`dr-payload-${i}`}
                      description={t('rulePayloadDescription')}
                    >
                      <Textarea
                        id={`dr-payload-${i}`}
                        value={a.payload}
                        onChange={(e) => setActionAt(i, { payload: e.target.value })}
                        // A JSON payload example, not prose — technical syntax, never translated.
                        // eslint-disable-next-line i18next/no-literal-string
                        placeholder='{"level":0}'
                        className="min-h-16 font-mono text-xs"
                      />
                    </FormField>
                    <FormField
                      label={t('inspectorExpiresAfterLabel')}
                      htmlFor={`dr-expires-${i}`}
                      description={t('inspectorExpiresAfterDescription')}
                    >
                      <Input
                        id={`dr-expires-${i}`}
                        value={a.expiresAfter ?? ''}
                        onChange={(e) => setActionAt(i, { expiresAfter: e.target.value })}
                        placeholder={t('inspectorExpiresAfterPlaceholder')}
                      />
                    </FormField>
                  </div>
                )}
              </div>
            ))}
          </div>
        )}

        {(hint || scopeHint) && <p className="text-sm text-amber-600 dark:text-amber-500">{hint ?? scopeHint}</p>}

        {/* Inline compiler feedback (advisory — does not block the draft save). */}
        {!hint && !scopeHint && validation?.status === 'checking' && (
          <p className="text-sm text-muted-foreground">{t('ruleCheckingCompiles')}</p>
        )}
        {!hint && !scopeHint && validation?.status === 'error' && (
          <p className="text-sm text-red-600 dark:text-red-500">{t('ruleCompilerError', { message: validation.message })}</p>
        )}
        {!hint && !scopeHint && validation?.status === 'ok' && (
          <p className="text-sm text-emerald-600 dark:text-emerald-500">{t('ruleCompilesOk')}</p>
        )}
        {/* Advisory warnings on a rule that compiled: accepted as written, but worth a read. */}
        {shownWarnings.length > 0 && (
          <ul className="space-y-1" data-testid="rule-warnings">
            {shownWarnings.map((w, i) => (
              <li key={i} className="text-sm text-amber-600 dark:text-amber-500">
                {ruleWarningText(t, w)}
              </li>
            ))}
          </ul>
        )}

        {/* Replay preview: the same previewRule query the canvas uses, over the rule as the form would
            save it right now. Gated on the compiler check above, so what is previewed is exactly a
            rule that compiles; a structural edit invalidates a shown result. */}
        <PreviewPanel
          ruleDefinition={definition ?? undefined}
          profileToken={profileToken}
          structuralKey={definition ?? ''}
          notReadyReason={
            definition == null
              ? t('previewCompleteRule')
              : validation?.status === 'ok'
                ? null
                : validation?.status === 'error'
                  ? t('canvasFixCompileErrors')
                  : t('canvasWaitingForCompiler')
          }
        />

        {/* Does this rule's severity reach anyone? Policies route by severity only, so the answer is
            about the severity, not the rule. */}
        {hasRaiseAlarm && severity !== '' && <NotificationCoverage severity={severity} />}

        <div className="flex gap-2 pt-1">
          <Button onClick={submit} loading={busy} disabled={busy || hint != null || scopeHint != null || numbers.unreadable}
        disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null}>
            {editing ? t('common:saveChanges') : t('ruleCreateButton')}
          </Button>
        </div>
      </div>
    </NumberValidityScope>
  );
}

// ── Client-side pre-publish hint ────────────────────────────────────────────

interface HintArgs {
  t: TFunction;
  editing: boolean;
  token: string;
  definitionName: string;
  ruleType: RuleType;
  condMode: CondMode;
  condMetric: string;
  condThreshold: string;
  condAttr: string;
  boundKind: BoundKind;
  cel: string;
  valueMetric: string;
  aggFunc: string;
  windowMode: string;
  windowStr: string;
  holdStr: string;
  timeoutStr: string;
  gapStr: string;
  countStr: string;
  aggThreshold: string;
  anchorType: string;
  gate: string;
  hasRaiseAlarm: boolean;
  severity: string;
  actions: ActionRow[];
}

// The cheap, unambiguous outbound-action checks: what the author can be told instantly, before the
// inline compiler check (which owns URL reachability rules, header reservations and CEL template
// type/cost) answers. They mirror compile.go's validateHTTPCall / validatePublish / validateTimeout /
// validateSecretHandle structural rules and decide nothing the compiler does not re-decide.
export function outboundHint(t: TFunction, act: ActionRow): string | null {
  if (act.type === 'httpCall') {
    const url = (act.url ?? '').trim();
    if (!url) return t('ruleHintHttpUrlRequired');
    // Only what httpsink.ValidateURL refuses: a scheme other than http/https, no host, or a
    // host Go's parser cannot read (whitespace in it). A space in the PATH or query is NOT
    // refused there — net/http escapes it on send — so it must not be refused here either, or
    // a stored rule the server accepts could never be saved from this form again.
    const authority = /^https?:\/\/([^/?#]*)/i.exec(url)?.[1];
    if (!authority || /\s/.test(authority)) return t('ruleHintHttpUrlScheme');
    // Userinfo is refused by the compiler too, but a draft is stored before it is compiled,
    // so a password typed into the URL would be persisted in the rule. Stop it here.
    if (authority.includes('@')) return t('ruleHintHttpUrlCredentials');
    const bad = malformedHeaderLine(act.headers ?? '');
    if (bad != null) return t('ruleHintHeaderMalformed', { line: bad });
    const handle = (act.secretRef ?? '').trim();
    if (handle && !validSecretHandle(handle)) return t('ruleHintSecretHandleInvalid');
    const signing = (act.signingSecretRef ?? '').trim();
    if (signing && !validSecretHandle(signing)) return t('ruleHintSecretHandleInvalid');
  }
  if (act.type === 'publish' && !(act.connectorRef ?? '').trim()) return t('ruleHintConnectorRequired');
  if (act.type === 'httpCall' || act.type === 'publish') {
    const ms = (act.timeoutMs ?? '').trim();
    if (ms) {
      const n = Number(ms);
      if (!Number.isInteger(n) || n < 0 || n > MAX_ACTION_TIMEOUT_MS) {
        return t('ruleHintTimeoutRange', { max: MAX_ACTION_TIMEOUT_MS });
      }
    }
  }
  return null;
}

// compile.go validateSecretHandle: bounded, alphanumeric plus - _ / ., no leading slash and no
// empty or dot path segment.
function validSecretHandle(h: string): boolean {
  if (h.length > 256 || !/^[A-Za-z0-9\-_/.]+$/.test(h) || h.startsWith('/')) return false;
  return h.split('/').every((seg) => seg !== '' && seg !== '.' && seg !== '..');
}

// validationHint returns the first obvious omission to surface before submit, or null. It is a
// UX convenience, NOT the authority — event-processing's compiler re-checks everything at
// publish (structure, CEL type/cost, injection). It deliberately mirrors only the cheap,
// unambiguous required-field rules from compile.go.
function validationHint(a: HintArgs): string | null {
  // A non-empty, non-negative integer / finite number, matching what the emit (intOrZero /
  // numOrZero) will faithfully serialize — so the hint never passes a value the emit corrupts.
  const posInt = (s: string) => Number.isInteger(Number(s)) && Number(s) > 0;
  const finite = (s: string) => s.trim() !== '' && Number.isFinite(Number(s));

  const { t } = a;
  if (!a.editing && !a.token.trim()) return t('ruleHintTokenRequired');
  if (!a.definitionName) return t('ruleHintNameRequired');

  // Condition. Absence forbids a leaf entirely; for every other type a chosen structured or
  // CEL condition must be complete. A required-leaf type (threshold/duration) has no
  // "match every event" mode — so 'none' there is a missing condition, not a valid choice
  // (Fable H1: a type switch could leave the mode at 'none' with the editor hidden).
  if (!conditionForbidden(a.ruleType)) {
    if (conditionRequired(a.ruleType) && a.condMode === 'none') return t('ruleHintConditionRequired');
    if (a.condMode === 'structured') {
      if (!a.condMetric.trim()) return t('ruleHintConditionMetric');
      if (a.boundKind === 'literal' && !finite(a.condThreshold)) return t('ruleHintConditionThreshold');
      if (a.boundKind === 'attr' && !a.condAttr.trim()) return t('ruleHintConditionThresholdAttr');
    }
    if (a.condMode === 'cel' && !a.cel.trim()) return t('ruleHintCelEmpty');
  }

  switch (a.ruleType) {
    case 'duration':
      if (!a.holdStr.trim()) return t('ruleHintDurationHold');
      break;
    case 'absence':
      if (!a.timeoutStr.trim()) return t('ruleHintAbsenceTimeout');
      break;
    case 'repeating':
      if (!posInt(a.countStr)) return t('ruleHintRepeatingCount');
      if (!a.windowStr.trim()) return t('ruleHintRepeatingWindow');
      break;
    case 'deltaRate':
      if (!a.valueMetric.trim()) return t('ruleHintDeltaMetric');
      if (!finite(a.aggThreshold)) return t('ruleHintDeltaThreshold');
      break;
    case 'aggregate':
      if (a.aggFunc !== 'count' && !a.valueMetric.trim()) return t('ruleHintAggMetric');
      if (!finite(a.aggThreshold)) return t('ruleHintAggThreshold');
      if ((a.windowMode === 'tumbling' || a.windowMode === 'sliding') && !a.windowStr.trim())
        return t('ruleHintAggWindow');
      if (a.windowMode === 'session' && !a.gapStr.trim()) return t('ruleHintAggGap');
      if (a.windowMode === 'count' && !posInt(a.countStr)) return t('ruleHintAggCount');
      break;
    case 'correlation':
      if (!a.anchorType.trim()) return t('ruleHintCorrAnchor');
      if (!posInt(a.countStr)) return t('ruleHintCorrCount');
      if (!a.windowStr.trim()) return t('ruleHintCorrWindow');
      break;
    case 'crossing':
      if (!a.gate.trim()) return t('ruleHintCrossingGate');
      if (!a.gapStr.trim()) return t('ruleHintCrossingGap');
      break;
  }

  // Actions are neither emitted nor rendered for correlation, so don't validate the stale
  // rows a user may have left before switching to it (Fable M1 — an unremovable hidden row
  // would otherwise block a valid rule).
  if (!actionsForbidden(a.ruleType)) {
    // A raiseAlarm action requires a severity tier.
    if (a.hasRaiseAlarm && !a.severity) return t('ruleHintRaiseAlarmSeverity');
    for (const act of a.actions) {
      if (act.type === 'sendCommand' && !act.command.trim()) return t('ruleHintSendCommandNeedsCommand');
      const hintOutbound = outboundHint(t, act);
      if (hintOutbound) return hintOutbound;
    }
  }
  return null;
}
