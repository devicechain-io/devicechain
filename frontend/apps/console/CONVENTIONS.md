# Console UI conventions

The patterns the management console follows, and the reasoning behind them. This is a
living doc — when we make a UI decision worth not re-litigating, record it here with a
pointer to the code that embodies it. It is descriptive of what the console already does,
not aspirational; if a rule here and the code disagree, one of them is a bug.

Scope: `apps/console`. The embeddable dashboard/widgets packages are deliberately
Tailwind-free and framework-neutral (they run inside a host), so these console-specific
rules do not apply to them.

---

## Detail pages

The tenant, tier, and AI-provider detail pages share one shape. Copy it for the next one.

- **Header.** (`token` below is the field; its label on screen is "ID".) Title is the human name, falling back to the token when unnamed
  (`entity.name || entity.token`). When the entity has a human name *distinct from its
  token*, that **token rides on the same line as the title** via `titleAdornment`, as a
  click-to-copy [`CopyToken`](src/components/ui/copy-token.tsx) chip — a token is the id
  everything references, so it belongs beside the name and must be trivially copyable. Gate
  the chip on the name existing (`name ? <CopyToken value={token} /> : undefined`): with no
  name the token *is* the title, so a chip would just repeat it. Entities whose identity
  simply is the token (e.g. a role) title by the token and add no chip. Other identifying
  metadata (tier, enabled state, counts) sits *below* as badges/pills in the `description`
  slot, one row. The **`action`** slot holds only the entity's OWN actions (Enable/Disable,
  Delete) — never a way back (see the top bar below). See
  [`TierDetailPage.tsx`](src/routes/admin/tiers/TierDetailPage.tsx) and
  [`TenantDetailPage.tsx`](src/routes/admin/tenants/TenantDetailPage.tsx).

- **The top bar says where the page is, and is the way back.** Both
  [`AppLayout`](src/routes/AppLayout.tsx) and [`AdminLayout`](src/routes/admin/AdminLayout.tsx)
  draw a [`TopBarPath`](src/components/ui/top-bar.tsx): section, list, record. Section and list
  come from the sidebar entry the address belongs to, the record from the `title` of the page's
  `PageShell`, so a new page gets all of it by having a sidebar entry. The list is a link on a
  detail page. A detail page passes **only its own actions** to `PageShell`, never a way back.

- **The star beside a title is [`FavouriteButton`](src/routes/favourites/FavouriteButton.tsx).** A page
  with a sidebar entry gets it from `AppLayout`; its favourite is keyed by the entry's address, so
  changing the address loses it. A device and a dashboard place their own, with the record's `id`,
  never its token, which another record can take over.

- **Tabs.** The detail page owns the tabs; each tab wraps its content in its own
  [`SectionPanel`](src/components/ui/section-panel.tsx). The editing tabs share **one form
  state and one submit** (see the full-replace rule below); read-only or
  independently-mutating tabs (Effective settings, AI models, the provider smoke test) are
  separate panels the page passes in as props, not part of the entity save.

- **First-load gating.** Gate the spinner and error on the **first** load only —
  `if (loading && !data)` / `if (error && !data)`. Our
  [`useQuery`](src/lib/hooks/use-query.ts) re-enters `loading` on every refetch while
  keeping the prior `data`, so a bare `if (loading)` unmounts the whole form after every
  save and dumps the operator from whatever tab they were on back to the default. With
  `&& !data` the form stays mounted and the refetch repaints in place.

- **One early return for every other state.** `if (!entity) return <PendingPage id={token} query={query} />`
  ([`pending-page.tsx`](src/components/ui/pending-page.tsx)) shows loading, then the error with
  Retry, then "not found" with a way back to the list. Don't write the three branches by hand,
  and pass the token as `useQuery`'s third argument so the previous record is never shown under
  the next one's address.

- **Width.** Detail forms span the page. Don't clamp the tabs container with `max-w-*`;
  individual inputs size themselves.

## Forms & inputs

