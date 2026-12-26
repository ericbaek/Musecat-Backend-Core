# Arcade Changelog Rules

## Overview
`arcade_changelog` is the audit trail for arcade mutations.

The important rule is simple:
- only the mutation endpoints listed below create `arcade_changelog` rows
- if an endpoint is not listed, it does not currently write an arcade changelog row

Rows are immutable. API v2 serves arcade timelines through `GET /arcade/changelog`
with active user authentication. `GET /user/changelog` returns only arcade/category
summaries (`id`, `arcade`, `arcade_name`, `changed`) for guests viewing current
accounts. Active authenticated users also receive revision details for rows allowed
by the existing arcade visibility filter. Both variants use private, no-store
caching. Clients must not use
PocketBase collection REST to read or mutate them. A report cites an existing
changelog id and derives the reported editor from the row's server-written `by`
value.

Deployment migrations are not user mutations. The guarded Full game-catalog
cutover does not create a changelog row because it has no authenticated editor.
It retains every old game batch and revision, records exact pre-change rows in
the locked migration-origin collection, creates a complete shadow current
batch, and moves `arcade.game_v2` atomically. It must never attribute that
system normalization to an arbitrary user.

Before that cutover, Full's legacy history import preserves each source
`arcade_game.id` as the matching history-batch ID and imports every source
molecule/atom. This is required because existing game changelog `from`/`to`
values are those legacy molecule IDs and must remain valid rollback targets.

Each row uses these common columns:
- `arcade`: the target arcade id
- `changed`: the arcade part that was modified
- `from`: previous value
- `to`: new value
- `by`: the authenticated user who made the change
- `log`: structured diff payload for the UI and supporter scoring

## API Matrix

| Endpoint | `changed` value | Row count | Log shape | Notes |
| --- | --- | --- | --- | --- |
| `PUT /arcade/basic` | `basic` | one row per request | `basic_diff` | Creates a new `arcade_basic` version and points `arcade.basic` to it. |
| `PUT /arcade/hour` | `hour` | one row per request | `hour_diff` | Replaces the current `arcade_hour` relation. |
| `PUT /arcade/sns` | `sns` | one row per request | `sns_diff` | Replaces the current `arcade_sns` relation. |
| `PUT /arcade/gtk` | `gtk` | one row per request | `gtk_diff` | Replaces the current `arcade_gtk` relation. |
| `PUT /arcade/game` | `game` | one row per request | `game_diff` | Accepts required `add`/`modify`/`remove` arrays, materializes the current immutable state, validates `base_state_id`, creates a new immutable history batch, then moves `arcade.game_v2` to it. Item IDs are persistent `arcade_game_id` IDs. |
| `POST /arcade/game/bulk_version` | `game` | one row per affected arcade | `game_diff` | Administrative version swap for admin/moderator accounts. It uses the normal immutable game-state batch flow. |
| `POST /campaign/check` | `game` when an old target is updated or reverted | one row | `game_diff` | Campaign checks append a report event with location-verification status. `result=updated` uses the normal immutable game-state batch flow; location bypass is available at any level and awards 1 XP for `updated`. A location-verified `still_old` report awards the configured campaign XP once per user and target (unverified reports award no XP) and can revert the latest campaign update for seven days. |
| `PUT /arcade/photo` | `photo` | one row per request | `photo_diff` | Replaces the current `arcade_photo` relation. |
| `PUT /arcade/memo` | `memo` | one row per changed request | `memo_diff` | Creates an immutable Tiptap JSON revision and moves `arcade.memo` for an authenticated user with arcade write access. |
| `POST /arcade/rollback` | the requested part | one row per request | `<part>_diff` | Generic rollback for `basic`, `hour`, `sns`, `gtk`, `game`, `photo`, or `memo`; private draft rollback requires the creator or an admin/moderator. |

