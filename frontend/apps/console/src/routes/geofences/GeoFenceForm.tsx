// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The geofence create/edit form. Follows the registry type-form shape (token,
// name, description, one state object, one submit, inline error banner) and adds
// the drawing surface, which is the only part that is not generic.

import { Disclosure } from '@/components/ui/disclosure';
import { useMemo, useState } from 'react';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { SegmentedControl } from '@/components/ui/segmented-control';
import { FormField } from '@/components/ui/form-field';
import { IdField } from '@/components/ui/id-field';
import { ErrorBanner } from '@/components/ui/error-banner';
import { Notice } from '@/components/ui/notice';
import { errMessage } from '@/routes/common';
import { Textarea } from '@/components/ui/textarea';
import {
  createGeoFence,
  getGeoFenceKinds,
  updateGeoFence,
  type GeoFence,
  type GeoFenceCreateRequest,
} from '@/lib/api/geofences';
import { fallbackView } from '@devicechain/client';
import { useTenantBasemap } from '@/auth/TenantProvider';
import { useQuery } from '@/lib/hooks/use-query';
import { FenceMap } from './FenceMap';
import { BoxFields } from './BoxFields';
import { CORRIDOR_3D, PRISM_3D, emptyZone, isZoneKind, zoneOf, type ZoneDraft, type ZoneKind } from './zones/zone';
import { EMPTY_BOX, boxComplete, boxOf, toBoxDocument } from './box';
import { HeightRangeField, draftOf, rangeOf } from './HeightRangeField';
import {
  TILE_ATTRIBUTION_KEY,
  TILE_URL_KEY,
  readPreference,
  resolveFenceBasemap,
  writePreference,
} from './tileBasemap';
import {
  BOX_3D,
  MAX_FENCE_VERTICES,
  MIN_VERTICES,
  POLYGON_2_5D,
  checkGeometry,
  heightRangeOf,
  fromGeometryDocument,
  toGeometryDocument,
  type GeometryProblem,
  type Vertex,
} from './geometry';
import { LoadingState } from '@/components/ui/loading-state';
import { RouteSuspense } from '@/components/RouteSuspense';
import { recordName } from '@/lib/record-name';
import '@/i18n/lazy/entities';

// The basemap now cascades (ADR-079): the tenant owns one, and these two keys are a
// PERSONAL override on top of it — how someone tries a provider in their own browser
// before committing it tenant-wide. They are not a per-fence field and never were.
//
// There is still deliberately no platform default tile source: shipping one would
// point every self-hosted instance at a public tile service that never agreed to
// serve it. What changed is that a blank field no longer means a blank map — it
// means "use whatever the tenant configured".

// The editor of prisms and corridors, which most tenants never open.
const ZoneEditor = lazy(() => import('./zones/ZoneEditor').then((m) => ({ default: m.ZoneEditor })));
const ZoneView = lazy(() => import('./zones/ZoneView'));

// The ways to describe a fence.
type Shape = 'drawn' | 'box' | ZoneKind;
const DRAWN = 'drawn';
const BOX = 'box';

const PROBLEM_KEYS: Record<GeometryProblem, string> = {
  tooFewVertices: 'entities:geofenceErrTooFewVertices',
  tooManyPositions: 'entities:geofenceErrTooManyPositions',
  coordinateOutOfRange: 'entities:geofenceErrCoordinateRange',
  coordinateNotFinite: 'entities:geofenceErrCoordinateRange',
  repeatedVertex: 'entities:geofenceErrRepeatedVertex',
  selfIntersecting: 'entities:geofenceErrSelfIntersecting',
};

interface FormProps {
  entity?: GeoFence;
  onDone: (message: string) => void;
}

/**
 * The page stays open after a save, so the form starts again from the record that comes back: held
 * against the older one, a value changed back would look unchanged and would not be sent. Any other
 * refresh leaves the form, and what is typed in it, alone.
 */