- **Code outside a component library uses our components, never a browser-drawn
  control.** If we have no component for the job, add one to the library and use
  it. Inside the library, a semantic element (button, input) is fine as the base
  of our component as long as the browser draws none of its visible interface,
  including OS popups, calendars, spinner arrows and default sliders. Use
  [`DatePicker`, `DateTimePicker` and `TimeField`](src/components/ui/date-time-field.tsx)
  for wall-clock input. Keep time-zone conversion and range endpoint semantics
  at the call site. Use [`NumberField`](src/components/ui/number-field.tsx) for
  numeric entry, [`Disclosure`](src/components/ui/disclosure.tsx) for expandable
  content, and [`Progress`](src/components/ui/progress.tsx) for task progress.
  A `NumberField` hands its caller nothing for text it cannot read (or a blank with
  `emptyOnInvalid`), and this app has almost no `<form>`s to refuse a submit. An editor that
  saves with a button therefore calls `useNumberValidity()`, wraps its fields in
  `NumberValidityScope`, and turns Save off (with `disabledReason`) while `unreadable` is true.
  The shared ESLint restrictions are enabled as each surface completes its migration.
- **A record's `token` is called "ID" on screen.** "Token" is kept for secrets: access tokens,
  bearer tokens. On a create form the name comes first and the ID follows with
  [`IdField`](src/components/ui/id-field.tsx) (`seed` is the name): it fills itself in, adds
  "-2" when the ID is taken, and stops following once the user types. An edit form shows the
  same field `locked`. Don't write another placeholder or hint for it.
- **A record is called by its name, and by its ID when it has none.** In a list,
  [`RecordCell`](src/components/ui/record-cell.tsx) is the first column (after a status dot at
  most): the name, the ID under it, badges beside it. No separate "ID" column. In a toast use
  `recordName(record)`; in a question before something that cannot be undone,
  `quotedRecord(record)`, which quotes the name and adds the ID, so the question's own text has
  no quotes ([`record-name.ts`](src/lib/record-name.ts)). Both go into the text's `{{token}}`,
  and never anywhere but a text: an API takes `record.token`.
- **Ask, act, say so** is [`useConfirmedAction`](src/lib/hooks/use-confirmed-action.ts): the
  question, the call, the toast, and what happens next. Don't write another try/catch for it.
- **A checkbox with a label is [`CheckboxField`](src/components/ui/checkbox-field.tsx)**: the label
  beside the box, its explanation (`hint`) under the label. A lint rule refuses a `Checkbox`
  inside a `<label>`; a bare `Checkbox` is for a table cell.
- **`Textarea` is for prose. Pass `code`** when a machine reads the value: JSON, an expression, a
  key, a list of IDs.
- **Something to know before going on is a [`Notice`](src/components/ui/notice.tsx)** (`warning` or
  `error`), with its one remedy in `action`. Don't colour a box by hand, and use `text-warning`,
  never a raw amber.
- **On or off is [`StatusBadge`](src/routes/common.tsx)**, in every list and header. A value the server
  sends in capitals (`ACCESS_TOKEN`) gets words of its own and is never shown raw.
- **The facts of a record are a [`DetailList`](src/components/ui/detail-list.tsx)** of `Detail`s; a
  value that is missing reads "—".
- **A value to take away is a [`CopyField`](src/components/CopyField.tsx)**; one that is shown only
  once goes in a `RevealOnceDialog` with its `warning`.
- **Fields side by side go in a [`FormRow`](src/components/ui/form-row.tsx)**, which keeps their
  controls on one line when a label wraps. On a phone the fields stack.
- **The field that decides which other fields there are comes first**, before the name: the type of a
  channel, connector or integration.
- **A create page offers Cancel**, a ghost button after the create button that goes to the list.
- **A `Combobox` in the filter row above a list passes `filter`** and no width: it is as wide as
  its longest choice in the language shown.
- **Closed enums use [`Combobox`](src/components/ui/combobox.tsx), never a native
  `<select>`.** A native select renders an OS-drawn arrow that doesn't match the theme (a
  visible tell). Set `allowClear={false}` when the field is required. This applies even to
  a one-option enum (e.g. provider `kind`) for visual consistency. Multi-select uses
  [`multi-select.tsx`](src/components/ui/multi-select.tsx). There is no shadcn `select`
  primitive in this repo — don't add one.

