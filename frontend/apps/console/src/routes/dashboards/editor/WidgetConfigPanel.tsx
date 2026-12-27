// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// WidgetConfigPanel — the edit-mode side panel for the selected widget (ADR-039,
// authoring in the console). It edits a widget's title/text, its datasource
// selector (device or anchor — the only Hub-supported kinds), and the
// type-specific options each widget reads. It is CONTROLLED: the workspace owns
// the working definition; this panel receives the selected widget and reports a
// replacement via onChange, which the workspace applies with the updateWidget
// transform.
//
// Unlike the standalone /dash editor's paste-a-token inputs, the datasource fields
// here use real entity pickers (EntityPicker) over the console's list queries.
//
// The type-specific fields are NOT written out here. They are derived from the widget
// option schema by widgetOptionFields.tsx (ADR-076 half 1), which is where the reasoning
// for that lives; what remains in this file is the part that is not a widget option — the
// datasource selector and the scoped-slot context, both of which are stored outside the
// options bag and reported through their own callbacks.

import {
  applyOptionPatch,
  type AnchorSelector,
  type AnchorTarget,
  type ConcreteSelector,
  type DatasourceSelector,
  type DeviceSelector,
  type FleetSelector,
  type FleetTargetKind,
  type LocationSelection,
  type SlotCandidates,
  type SlotDefinition,
  type ResolvedWidgetInstance,
  type SlotScope,
  type UnknownWidgetInstance,
} from '@devicechain/dashboards';
import type { WidgetEditorProps, WidgetEditorServices } from '@devicechain/widget-sdk';
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { ErrorBoundary } from '@/components/ui/error-boundary';
import { IconButton } from '@/components/ui/icon-button';
import { NumberValidityScope, useNumberValidity, useNumberValidityReport } from '@/components/ui/number-validity';
import { useToast } from '@/components/ui/toast';
import { Input } from '@/components/ui/input';
import { FormField } from '@/components/ui/form-field';
import { Combobox, type ComboboxOption } from '@/components/ui/combobox';
import { EntityPicker, type EntityKind } from './EntityPicker';
import { Checkbox } from '@/components/ui/checkbox';
import { MetricChoices } from './MetricChoices';
import { commandChoicesService } from './editorServices';
import { resolveText, useMessageLookup } from './optionWording';
import {
  WidgetOptionFields,
  WidgetOptionNotices,
  type OptionFieldContext,
} from './widgetOptionFields';
import { defaultWidgetRegistry, type EditorWidgetRegistry } from './widgetRegistry';
import '@/i18n/lazy/dashboards';

// What the panel offers for a widget's data source is read from the widget's DESCRIPTOR —
// its datasource policy (does it bind one at all, and to which kinds of entity) and its
// channel (what the binding means) — never from a list of widget ids. A hand-written set of
// widget types is a list that silently omits whatever nobody remembered to add: a new alarm
// widget would have been offered no scope picker, and nothing would have failed.
//
// Alarm widgets carry a datasource as SCOPE (which entity's alarms; "None" means
// tenant-wide); the control widget carries one as its single TARGET device.

// The location series a map widget reads. Stamped onto the selector the panel emits
// rather than offered as a choice: the vocabulary has exactly one member today, so a
// dropdown would be a control with nothing to decide.
//
// It must be stamped SOMEWHERE, though, and here is the only place that knows both the
// widget type and the entity the author just picked. The hub reads positions only for a
// selector that NAMES a location series — deliberately, so the field cannot be
// decorative — which means a map bound through a panel that forgot this would show its
// empty state forever with nothing failing to say why.
const LATEST_LOCATION: LocationSelection = { series: 'latest' };

// The text of whatever an editor's write or a host service threw. An editor's mistake is
// rarely an Error from the transport, so a non-Error is shown as itself rather than as a
// generic network failure.
function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

// withLocationSeries stamps (or leaves off) the location series on the selector the
// datasource form produced. Applied at the panel's edge so every path through the form —
// picking a kind, picking an entity, editing an anchor — carries it, rather than each
// field component having to remember.
function withLocationSeries(
  ds: DatasourceSelector | undefined,
  isLocationWidget: boolean,
): DatasourceSelector | undefined {
  if (!ds || !isLocationWidget) return ds;
  if (ds.kind !== 'device' && ds.kind !== 'anchor') return ds;
  return { ...ds, location: LATEST_LOCATION };
}

// The option arrays below build Combobox dropdown text, so each is a FUNCTION of the
// caller's `t` (module scope has no hook access) rather than a plain constant — a
// plain constant here would render correct-looking but permanently-English option
// text with no lint signal, since eslint-plugin-i18next only walks literals actually
// nested inside a JSX tree (mode: jsx-only) and this array sits above the return.

