# Tierlist.fm

A self-hosted web app that turns a user's own YouTube playlists into tier lists. You log
in with Google; playlists whose names follow your naming template (`{category} {tier}`
by default, e.g. `Rap S` ... `Rap D`, plus an unranked `Rap TODO`) are grouped into one
tier board per category. You rank by dragging songs between tiers or by head-to-head
**duels** (a backend ranking engine suggests tier moves you approve), listen with a
global YouTube-Music-style player, and push the changes back to the real playlists -
YouTube stays the source of truth. Built first for its maintainer (the user), open
source for anyone who self-hosts it; every Google account on an instance sees only its
own data.

## Read this first

This file is the entry point: stack, rules and conventions for changing the code. The
rest lives in linked docs - read the one that matches the task before starting.

| Doc | What's in it | Read it when |
|---|---|---|
| [`PRODUCT.md`](PRODUCT.md) | Positioning ("the tier list is the moat"), users, principles, brand | Any product/UX/design decision; it's also the design skill's product brief |
| [`docs/requirements.md`](docs/requirements.md) | Every business requirement with its why, the user's explicit product calls, removed features, **open questions** | Before adding/changing behaviour, or when unsure whether something was decided |
| [`docs/features.md`](docs/features.md) | Every user-facing feature and shortcut, page by page - the no-regression checklist | Before touching any page; update it with every user-facing change |
| [`docs/architecture.md`](docs/architecture.md) | System diagram, repo map, main flows (login, board load, push, duels, settings), HTTP API + quota costs, data model | Before backend/API/schema work or anything crossing frontend and backend |
| [`docs/status.md`](docs/status.md) | Current state, engineering backlog (library swaps, CSS), recently done | Picking up work, or when something lands (tick it there) |
| [`docs/qa-pass.md`](docs/qa-pass.md) | The QA pass over every existing feature (done and deployed 2026-10-23): per-area checklist, follow-ups, **open questions it raised** | Before touching an area it covered, or when one of its questions is answered |
| [`README.md`](README.md) | Public pitch, self-host steps, reverse proxy / sub-path, backups, dev setup, troubleshooting | Deploy/self-host/config questions; keep it in step with features |
| [`CONTRIBUTING.md`](CONTRIBUTING.md) | Branching, commit style, releases (for outside contributors) | Git questions (the maintainer's exact flow is under Housekeeping below) |

## Everyday commands

```bash
cd frontend && npm test && npx oxlint     # frontend tests + lint
cd frontend && npm run dev                # Vite dev server (proxies /api to localhost:48123)
cd backend && mvn verify                  # backend unit + Testcontainers ITs + 80% coverage gate (needs Docker)
docker compose -f docker-compose.dev.yml up   # live-reload stack
go -C tools run ./deploy [frontend]       # the only way to ship: all tests, build, backup, Compose, served-bundle check
go -C backup test ./...                   # tests of the backup program
go -C tools test ./...                    # tests of the deploy command
docker compose exec backup backup create|list|verify|restore    # database backup / restore (README)
```

No shell scripts (the owner's call): tooling is Go in `tools/`, or one documented command.
The backup program is Go too, its own module in `backup/`, built into the backup image.

## Stack

- **Frontend**: React 19 + Vite 8, in `frontend/` - plain JavaScript/JSX (no
  TypeScript), linted with oxlint. Major versions: Mantine 9, React Router 7, Redux
  Toolkit 2, TanStack Query 5.
  - **Mantine** (`@mantine/core`, `@mantine/hooks`, `@mantine/spotlight`) is the UI
    component library - this is the final choice after trying MUI (rejected up front,
    too Material-flavored), then Tailwind+shadcn/ui (rejected, shadcn is copied-in
    scaffold code not a real dependency), then Tailwind+Radix UI (rejected in favor of a
    single full component library rather than utility CSS + headless primitives). Use
    Mantine's own components (`Tabs`, `Modal`, `Select`, etc.) for anything new/touched
    instead of hand-rolling equivalents.
  - **Every color is a variable, defined in exactly one place: `src/themes.js`.** It
    holds the `THEMES` (3 dark + 3 light chromes), `ACCENTS` (8 most popular, usable with any theme; most reuse Mantine's own default palettes),
    `TIER_PALETTES` (3), `MEDIA` (colors drawn over art/video) and `DEMO_ART`. The user
    picks theme/accent/tier palette in Settings -> Appearance (`appearanceSlice`,
    persisted per account in Postgres - see the Database bullet). `buildAppearance()` turns the choice into CSS variables
    on `<html>` (`--bg`, `--editor` (the page card, also Mantine's body color) and the `--chrome*` shell tokens (`--chrome`, `--chrome-border`, `--chrome-fg-muted`, `--chrome-hover`, `--chrome-selected`, `--chrome-input*` - derived from the theme by VS Code's Dark/Light Modern ratios, see the comment in `buildAppearance`), `--surface*`, `--border*`, `--text*`, `--accent*`, `--shadow`,
    `--overlay`, `--tier-s..d` + `--tier-todo`, `--tier-ink`, `--media-*`) plus the Mantine theme;
    `AppearanceRoot.jsx` wraps `MantineProvider` and re-applies both live.
    `cssVariablesResolver` points Mantine's own color variables at ours and
    `variantColorResolver` picks readable text on filled accent/tier colors - so there
    is one set of color variables, and Mantine reads it.
  - **Never hard-code a color** in a component or `App.css` - use `var(--token)`,
    `TIER_COLORS` / `TIER_INK` (which are themselves `var(--tier-*)`), or Mantine color
    props (`c="dimmed"`, `color="gray"` - never `dark.N`, which breaks light themes).
    A genuinely new color means a new token in `themes.js` (+ its fallback in
    `index.css :root`), not a literal. SVG icon props (`fill`/`color`) can't read CSS
    variables - use `currentColor` and set `color` via `style`.
  - `src/index.css :root` only holds *fallback* values for those tokens (the default
    Graphite theme, for the instant before `themes.js` runs) plus font/radius tokens;
    the pre-Mantine hand-written `App.css` reads the same variables. Don't add new hand-written CSS classes
    there for anything a Mantine component could do instead; convert an existing class
    to Mantine opportunistically when already touching that component, but there's no
    standing task to rewrite all of `App.css` at once.
  - The command palette (`CommandPalette.jsx`) is Mantine's `Spotlight` - it owns its
    own Cmd/Ctrl+K shortcut and open/close state internally (via the `spotlight` object
    from `@mantine/spotlight`), so don't reintroduce a manual keydown listener or Redux
    state for "is the palette open."
  - **Redux Toolkit** (`@reduxjs/toolkit` + `react-redux`) for *client* state only, in
    `frontend/src/store/` (`authSlice` mirrors login/playlists, `viewSlice`,
    `tiersSlice` - the local editable draft over the open board's data -, `draftsSlice` -
    every other board's kept draft - and `focusSlice`).
    Cross-slice derived values (pending moves, duel pools, focus navigation sequence,
    etc.) are memoized selectors in `store/selectors.js`, not component-level `useMemo`.
  - **TanStack Query** (`@tanstack/react-query`) is the primary data-fetching layer for
    *server* state - all API reads/writes go through hooks in `frontend/src/api/queries.js`
    (`usePlaylistsQuery`, `useTierBoardQueries`,
    `useTierSyncMutation`, ...), never a raw `fetch`/`axios` call inline in a component.
    **axios** (`frontend/src/api/client.js`'s `api` instance) is the HTTP transport
    underneath it, not a separate calling convention - nothing outside `src/api/` should
    import axios directly. Playlists/login state is mirrored from its query result into
    `authSlice` via a `useEffect` (selectors elsewhere in the app read Redux, not the
    query cache, to avoid rewriting them) - see `App.jsx`'s top-level `App()` component
    and the `useLoadTierBoard` hook for the pattern.
    **Board cache (persistence):** `api/QueryProvider.jsx` is TanStack Query's
    `PersistQueryClientProvider` with `@tanstack/query-async-storage-persister` over
    `idb-keyval` (IndexedDB) - no hand-rolled IndexedDB code. `api/boardCache.js` owns
    the rules: `shouldDehydrateQuery` persists **only** `playlists`, `playlist-items`
    and `cache-owner` (keys in `api/queryKeys.js`) - big boards open instantly, since
    YouTube's playlist-items reads are slow. Never persisted: mutations, settings (the
    account's row wins), duel analysis/sessions (Postgres, must be fresh), auth status.
    `buster` = `BOARD_CACHE_SCHEMA` (bump it when cached data's shape changes), `maxAge`
    7 days, those queries' `gcTime` >= maxAge (`configureBoardCache`). It belongs to
    one account: `/api/auth/status` returns `userId`, and `useAuthStatusQuery`'s
    queryFn calls `claimBoardCache` *before resolving*, dropping every cached read if
    the owner differs (or is unknown); logout calls `clearBoardCache`. Restored data
    predates `SESSION_START`, so the `staleTime` function (`staleUnlessFromCache`,
    `api/queryClient.js`) makes only it stale -> shown at once, refetched in the
    background; data fetched this session stays `Infinity` (quota). A board loaded
    from such data sets `tiersSlice.awaitingRefresh`; `landBoardRefresh`
    (`tierActions`) applies the fresh copy **once** - plainly when nothing was
    edited, else as a re-base of the draft over it (`loadBoard({ rebase })`, see
    Drafts below), but never after something was written from the board since it
    loaded (`tiersSlice.wroteSinceLoad`) or mid-push - and never a later refetch,
    which can lag behind a sync (except one asked for by another tab's write,
    `awaitingRefresh.after`). A failed refresh keeps the board with a
    quiet notice (`refreshError`). No IndexedDB -> plain `QueryClientProvider`.
    **A push never sends an item id older than the last push to its playlist**
    (`src/syncCache.js`): after a push, `recordPush` cancels in-flight reads of
    the touched playlists and *patches* their cached items (deleted ids out,
    inserted items in, under the backend's `newItemId` - never a placeholder)
    - never an invalidate-and-refetch, whose lagging answer used to put deleted
    ids back in the cache (and IndexedDB) as fresh data, so a later drag
    inserted a copy and failed to delete: "some failed" plus a duplicate. The
    same is written to a session ledger (`api/pushLedger.js`) that **every**
    playlist read is reconciled with (`playlistItemsQuery`'s queryFn): deleted
    ids dropped, inserts the read hasn't caught up with kept. A failed row or
    an insert with no id known marks only that row's playlists invalidated
    (`refetchType: 'none'`). Before a push, `preparePush` re-reads every
    playlist whose ids it would send that isn't known good (restored and not
    yet refreshed, invalidated, mid-fetch), re-points stale ids by videoId
    **per playlist** (`store/itemIds.js` `itemIdsRebased`: draft, baseline,
    undo/redo, staged transfers, sync failures), and settles changes whose item
    is gone: delete-only ones and moves already in their target are applied as
    done, the rest stay staged with "This song is no longer in that playlist on
    YouTube". A read that fails stops the push. Other tabs of the browser
    write too: every playlist write (`recordPush`, Add songs' add / remove)
    is announced over a BroadcastChannel (`api/pushBroadcast.js`), and each
    other tab marks those playlists invalidated, so its next push re-reads
    them instead of sending ids that tab already deleted. Push status resets per run
    (`syncStatus.js`).
    `useTierBoardQueries` waits on `isPending` (not `isLoading`): during restore
    nothing fetches, and `isLoading` "loaded" empty tiers.
    **Drafts (unpushed changes belong to their board - the user's call,
    2026-10-23):** `tiersSlice` is the open board only; `loadBoard` *parks* the
    board being left in `draftsSlice.boards[category]` (`packBoard`: draft,
    baseline, hidden copies, undo/redo) and, opening a board with a kept draft
    that has edits (`selectors.boardHasEdits`: undo steps, user changes, a
    half-done move's leftover delete), lays it over the fresh load
    (`tiersSlice.draftRestored`: per-playlist id re-point with `itemIdChanges`,
    gone copies out of draft + history, new YouTube copies in, hidden copies
    kept hidden, live transfers respected); a user change that no longer
    applies is dropped with a note (`tierActions.restoreDraft` ->
    `draftsSlice.notes`, shown by `BoardDraftNotes`). The same re-base runs when
    a naming change changes the open board's playlists
    (`tiersSlice.loadedPlaylists`) and when another tab writes to them
    (`useOtherTabWrites` callback). **A kept board is still live:**
    `store/boardScope.js` `boardScope(category)` / `inBoard(category, thunk)`
    give any thunk or push a `{ dispatch, getState }` where `state.tiers` *is*
    that board (tiersSlice actions go to `draftsSlice.draftEdited`, which runs
    the tiersSlice reducer on it; push status / failures stay global) - so
    `moveWithFeedback(moves, { category })` rates the playing song on its own
    board from any page, Add songs files into a kept board, and App's
    `pushAll` pushes each board planned from its own draft (open board first,
    with the transfers) through the same chain, `preparePush` and
    `recordPush`. Never write a new reducer that assumes the open board is
    the only board with changes: read `selectBoardsChanges` (per board,
    user `changes` apart from auto `dedupes`) for anything global. **Kept
    across reloads, per account:** `api/draftStore.js` (idb-keyval, own
    store; `{ owner, schema: DRAFTS_SCHEMA, boards }`, last 20 undo steps)
    written by `useDraftPersistence` (debounced, flushed on pagehide) from
    `draftsToSave` (kept boards with edits + the open one); read before any
    board loads (`drafts.hydrated` gates `useLoadTierBoard`); another or
    unknown account's copy is dropped; logout clears it (`clearDrafts`,
    `draftsCleared`). A board with unpushed changes is counted as its draft
    away from it (`selectShownTierGroups` for the side panel and Home cards,
    `UnpushedDot`).
  - **React Hook Form** (`react-hook-form`) - used where a real form with cross-field
    validation exists: Settings -> Duels' tier ranges (`DuelSettings.jsx`, a resolver over
    `duel/tierRanges.js` `validateMinimums`, Mantine `NumberInput` via `Controller`,
    `useWatch` - not `watch()`, which the React Compiler lint flags). Elsewhere
    (filter/search/simple settings) plain controlled inputs; don't force it in.
  - **Shell spacing is one standard: `src/layout/spacing.js`** (Mantine spacing
    keys - `SHELL_Y` top/bottom of every shell column, `SIDEBAR_X`/`CANVAS_X`/
    `RAIL_X` sides, `PART_GAP` the 8px gap around the page card). Resizable
    edges are `layout/Sash.jsx` (react-resizable-panels `Separator` + grip). Sidebar, canvas and rail pass these to Mantine `p*` props;
    layout maths reads them via `spacingPx()`. Don't hand-pick a padding number
    for a shell column - change the token.
  - **Spacing and type are scales, never raw px** (the user's call: "variable the
    thing", VS Code density). Every margin/padding/gap is a key of `themes.js`
    `SPACING` (`5xs` 2 · `4xs` 4 · `3xs` 6 · `2xs` 8 · `xs` 10 · `sm` 12 · `md` 16
    · `lg` 20 · `xl` 32 · `2xl` 40 · `3xl` 48 · `4xl` 64 · `5xl` 80) and every font
    size a key of `FONT_SIZES` (`2xs` 10 · `xs` 11 · `sm` 12 · `md` 13 body · `lg`
    14 · `xl` 16 · `2xl` 20 · `3xl` 26 · `4xl` 32); both are in the Mantine theme,
    so props take the key (`gap="2xs"`, `fz="sm"`) and CSS reads
    `var(--mantine-spacing-*)` / `var(--mantine-font-size-*)`. `<Title>` takes its
    size from `HEADING_SIZES` (h1 page title 26, h2 section 16) - no `fz` on it.
    Default Button/Input height is 30px (`CONTROL`); don't use `size="lg"` for
    ordinary page actions. A new value means a new key, not a literal. Exempt:
    intrinsic sizes (icon `size`, tile/thumbnail `w`/`h`), sizes derived from the
    tile size, and geometry (centering offsets, hairlines).
  - **One button system** (the user's call: "fix CSS, buttons and UIs" - three
    looks side by side read as foreign). Four kinds, plain Mantine props:
    **primary** = Mantine's default (filled accent), at most one per view;
    **secondary** = `variant="default"`; **quiet** = `variant="subtle"
    color="gray"` (Reset, Add missing tiers, low-weight links); **danger** =
    `variant="light" color="red"`. No accent `variant="light"` buttons and no
    `color="dark"`. **Order: lightest first, the primary last (rightmost)** -
    page actions go in `PageHeader`'s `actions` slot, pairs read Keep / Move,
    Cancel / Create, Reset / Save. Size: the default (30px) for page and dialog
    actions, `compact-sm` inside cards, alerts, toasts and dense rows. Gray
    light/subtle tints are a `--text` wash (`cssVariablesResolver`) - Mantine's
    own `darken(shade 9)` made them black in dark themes.
  - **Every page header is `components/PageHeader.jsx`** (the user's call: spacing
    "coherent across pages"): eyebrow-or-crumb slot, optional badge, the h1 title,
    meta line, actions top-aligned with the title - so titles and first content line
    up page to page. Under it and between a page's sections: `SECTION_GAP`
    (`layout/spacing.js`). Pages are full width (duel pages too: `Container fluid`),
    never their own centred max-width column.
  - **Right-click menus are `mantine-contextmenu`** (`ContextMenuProvider` in
    `AppearanceRoot`, `useContextMenu()`), chosen over react-contexify / Radix
    because it's built on Mantine and follows the theme. The song menu's items
    are defined once as data in `src/songMenu.jsx` (`songMenuGroups`) and drawn
    by both the `...` button (`MoveMenu`, Mantine `Menu`) and right-click
    (`useSongContextMenu`) - add a song action there, never in one of them.
  - `lucide-react` is available for icons - prefer it over new unicode/emoji glyphs
    where a component is otherwise being touched.
  - **Mantine's `Skeleton`** for loading placeholders (tier board thumbnails, playlist
    cards) - don't hand-roll a shimmer div/CSS animation for a new loading state, use
    `<Skeleton>` and only add layout-sizing CSS (width/aspect-ratio) it has no prop for.
  - **`@bprogress/react`** (`ProgressProvider` mounted once in `main.jsx`, `useProgress()`
    elsewhere) drives the slim top-of-page progress bar. It's manually driven
    (`start()`/`stop()`), not the router-integrated mode, since what it currently tracks
    is `useLoadTierBoard`'s own loading state, not raw route navigation - wire new pages'
    async loads into it the same way rather than adding a second, differently-styled
    loading indicator.
- **Backend**: Spring Boot 3.3 (Java 21, Maven), in `backend/`. Session-based Google OAuth2
  login; talks to the YouTube Data API v3 directly (no separate token DB).
- **Database**: **Postgres 17** (the `db` compose service, data in the `pgdata`
  volume), accessed via **Spring Data JPA**, schema owned by **Flyway**
  (`backend/src/main/resources/db/migration/V*__*.sql`; Hibernate is `ddl-auto:
  validate` only). **Proper typed schemas, no JSON/`jsonb` blob columns, and every
  closed option set is a native Postgres `ENUM`, never a free VARCHAR** (the user's
  explicit calls). **`V1` is applied on the live database with real data**: never
  edit an applied migration (Flyway's checksum check fails the boot) and never
  reset the volume - a schema change is a new `V<n>__*.sql`. Back up first
  (`docker compose exec backup backup create`).
  Every table and what it holds: `docs/architecture.md` "Data model". Gotchas:
  `todo_list_link` and `activity_bar_item` are `@ElementCollection`s of the settings
  row, excluded from Hibernate's auto-versioning (it bumped the version on insert), so
  `SettingsService` force-increments the version when they change; the activity order
  is `appearance.activityOrder` on the wire (frontend ids; missing/partial -> completed
  in default order, duplicates/unknown -> 400; frontend `activityOrder.js` +
  `appearanceSlice` `setActivityOrder` / `selectActivityOrder`). The V3 duel tier
  borders' CHECKs (all four minimums or none, required for CUSTOM, strictly
  descending, 0-1000) are mirrored by the embeddable `DuelSettings` and
  `SettingsDto.DuelsDto` - keep the three in step; the setting is global per account,
  not per board. Backend package
  `fm.tierlist.settings`, layered and SOLID:
  - enums `Theme`/`Accent`/`TierPalette`: constant name = Postgres
    enum label (Hibernate `@JdbcTypeCode(SqlTypes.NAMED_ENUM)` + `columnDefinition`
    naming the type so `validate` matches), `@JsonValue key()` = the frontend's id
    (`tokyo`, `vivid`) - the API speaks frontend keys, the DB its labels;
  - `@Embeddable` records `Appearance`/`Naming` (same grouping as the Redux
    slices) inside the `UserSettings` entity; `SettingsDto` is the separate wire
    contract with `from()`/`toX()` conversions (the DTO depends on the domain, never
    the reverse); unknown JSON properties are ignored (Boot's Jackson default), so
    an older tab still sending the retired `prefs` group saves fine;
  - `@NamingTemplate` is a Bean Validation constraint mirroring `naming.js`
    `validateTemplate` - keep the two grammars in step;
  - `SettingsController` (thin, HTTP only) -> `SettingsService` (transactions, rules)
    -> `UserSettingsRepository`;
  - **conditional writes** (RFC 9110): the row's `@Version` is its `ETag`; a PUT must
    send `If-Match: "<version>"` or `If-None-Match: *` (first save) - the sealed
    `WritePrecondition` - else 428; stale -> 412 (`SettingsConflictException`, also
    for lost `@Version`/insert races via `SettingsExceptionHandler`). Errors are
    RFC 9457 ProblemDetail (`spring.mvc.problemdetails.enabled`).
  Adding a setting: column (or enum type + column) in the migration, field in the
  right embeddable + `SettingsDto`, one entry in the frontend's
  `api/settingsMapping.js` `SCHEMA`. Adding an *option* (new theme etc.): enum label
  in the migration, Java constant, and the frontend catalogue entry - the three
  must match or the API rejects it (400).
  Frontend side: `api/useSettingsSync.js` (called in `App()`) loads the row into the
  `appearance`/`naming` slices via the `settingsLoaded` action, uploads this
  browser's settings when the account has no row yet, PUTs changes (debounced, one
  in flight) and on 412 refetches and `rebase()`s (three-way merge: this browser's
  edits on top of the newer row). localStorage (`settings.js`) is only a boot cache
  so the theme applies before first paint - the account's row wins.
- **Per-device UI prefs vs account prefs.** Account prefs (theme/accent/tier
  palette, naming, to-do links, activity order, duel tier borders) live in Postgres (`user_settings`);
  `settings.js` `SETTINGS` is only their boot cache - never duplicate one as a
  device pref. Per-device UI state (side panel shut/view, player volume/mute and
  repeat, duel session length, Add songs' last board) lives only in this browser's
  localStorage, declared once in `settings.js` `DEVICE_UI` (`{ key, fallback,
  parse }`; synchronous, guarded, invalid -> default); the side panel's width is
  react-resizable-panels' `useDefaultLayout` through `layoutStorage`. Adding one:
  a `DEVICE_UI` entry, then `useDevicePref(name)` for component state, or for Redux
  state `readDevicePref(name)` in the slice's (function) initial state + one
  `DEVICE_PREF_SOURCES` line in `store/store.js`. Never call `localStorage` or
  Mantine's `useLocalStorage` directly elsewhere. Don't persist search text,
  selections, modals, the queue or server data. Boot runs `cleanStorage()`: a key
  a feature stops reading goes on `RETIRED_KEYS`.
- **Duels: the algorithm lives only in the backend, in `fm.tierlist.duel.engine`**
  (the user's call: "the algorithm logic should be in our backend", its own package).
  Plain Java - no Spring/JPA/HTTP imports there - built from swappable parts (Strategy
  pattern) behind the `DuelEngine` facade (`DuelEngine.builder()`): `RatingModel`
  (`WengLinBradleyTerry`, OpenSkill's model implemented from the paper - no
  third-party rating lib), `Refitter` (`DavidsonBradleyTerryRefit`, run over the
  whole log on every analysis), `PriorPolicy` (`TierPriorPolicy`: a song starts from
  the tier it's in), `TierModel` (`OrdinalProbitTierModel`, Commons Math - learned
  borders; or `FixedCutpointsTierModel` - the user's own ranges from Settings -> Duels as
  fixed cutpoints, only the noise term still learned; `DuelService.engineFor(user)` picks
  it per request via `DuelEngine.withTierModel`),
  `pairing.PairingStrategy` per `Focus` (registry `PairingStrategies`; the focuses
  are `SMART_MIX`, `BORDERLINES` - the "One song" and "Place TODO" modes were
  removed, the user's calls), and
  `policy.SuggestionPolicy`, a composite of `SuggestionRule`s (the 85% / 4 duels /
  2 border opponents gate, Keep hysteresis, locks). Tunables: `EngineConfig`. **The score users see is the
  engine's mu x 10** (`ScoreScale` backend, `duelText.score()` frontend - keep in step);
  user-typed ranges are on that scale, `ScoreScale.borderBelow(min)` = (min - 0.5) / 10 so
  "shown score >= min" is exactly "above the border". The duel
  log is the source of truth (event sourcing): scores are always rebuilt from priors +
  log, never stored. `fm.tierlist.duel` is the layered rest: entities/repositories on
  the `duel_session`, `duel`, `duel_skip`, `duel_prior`, `duel_decision`, `duel_lock`
  tables (V1), `DuelService` (history in, engine, results out), `DuelController`
  (endpoints in `docs/architecture.md`; **the board name is the `?board=` query
  parameter, never a path segment** - names with `/`, `%`, `;`, `\` were refused
  there; reads are POSTs carrying the browser's board layout, staged edits included). The frontend's duel screens (`components/duel/`) only show
  what the API returns - add ranking logic to the engine, never to the frontend.
  **A suggested Move pushes at once** (the user's call: "move should mean literal
  move"): `useDuelBoard.accept` stages it through `tierActions` then calls the
  Layout's `pushSongs(category, videoIds)` - App's `syncChanges` with `videoIds`,
  which pushes only those songs' moves (`syncPlan.songMoves`) and leaves other
  staged edits for the bar. Pushes are chained (one at a time, each planned from
  the store when it starts), so overlapping pushes never re-send a move.
  Every duel/user datum lives in Postgres (the user's call), not localStorage.
  **To-do songs are never part of duels; the user places them** (the user's call:
  "for the entire duel concept the todo song will not be there"). `DuelEngine.analyze`
  leaves `BoardLayout.toDo()` out entirely - no prior, score, pairing, opponent,
  certainty/fence count, suggestion, leaning or tier order - and drops old duels
  involving a song now in to-do; `SuggestionPolicy.userPlacesIt` states the same
  rule. The frontend still sends the to-do list in the layout so the backend knows
  what to leave out. Verdicts with a to-do song and decisions from TODO are 400.
  **Retired schema bits, drop at the next schema reset:** V1 still has the
  `ONE_SONG` and `PLACE_TODO` labels in the `duel_focus` enum (`Focus.PLACE_TODO`
  is kept as a `@Deprecated` constant so old sessions still load; an open one plays
  as Smart mix, a new one is refused with 400), the nullable `duel_session.song_id`
  column and its `session_song_for_one_song` CHECK. They're harmless (nothing
  writes them; `DuelSession` no longer maps `song_id`), and V1 is applied on the
  live DB, so they're left in place rather than editing the migration.
- **Backend tests**: `mvn verify` - unit tests (`*Test`, surefire) plus
  Testcontainers integration tests (`*IT`, failsafe) against a real `postgres:17-alpine`
  (needs Docker; `testcontainers.version` is pinned in `pom.xml` because Boot 3.3's
  is too old for current Docker engines). New persistence/API behaviour gets an IT,
  not a mock. The Docker image build skips tests.
- **Frontend tests**: `npm test` in `frontend/` (Vitest + Testing Library, jsdom;
  `vitest.config.js`, test files next to their module as `*.test.js(x)`). Pure logic
  lives in plain modules so it can be tested without React - e.g. the board rename
  plan is `src/boardRename.js`, the component only calls it. A bug fix comes with a
  test that fails without it.
  **Sync changes get an end-to-end test**: `src/sync.e2e.test.jsx` (scenarios) and
  `src/sync.fuzz.test.jsx` (seeded random sessions, `SYNC_FUZZ_RUNS`/`SYNC_FUZZ_OPS`
  to scale up) run the real App over a fake YouTube (`src/test/fakeYoutube.js`,
  installed as the `api` axios adapter; tier-sync mirrors `PlaylistController`)
  and check after every push that YouTube holds what the boards showed
  (`src/test/syncInvariants.js`). Drive edits through `src/test/syncHarness.jsx`.
- **Tests gate every deploy (the user's explicit call).** Deploy only via
  `go -C tools run ./deploy` (all tests + build, backup, then Compose, then checks the served
  bundle) - `go -C tools run ./deploy frontend` for a frontend-only redeploy that keeps
  the login. Never run `docker compose up --build` by hand to ship a change, and
  never report a fix as live if it failed. No CI pipeline (the user's
  call) - the tests run locally. The backend must keep >= 80% line coverage
  (JaCoCo, enforced by `mvn verify`).
- **Deploy**: Docker Compose. `docker-compose.yml` (prod-style multi-stage builds, what
  self-hosters run) and `docker-compose.dev.yml` (dev only, volume-mounted, backend port
  published). **Self-hosting native**: `.env.example` is the one documented config
  surface and every compose value is `${VAR:-default}` (`TIERLIST_URL`, `TIERLIST_PORT`,
  `DB_*`, `DB_DATA_LOCATION`, `BACKUP_LOCATION`, `PUID`/`PGID`, `TZ`); old names
  (`FRONTEND_URL`, `FRONTEND_PORT`, `POSTGRES_*`, `BACKUP_UID/GID`) stay as fallbacks.
  Same origin: only the frontend publishes a port; its nginx proxies `/api/`, `/oauth2/`
  and `/login/oauth2/` to the backend (Vite's `server.proxy` does the same under `npm run
  dev`), so the image has no URL baked in and Google's redirect URI is
  `<TIERLIST_URL>/login/oauth2/code/google`. **Optional sub-path** (`TIERLIST_BASE_PATH`,
  e.g. `/tierlist.fm`, empty by default): the one thing baked into the frontend image
  (build arg `BASE_PATH` -> Vite `base`), so every browser URL goes through
  `import.meta.env.BASE_URL` (`api/client.js` `BASE_PATH`/`API_BASE`, the router's
  `basename`, the PWA manifest) - never a bare `/api`-style URL outside the axios
  instance. The proxy in front strips the prefix and sends `X-Forwarded-Prefix`, which
  the backend's forwarded-header handling puts back on its redirects; the backend
  also gets the variable to scope the session cookie to it, and allows only
  `TIERLIST_URL`'s origin for CORS. The backend trusts forwarded headers
  (`server.forward-headers-strategy: framework`) to build it behind proxies/HTTPS.
  Never add homelab/proxy-specific config (Traefik labels, external networks) here. Rebuilding either container clears
  the backend's in-memory session, so you'll need to log in again after a redeploy.
- **Backups** follow hl's backup contract v1 (`docs/backup-contract.md` in
  DeM-Conve/project__hl; the four self-hosted apps and `hl` drive them the same way -
  keep it that way). The database is the whole state (no user files), so a backup is one
  archive `tierlist.fm-[<tag>-]YYYYmmdd-HHMMSS.tar.gz` (app slug `tierlist.fm`) holding
  `backup-info.txt` (format=1, app, app_version, created, db, Flyway schema_version, tag,
  `sha256.db.sql`) and `db.sql` (plain `pg_dump --no-owner --no-privileges`). The `backup`
  Compose service is the app's own image (`backup/`: postgres:17-alpine + supercronic
  + a Go program, standard library only, that runs `pg_dump` / `psql`;
  labels `backup.contract: "1"`, `backup.stop: "backend"`) whose `backup` command does
  `create [--tag]`, `list`, `verify` (checksums + load into `<db>_verify`, per-table row
  check against the COPY blocks), `restore <name|latest>` (load into `<db>_restoring`,
  `pre-restore` safety backup, rename the live db aside, swap, re-check, roll back with
  exit 4) and `run` (supercronic on `BACKUP_SCHEDULE`, `@hourly`). **Retention (the user's
  rule)** runs after every new backup (scheduled, `create`, the deploy's, a successful
  restore's safety backup): at most `BACKUP_KEEP_LAST` (3) archives in all, tagged and
  `pre-restore` ones included - the 2 newest plus the one with the most user data (biggest
  `db.sql` among those with accounts), or the 3rd newest if that is one of the 2. Never
  deleted: the archive just created, the one with the most user data (whatever
  `BACKUP_KEEP_LAST`), the one just restored (counted in the 3),
  unreadable archives (warned about, not counted) and files that don't match the archive name. A refused
  delete only warns: the backup still succeeds. Opt-in
  `BACKUP_KEEP_HOURS/DAYS/WEEKS/MONTHS` (0) only keep more. Old backups (`tierlistfm-*.sql.gz`, the retired
  postgres-backup-local `last/ daily/ weekly/ monthly/yt-*.sql.gz`) list and restore as
  format 0. There are no wrapper scripts: `hl backup` / `hl restore` (contract section 5), or
  `docker compose exec backup backup create|restore <name|latest>` with `backup.stop`
  (`backend`) stopped around a restore. `tools/deploy` (Go) honours `COMPOSE_PROJECT_NAME`
  (old: `TIERLISTFM_PROJECT`), `COMPOSE_FILE`, `COMPOSE_ENV_FILES`, so a homelab tool's
  project is deployed in place; it builds the backup image and takes a backup before
  deploying when `db` is up (and deploys nothing if that fails), builds with the `BASE_PATH`
  Compose resolves and checks the bundle the new frontend container's own nginx serves
  (works behind a proxy too). `.env` is never in a backup.
  Use these instead of hand-made CSV/pg_dump copies before a schema reset.

- **Speed rules** (the user asked for a fast end-to-end experience): nginx and
  Spring (`server.compression`) both gzip (the browser goes through nginx; Spring's
  covers dev setups that call the backend port directly). Library code is split into long-cached chunks (`vite.config.js`
  `codeSplitting.groups`); pages most visits don't open first (duels, Add songs,
  Settings) are `lazy()` via `App.jsx` `PAGE_LOADERS`, preloaded in idle time -
  a lazy view gets its *own* `Suspense` inside its page, so the page's data load
  never waits on the chunk. Every YouTube read asks for only the fields it uses
  (`fields=`). Batch writes (tier-sync, rename, create) run through
  `YoutubeBatch` (4 at a time, one-at-a-time per playlist written - a tier-sync
  row that sends its optional `fromPlaylistId` locks its source as well as its
  target, `runLocked` - results in input order) with `retryAborted` on YouTube's 409 (deletes, being safe to
  repeat, also retry 5xx/network errors via `retryTransient`; inserts never do -
  a 500'd insert may have landed). Tier-sync's request/result fields are in
  `docs/architecture.md` "HTTP API"; every failed item is logged at WARN. The browser
  must adopt `newItemId` as the song's item id, or its next move re-inserts (a
  duplicate) and deletes a stale id. The sidebar prefetches a
  board when the pointer rests on it (`usePrefetchBoard`, same query as the
  board). Entities with assigned ids that are inserted in bulk implement
  `Persistable` (`DuelPrior`) so `save()` doesn't SELECT per row.

## Conventions / decisions worth knowing

- **Default look: Tokyo Night theme + Blue accent + Vivid tiers**, user-switchable in
  Settings -> Appearance (see the themes.js bullet above). Accents offered by default
  stay outside the tiers' red -> blue ramp so buttons don't read as tiers.
- **No MUI, no Tailwind, no shadcn/ui, no bare Radix.** All considered and explicitly
  rejected in favor of Mantine as a single, final UI library choice - see git history
  around the frontend stack migration for the reasoning behind each.
- **A failed load must say why, never skeleton forever.** YouTube API errors
  come back as ProblemDetail from `YoutubeErrorHandler` with a plain-language
  `detail` (quota -> 429, login expired -> 401, missing YouTube scope
  `insufficientPermissions` -> 403 "log in again and tick the YouTube
  permission", else 502); `errorMessage()` in `api/client.js` reads it. Home
  shows a playlists-load failure as an error card with Log in again / Retry
  (`HomeView` `loadError`). A new page that loads data needs the same.
- **Ranks are positions.** A playlist can hold the same video twice, so a
  row's number is its index (`i + 1`), and list keys include the index -
  never a `videoId -> rank` map, which gave both copies the last one's number.
- **Duplicate videos are auto-resolved, not flagged for the user to decide.** If the same
  video exists in two of a board's real tier playlists, the highest-tier copy is kept and
  every other copy is automatically staged as a pending removal (shows in the "N pending"
  popup as `tier → removed (duplicate)`). The same goes for a video listed more than once
  in *one* tier playlist (the user's call, 2026-10-22): the board shows only the first copy
  (`tiersSlice.duplicateCopies` holds the rest) and every extra copy is staged as a dedupe
  with `keptTier === tier`, deleted by its own playlist-item id on push. No manual dedupe UI.
- **The embedded video player must never be unmounted/remounted just to change its
  layout.** `PlayerDock` renders in `expanded` (full-screen) or `mini` (bottom bar,
  YouTube-Music-style) mode via CSS class changes on the same DOM shape - never via
  conditionally mounting/unmounting the player subtree - so minimizing never
  interrupts playback.
- **The player dock is global and navigation-independent.** It's mounted once in the
  router `Layout` (above `<Outlet/>`), and no route/page effect ever dispatches
  `closeFocus` on mount - only its own "stop" control (and logout) does. Don't
  reintroduce a "close the player when navigating away" call; that defeats the whole
  point of a background-playback mini bar. The one exception is a duel matchup, whose
  own clips are the audio: it *holds* the dock (`focusSlice.holdPlayer` /
  `releasePlayer`) - hidden by CSS (still mounted), paused, keys off, resumed on
  release if it was playing. Every other page uses the dock as the only player: a
  page "Play" hands the song to it (`queueActions.playSongNow`), never a second
  embed. Dock keys work everywhere; a page key wins by `preventDefault` in its
  (document-level) `useHotkeys` handler - the dock skips `e.defaultPrevented`. Also don't derive the *playing* video's
  data from `state.tiers.tierItems` (live, current-board-only) - every `focusSlice`
  queue entry (`history` / `current` / `upcoming`) carries a `{tier, video}` snapshot
  taken when it was queued, and the dock reads the playing song from
  `focus.current` (`selectFocusedVideoData`). This was a real bug, not just
  theoretical: navigating to a different tier board replaces `tierItems`, so a
  selector chain rooted in it loses the still-playing video and the dock silently
  unmounts mid-navigation - the snapshot is what actually makes the dock global.
- **The dock takes real layout space - never overlay it and offset things.** `Layout`
  is a `100dvh` column: a body row (`Sidebar` | scrolling `<main>` canvas | `TierRail`)
  above the mini dock, which sits in normal flow as the last row. Nothing is
  `position: fixed` against the bottom, and nothing measures the dock's height (the old
  `--player-dock-height` variable undercounted and cut the rail off). The canvas, not the
  window, is the scroll container - use `useCanvas()` (`layout/canvas.js`) to measure or
  scroll it. Overlays that must float above the dock (staged-changes bar, mobile drawer)
  are `position: absolute` against the body row.
- **Real Document Picture-in-Picture doesn't work for the YouTube iframe embed** -
  moving it into a separate top-level browsing context makes YouTube's embed treat it
  as an unauthorized origin and refuse to play ("owner has disabled embedding"),
  regardless of the video. `PlayerDock`'s "floating corner" button is a CSS-only
  restyle of the mini bar into a small fixed box in the bottom-right corner (like
  YouTube Music's in-app miniplayer) - nothing is ever moved to another window/
  document. Don't reintroduce `window.documentPictureInPicture`.
- **Routing is React Router** (`react-router-dom`), not hand-rolled History API calls -
  see `App.jsx`. `tiersSlice.loadedCategory` guards `TierBoardPage`/`DuelPage` against
  re-fetching a board that's already loaded when the router remounts the page (e.g.
  returning from a duel) - removing that guard would reload the board on every
  board/duel round-trip. Don't refetch tier-board data on mount without checking
  `loadedCategory` first. (Opening a *different* board parks this one with its
  draft - see Drafts above.)
- **Playlist names follow the user's naming (`src/naming.js`, `namingSlice`) = template
  + tier names.** The product knows exactly two tokens, `{category}` and `{tier}`; any
  other `{word}` in the template is a token *of the user's own*, named by them (e.g. `{my_label}` for
  `[Chill] Rap S`) - free text read from each title into `parsed.fields` and written back
  unchanged, with no meaning to the app. Never build a user's personal convention into
  the product (no built-in or detected token names, no `[G]` examples; `detectNaming` only tries the presets + the user's own current template) - the user's explicit call.
  **Tier ids are `S A B C D` + `TODO`** (`tiers.js`), fixed internal slots that colors
  (`--tier-s..d`), the rail, duels and shortcuts key on. What each is *called* is the
  user's choice: `naming.tierLabels` = the name in playlist names (default `S A B C D` /
  `TODO`; e.g. `T1..TZ` / `(**TODO**)`, matched exactly), `naming.tierDisplayNames` =
  optional "shown as" per tier (null = the name; backend `naming_tier_*_shown`), used
  **everywhere on screen**: render a
  tier's name with `useTierName()` / `tierName()` (`src/tierLabels.js`) or `TierChip`,
  never the raw id. Never hard-code a tier name like `T1`. No legacy/back-compat
  labels (the user's call): no saved tier names -> defaults + first-run detection
  (`detectNaming`, which tries the typed-in names and the `TIER_LABEL_PRESETS`).
  **Settings -> Playlist naming never renames anything** (the user's call): it only
  decides which playlists are tier playlists (a live "Matching playlists" preview +
  Save). `migratingFrom*` (a previous naming still recognised) stays in the state /
  schema but nothing in that page sets it any more.
  Never parse playlist titles with an ad-hoc regex - use `parseTitle`/`renderTitle`,
  and read playlists through `selectTierPlaylists` (template-matching only, each with
  `.parsed`), never `state.auth.playlists` directly in UI: non-matching playlists are
  deliberately invisible everywhere (privacy). Renames/creates go through
  `/api/playlists/rename` / `/api/playlists/create` (per-item results).
- **Every tier edit goes through `src/tierActions.jsx`** (`moveWithFeedback`,
  `applyOrderWithFeedback`, `undoEdit`, `useTierDnd`) - never dispatch
  `moveVideoToTier`/`moveVideos` directly from a component. That's what gives every
  surface the same undo toast, the same Ctrl+Z step (`tiersSlice.undoStack`), and keeps
  the player's `focusedVideo.tier` in sync after a move.
  **An undo/redo snapshot never resurrects or drops a song relative to YouTube**:
  whatever changes a song's *presence* on YouTube (a pushed removal / duplicate
  removal, a pushed transfer's arrival, an Add songs filing or its undo, a transfer
  put back) rebases every snapshot onto it (`tiersSlice` `rebaseHistory`: gone item
  ids out of the draft + every snapshot, a new copy into every older snapshot where
  the next newer board has it), and steps that then change nothing are dropped
  (`applySyncOutcome` closes the edit toast when that happens). A song's *tier* is
  not rebased - undoing a pushed move re-stages the way back, visibly. A new
  reducer that adds or deletes a playlist item must call `rebaseHistory` too.
- **The tier list is the product's moat** (see `PRODUCT.md`): the Tier Rail
  (`TierRail.jsx`) is always on board pages; board pages render inside `BoardShell`
  in `App.jsx`. The staged-changes bar (`PendingChanges`, owns Shift+P) is the
  Layout's, on every page but a duel matchup, and reads its actions through
  `layout/shellActions.js` `useShellActions` (it sits beside the routed page).
- **TODO is a special, unranked tier** (`tiers.js`: `TODO_TIER`, `BOARD_TIERS` =
  `TIER_ORDER` + TODO). Use `BOARD_TIERS` for what a board holds/loads/plays/moves
  between, `TIER_ORDER` for ranking only (duels, dedupe priority, "missing tiers",
  player Shift+digit rating). Triage (`focusSlice.isTriage`) auto-advances in
  `tierActions.moveWithFeedback` when the playing to-do song is rated.
  To-do lists **follow the naming** with the to-do tier's name
  (`tierLabels.TODO`, kept exactly as typed, symbols and all - e.g.
  `(**TODO**)`) in `{tier}`'s place (`todoTitle()`), and the rename job renames
  them too - the user's call: TODO *is* a tier type, just unranked.
  They're matched **literally, like any tier** (the user's call): `parseTitle`
  matches all six names in `{tier}`'s slot, so a to-do list is the template
  with the exact to-do name there - no keyword/fuzzy matching, symbols count.
  `src/todoLists.js` `resolveTodoLists`: an explicit link, else that literal
  name. Explicit links are `naming.todoLinks` (backend `todo_list_link`
  table). `selectTierPlaylists` merges them in with `parsed.tier = 'TODO'`;
  `selectTodoRows` lists every
  candidate (the board's "Add a to-do list" modal uses it; Settings has no to-do
  section - the user removed it). Keep `validateTemplate`/`@NamingTemplate` and
  `validateTierLabels`/`@TierLabel` + `TierLabelsDto.isDistinct` in step.
- **Duel ranking is the backend engine** (`fm.tierlist.duel.engine`, see the Duels
  bullet in the Stack section) - no ranking algorithm and no strategy setting on the
  frontend (the old Settings -> Duels "default strategy" was removed).
- Full feature list: `docs/features.md`. Keep it updated when you add a user-facing
  feature. It doubles as the no-regression checklist (the user asked for this) -
  before redesigning/rewriting any page, check every item listed for it (and the
  "Keyboard shortcuts" section) still works afterwards, and update the entries.

## Pending work

Tracked in [`docs/status.md`](docs/status.md) (no issue tracker is in use): the
remaining swaps of hand-rolled UI code for Mantine / proven libraries (the user,
2026-10-10), the hand-written CSS still in `App.css`, and smaller items. Product-level
open questions are in [`docs/requirements.md`](docs/requirements.md#open-questions),
the QA pass's follow-ups and open questions in [`docs/qa-pass.md`](docs/qa-pass.md) -
ask the user rather than guess. Tick items there as they land.

## Housekeeping

- **Prefer popular, well-tested libraries over hand-written code - the user's standing
  preference.** If a mainstream library (high download count, actively maintained)
  solves the problem, use it rather than writing and debugging it ourselves: installing
  one is preferred over hand-rolling. Examples already in the codebase: `colord` for
  color math (not hex arithmetic), Mantine's
  `Radio.Card`/`ColorSwatch`/`Notifications`/`Spotlight`/`useElementSize`/`useHotkeys`
  instead of custom pickers, toasts, palettes or listeners, Mantine's
  `variantColorResolver`/`cssVariablesResolver` for theming. Only popular libraries -
  no obscure or unmaintained packages. Extensible, quick-to-write code built on those
  beats clever custom code.
- **Library-first, every time, no exceptions.** Before writing a single line of
  hand-rolled CSS or plain-DOM/manual state code, check whether an already-installed
  library does the job: Mantine's own component props (`style`/`styles`, `gap`, `radius`,
  `fit`, etc.) for anything visual, `ThemeIcon`/`Badge`/`Image`/`Kbd` etc. instead of a
  raw styled `<div>`/`<img>`, Redux Toolkit/TanStack Query patterns already established in
  `store/`/`api/` instead of ad hoc `useState`/`fetch`. Only fall back to a plain CSS rule
  in `App.css` when the library genuinely has no prop/component for it (a CSS Grid/flex
  layout shape, a `:hover` pseudo-class, an `@media` breakpoint) - and say so in a comment
  when you do, so it's clear it wasn't just the lazy default. The user has said this
  multiple times; reaching for `className`+`App.css` first, or "as well as" a library
  prop instead of "instead of" it, is the specific mistake to stop making.
- **The repo is public and source-available (BSL 1.1, not open source)** at
  `https://github.com/DeM-Conve/project__tierlist.fm` (the user's explicit
  call: "use proper git strategy from now on for oss repo"). The product is
  **Tierlist.fm** everywhere - `project__yt` was a temporary name and is gone
  from the code; the Compose
  project is pinned to `name: tierlistfm` (containers `tierlistfm-*`, volume
  `tierlistfm_pgdata`). Never commit secrets - `.env` is gitignored, only
  `.env.example` (placeholders) is tracked.
- **Git strategy: trunk-based, every change through a PR** (see
  `CONTRIBUTING.md`). `main` is the only long-lived branch and the GitHub
  default (`dev` was retired 2026-09-24). For every piece of work: branch off
  `main` as `feat/*`, `fix/*`, `docs/*`, `chore/*` or `refactor/*`, commit
  there (Conventional Commits), push, open a PR into `main` with `gh pr
  create` (the template in `.github/` fills the body), then **merge it
  locally, never with GitHub's merge button**: squash the branch to one
  commit (`git reset --soft main && git commit`, message = the PR title, a
  Conventional Commit), `git push --force-with-lease` the branch, then
  fast-forward `main` to it (`git switch main && git merge --ff-only <branch>
  && git push`) - GitHub sees the PR's head land on `main` and marks it
  merged. Then `git push origin --delete <branch>` and delete it locally.
  Why: the merge button authors the commit with the GitHub *profile* name
  (the user's real name) and "GitHub" as committer; the user wants only
  `DeM-Conve` in history (a squash-merge leaked it once and history had to
  be rewritten on 2026-09-24).
  Don't commit straight to `main`. The GitHub
  repo auto-deletes merged branches, and a ruleset ("Protect main") blocks
  force-pushes and deleting `main`. Releases are
  annotated `vX.Y.Z` tags on `main` + `gh release create --generate-notes`
  (SemVer; not tagged yet - ask before cutting the first). Delete local
  topic branches once merged. `gh` lives at `~/.local/bin/gh` (not on the
  default PATH).
- **Nothing personal in the public repo** (the user's explicit call). No real
  name, work email/employer, home-directory paths or personal playlists in
  code, docs, screenshots, commit messages or authorship - only the
  `DeM-Conve` identity and its noreply email. The Java package is
  `fm.tierlist` (renamed through all history on 2026-09-24).
  Machine-local config (`.cursor/`, `.claude/`, `.impeccable/`, `.vscode/`)
  is gitignored - never commit it. Before pushing, scan the diff for these.
- **License: Business Source License 1.1** (`LICENSE`). Licensor DeM-Conve,
  work "Tierlist.fm", Additional Use Grant = free self-hosting for personal,
  non-commercial use (no hosted/managed/paid service, no selling), Change
  Date 2033-01-01, Change License MIT. BSL caps it at 4 years per released
  version, so each version really turns MIT 4 years after release. Don't
  touch the license terms without the user asking; third-party deps are
  MIT/Apache, so adding one with a copyleft or non-commercial license needs
  a check first.
- **`README.md` is the product pitch** (hero screenshot, why, features,
  how it works, self-host steps) for people landing on the public repo.
  Screenshots live in `docs/screenshots/` (`landing.png` is the signed-out
  page, capturable headless: `google-chrome --headless=new --window-size=1600,1000
  --virtual-time-budget=6000 --screenshot=... http://localhost/`); signed-in
  screens need the user's own login, so ask them for those. Keep README's
  feature list in step with `docs/features.md` when a headline feature lands.
- Commit incrementally as you go (the user asked for this explicitly, more than once).
- **Keep the docs true.** A user-facing change updates `docs/features.md` (and README's
  feature list if it's a headline feature); a new user decision goes into
  `docs/requirements.md` (and, if it's a coding rule, here); an API or schema change
  updates `docs/architecture.md`; finished or new backlog items update
  `docs/status.md`. One fact lives in one place - link instead of copying.
- **Never add a `Co-Authored-By: Claude` (or any Claude/Anthropic attribution) line to
  commit messages or PR descriptions.** The user had these stripped from all existing
  history with `git filter-repo` and does not want Claude credited as an author
  anywhere in this repo's git history, going forward.
- After changing code, redeploy with `go -C tools run ./deploy` (or `go -C tools run
  ./deploy frontend`) before saying a fix is live - it runs every test first and refuses to
  deploy on a failure, then verifies the served bundle hash is the one just built
  (this repo has a history of "fixes" that were actually just a stale cached
  bundle).

## Commits

- Author and committer are always `DeM-Conve <154665057+DeM-Conve@users.noreply.github.com>`
  (this repo's local git config). Never commit under any other name or email.
- No `Co-Authored-By:` trailer (no Claude co-author line) and no "Generated with Claude" line in
  commit messages or PR descriptions.