- **A tab-split form keeps one state and one `save()` until its own reason to is gone —
  and the reasons are not interchangeable.** Every backend update is now a **partial
  update**: an omitted field is left alone, an explicit `null` clears it, a value sets it.
  The tenant, tier and provider detail tabs are still views over a single editor with the
  Save button on each editing tab, but *why* has changed per page, and the difference is
  the thing to preserve.

  🔴 **This bullet used to say those three updates were full replacements**, so any per-tab
  submit would silently blank a field another tab owned. That hazard is gone — no update on
  the platform writes a field the caller did not name. What replaced it is weaker and page-
  specific, and treating the two alike is how a convention outlives its reason:

  - **Silent data loss** — a value disappears, the mutation returns success, nobody is told.
    This is what the old rule was for, and nothing produces it any more.
  - **A visible refusal** — the server rejects the request and the operator sees an error.
    Worth designing around, but it is a usability cost, not a correctness one, and it must
    never be described in the language of the first.

  So, per page:

  - [`AiProviderDetailPage.tsx`](src/routes/admin/ai-providers/AiProviderDetailPage.tsx) is
    undivided for a **refusal** reason. `kind` (basic tab) and `endpoint` (connection tab)
    are validated by the server **as a pair**: a kind defined by its address
    (`openai-compatible`) has no built-in base URL, so a basic-tab-only submit switching to
    it on a provider with no stored endpoint is refused. It may be split once **both** hold
    — `kind` and `endpoint` sit on one tab, **and** each tab re-baselines its own
    `expectedUpdatedAt` from the response it gets back, since that precondition is per-save
    and two independent submits would otherwise conflict.
  - [`TenantForm.tsx`](src/routes/admin/tenants/TenantForm.tsx) and
    [`TierForm.tsx`](src/routes/admin/tiers/TierForm.tsx) no longer need a shared submit for
    correctness, but are **not safe to split as written**: they spell a blank field as an
    explicit `null` (`name.trim() || null`), which under the three-state semantic still
    CLEARS. Splitting them means first moving the payload from explicit-null to **omission**
    for every key the submitting tab does not own — a deliberate piece of work, not a
    consequence of the conversion.

- **Write-only secrets (ADR-059) are never displayed.** The read side exposes only
  `hasSecret`. Show "configured" with Replace / Clear affordances; the input is only ever
  for a *new* value. On an update, **"no change" must OMIT the field** — leave it
  `undefined` so it never reaches the wire. **`null` and `""` both CLEAR** the stored
  credential. On a create, `null` or `""` means "no credential yet". See
  [`ProviderApiKeyControl`](src/routes/admin/ai-providers/AiProviderForm.tsx), and
  `editorSecretArg` / `providerSecretArg`, which return `undefined` for "keep".

  🔴 This sentence used to say the opposite — that "no change" must send `null` (preserve)
  rather than `""` (clear). That was true while these updates were full replaces, and it
  became an instruction to destroy a credential the moment they became partial updates:
  `null` now means "clear the field you name", the same as everywhere else on the
  platform. Do not reintroduce a `?? null` in an update wrapper; it turns "unchanged" into
  "delete this", and the mutation returns success.

## Navigation (admin sidebar)

- **Names are in sentence case** ("Device types"), and a sidebar entry has the same words as the
  title of the page it opens.
- **Groups** are collapsible via `SidebarMenuSub`. Nest a screen under a parent when it is
  configuration *of* that parent's domain, and give the parent an explicit **List** child
  for its own list page. Established instances: Tiers under Tenants (a tier is packaging of
  tenants, ADR-065) and Roles under Identities (roles are the RBAC vocabulary identities are
  assigned). See [`AdminSidebar.tsx`](src/routes/admin/AdminSidebar.tsx) and the richer
  [`AppSidebar.tsx`](src/routes/AppSidebar.tsx).
- **Accordion:** at most one group open. Auto-expand the group that owns the active route,
  computed from the pathname so deep links and refreshes land expanded.
- **Don't yank the user off an active child.** Re-expanding a group navigates to its first
  child only when opening from *outside* the group; if the current route is already a child
  (a tier detail page, say), expanding just toggles the disclosure.
- **Active state is a prefix match** (`pathname.startsWith(href)`), so a detail page keeps
  its section highlighted. Keep sibling hrefs on **disjoint prefixes**
  (`/admin/tenants` vs `/admin/tiers`) so exactly one matches.

## Layout primitives

- **Every page uses [`PageShell`](src/components/ui/page-shell.tsx).** Don't hand-roll a
  page header. Its slots: `title`, `titleAdornment` (inline with the title — the token
  chip), `description` (string or node, sits below the title — header badges), `action`
  (right-aligned buttons), and an optional decorative `banner`. Pages own their vertical
  rhythm with `space-y-*`.