// eslint-disable-next-line i18next/no-literal-string -- 'device'/'anchor' are the
// DatasourceSelector kind discriminants, not user text; only the labels are shown.
function kindOptions(t: TFunction): ComboboxOption[] {
  return [
    { value: 'device', label: t('common:familyDevice') },
    { value: 'anchor', label: t('widgetKindAnchor') },
    { value: 'fleet', label: t('widgetKindFleet') },
  ];
}

// eslint-disable-next-line i18next/no-literal-string -- FleetTargetKind discriminants, not user text.
function fleetTargetOptions(t: TFunction): ComboboxOption[] {
  return [
    { value: 'group', label: t('widgetFleetTargetGroup') },
    { value: 'deviceType', label: t('widgetFleetTargetDeviceType') },
    { value: 'customer', label: t('common:familyCustomer') },
  ];
}

// eslint-disable-next-line i18next/no-literal-string -- target-type API values.
function targetTypeOptions(t: TFunction): ComboboxOption[] {
  return [
    { value: 'customer', label: t('common:familyCustomer') },
    { value: 'area', label: t('common:familyArea') },
    { value: 'asset', label: t('common:familyAsset') },
  ];
}

// eslint-disable-next-line i18next/no-literal-string -- 'root'/'scoped' are the
// SlotScope mode discriminants, not user text.
function contextModeOptions(t: TFunction): ComboboxOption[] {
  return [
    { value: 'root', label: t('widgetContextModeRoot') },
    { value: 'scoped', label: t('widgetContextModeScoped') },
  ];
}

// eslint-disable-next-line i18next/no-literal-string -- 'first'/'manual' are the
// SlotScope strategy discriminants, not user text.
function scopeStrategyOptions(t: TFunction): ComboboxOption[] {
  return [
    { value: 'first', label: t('widgetScopeStrategyFirst') },
    { value: 'manual', label: t('widgetScopeStrategyManual') },
  ];
}

export interface WidgetConfigPanelProps {
  // Only a widget some installed implementation resolved (a built-in or a registered
  // extension) is configurable here; a placeholder gets UnknownWidgetPanel instead.
  widget: ResolvedWidgetInstance;
  depth?: boolean;
  // The widget's data source resolved to a slot-free entity view (device/anchor +
  // measurements), or undefined when unbound. The panel edits THIS; the workspace
  // maps changes back to slot storage (find-or-create slot, prune).
  datasource: ConcreteSelector | undefined;
  // The slot this widget is bound through — shown as a muted hint so the author can
  // see it's slot-backed (matters for export). undefined when unbound.
  slotName?: string;
  // Whether that slot is SCOPED (context-driven). A scoped slot's entity is derived by the
  // cascade from its parent, not chosen here, so the entity is shown read-only; the scope
  // itself (parent + strategy) IS authored here via onScope.
  slotScoped?: boolean;
  // The dashboard's slots — the candidate PARENTS for scope authoring and the candidate
  // TARGETS for an entity-selector widget. Undefined on a slot-free dashboard.
  slots?: Record<string, SlotDefinition>;
  // The widgets the console can author. Defaults to the built-ins; a host that composes
  // extra widgets passes the registry it composed, so the panel reads THEIR descriptors.
  registry?: EditorWidgetRegistry;
  // Title/text/type-specific option edits (widget-only; datasource is separate).
  onChange: (next: ResolvedWidgetInstance) => void;
  // Data-source edits: the new entity view, or undefined for "None".
  onDatasource: (next: ConcreteSelector | undefined) => void;
  // Edits of a fleet source (a fleet total's source over a group, device type or customer): the new
  // selector. A fleet is not a slot binding, so it is stored as the widget's own datasource. Absent
  // where the host stores no fleet, and the panel then offers none.
  onFleet?: (next: FleetSelector) => void;
  // Set (or, with undefined, clear) the scope of the selected widget's slot — the scoped-slot
  // context authoring (ADR-039). Undefined when the widget has no slot to scope.
  onScope?: (scope: SlotScope | undefined) => void;
  // Set (or, with undefined, clear) the picker type filter of the selected widget's ROOT anchor
  // slot. Undefined when the widget has no slot to filter.
  onCandidates?: (candidates: SlotCandidates | undefined) => void;
  onBoardPicker?: (enabled: boolean) => void;
  inventorySlot?: string;
  onInventorySlot?: (enabled: boolean) => void;
  onClose: () => void;
}