export function GeoFenceForm({ entity, onDone }: FormProps) {
  const [form, setForm] = useState<{ round: number; replaced?: GeoFence }>({ round: 0 });
  if (form.replaced && entity !== form.replaced) setForm({ round: form.round + 1 });
  return <Form key={form.round} entity={entity} onDone={(message) => { setForm({ ...form, replaced: entity }); onDone(message); }} />;
}

function Form({ entity, onDone }: FormProps) {
  const { t } = useTranslation(['entities', 'common', 'basemap']);
  const tenantBasemap = useTenantBasemap();
  const editing = entity != null;
  // What the form opened on. An edit names what differs from this, whatever the fence is by now.
  const [opened] = useState(entity);

  const [token, setToken] = useState(entity?.token ?? '');
  const [name, setName] = useState(entity?.name ?? '');
  const [description, setDescription] = useState(entity?.description ?? '');
  const initialVertices = useMemo(
    () => (opened?.geometry ? (fromGeometryDocument(opened.geometry) ?? []) : []),
    [opened],
  );
  const [vertices, setVertices] = useState<Vertex[]>(initialVertices);
  const kinds = useQuery(getGeoFenceKinds, []);
  const [height, setHeight] = useState(() => draftOf(entity && heightRangeOf(entity.geometry)));
  const heightRange = rangeOf(height);
  // An existing range stays visible and removable where the instance no longer accepts new ones.
  const [hadHeight] = useState(height != null);
  const heightOffered = hadHeight || (kinds.data ?? []).includes(POLYGON_2_5D);
  // A fence keeps the way it was made: only a new one can choose between drawing and a box.
  const savedBox = useMemo(() => (opened ? boxOf(opened.geometry) : null), [opened]);
  const savedZone = useMemo(() => (opened ? zoneOf(opened.geometry) : null), [opened]);
  const [shape, setShape] = useState<Shape>(() => (savedBox ? BOX : savedZone ? savedZone.draft.kind : DRAWN));
  const [box, setBox] = useState(savedBox?.draft ?? EMPTY_BOX);
  const boxOffered = !editing && (kinds.data ?? []).includes(BOX_3D);
  // Each shape keeps its own draft while a person looks at the other.
  const [zones, setZones] = useState<Partial<Record<Shape, ZoneDraft>>>(savedZone ? { [savedZone.draft.kind]: savedZone.draft } : {});
  const zonesOffered = editing ? [] : ([PRISM_3D, CORRIDOR_3D] as const).filter((kind) => (kinds.data ?? []).includes(kind));
  // An existing ring opens CLOSED. Otherwise the first click anywhere on the map
  // would append a corner to a finished fence, which is never what someone who
  // opened it to change its name was reaching for.
  const [closed, setClosed] = useState(initialVertices.length >= MIN_VERTICES);
  // 🔴 Two states per field, and the split is the point. The map is rebuilt from
  // scratch when its style changes, so driving it from the INPUT would tear it
  // down on every keystroke — forty rebuilds while typing a tile template, each
  // one firing real tile requests at a truncated URL and resetting the camera.
  // The draft follows the keyboard; the applied value moves only on blur.
  const [tileUrlDraft, setTileUrlDraft] = useState(() => readPreference(TILE_URL_KEY));
  const [tileUrl, setTileUrl] = useState(tileUrlDraft);
  const [attributionDraft, setAttributionDraft] = useState(() =>
    readPreference(TILE_ATTRIBUTION_KEY),
  );
  const [attribution, setAttribution] = useState(attributionDraft);
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // 🔴 A fence whose geometry this editor cannot represent (a reserved kind, a
  // ring with holes) must NOT open as an empty map. This form always SENDS a
  // geometry — it is one of the three fields an edit names — so saving from a blank
  // canvas would overwrite the real shape with nothing. Refusing to edit is the only
  // safe reading of "cannot parse", and the partial update does not soften it: the
  // danger was never the fields the request omits, it is the one it names wrongly.
  // A prism or corridor is edited only while the instance accepts writes of one.
  const unreadable = editing && entity.geometry !== '' &&
    (savedZone ? !kinds.data?.includes(savedZone.draft.kind) : fromGeometryDocument(entity.geometry) === null || (entity.kind === BOX_3D && !savedBox));

  /**
   * 🔴 A ring that falls below three corners cannot still be "finished", and the
   * reset is what keeps the editor escapable.
   *
   * While closed, a map click does not add a corner. Remove corners one by one
   * from a closed fence and, without this, the operator reaches an empty map with
   * clicks inert, Undo and Clear both disabled (nothing to undo), and no control
   * anywhere that reopens drawing — the form has to be abandoned. Reopening on
   * the way down is also what makes removeVertex's promise true: the ring really
   * is recoverable by placing another corner.
   */
  const applyVertices = (next: Vertex[]) => {
    setVertices(next);
    if (next.length < MIN_VERTICES) setClosed(false);
  };

  /** Undo and Clear are "keep drawing" actions, so they always reopen the ring. */
  const redraw = (next: Vertex[]) => {
    setVertices(next);
    setClosed(false);
  };

  // The words a zone's own write carries: all of a new fence's, only what changed of a stored one's.
  const texts = { name: name.trim() || null, description: description.trim() || null };
  const changedTexts = Object.fromEntries((Object.keys(texts) as (keyof typeof texts)[])
    .filter((key) => !opened || texts[key] !== (opened[key]?.trim() || null)).map((key) => [key, texts[key]]));

  const check = checkGeometry(vertices);
  const tilePairProblem = tileUrlDraft.trim() !== '' && attributionDraft.trim() === ''
    ? 'entities:geofenceTileUncredited'
    : tileUrlDraft.trim() === '' && attributionDraft.trim() !== ''
      ? 'basemap:errAttributionOrphan'
      : null;

  const submit = async () => {
    setFormError(null);
    setBusy(true);
    try {
      // 🔴 AN EDIT SENDS EXACTLY WHAT WAS CHANGED HERE, AND NOTHING ELSE. It used to
      // send the fence's whole stored state — metadata included — because the update was
      // a full replace and an omitted field was a deleted one. Under the partial update
      // an omitted field is left alone, so re-sending metadata would mean writing back a
      // value nobody looked at, over whatever it has become since this form opened.
      //
      // A CREATE still names everything, because a create has nothing to leave alone.
      const edited = {
        name: name.trim() || null,
        description: description.trim() || null,
        geometry: shape === 'box' ? toBoxDocument(box) : toGeometryDocument(vertices, heightRange),
      };
      if (opened && entity) {
        const before: typeof edited = {
          name: opened.name?.trim() || null,
          description: opened.description?.trim() || null,
          geometry: savedBox ? toBoxDocument(savedBox.draft) : toGeometryDocument(initialVertices, heightRangeOf(opened.geometry)),
        };
        const changed = (Object.keys(edited) as (keyof typeof edited)[]).filter((key) => edited[key] !== before[key]);
        await updateGeoFence(entity.token, Object.fromEntries(changed.map((key) => [key, edited[key]])));
        onDone(t('entities:geofenceUpdatedToast', { token: recordName({ token: entity.token, name }) }));
      } else {
        const created: Required<GeoFenceCreateRequest> = {
          token: token.trim(),
          metadata: null,
          ...edited,
        };
        await createGeoFence(created);
        onDone(t('entities:geofenceCreatedToast', { token: recordName(created) }));
      }
    } catch (err) {
      setFormError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  // Precedence: this browser's personal override → the tenant's basemap → nothing
  // (ADR-079 §9). 🔴 resolveBasemap is not a per-field fold: typing a tile URL here
  // does NOT keep the tenant's credit line underneath it, because that would credit
  // the tenant's provider for tiles it is not serving. It also does not render those
  // tiles bare — an override missing its credit line is discarded whole, and the
  // tenant's properly-credited basemap is drawn instead.
  const basemap = resolveFenceBasemap(tenantBasemap, { tileUrl, attribution });
  // 🔴 …which would be SILENT without this. The rule is right and invisible: someone
  // pastes a tile URL, presses tab, and the map goes on showing the tenant's tiles
  // with no indication that what they typed was set aside. Saying so is the whole
  // difference between a licence rule and a bug report.
  // The tenant's centre is a FALLBACK, used only when there is no ring to fit to. An
  // existing fence always wins — editing a fence in Rome from a tenant centred on
  // Atlanta would otherwise open on Atlanta every time.
  const initialView = vertices.length === 0 ? fallbackView(tenantBasemap) : null;

  const commitBasemap = () => {
    // Keep the last complete pair while either draft is incomplete. Applying on
    // blur still avoids rebuilding the map on every keystroke.
    if (tilePairProblem) return;
    const nextUrl = tileUrlDraft.trim();
    const nextAttribution = attributionDraft.trim();
    setTileUrl(nextUrl);
    setAttribution(nextAttribution);
    writePreference(TILE_URL_KEY, nextUrl);
    writePreference(TILE_ATTRIBUTION_KEY, nextAttribution);
  };

  if (savedZone && kinds.loading && !kinds.data) return <LoadingState description={t('common:loading')} />;
  // A zone this instance takes no writes of is still enforced, so it is still shown.
  if (unreadable && savedZone && kinds.data) {
    return (
      <div className="space-y-4">
        <Notice>{t('entities:geofenceZoneReadOnly')}</Notice>
        <RouteSuspense>
          <ZoneView zone={savedZone} />
        </RouteSuspense>
      </div>
    );
  }
  if (unreadable) {
    return (
      <ErrorBanner message={t('entities:geofenceUnreadableGeometry')} />
    );
  }

  return (
    <div className="space-y-4">
      {formError && <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />}

      <FormField label={t('common:colName')} htmlFor="gf-name">
        <Input id="gf-name" value={name} onChange={(ev) => setName(ev.target.value)} />
      </FormField>
      <IdField id="gf-token" entityType="geofence" value={token} onChange={setToken} seed={name} locked={editing} />

      <FormField label={t('common:colDescription')} htmlFor="gf-description">
        <Textarea
          id="gf-description"
          value={description}
          onChange={(ev) => setDescription(ev.target.value)}
        />
      </FormField>

      {(boxOffered || zonesOffered.length > 0) && (
        <SegmentedControl<Shape>
          ariaLabel={t('entities:geofenceShape')}
          value={shape}
          onValueChange={setShape}
          disabled={busy}
          // The names are long, and four of them are wider than the panel.
          className="max-w-full flex-wrap"
          options={[
            { value: DRAWN, label: t('entities:geofenceShapeDrawn') },
            ...(boxOffered ? [{ value: BOX, label: t('entities:geofenceShapeBox') } as const] : []),
            ...zonesOffered.map((kind) => ({ value: kind, label: t(`entities:geofenceShape_${kind}`) })),
          ]}
        />
      )}
      {isZoneKind(shape) && (
        <RouteSuspense>
          <ZoneEditor
            key={shape}
            draft={zones[shape] ?? emptyZone(shape)}
            saved={savedZone}
            onChange={(next) => setZones({ ...zones, [shape]: next })}
            write={{ token: entity?.token ?? token.trim(), name: name.trim() || null, fields: changedTexts, editing }}
            ready={!editing || Object.keys(changedTexts).length > 0}
            onDone={() => onDone(t(editing ? 'entities:geofenceUpdatedToast' : 'entities:geofenceCreatedToast', { token: recordName({ token: token.trim(), name }) }))}
          />
        </RouteSuspense>
      )}
      {shape === 'box' && (
        <BoxFields
          draft={box}
          saved={savedBox}
          onChange={setBox}
          disabled={busy}
          map={{ tileUrl: basemap?.tileUrl, attribution: basemap?.attribution ?? undefined }}
        />
      )}

      {shape === 'drawn' && (<>
      {/* No htmlFor: `label[for]` must reference a LABELABLE element (input,
          select, textarea, button, …) and the drawing surface is a div. Pointing
          it at one is invalid HTML and associates nothing, which is what it was
          doing before. The map carries its own role="application" + aria-label,
          which is the correct accessible name for an interactive region. */}
      <FormField label={t('entities:geofenceBoundary')}>
        <div className="space-y-2">
          <FenceMap
            vertices={vertices}
            onChange={applyVertices}
            onClose={() => setClosed(true)}
            tileUrl={basemap?.tileUrl}
            tileUrlField
            attribution={basemap?.attribution ?? undefined}
            initialCenter={initialView?.center}
            initialZoom={initialView?.zoom ?? undefined}
            // 🔴 Two props, not one. Passing `busy || closed` as `disabled` — which
            // is what this did — froze every corner of an existing fence, because
            // a saved ring opens closed. Finished means "no new corners"; it must
            // never mean "not editable".
            closed={closed}
            disabled={busy}
          />
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-muted-foreground text-xs" data-testid="fence-vertex-count">
              {t('entities:geofenceVertexCount', {
                count: vertices.length,
                max: MAX_FENCE_VERTICES,
              })}
            </span>
            <span className="flex-1" />
            <Button
              variant="outline"
              size="sm"
              onClick={() => redraw(vertices.slice(0, -1))}
              disabled={busy || vertices.length === 0}
            >
              {t('entities:geofenceUndo')}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => redraw([])}
              disabled={busy || vertices.length === 0}
            >
              {t('entities:geofenceClear')}
            </Button>
          </div>
          {/* Only once there is something to edit: on an untouched map none of
              the three gestures it describes has a target. */}
          {vertices.length > 0 && (
            <p className="text-muted-foreground text-xs" data-testid="fence-edit-hint">
              {t('entities:geofenceEditHint')}
            </p>
          )}
          {closed && (
            <p className="text-muted-foreground text-xs" data-testid="fence-closed">
              {t('entities:geofenceClosedHint')}
            </p>
          )}
          {/* Shown only once something is drawn: "too few corners" on an
              untouched map describes an empty form, not a mistake. */}
          {vertices.length > 0 && check.problem && (
            <p className="text-destructive text-xs" data-testid="fence-geometry-problem">
              {t(PROBLEM_KEYS[check.problem], {
                count: vertices.length,
                max: MAX_FENCE_VERTICES,
              })}
            </p>
          )}
        </div>
      </FormField>

      {heightOffered && <HeightRangeField draft={height} onChange={setHeight} disabled={busy} />}
      </>)}

      {!isZoneKind(shape) && (<>
      <Disclosure className="rounded-md border px-3 py-2" keepMounted summary={t('entities:geofenceBasemap')}>
        <div className="mt-3 space-y-3">
          <FormField
            label={t('entities:geofenceTileUrl')}
            htmlFor="gf-tile-url"
            description={t('entities:geofenceTileUrlHelp')}
          >
            <Input
              id="gf-tile-url"
              value={tileUrlDraft}
              onChange={(ev) => setTileUrlDraft(ev.target.value)}
              onBlur={commitBasemap}
              placeholder={t('entities:geofenceTileUrlPlaceholder')}
            />
          </FormField>
          <FormField
            label={t('entities:geofenceTileAttribution')}
            htmlFor="gf-tile-attribution"
            description={t('entities:geofenceTileAttributionHelp')}
          >
            <Input
              id="gf-tile-attribution"
              value={attributionDraft}
              onChange={(ev) => setAttributionDraft(ev.target.value)}
              onBlur={commitBasemap}
            />
          </FormField>
          {tilePairProblem && (
            <p className="text-destructive text-xs" data-testid={tilePairProblem === 'entities:geofenceTileUncredited' ? 'geofence-tile-uncredited' : 'geofence-tile-orphan-attribution'}>
              {t(tilePairProblem)}
            </p>
          )}
        </div>
      </Disclosure>

      <div className="flex gap-2">
        <Button
          onClick={submit}
          loading={busy}
          disabled={busy || (shape === 'box' ? !boxComplete(box) : !check.ok || heightRange === undefined) || (!editing && !token.trim())}
        >
          {editing ? t('common:saveChanges') : t('entities:geofenceCreateAction')}
        </Button>
      </div>
      </>)}
    </div>
  );
}