- **Pass bare buttons to `action`; the shell lays them out.** It right-aligns them, puts a
  gap between them, and wraps them below the description when the header runs out of room.
  One button or several, just pass them (a fragment is fine).
- **Filters go in the `filters` slot, actions in `action`.** The `filters` row sits between the
  header and the list on every page, so a control that narrows the list is never mistaken for a
  button that does something. `action` is for things that create or change.
- **Every failed load can be tried again.** `ErrorState` for a query always takes
  `onRetry={refetch}`; ESLint refuses one without it. For an error a retry cannot fix, use a
  plain message instead.
- **An empty list says which kind of empty it is.** With a filter set, pass `onClearFilters` to
  [`EmptyState`](src/components/ui/empty-state.tsx): it says nothing matches and offers to clear
  the filters. With none, say what the page would hold and pass `create` when the reader may
  create the first one.
- Use [`ListFilters`](src/components/ui/list-filters.tsx) for list criteria. Search stays in
  the toolbar. Pass each criterion's current value, or whether it differs from its default.
- [`SectionPanel`](src/components/ui/section-panel.tsx) — the titled card. One per tab; it
  supplies its own border/heading, so don't wrap already-bordered content in it (that
  double-borders).

## Client logic

- **Split pure rules out of components.** Fold/derive/validate logic lives in a plain,
  unit-tested `.ts` beside the component, not inline in JSX — e.g.
  [`aiPackaging.ts`](src/routes/admin/ai-packaging/aiPackaging.ts),
  [`tenantAiModels.ts`](src/routes/admin/tenants/tenantAiModels.ts). The component stays a
  thin renderer; the rules get tests.
- **A client-side mirror of server logic is a hint, and says so.** When the console
  re-states a server rule it cannot query (e.g. what a tenant's AI function resolves to), it
  carries an explicit "mirrors the server, decides nothing" caveat and stays a re-statement
  of the server's cases — never a second source of truth. The server always re-checks. See
  the doc comment in [`tenantAiModels.ts`](src/routes/admin/tenants/tenantAiModels.ts).

## Internationalization (i18n)

The console is internationalized with **react-i18next** (ADR-066). The framework is
wired ([`src/i18n/config.ts`](src/i18n/config.ts)); [`Login.tsx`](src/routes/Login.tsx) is
the reference-converted screen — copy its shape. The string-externalization *sweep* over
the rest of the console (and the CI lint that holds the line, and the Spanish catalog) are
follow-on sub-workstreams; until the sweep reaches a screen, that screen's strings are still
hardcoded — but **new** copy must be written i18n-aware from now on.

- **No bare user-facing text.** Every string the user reads goes through the catalog:
  `t('key')` or `<Trans i18nKey="key">`. This includes `aria-label`, `title`, `placeholder`,
  and toast/error copy the console composes. It does **not** include tokens, ids, log
  messages, or user/tenant data (a device's name is the customer's data), and it does **not**
  include backend-originated error text — that stays English at GA (ADR-066 scope boundary);
  the console localizes only the copy it owns.
- **A sentence is one key with interpolation slots — never assembled from fragments.**
  Write `t('devices.count', { count })` (catalog: `"{{count}} devices"`), not
  `` `${count} ` + t('devices') ``. Fragment concatenation hard-codes English word order and
  is untranslatable. For counts/plurals use ICU/i18next plural keys (`_one`/`_other`), not an
  `n === 1 ? … : …` branch in the component. For a sentence with embedded markup (a link, a
  `<strong>`), use `<Trans>` so the whole sentence stays one translatable unit.
- **One namespace per screen; `common` for cross-screen copy.** `useTranslation('devices')`
  binds `t` to the screen's namespace; pull shared strings explicitly with the namespace
  prefix (`t('common:back')`). Namespaces are registered in
  [`config.ts`](src/i18n/config.ts) (`NAMESPACES`) and catalogs live under
  `src/i18n/locales/<code>/<namespace>.json`. Keys are **flat semantic identifiers**
  (`signInSubtitle`), never the English text and never dotted into a tree.
- **Keep copy in the render, in whole sentences**, not pre-built in a helper — so the
  extraction sweep can find it and so a translator sees a full sentence.
- **Locale precedence** (ADR-066): explicit user choice → tenant default → browser → `en`.
  All four rungs are live. The switcher persists the user choice (`dc.locale`, and it is
  the only writer of that key — the detector runs with `caches: []` so the key's presence
  means "chosen"); `applyTenantDefaultLocale` applies the tenant rung and is called from
  `TenantProvider` and nowhere else. **Rung 2 beats rung 3 by overwriting a language the
  detector has already resolved**, which is why it is a function rather than an entry in
  `detection.order` — anything that makes it skip when a language is in effect demotes it
  below the browser while every rung-1 test stays green. Prefer CSS logical properties
  (`ms-*`/`me-*`, `start`/`end`) over `left`/`right` where it's free, so a future RTL
  locale is cheaper — RTL is out of GA scope.

## Screenshot anchors (`data-shot*`)

The user guide's screenshots are captured by `hack/guide-capture`, which drives the console an
instance serves and selects on attributes, never on CSS classes or visible text (text is
translated, so a text selector would break the `es` run). The attributes are inert markup.

- **Primitives carry the anchors, so one edit covers the whole console.**
  `data-shot-tab={value}` on every tab trigger (the tab key, e.g. `connectivity`);
  `data-shot="drawer"` on `FormDrawer`, with `data-shot-drawer` from its `shot` prop;
  `data-shot="confirm"` on the confirm dialog; `data-shot="sheet"` on any other sheet;
  `data-shot="page"` on the content region of `AppLayout` and `AdminLayout`;
  `data-shot="empty" | "error" | "loading"` on the shared state components, which is how a
  recipe refuses to photograph a spinner or an empty table.
- **Every `FormDrawer` call site passes `shot`:** a stable kebab-case id (`device-new`,
  `profile-defMetric`). Its `title` is translated, so it cannot be selected on.
- **Page-specific anchors** (`data-shot="device-new-button"`) go on an element only when a
  recipe must open something no primitive covers. Prefer an existing `data-testid` where it
  already sits on the right element.
- **More primitives:** `data-shot="combobox"` on a Combobox / MultiSelect trigger with
  `data-shot="combobox-option"` + `data-shot-value` on each option (a recipe picks by VALUE, not
  translated text); `data-shot-option={value}` on each SegmentedControl option;
  `data-shot-pii` on anything that shows an operator's e-mail address (always painted over,
  whatever the recipe).