function WidgetConfigPanelBody({
  widget,
  depth,
  datasource,
  slotName,
  slotScoped,
  slots,
  onCandidates,
  onBoardPicker,
  inventorySlot,
  onInventorySlot,
  onChange,
  onDatasource,
  onFleet,
  onScope,
  onClose,
  registry = defaultWidgetRegistry(),
}: WidgetConfigPanelProps) {
  const { t } = useTranslation(['dashboards', 'common']);
  const lookup = useMessageLookup();
  const descriptor = registry.descriptor(widget.type);
  // Read/write a single options key, dropping it when cleared so the widget falls
  // back to its default rather than reading an empty string/NaN/false. Dropping a false
  // boolean keeps opt-in flags absent-when-off (matching optBoolean's absent = false).
  const setOption = (key: string, value: string | number | boolean | undefined) => {
    const options = { ...(widget.options ?? {}) };
    if (value === undefined || value === '' || value === false) delete options[key];
    else options[key] = value;
    onChange({ ...widget, options });
  };

  // Write several option keys atomically (a value of undefined/'' drops that key). Used
  // where one choice bakes multiple options at once (e.g. picking a command sets its
  // name, label, and parameter schema together).
  //
  // This is the write a registered editor is given, so it is VALIDATED against the
  // descriptor's schema (applyOptionPatch): a key the descriptor does not declare, or a value
  // of the wrong kind, throws where the editor made the mistake instead of becoming a stored
  // option nothing reads.
  //
  // A throw here happens inside an editor's event handler, where React reports it to the
  // browser console and nothing else -- the author would see a control that does nothing. It
  // is caught and shown beside the editor instead; the write itself never happened. The same
  // holds when the editor calls setOptions from a promise continuation: the wrapper catches it
  // wherever the call came from.
  const [editorError, setEditorError] = useState<{
    key: 'widgetEditorWriteFailed' | 'widgetEditorServiceFailed';
    error: string;
  } | null>(null);
  useEffect(() => setEditorError(null), [widget.id]);
  const setOptions = (patch: Record<string, unknown>) => {
    if (!descriptor) return;
    try {
      onChange({
        ...widget,
        options: applyOptionPatch(descriptor.options, widget.options, patch, widget.type),
      });
      setEditorError(null);
    } catch (err) {
      console.error('widget editor setOptions failed', err);
      setEditorError({ key: 'widgetEditorWriteFailed', error: errorText(err) });
    }
  };
  // The command lookup as a package's own editor receives it. A rejection still reaches the
  // editor (it may handle it), and is ALSO shown beside it: an editor that lets the promise go
  // unhandled would otherwise leave the author with an empty picker and no reason. Memoised so
  // its identity is as stable as the service's, since an editor may key a query on it.
  const reportedCommandChoices = useCallback(
    (deviceToken: string) =>
      commandChoicesService(deviceToken).catch((err: unknown) => {
        console.error('widget editor commandChoices failed', err);
        setEditorError({ key: 'widgetEditorServiceFailed', error: errorText(err) });
        throw err;
      }),
    [],
  );

  // A widget whose id this console's registry does not hold has no schema to derive fields
  // from. Say so plainly rather than render an empty panel that reads as "nothing to configure".
  if (!descriptor) {
    return (
      <aside className="w-80 shrink-0 overflow-auto border-l bg-card p-4">
        <div className="mb-4 flex items-center justify-between">
          <div className="text-sm font-semibold">{widget.type}</div>
          <IconButton label={t('widgetClosePanel')} onClick={onClose}>
            <X size={14} />
          </IconButton>
        </div>
        <p className="text-sm text-muted-foreground">{t('widgetNotInstalled')}</p>
      </aside>
    );
  }

  const policy = descriptor.datasource;
  const channel = descriptor.channel;
  const isAlarm = channel === 'alarm';
  const isControl = channel === 'control';
  const isLocation = channel === 'location';
  // A widget whose only source is a fleet (the fleet total) has no device or anchor to choose.
  const selectors = (policy as { selectors?: readonly string[] }).selectors ?? [];
  const fleetOnly = selectors.join() === 'fleet';

  // Host CALLBACKS go only to an editor whose descriptor declared the control that needs them.
  // `slots` and `deviceToken` are not callbacks: they are read-only facts about the board and
  // the widget's own binding, both already in the definition the author is editing, and they
  // reach no backend. They are passed to every editor, as the SDK's interface promises.
  const declaresCommands = Object.values(descriptor.options).some((spec) => spec.control === 'command-vocabulary');
  const services: WidgetEditorServices = {
    slots: slots ?? {},
    deviceToken: datasource?.kind === 'device' ? datasource.deviceToken : undefined,
    ...(declaresCommands ? { commandChoices: commandChoicesService } : {}),
  };
  const fieldContext: OptionFieldContext = { widget, descriptor, setOption, setOptions, services };
  // A package's own editor for the whole widget, when its registration ships one. It takes
  // the place of the generic option fields; the datasource block, the slot-scope block and
  // the notices stay the host's.
  const CustomEditor = registry.implementation(widget.type)?.editor;
  const editorProps: WidgetEditorProps = {
    options: widget.options ?? {},
    setOptions,
    services: { ...services, ...(declaresCommands ? { commandChoices: reportedCommandChoices } : {}) },
    descriptor,
  };
  // Provenance, not a fault: a widget authored with one release of its package and rendered
  // by another still renders. The author is told, so a changed look is not a surprise.
  const authoredVersion = widget.widget?.version;
  const versionDrift = authoredVersion !== undefined && authoredVersion !== descriptor.version;

  return (
    <aside className="w-80 shrink-0 overflow-auto border-l bg-card p-4" data-shot="widget-config">
      <div className="mb-4 flex items-center justify-between">
        <div className="text-sm font-semibold">
          {resolveText(lookup, descriptor.display.titleId, descriptor.display.title)}
        </div>
        <IconButton label={t('widgetClosePanel')} onClick={onClose}>
          <X size={14} />
        </IconButton>
      </div>

      <div className="space-y-4">
        {depth && widget.frame?.variant !== 'none' && widget.frame?.background !== 'transparent' && (
          <FormField label={t('widgetElevation')}>
            <Combobox
              options={[
                // The values are stored elevations. The labels are translated.
                // eslint-disable-next-line i18next/no-literal-string
                { value: 'flat', label: t('workspaceLookFlat') },
                // eslint-disable-next-line i18next/no-literal-string
                { value: 'raised', label: t('widgetElevationRaised') },
                // eslint-disable-next-line i18next/no-literal-string
                { value: 'floating', label: t('widgetElevationFloating') },
              ]}
              value={widget.frame?.elevation ?? 'flat'}
              onChange={(level) => {
                if (level === 'flat' || level === 'raised' || level === 'floating') {
                  onChange({ ...widget, frame: { ...widget.frame, elevation: level } });
                }
              }}
              allowClear={false}
            />
          </FormField>
        )}
        {versionDrift && (
          <p className="rounded-md border border-border bg-muted/50 p-2 text-xs text-muted-foreground" data-testid="widget-version-drift">
            {t('widgetVersionDrift', { authored: authoredVersion, installed: descriptor.version })}
          </p>
        )}
        {CustomEditor ? (
          // A package's editor is code this console did not write. A throw while it renders
          // must cost the author that editor, not the route: the route's own boundary would
          // replace the whole workspace and discard every unsaved edit on the board.
          <ErrorBoundary
            fallback={(_error, reset) => (
              <div
                className="space-y-2 rounded-md border border-destructive/40 bg-destructive/5 p-3"
                data-testid="widget-editor-failed"
              >
                <p className="text-xs">{t('widgetEditorFailed')}</p>
                <Button variant="outline" size="sm" onClick={reset}>
                  {t('common:tryAgain')}
                </Button>
              </div>
            )}
          >
            <CustomEditor {...editorProps} />
          </ErrorBoundary>
        ) : (
          <WidgetOptionFields ctx={fieldContext} leading />
        )}
        {editorError && (
          <p
            className="rounded-md border border-destructive/40 bg-destructive/5 p-2 text-xs text-destructive"
            role="alert"
            data-testid="widget-editor-write-error"
          >
            {t(editorError.key, { error: editorError.error })}
          </p>
        )}

        {policy.mode !== 'none' && (
          <>
            {/* Scope authoring (ADR-039): a DEVICE slot can FOLLOW a parent anchor context
                (a thermostat within the selected building). Offered only for a device-typed
                slot — the cascade's strategies bind devices, so scoping an anchor slot has no
                meaning; an anchor slot stays a root context a selector can re-point. */}
            {onScope && slotName && slots && slots[slotName]?.type === 'device' && (
              <SlotScopeFields
                slotName={slotName}
                slots={slots}
                scope={slots[slotName]?.scope}
                onScope={onScope}
              />
            )}

            {onCandidates && slotName && slots && (
              <SlotCandidatesFields slot={slots[slotName]} onCandidates={onCandidates} onBoardPicker={onBoardPicker}
                inventory={inventorySlot === slotName} onInventorySlot={onInventorySlot} />
            )}

            {slotScoped ? (
              // A scoped slot's ENTITY is derived by the cascade from its parent (plus any
              // in-context pick), not chosen here — show it read-only. The scope itself is
              // authored above.
              <div className="space-y-2 rounded-md border border-border p-3">
                <div className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                  {t('widgetLabelDataSource')}
                </div>
                <p className="text-xs text-muted-foreground">
                  {slotName ? (
                    <Trans
                      t={t}
                      i18nKey="widgetDerivedFromParentWithSlot"
                      values={{ slotName }}
                      components={{ mono: <span className="font-mono" /> }}
                    />
                  ) : (
                    t('widgetDerivedFromParentNoSlot')
                  )}
                </p>
              </div>
            ) : (
              <>
                {/* DatasourceFields edits a device/anchor selector, which is exactly a
                    ConcreteSelector — the workspace re-stores it as a slot. Alarm widgets
                    use it as scope and don't carry measurement names; the command-button
                    targets a single device (device-only, no measurements). */}
                <DatasourceFields
                  datasource={datasource}
                  label={
                    isControl
                      ? t('widgetLabelTargetDevice')
                      : isAlarm
                        ? t('widgetLabelScope')
                        : t('widgetLabelDataSource')
                  }
                  // A map reads a LOCATION series, not named scalar series, so it hides
                  // the measurements field for the same reason the alarm widgets do —
                  // measurement names on a map selector would be read by nothing. A presence
                  // widget, a host-read widget or an incident timeline reads a device without naming measurements.
                  showMeasurements={!fleetOnly && ((channel === 'measurement' && !('presence' in descriptor.binding) && !('hostRead' in descriptor.binding) && !('incidentHistory' in descriptor.binding)) || channel === 'aggregate')}
                  // The kinds the descriptor accepts: a widget that does not accept an
                  // anchor offers only the device kind. A fleet total names no device: it has a target
                  // of its own (a group, device type or customer) and no kind to choose.
                  allowAnchor={(policy.selectors as readonly string[]).includes('anchor')}
                  fleet={widget.datasource?.kind === 'fleet' ? widget.datasource : fleetOnly ? EMPTY_FLEET : undefined}
                  fleetOnly={fleetOnly}
                  onFleet={selectors.includes('fleet') ? onFleet : undefined}
                  onChange={(ds) =>
                    onDatasource(withLocationSeries(ds, isLocation) as ConcreteSelector | undefined)
                  }
                />
                {fleetOnly && (
                  <p className="text-xs text-muted-foreground" data-testid="widget-fleet-notice">
                    {t('widgetFleetNotice')}
                  </p>
                )}
                {datasource && slotName && (
                  <p className="text-xs text-muted-foreground">
                    <Trans
                      t={t}
                      i18nKey="widgetBoundViaSlot"
                      values={{ slotName }}
                      components={{ mono: <span className="font-mono" /> }}
                    />
                  </p>
                )}
                {isAlarm && !datasource && (
                  <p className="text-xs text-muted-foreground">{t('widgetNoScopeSelected')}</p>
                )}
              </>
            )}
          </>
        )}

        {!CustomEditor && <WidgetOptionFields ctx={fieldContext} leading={false} />}
        <WidgetOptionNotices widget={widget} descriptor={descriptor} />
      </div>
    </aside>
  );
}