The read-only arcade timeline accepts the optional
`changed=basic|game|hour|sns|gtk|photo|memo` filter. The user timeline is available
through `GET /user/changelog?user=...` and accepts the same optional filter. It
uses the same immutable rows, but scopes them by `arcade_changelog.by` and
adds `arcade_name` for profile timelines. Anonymous callers see only rows whose
arcade is public; the authenticated owner may also see their private arcade
rows, and `admin`/`moderator` reviewers may audit all rows. The optional
`changed` filter accepts exactly `basic`, `game`, `hour`, `sns`, `gtk`, or
`photo`, or `memo`. These are the complete current changelog categories in the Core
bootstrap schema and mutation handlers; activity-only values such as `flag`,
`flag_reaction`, `visit`, `achievement`, and `legacy` are not `arcade_changelog.changed`
values and are intentionally excluded. Rows whose arcade aggregate was deleted
are omitted. When the editor has withdrawn, guests and restricted viewers
receive an empty page with zero totals. Active accounts can still review and
report the permitted edits by the original editor ID. The shared withdrawn
display name is never an identifier. Profile masking and private arcade
permissions are unchanged.

When rollback includes `report=true`, its cited prior changelog and the `rollback_report` record are created/validated in the same transaction as the rollback. `POST /arcade/edit_report` is the report-only path and does not change the arcade.

## Log Shape Reference

All changelog rows use the same outer wrapper:

```json
{
  "type": "basic_diff",
  "version": 1,
  "items": []
}
```

The meaning of `type` changes per endpoint:

- `basic_diff`
- `hour_diff`
- `sns_diff`
- `gtk_diff`
- `game_diff`
- `photo_diff`
- `memo_diff`
- `<part>_diff` for rollback rows

### `memo_diff`

Memo rows identify the previous and next immutable `arcade_memo` revision in
`from` and `to`. The API additionally exposes `memo.before` and `memo.after`
document snapshots so clients can render a Tiptap before/after comparison.
An empty document is still a real revision and is never represented as a
delete. A rollback points `arcade.memo` directly at the selected prior
revision and writes another `memo_diff` row, preserving every earlier row.

Both timeline endpoints return `memo.before_status` and `memo.after_status`:
`available` includes an empty document, `absent` means no revision ID, and
`unavailable` means a missing revision or a reference to a different arcade.
An unavailable snapshot must not be displayed as a newly added/deleted memo.

### `PUT /arcade/basic`

Request body may update any of these fields:

- `name`
- `address`
- `direction`
- `nickname`
- `subway_line`
- `location`

Location changes are checked against the authenticated editor's current level:
below level 10 allows 1 km, levels 10-14 allow 5 km, levels 15-29 allow 10 km,
and level 30 or above allows any distance within the arcade's current country.
Rejected moves return `403` with a location-policy `code`.

`items[]` contains one object with:
- `change_type`: `added`, `updated`, or `unchanged`
- `bullets[]`: translated bullet keys for each changed field
- `diff[]`: field-level before/after values

Fields inside each diff item:
- `name`
- `address`
- `direction`
- `nickname`
- `location`
- `subway_line`

### `PUT /arcade/hour`

`items[]` contains one object with:
- `change_type`
- `bullets[]`
- `diff[]`

Fields inside each diff item:
- `Monday`
- `Tuesday`
- `Wednesday`
- `Thursday`
- `Friday`
- `Saturday`
- `Sunday`
- `Note`

This log preserves the difference between `null`, `499`, and `{ start, end }`.

### `PUT /arcade/sns`

`items[]` contains one object per SNS atom. Each item includes:
- `atom_id`
- `prev_id`
- `sns_type`
- `link`
- `name`
- `change_type`
- `bullets[]`
- `diff[]`

Field-level diffs are usually:
- `link`
- `name`

### `PUT /arcade/gtk`

`items[]` contains one object per GTK atom. Each item includes:
- `atom_id`
- `prev_id`
- `gtk_type`
- `change_type`
- `bullets[]`
- `diff[]`

`gtk_type` is server-validated against the GTK catalog, including `ATM`,
`SellFood`, `SeatingArea`, and `SharedEarphones`. These use the normal `bool` and optional `note`
fields and have no special metadata. `SellFood` means food is available for
purchase; `SeatingArea` means the arcade has a place to sit, such as chairs or
sofas behind the games.
`SharedEarphones` records whether the arcade provides shared earphones.
Use the optional `note` for details such as where to find disposable ear tips.