- **`data-shot-mask`** marks a region whose content moves on its own (a live time, a live
  reading, a connectivity status). A recipe that sets `mask: true` paints over every one.
- **Ids are stable.** Renaming an anchor means renaming it in `hack/guide-capture/recipes.ts`
  in the same change; `node hack/guide-capture/check-anchors.mjs` (a CI step in the frontend
  job) imports the recipes and greps the source for every anchor each names, in the file the
  recipe lists under `sources`, and fails on a miss. The primitives' own output is pinned by
  `src/components/guideAnchors.test.tsx`. Neither proves an anchor sits on the right
  element on a live page; the capture run does.

## Gotchas

- **Radix Tabs `forceMount` does not reliably hide inactive tab content in this Tailwind
  setup** — it renders the panel on *every* tab. Don't reach for it to preserve a tab's
  ephemeral state across switches; lift that state into the parent instead (or accept the
  reset). We hit this on the provider Test tab.
- **`useQuery` keeps prior `data` through a refetch and even a refetch error.** Gate
  loading/error UI on `&& !data` (see Detail pages) so background refetches don't blank a
  populated screen.

## Console review captures

From `apps/console`, run the Playwright layout command for `e2e/console-review.e2e.ts`
with `CONSOLE_REVIEW=before` or `CONSOLE_REVIEW=after`. The route matrix uses the real app,
local GraphQL fixtures, and axe. The `comparison` mode captures the shorter list at 390,
1024, and 1440 px; `headers` writes every page header's height and control rows at 1024 and 1440 px
(JSON only); `checks` runs the few assertions. Without `CONSOLE_REVIEW` the file is not loaded, so the
CI layout gate never runs it. Set `CONSOLE_REVIEW_PHASE` to name each comparison run.
`CONSOLE_REVIEW_BATCH=1` reuses a browser page across each tenant or admin group.

Captures and matching measurement JSON go to `review-evidence/` by default. Set
`CONSOLE_REVIEW_DIR` to use another directory. Set `CONSOLE_REVIEW_PREVIEW=1` to capture
the output of `npm run build` on Vite preview. For a targeted rerun, pass Playwright a
`--grep` expression matching the route, state, width, theme, and language in the test title.