// ---- Datasource -------------------------------------------------------------

const EMPTY_DEVICE: DeviceSelector = { kind: 'device', deviceToken: '', measurements: [] };
const EMPTY_FLEET: FleetSelector = { kind: 'fleet', target: { kind: 'group', token: '' }, measurements: [] };
const EMPTY_ANCHOR: AnchorSelector = {
  kind: 'anchor',
  anchor: { relationship: '', targetType: 'customer', targetToken: '' },
  measurements: [],
};

function DatasourceFields({
  datasource,
  label,
  showMeasurements = true,
  allowAnchor = true,
  fleet,
  fleetOnly = false,
  onFleet,
  onChange,
}: {
  datasource: DatasourceSelector | undefined;
  label?: string;
  // Alarm widgets scope by entity but carry no measurement names, so they hide the
  // measurements field.
  showMeasurements?: boolean;
  // Whether the anchor kind is offered: a widget that shows one device's readings (a command target,
  // a stat card) offers only the device kind.
  allowAnchor?: boolean;
  // A fleet source, and how to edit it; offered only with `onFleet`. A `fleetOnly` widget has no
  // kind to choose.
  fleet?: FleetSelector;
  fleetOnly?: boolean;
  onFleet?: (next: FleetSelector) => void;
  onChange: (next: DatasourceSelector | undefined) => void;
}) {
  const { t } = useTranslation(['dashboards', 'common']);
  // Every current caller passes an explicit label; this default only guards a future
  // caller that omits it, so it must still be translated rather than hard-coded English.
  const resolvedLabel = label ?? t('widgetLabelDataSource');
  // Only device/anchor are offered (device only when deviceOnly); a stored reserved kind
  // (devices, slot, …) reads as unset here rather than being shown in a form that can't
  // edit it.
  const kind = fleet && onFleet ? 'fleet' : datasource?.kind === 'anchor' ? 'anchor' : datasource?.kind === 'device' ? 'device' : '';
  const options = kindOptions(t).filter((o) =>
    o.value === 'device' || (o.value === 'anchor' && allowAnchor) || (o.value === 'fleet' && onFleet && !fleetOnly));

  const onKind = (next: string) => {
    if (next === 'device') onChange(EMPTY_DEVICE);
    else if (next === 'anchor') onChange(EMPTY_ANCHOR);
    else if (next === 'fleet') onFleet?.(EMPTY_FLEET);
    else onChange(undefined);
  };

  return (
    <div className="space-y-3 rounded-md border border-border p-3">
      <div className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
        {resolvedLabel}
      </div>
      {!fleetOnly && (
        <FormField label={t('widgetLabelKind')}>
          <Combobox options={options} value={kind} onChange={onKind} placeholder={t('widgetPlaceholderNone')} />
        </FormField>
      )}

      {datasource?.kind === 'device' && (
        <DeviceFields selector={datasource} showMeasurements={showMeasurements} onChange={onChange} />
      )}
      {datasource?.kind === 'anchor' && (
        <AnchorFields selector={datasource} showMeasurements={showMeasurements} onChange={onChange} />
      )}
      {fleet && onFleet && <FleetFields selector={fleet} total={fleetOnly} onChange={onFleet} />}
    </div>
  );
}