Field-level diffs are usually:
- `bool`
- `note`
- `meta` for `Parking` atoms

### `PUT /arcade/game`

The public request is a Delta payload, not the legacy full `games[]` payload:

```json
{
  "arcade": "arcade_123",
  "base_state_id": "batch_current",
  "add": [],
  "modify": [{
    "id": "arcade_game_123",
    "game": "version_2",
    "cabinet": "cabinet_dx",
    "location": "2F",
    "quantity": 2,
    "price": {"currency": "KRW", "type": "custom", "list": [{"value": 500}], "accept": []},
    "tag": [{"category": "기타", "note": "updated"}]
  }],
  "remove": []
}
```

All three arrays are required. `add` contains complete objects without `id`,
`modify` contains complete replacement objects with an active `id`, and
`remove` contains active `arcade_game_id` strings. A single modify does not
remove any other active game. A stale `base_state_id` returns `409`; clients
should reload the current game state and retry their intended delta. The old
`games[]` request must not be sent to this endpoint.

The server writes one immutable batch and one `game_diff` row for every
successful request. Each item records `before` and `after` snapshots and one of
`added`, `updated`, `unchanged`, or `deleted`. Removed entries are not deleted
from `arcade_game_id`, so historical flags remain attached and are returned as
`orphanFlags` until that entry becomes active again.

The server builds this version 2 diff once from the selected batch. It passes
the durable IDs of added, updated and deleted entries directly to the game XP
policy in the same transaction. Unchanged entries do not count toward XP.
The HTTP response expands the saved records before commit. If the catalog or
flag query fails, the write, its changelog and XP roll back together. A genuine
removal of the final item still returns a successful empty list.

For `PUT /arcade/game`, a `modify` object may omit `price` to preserve the
stored price exactly, including null or legacy values. All other replacement
fields retain their existing requirements. New `add` objects require price;
explicit null price is invalid. A location-only edit does not introduce a
price change in immutable history or `game_diff`.

When an add has a verified cabinet, the server may reuse the newest inactive
entry for the same arcade, canonical series, and cabinet. It orders candidates
by matching history revision `created`, entry `created`, and entry id, all
descending. Empty/unverified cabinets never participate in automatic reuse. Reusing an
entry also reactivates its durable flags. A different cabinet creates a new
entry. Version changes are allowed only within the entry's series.

Optional `remove_reasons` maps IDs in `remove` to `gone`, `wrong` or `other`.
Only the corresponding `deleted` item receives a `reason`. Explicit
`add[].restore_id` reserves an inactive identity from the same arcade and
series, including when the cabinet is unverified. That `added` item has
`restored: true`. Automatic matches skip all reservations regardless of input
order. Prior batches stay immutable and the XP identity stays the same.

New selections must use an active series and active non-alias version.
A known cabinet must belong to that series and have an active compatibility
link. These checks also apply to bulk and campaign destinations. An unchanged
pair may retain archived or aliased references when editing other fields.
Rollback and historical reads preserve the original IDs. Rejected selections
leave the current pointer, immutable rows and XP untouched.

`items[]` contains one object per stable game entry. Each item includes:
- `entry_id`
- `change_type`: `added`, `updated`, `unchanged`, or `deleted`
- `before`: the previous revision snapshot, or `null`
- `after`: the resulting revision snapshot, or `null`

Each non-null revision snapshot contains:

- `version`
- `cabinet`: canonical `game_cabinet` id, or an empty value when unverified
- `location`
- `quantity`
- `price`
- `tag`
- `uncertain`
- `previous_version`

A cabinet change is a normal game-state change and must appear in these
before/after snapshots. State-cloning mutations must preserve the cabinet so a
confirmation, rollback, or bulk version action cannot silently erase cabinet
identity.

The row-level `state_from` and `state_to` values identify the immutable
history batches selected before and after the mutation. This keeps the log
self-contained without any review-only game metadata.

### `POST /arcade/game/bulk_version`