// The target of a fleet source: a device group, a device type or a customer. The measurement is the
// widget's own `measurement` option, so it is not asked for twice here.
function FleetFields({ selector, total, onChange }: {
  selector: FleetSelector;
  // Whether the widget shows one total over the target, rather than its devices.
  total: boolean;
  onChange: (next: FleetSelector) => void;
}) {
  const { t } = useTranslation(['dashboards', 'common']);
  return (
    <>
      <FormField label={t(total ? 'widgetLabelFleetTargetKind' : 'widgetLabelTargetType')}>
        <Combobox
          options={fleetTargetOptions(t)}
          value={selector.target.kind}
          // Changing the kind clears the now-mismatched token.
          onChange={(v) => onChange({ ...selector, target: { kind: v as FleetTargetKind, token: '' } })}
          allowClear={false}
        />
      </FormField>
      <FormField label={t('widgetLabelTarget')}>
        <EntityPicker
          kind={selector.target.kind as EntityKind}
          value={selector.target.token}
          onChange={(token) => onChange({ ...selector, target: { ...selector.target, token } })}
        />
      </FormField>
    </>
  );
}

function DeviceFields({
  selector,
  showMeasurements,
  onChange,
}: {
  selector: DeviceSelector;
  showMeasurements: boolean;
  onChange: (next: DatasourceSelector) => void;
}) {
  const { t } = useTranslation(['dashboards', 'common']);
  return (
    <>
      <FormField label={t('common:familyDevice')}>
        <EntityPicker
          // 'device' is the EntityKind discriminant, not user text.
          // eslint-disable-next-line i18next/no-literal-string
          kind="device"
          value={selector.deviceToken}
          onChange={(token) => onChange({ ...selector, deviceToken: token })}
        />
      </FormField>
      {showMeasurements && (
        <FormField label={t('widgetLabelMeasurements')} description={t('widgetMeasurementsHint')}>
          <MeasurementsInput
            measurements={selector.measurements}
            onChange={(m) => onChange({ ...selector, measurements: m })}
          />
          <MetricChoices
            deviceToken={selector.deviceToken}
            measurements={selector.measurements}
            onChange={(m) => onChange({ ...selector, measurements: m })}
          />
        </FormField>
      )}
    </>
  );
}

function AnchorFields({
  selector,
  showMeasurements,
  onChange,
}: {
  selector: AnchorSelector;
  showMeasurements: boolean;
  onChange: (next: DatasourceSelector) => void;
}) {
  const { t } = useTranslation(['dashboards', 'common']);
  const setAnchor = (patch: Partial<AnchorTarget>) =>
    onChange({ ...selector, anchor: { ...selector.anchor, ...patch } });

  return (
    <>
      <FormField label={t('widgetLabelRelationship')}>
        <Input
          value={selector.anchor.relationship}
          onChange={(e) => setAnchor({ relationship: e.target.value })}
        />
      </FormField>
      <FormField label={t('widgetLabelTargetType')}>
        <Combobox
          options={targetTypeOptions(t)}
          value={selector.anchor.targetType}
          onChange={(v) =>
            // Changing the target type clears the now-mismatched token.
            setAnchor({ targetType: v as AnchorTarget['targetType'], targetToken: '' })
          }
          allowClear={false}
        />
      </FormField>
      <FormField label={t('widgetLabelTarget')}>
        <EntityPicker
          kind={selector.anchor.targetType as EntityKind}
          value={selector.anchor.targetToken}
          onChange={(token) => setAnchor({ targetToken: token })}
        />
      </FormField>
      {showMeasurements && (
        <FormField label={t('widgetLabelMeasurements')} description={t('widgetMeasurementsHint')}>
          <MeasurementsInput
            measurements={selector.measurements}
            onChange={(m) => onChange({ ...selector, measurements: m })}
          />
        </FormField>
      )}
    </>
  );
}