This endpoint uses the normal `game_diff` shape described for `PUT /arcade/game`.
There is one changelog row per affected arcade. Its `state_from` and `state_to`
identify the immutable revision batches, and `items[]` contains entry-level
before/after snapshots. The operation is restricted to `admin`/`moderator`
accounts; it does not award XP. A removed entry or source version mismatch
rejects the entire selection with `400` and leaves no new batches or log rows.

### `PUT /arcade/photo`

`items[]` contains one object per photo atom.

The mutation promotes pending atoms and awards XP only for atoms whose
`public` flag was false before the transaction. Each newly published atom is
worth 4 XP for an automatic photo-campaign target (double the normal 2 XP),
capped over a rolling seven-day window at 20 XP for a campaign target and 10 XP
for another public arcade. Uploading a pending
atom, changing order, removing a gallery member, or re-adding an already
published atom does not award XP. Aggregate pointer, atom promotion, changelog,
and XP ledger updates commit atomically.

Each item includes:
- `atom_id`
- `prev_id`
- `photo`
- `change_type`
- `bullets[]`
- `diff[]`

Photo items are mostly membership changes:
- `added` when the atom is newly attached
- `unchanged` when the atom was already part of the same photo molecule
- `deleted` when an old atom is removed from the molecule

Removal means **removed from the arcade gallery**, not made private. Published
atoms remain immutable and public independently of current gallery membership.
Both timeline endpoints add `photo_assets: [{id, file_url}]` at read time, using
the same authorization as the custom photo-file route. Only referenced atoms
belonging to the row's arcade are eligible; missing atoms or file references, foreign atoms,
and inaccessible atoms are omitted. An empty array is not evidence of deletion.
The frontend uses its authenticated same-origin file proxy for these references.

Presentation uses structured diffs/snapshots as the primary detail. Translation
bullets are a legacy fallback, not an additional copy of each displayed diff.
`unchanged` items may be summarized; an all-unchanged record is distinct from
missing or unreadable historical detail. SNS/GTK deletions may embed the previous
atom in `diff[].from` under `field="deleted"`; clients extract its known fields.

### `POST /arcade/rollback`

New rollback envelopes include `source: "rollback"`. Older envelopes can be
recognized by the `arcade.changelog.rollback.applied` bullet key. Their diff
values are relation IDs, not user-facing field values or photo membership
changes. Display a restore event (and memo snapshots when available). Earlier
changelog rows remain valid immutable evidence; rollback does not invalidate them.

Rollback logs use the same pattern as the target part, but the `items[]` payload is usually a single `rollback_diff` item with:
- `change_type`: `updated`
- `message`: human-readable summary
- `bullets[]`: rollback-specific translation bullets
- `diff[]`: single field-level before/after entry

The `field` inside the diff is the rolled-back part, such as `basic`, `hour`, `sns`, `gtk`, `game`, `photo`, or `memo`.

## Non-Changelog Endpoints

These mutation endpoints currently do not write `arcade_changelog` rows:

- `PUT /arcade/public` (level-based public-conversion requirements; no supporter bypass)
- `POST /arcade/location-verification` (one-time creator location proof tied to the current basic-information revision)
- `POST /arcade/flag`
- `POST /arcade/flag/delete`
- `POST /arcade/flag/reaction`
- `POST /arcade/request_admin`
- `POST /arcade/photo/upload`

## Practical Reading Order

If you are trying to understand one changelog row, read it in this order:

1. `changed` on the `arcade_changelog` row tells you which arcade part moved.
2. `log.type` tells you which schema to use.
3. `log.items[]` tells you whether the change was a part-level edit, an atom-level edit, or a request-level summary.
4. `bullets[]` is the user-facing explanation.
5. `diff[]` is the machine-readable before/after snapshot.

## How To Read The Log

- `basic`, `hour`, `sns`, `gtk`, `game`, `photo`, and `memo` represent the editable arcade parts.
- Memo diffs expose document snapshots under `memo.before` and `memo.after`; an empty document is a valid revision.
- `game_diff` items are entry-level before/after snapshots inside the current game state.
- Administrative bulk version swaps use the same `game_diff` log as ordinary game edits.
- `rollback` logs use the same `<part>_diff` naming pattern as the part that was rolled back.