// ---- scoped-slot context authoring (ADR-039) --------------------------------

// SlotScopeFields authors a device slot's CONTEXT: a root context (bound directly / by a
// context-selector) or scoped to a parent anchor slot (following the selected building, say)
// with a strategy — 'first' auto-follows the parent's first member, 'manual' keeps a chosen
// member. The parent choices are the dashboard's OTHER anchor slots. Emitting undefined
// clears the scope back to root. The workspace validates + applies (cycle/self/non-anchor
// parents are rejected there), so this only offers structurally valid choices.
function SlotScopeFields({
  slotName,
  slots,
  scope,
  onScope,
}: {
  slotName: string;
  slots: Record<string, SlotDefinition>;
  scope: SlotScope | undefined;
  onScope: (scope: SlotScope | undefined) => void;
}) {
  const { t } = useTranslation('dashboards');
  const parents = Object.keys(slots).filter((n) => slots[n].type === 'anchor' && n !== slotName);
  const mode = scope ? 'scoped' : 'root';
  const strategy = scope?.strategy ?? 'first';
  const parent = scope?.parent ?? '';

  const setMode = (next: string) => {
    if (next === 'root') return onScope(undefined);
    const p = parent || parents[0];
    if (p) onScope({ parent: p, strategy });
  };

  return (
    <div className="space-y-3 rounded-md border border-border p-3">
      <div className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
        {t('widgetContextHeading')}
      </div>
      {parents.length === 0 && mode === 'root' ? (
        <p className="text-xs text-muted-foreground">{t('widgetContextEmptyHint')}</p>
      ) : (
        <>
          <FormField label={t('widgetLabelBindsTo')} description={t('widgetBindsToHint')}>
            <Combobox options={contextModeOptions(t)} value={mode} onChange={setMode} allowClear={false} />
          </FormField>
          {mode === 'scoped' && (
            <>
              <FormField label={t('widgetLabelParentSlot')}>
                <Combobox
                  options={parents.map((p) => ({ value: p, label: p }))}
                  value={parent}
                  onChange={(p) => p && onScope({ parent: p, strategy })}
                  allowClear={false}
                  placeholder={t('widgetPlaceholderSelectParent')}
                />
              </FormField>
              <FormField label={t('widgetLabelStrategy')} description={t('widgetStrategyHint')}>
                <Combobox
                  options={scopeStrategyOptions(t)}
                  value={strategy}
                  onChange={(s) => onScope({ parent: parent || parents[0], strategy: s as SlotScope['strategy'] })}
                  allowClear={false}
                />
              </FormField>
            </>
          )}
        </>
      )}
    </div>
  );
}

// SlotCandidatesFields authors the type a ROOT area or asset slot's picker is limited to, so a Floor
// picker does not also offer buildings and plants. Shown only where the loader would keep it: an
// unscoped anchor slot whose default binding is an area or an asset. A blank clears the filter.
function SlotCandidatesFields({
  slot,
  onCandidates,
  onBoardPicker,
  inventory,
  onInventorySlot,
}: {
  slot: SlotDefinition | undefined;
  onCandidates: (candidates: SlotCandidates | undefined) => void;
  onBoardPicker?: (enabled: boolean) => void;
  inventory: boolean;
  onInventorySlot?: (enabled: boolean) => void;
}) {
  const { t } = useTranslation('dashboards');
  if (!slot || slot.scope) return null;
  if (slot.type === 'device') {
    if (!onBoardPicker) return null;
    const kind: EntityKind = 'deviceType';
    return (
      <>
        <label className="flex items-center gap-2 text-sm">
          <Checkbox checked={!!slot.boardPicker} onCheckedChange={(checked) => onBoardPicker(checked === true)} />
          {t('widgetBoardPicker')}
        </label>
        {onInventorySlot && <div>
          <label className="flex items-center gap-2 text-sm">
            <Checkbox checked={inventory} onCheckedChange={(checked) => onInventorySlot(checked === true)} />
            {t('widgetFleetInventory')}
          </label>
          <p className="text-xs text-muted-foreground">{t('widgetFleetInventoryHint')}</p>
        </div>}
        {(slot.boardPicker || inventory) && (
          <FormField label={t('widgetLabelPickerDeviceType')}>
            <EntityPicker kind={kind} value={slot.candidates?.deviceType ?? ''}
              onChange={(token) => onCandidates(token ? { deviceType: token } : undefined)} />
          </FormField>
        )}
      </>
    );
  }
  const binding = slot?.defaultBinding;
  if (binding?.kind !== 'anchor') return null;
  const kind = binding.anchor.targetType;
  if (kind !== 'area' && kind !== 'asset') return null;
  const value = (kind === 'area' ? slot.candidates?.areaType : slot.candidates?.assetType) ?? '';
  return (
    <FormField
      label={kind === 'area' ? t('widgetLabelPickerAreaType') : t('widgetLabelPickerAssetType')}
      description={t('widgetPickerTypeHint')}
    >
      <Input
        value={value}
        onChange={(e) => {
          const token = e.target.value.trim();
          onCandidates(token ? (kind === 'area' ? { areaType: token } : { assetType: token }) : undefined);
        }}
      />
    </FormField>
  );
}

// ---- measurement <-> comma-string helpers -----------------------------------

// MeasurementsInput keeps its own text buffer so the controlled join→split→join
// round-trip doesn't eat a comma (or trailing space) the user is mid-typing. It
// reconciles down to the parent only when the parsed measurements actually differ.
function MeasurementsInput({
  measurements,
  onChange,
}: {
  measurements: string[];
  onChange: (m: string[]) => void;
}) {
  const [text, setText] = useState(() => measurements.join(', '));
  useEffect(() => {
    if (splitMeasurements(text).join(',') !== measurements.join(',')) setText(measurements.join(', '));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [measurements]);
  return (
    <Input
      value={text}
      onChange={(e) => {
        setText(e.target.value);
        onChange(splitMeasurements(e.target.value));
      }}
    />
  );
}

function splitMeasurements(value: string): string[] {
  return value
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

// UnknownWidgetPanel is what the side panel shows for a widget whose type this console
// does not know — one a newer release added. There is nothing here to configure: the
// widget's stored object is saved back unchanged, and the canvas can still move,
// resize or delete it. The stored type is named so the author can tell which widget it is.
export function UnknownWidgetPanel({ widget, onClose }: { widget: UnknownWidgetInstance; onClose: () => void }) {
  const { t } = useTranslation(['dashboards', 'common']);
  const storedType = typeof widget.raw.type === 'string' ? widget.raw.type : '';
  return (
    <aside className="w-80 shrink-0 overflow-auto border-l bg-card p-4">
      <div className="mb-4 flex items-center justify-between">
        <div className="text-sm font-semibold">{t('widgetUnknownTitle')}</div>
        <IconButton label={t('widgetClosePanel')} onClick={onClose}>
          <X size={14} />
        </IconButton>
      </div>
      <div className="space-y-2 text-sm text-muted-foreground">
        {storedType && <p className="font-mono text-xs">{t('widgetUnknownType', { type: storedType })}</p>}
        <p>{t('widgetUnknownBody')}</p>
      </div>
    </aside>
  );
}

// A number box whose text is not a number keeps the previous number (the workspace refuses to save
// meanwhile). Closing the panel with such text would drop it without a word, so say so.
function DiscardedNumberNotice({ children }: { children: ReactNode }) {
  const { t } = useTranslation('dashboards');
  const { toast } = useToast();
  const outer = useNumberValidityReport();
  const local = useNumberValidity();
  const unreadable = useRef(false);
  unreadable.current = local.unreadable;
  const { report: reportLocal } = local;
  const report = useCallback((id: string, bad: boolean) => {
    reportLocal(id, bad);
    outer?.(id, bad);
  }, [reportLocal, outer]);
  const scope = useMemo(() => ({ unreadable: local.unreadable, report }), [local.unreadable, report]);
  const say = useRef(() => {});
  say.current = () => toast(t('widgetNumberDiscarded'), 'error');
  useEffect(() => () => {
    if (unreadable.current) say.current();
  }, []);
  return <NumberValidityScope validity={scope}>{children}</NumberValidityScope>;
}

export function WidgetConfigPanel(props: WidgetConfigPanelProps) {
  return (
    <DiscardedNumberNotice>
      <WidgetConfigPanelBody {...props} />
    </DiscardedNumberNotice>
  );
}