## Practical Rule

If you change a mutation handler, check two questions:

1. Does it need to write `arcade_changelog`?
2. If yes, is the log shape stable enough for supporter score, audit views, and the frontend?

If the answer is yes, add the endpoint here when you implement it.


### Admin area and Passport city

The admin area and Passport city are derived values on `arcade`, recomputed in
the same save whenever `arcade.basic` or `arcade.country` changes. They write
no `arcade_changelog` row and grant no XP; the basic revision that moved the
location already records the edit. `PUT /arcade/basic` still accepts the
deprecated `city_id` but ignores it. The server verifies the revision used for
the merge at write time, and checks `base_basic_id` when supplied. Either
conflict returns 409 before changing any row. Historic `basic_diff` rows may still
contain `city_id` and remain immutable.


### Flag and notice upload validation

Flag and notice mutations validate image count, bytes and actual contents before
writing. These validation changes do not add or rewrite arcade_changelog rows or
change XP rules. The limits and multipart-only file contract are documented in the
architecture contract and OpenAPI; Full retains ownership of existing-data migrations.

## Arcade moderation tools

`GET /moderation/arcade/requests` lists all `arcade_request_admin` records,
including general inquiries, edit reports and rollback reports. Active users with
`admin` or `moderator` tags may resolve a request through
`PUT /moderation/arcade/request` with `id`, `outcome=upheld|dismissed|actioned`
and an optional note (up to 1200 characters). Resolution atomically records
`status=done`, reviewer, review time, outcome and note; repeated resolution is 409.
The existing own-request endpoint and edit-report-only queue retain their scopes.

`GET|PUT /moderation/arcade/status` reads or updates `public`, `closed`, `country` and `timezone` for
any arcade, including private or closed records. The same strict active reviewer
guard applies. PUT requires both boolean flags, an ISO 3166-1 alpha-2 country
code and a valid IANA timezone name (excluding `Local`), and persists all four
settings in a transaction. Country is trimmed and uppercased; timezone is trimmed.
Existing aggregate hooks invalidate discovery caches after commit. This operator
status correction does not award publication/edit XP or create a content revision
or arcade changelog row; public-conversion requirements apply to the creator's
publication workflow, not this administrative correction.

## Delegated admin requests

The `/developer/v1/arcade/flag`, `/developer/v1/arcade/flag/reaction` and
`/developer/v1/campaign/check` endpoints apply an OAuth scope boundary and then call the existing
domain handlers with the verified Musecat user. They preserve the same transaction, XP and history
behavior. Delegation itself creates no arcade changelog row. Campaign responses retain the existing
game-change rows and GPS/eligibility rules; report/reaction activity remains outside the changelog
category set. The OAuth client is never substituted for `by` or supplied as a caller-selected user ID.

The `account:access` transport at `/developer/v1/account` reuses the original general-user mutation
handlers, including information edits, photo upload/application and rollback. The same atomic aggregate,
immutable changelog, XP and cache-invalidation rules apply; no separate partner history or XP path exists.
Management operations remain excluded even for connected staff accounts. Request-attempt logs include
the verified user and app-specific delegation subject, but do not replace committed changelog history.

## Custom game prices

`custom_v1` uses the existing named numeric `PriceItem[]` contract, including
currency, payment methods and representative flags. `custom_v2` uses literal
`string[]`, one price or condition per line in order; `[]` means no information.
Strings have no numeric interpretation or exchange-rate conversion. The UI shows
both as Custom and chooses the input mode inside the price editor.
Legacy `custom` accepts both shapes for unchanged round trips and historical
rollback. No migration rewrites stored prices, revisions or changelog rows.
Untouched revisions and rollback retain their original raw price JSON. New
edits may have a legacy price in `before` and a versioned price in `after`.
Guest custom_v2 uses the first-item fallback with `hasHiddenPrices`; custom_v1
retains the existing representative-item policy.


Photo `captured_at` metadata and Full's fill-only EXIF backfill do not create or
rewrite changelog rows. `created` remains upload time; gallery date labels and
photo campaign freshness prefer capture time. Photo membership/order and XP event
timestamps retain their existing contracts.

### Report destination settings

`PUT /arcade/report-settings` is operational configuration, like moderation status. It changes no immutable content revision, awards no XP and writes no arcade_changelog. External mode hides existing reports without deleting them. Subscription registration/deletion and push delivery receipts likewise do not produce content changelog rows.

Support inquiry replies update support status only; they never write arcade changelog or arcade XP. Reply and recipient notifications are atomic in their private support transaction.

- A `fixed` flag reaction from a current admin/moderator or the official owner assigned to that arcade resolves immediately regardless of level. The reaction attribution and notification/XP transaction are preserved; other users retain the existing resolution-voting delay.

Explicit inquiry resolve/reopen changes only private support status; no arcade changelog or XP is created. The author, current scoped official, or strict staff may act through the authenticated thread API.

`PUT /arcade/inquiry-settings` is operational configuration independent of fault-report routing.
It awards no XP and creates no arcade changelog/content revision. External mode only redirects
new inquiries; disabled mode blocks new official inquiries. Missing configuration defaults to OFF,
and explicit internal/external/disabled choices are retained. The read-only owner onboarding
endpoint and settings changes create no history or XP; existing private conversations remain intact.


The one-time `arcade_setup` account notification and notification-initiated dashboard setup funnel
create no arcade history or XP. Existing OFF/internal/external settings are preserved, and current
owners may review all their arcades through the scoped setup endpoint.

## Optional PASELI numeric prices

`price.accept` accepts `PASELI`. A numeric row (`gamemode`, `credit`, `song`, `time`, `custom_v1`, or legacy object-form `custom`) may include optional
`paseli_value` (> 0), in JPY and with PASELI acceptance. Omission means unknown,
not the base price. Base `value` may remain null for a PASELI-only price. Existing
prices and immutable history are not migrated. Representative guest rows retain
the PASELI amount alongside the base amount.


### Notice presentation and inquiry configuration

Notice titles and required/pinned display modes preserve the existing standalone notice history, timestamps and XP behavior. Current official accounts may manage legacy notices for their owned arcade. Active required/pinned caps are enforced atomically. Inquiry bot configuration is operational inbox policy and creates no arcade changelog entries or XP; existing conversation flow snapshots remain unchanged.

## Bot contribution attribution

A bot key authenticates as its issuing account only under `/bot/v1`. The normal
changelog `by` relation remains that account; a separate immutable
`contribution_source` snapshot stores `kind=bot`, the key record ID and bot name.
Both arcade and user timeline responses include the source, including after key
revocation. The frontend shows the account and bot name. Creation's initial basic
changelog uses the same attribution. No secret, hash, authorization header or
owner token fingerprint is exposed.

Bot edits grant no XP, bot creation receives no public-conversion reward, bot
changelog rows are excluded from draft reward backfill, and bot photo atoms
remain ineligible after web application. Real web edits keep existing reward
rules; unchanged saves do not convert prior bot work into rewarded contributions.
Source snapshots and existing changelog rows are not rewritten on revocation.

## Bot name privacy

Bot contribution names are private to the issuing account. Arcade and user history
responses retain the verified bot kind and identifier but omit its name for every
other viewer, including reviewers. Owner-only history retains immutable names even
after key revocation. Raw photo metadata does not expose stored contribution data.

Developers may read another account's bot console through `GET /user/bot-keys?user=<id>` and `/user/changelog?user=<id>&bot=all|<key-id>`. Bot names remain owner-only; foreign key metadata omits the name and never includes secrets. Other roles cannot inspect foreign consoles. Issuance and revocation remain scoped to the authenticated owner. Public user-history summaries retain redacted bot attribution for activity badges without exposing edit details.

API keys issued by official arcade accounts use the same notice, report/inquiry
settings, automatic-reply and conversation handlers as interactive accounts.
Notice changes retain their standalone notice records; operational settings and
messages create no arcade changelog rows. Existing automation requests retain the
verified issuing account and contribution source and earn no XP.
