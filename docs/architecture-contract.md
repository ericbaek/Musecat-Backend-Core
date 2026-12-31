# Backend Architecture Contract (API v2)

This is the normative architecture contract for Musecat Backend Core API v2.
It is deliberately written for both people and AI agents.

- [`openapi.yaml`](openapi.yaml) is the wire-format contract: route, request, response, status, and schema.
- This document is the behavioural contract: authorization, ownership, state transitions, transaction boundaries, and deployment boundaries.
- If the documents disagree, do not guess. Update both in the same change and add a regression test.

API v2 is a deliberate breaking cutover. Existing frontend calls to PocketBase collection REST endpoints are unsupported from this release onward.

## Non-negotiable boundaries

1. Frontends and integrations MUST use documented custom API routes. They MUST NOT use `/api/collections/{collection}/records` for arcade-domain reads or mutations.
2. `arcade` is the aggregate root. `arcade.game_v2` is the only pointer to the current game state; its target batch and revisions are immutable. Changelog rows are immutable audit history.
3. Public access is controlled by `arcade.public`. `closed=true` means a public historical venue, not a private record.
4. Every cross-record arcade mutation MUST use a transaction. External HTTP, notification delivery, and unbounded work MUST NOT occur inside that transaction.
5. Core owns reusable schema and API semantics. Full owns deployment-only migration execution and operational notification delivery.

The fresh Core bootstrap enables password authentication for the `user` auth
collection with email and username as its identities. This is a collection-wide
authentication setting; the test-account endpoint does not change it. Full keeps existing
installations aligned through its guarded forward migration.

## Product and deployment composition

| Concern | Core | Full (deployment application) |
| --- | --- | --- |
| API, authorization, visibility, XP, history | Own implementation and contract | Consume Core without parallel handlers |
| Schema | Reusable schema and fresh bootstrap only | Guarded forward migrations for existing data |
| Background work | Domain transitions and reusable worker/provider adapters | Choose providers, credentials, and register schedules |
| Runtime | Reference runner for a fresh standalone instance | Compose production resources and operational hooks |
| Documentation | Canonical OpenAPI embedded in the module | Serve the exact contract from the compiled Core dependency |
| Release | Test and publish Core independently | Pin, test, migrate, and deploy the selected version |

`coreapp.Configure` accepts a `Config` with an offline geo resolver and explicit
`DocumentationConfig`. It installs domain hooks and routes, but does not read
environment variables, register a migration runner, or register cron jobs.
The executables own those decisions in `main.go` and `runtime.go`. A translation
job is registered only with an injected `community.Translator`; credentials are
read once at startup. Missing translation credentials disable that job. Invalid
configured resources fail startup. Core's reference runner supports an explicit
OpenAPI file override for development; Full always serves the embedded contract.
Documentation credentials are optional, but supplying only one credential fails
closed for all documentation routes.

A local workspace is an explicit development opt-in. Release builds and CI use
`GOWORK=off` and Full's `go.mod`; an adjacent Core checkout never selects the
contract implicitly. Full must pin a Core revision containing the APIs it uses
before a release. Core CI must not require access to the private Full repository.

## Public endpoint request limits

Active `user_ban` records block OAuth sign-in by the provider email hash or
the matched user's record and email hash. Password sign-in and auth refresh
also check the matched user. The OAuth and refresh auth responses include
`ACCOUNT_BANNED`, reason, expiry, and permanence so clients can explain the
restriction. `POST /user/signup` returns the same ban details with 403 when
an authenticated account becomes banned before signup is completed, including
an active withdrawal cooldown on an already withdrawn account.

Fresh Core databases enable per-client-IP limits for anonymous and authenticated
users together: `GET /geocode` and `GET /reverse_geocode` allow 30 requests per
60 seconds each, `GET /geo` allows 60 per 60 seconds, and
`POST /support_feedback` allows 10 per 600 seconds. Exceeding a limit returns
`429` with the PocketBase error envelope. Switching authentication state does
not reset the default IP bucket. PocketBase superuser and excluded-IP exemptions
still apply.

At server startup, Core enables rate limiting and adds missing all-user rules
without replacing existing rules or their configured thresholds. Existing
operator-defined audience-specific rules retain their precedence. This runtime
configuration also covers Full installations without importing Core migrations.

`POST /support_feedback` accepts at most three images, each at most 15,000,000
bytes. Its encoded body ceiling is 46,048,576 bytes (three files plus 1 MiB for
form fields and multipart overhead). File and body overflow return `413`,
including streamed requests without Content-Length. The web BFF enforces the
same byte ceiling before parsing the body. Creation includes `created` and
`updated` timestamps, matching the feedback mapper. Raw collection capacity is
not the public upload contract. The strict reviewer-only GET queue is unchanged.

## Nickname badge eligibility

All earned badge types including hidden feats, lifetime milestones and season medals are eligible. Feats are manual picks only, even when automatic selection leaves empty slots. At most one supporter badge may be shown. Season supporter trophies are selectable and visible only while their perks are active, ending at the start of the second subsequent half-year in KST. Expiry affects automatic and manual display, including cached lists, but preserves collection history. Founding supporter badges remain wearable after benefits expire.

## Supporter application review

`GET /moderation/supporter/requests`, `GET /moderation/supporter/request?id=...`,
and `PUT /moderation/supporter/request` require an active admin or moderator.
Supporter roles alone cannot read applicant ledgers or make decisions. Detail
reads include the applicant's joined date, current XP ledger, actual authored
changelog count, and edits grouped by arcade, including private venues visible
to strict reviewers. Edit counts are not XP grant counts and retain rate-limited
contributions. The saved `score_total` remains the application-time snapshot.
Ledger entries resolve verified visit records to their arcade ID and name, so
reviewers can include visit grants in per-arcade earned XP. Missing source records
keep their XP in the ledger without inventing an arcade association.

A decision changes only a pending application to approved or rejected and stores
`decision_reason`. Approval records the permanent `founding_supporter` award and
the decision in one transaction. An existing active award is reused. Revoked
awards and repeated reviews return 409. Applications and approvals close at
season launch (410) even while seasonal issuance is paused. A failed grant
leaves the application pending. Rejection only records the decision. No
arcade changelog row is written. Core adds no production migration: the fields
and role value already exist in the shared schema.

## Geocoding cache identity

Geocoding caches encode query, region, and mode as separate components. Forward
responses preserve the exact trimmed query, including its case. Reverse lookup
keys retain full coordinate precision; nearby positions must not reuse another
position's address or response coordinates. Non-finite coordinates are rejected.

## Community post prototype

`community_post` is the source of truth for the first community vertical slice.
Its raw PocketBase REST rules are locked; clients use only `GET /community/posts`,
`GET /community/post`, `POST /community/post`, `PUT /community/post`, and `DELETE /community/post`.

- First-party maimai posts may include `author_maimai_rating` from the same published snapshot as the profile. Batch reads must enforce active accounts, mutual blocks, field selection and freshness. Omit the rating on any failure. Never contact the provider on a feed read.
- List reads accept repeated `game_series` IDs and apply their union before
  counting and pagination. Omitted filters include all active posts.
  Only `GET /community/posts` accepts `flair=info`. It selects active `tip` and
  `news` posts together before sorting, counting, pagination and game facets.
  The two individual filters still work. Each post keeps its original ID and
  stored flair. POST and PUT reject `info` with 400.
- Determine the language of each item separately. Ignore masked tokens, links and mentions when detecting the script. The legacy Korean-only original_locale column is not authoritative. Active authenticated users
  may publish, and active posts are publicly readable immediately after persistence.
- An author may edit the original only until `editable_until`, exactly five
  minutes after creation. Editing does not extend the deadline.
- An active author may delete a post at any time. Deletion retains a private
  tombstone, clears public photos and cached translations, and excludes the post
  from public detail, feeds, galleries, counts and translation jobs. An author
  retry returns 204. Other users cannot edit or delete the post.
- `translate_after` initially equals `editable_until`. The translation worker
  creates six variants across ko-KR, en-US, ja-JP, zh-CN, zh-TW, vi-VN and id-ID (legacy two-target caches remain readable) per post, comment or reply. The original and its mention IDs stay intact. An optional MUSECAT_TRANSLATION_KST_DATE (YYYY-MM-DD) limits both claims and publication to that creation day in Korea.
- External translation HTTP is outside database transactions. A short claim
  transaction marks one post as processing; a second transaction stores a
  validated result or retry state. Source hashes prevent stale results from
  overwriting a concurrently changed post.
- The worker timestamps each claim independently. A ten-minute lease allows
  recovery after interruption. If attempt five expires, the worker records a
  terminal failure without another provider call. Provider failures remain
  represented only in API translation metadata while the original stays readable;
  the launch UI does not display translation state.
- `MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED` defaults off for launch. Executables
  skip translator setup and cron registration while disabled, independently of
  a shared `OPENAI_API_KEY`. Explicitly injected prototype workers remain callable.
- `MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC` also defaults off and requires runtime
  enablement. All reads fall back to the original until both flags are set. The returned document and mention offsets correspond to the served locale.
- The executable selects either a masked pull queue or an explicit API adapter. Pull requests never fall back to an API key.
  The default model is `gpt-6-luna` with reasoning effort `none` (`low` is optional). Prompts preserve official arcade,
  game, cabinet, version, product, username, URL, price, and mention values and
  may include an operator-maintained Musecat glossary.

Community achievement posts require a valid game series and at least one attached
photo. The body is optional. Other flairs require a nonblank body and allow
an omitted or empty `game_series` on creation and edit. Either clears the game
on edit. Untagged posts return `game_series: ""`, contribute no game facet
and match only lists with no game filter. An empty game query value returns 400.
Updates validate the final retained/uploaded photo set inside the author transaction.
Optional `photo_order` selects retained filenames or upload indices in final order;
omission retains the legacy append behavior. Invalid, duplicate, foreign, omitted
upload references or a photo-less achievement return 400 without changing the post.
The five-minute deadline never extends. Empty title/body content is ready without
calling a translation provider. A title alone queues translation and the caption
stays empty in each locale. The adapter requires translations for all supplied text.
`game_series_ids` lists distinct games across the author/flair/image/arcade scope before
game filtering and pagination, so profile pills include games beyond page one.
`sort=newest|popular` applies before pagination; popular uses all-time like count,
created time and ID descending. Responses remain private/no-store with viewer state.

### Community conversations and likes

`community_comment` owns comments and one-level replies; `parent` always points to
its root and `reply_to` identifies the active comment being addressed in the same
post. Custom APIs alone expose these collections. Comments require text (up to 2000 Unicode characters after trimming) or at least
one photo, a live post and an active author. Comments and replies accept at most
three JPEG/PNG/WebP/GIF images, at most 10 MiB each. Updates retain existing images
when omitted; explicit `keep_photos` must be a unique subset of the current filenames.
Retained plus new images cannot exceed three. Only the author may
edit before the original five-minute deadline or delete at any time. Actual edits
set `edited_at` and do not extend the deadline; text changes invalidate cached translations.
Deletion erases the body, photos and translations. A deleted root is returned with blank
identity/body only while active replies remain; an active reply beneath that root
can still receive replies. Deleted posts make the whole conversation inaccessible.

`community_post_like` and `community_comment_like` enforce unique target/author
pairs. PUT sets and DELETE removes a like idempotently inside a transaction which
also validates current target visibility. Reads aggregate counts and viewer state
in batches and return `Cache-Control: private, no-store`; omitted authentication
is a guest read. `comment_count` counts active root comments and replies. Root and
reply wire pages contain up to 20 newest-first items with a stable created/id older
cursor; the web client reverses loaded reply pages for chronological display.

Who liked a post is visible only to that post's author through
`GET /community/post/likes` (403 for anyone else); other viewers see the count
only. The list excludes the author's own like and pages newest first by insertion
rowid, because like rows carry no timestamp. The author's all-time received
likes (other users' likes on active achievement posts) are exposed as
`author_received_like_count` on author-filtered achievement lists and as
`received_like_count` on `/user/activity`, which is outside its date range.

The existing OpenAI worker processes up to 25 posts and 25 comments independently
per run. Photo-only comments are ready immediately without an OpenAI call. Comments use empty titles and the same three-language cache,
leases, source hashes, retry bounds and five-minute delay. Claim, completion and
failure check the parent post as well as the comment, so deleted content cannot
be published by an in-flight translation. Credentials remain executable-owned.

## Account access

`service/access` evaluates permissions against the current database or write
transaction. For optional authentication, resolve `ActiveViewer` before
computing privileged fields. On protected routes bind `RequireActiveUser` before
`RequireStaff` or `RequireGameTools`. Missing grants and lookup failures never
add authority. Account moderation, withdrawal, messaging and Passport review
use the same account-ID and normalized email ban policy. Do not infer access from a cookie, a client field, public badges,
a historical actor snapshot or a username.

- `service/access/roles` loads active `staff_role` and `arcade_member` rows for
  non-withdrawn users. Lists use the batch loaders. A staff member is an `admin`
  or `moderator`. A `designer` can also create official accounts. Only admins
  can inspect another user's bot console. The `developer_program` award grants no bot or staff permissions.
- A live `owner` membership applies to one existing arcade. `manager` is
  reserved. The creator of a draft retains the separate draft policy.
- `service/awards.LoadPerks` resolves unrevoked `user_award` records at request
  time. Founders have benefits before 2027-07-01 00:00 KST. The badge persists.
  From launch, seasonal benefits last through the following half-year and
  veteran benefits have no fixed end. Overlap uses the latest valid expiry or
  the permanent benefit. A revoked badge provides no access.
- `GET /user/me` and `GET /native/user/me` return `UserProfile.capabilities` for
  the active account, including the exact owner scope in `capabilities.official_arcade_ids`.
  The sibling `owns` list is for older clients only. Account setup and profile update return the same self projection.
  Profile lookups omit capabilities even when staff can see additional fields.
  Clients deny unknown capabilities, refresh on account changes and expiry,
  and honor server denials. The server checks writes independently.
- The `user` collection has no `tags` or `owns` fields. Profile `tag` and
  ranking `tags` are one-way compatibility projections. Legacy `developer`
  in that projection represents an admin. Display choices never change access.
- Arcade detail returns `admin.canManageReports`, `canWriteNotice`,
  `canManageStatus`, `canModerate` and `isDraftCreator` for the viewer.
  Notice list items have a separate `canEdit`. These personalized reads bypass
  shared caches. Delegated arcade reads omit the management fields.
- Full alone retires the old fields in existing installations after validating
  assignments and revocations. Core bootstraps the final schema directly.
  No startup job can reconstruct a revoked grant from a stale user record.

## Visibility and role matrix

- **anonymous** means no active user token. Optional web reads of the directory,
  nearby results, photos, memo and profile history treat restricted accounts
  as anonymous. The authenticated updates history requires an active account.
- **contributor** means an active authenticated user without review access.
- **creator** is the `arcade.createdBy` user.
- **official arcade account** holds an active owner membership for the target arcade.
- **moderator** includes the admin and moderator staff roles.
- **public/open**: `public=true`, `closed=false`.
- **public/closed**: `public=true`, `closed=true`.
- **private**: `public=false` regardless of `closed`.

| Resource / action | Anonymous | Contributor | Creator | Moderator |
| --- | --- | --- | --- | --- |
| Public/open detail, search, notices | allow | allow | allow | allow |
| Public/closed detail, search, notices | allow | allow | allow | allow |
| `/arcade/changelog` detailed public history | deny | allow | allow | allow |
| `/user/changelog` public arcade rows | summaries unless the editor has withdrawn | details | details | details |
| `/user/changelog` private arcade rows | deny | deny | details in own arcades | details |
| `/rankings` leaderboard | top 100; `viewer=null` | top 100 plus own eligible rank | top 100 plus own eligible rank | top 100 plus own eligible rank |
| `/arcades` operating list | public/open only | public/open only | public/open only | public/open only |
| Nearby with `include_closed=true` | public/open and public/closed | public/open and public/closed | public/open and public/closed | public/open and public/closed |
| Default nearby, updates, visit, visit stats | public/open only | public/open only | public/open only | public/open only |
| `/arcade/analytics` basic metrics | public/open only | public/open only | public/open only | public/open only |
| `/arcade/analytics` breakdowns (`page_views_by_source`, `series_filter_entries`) | omitted | level 15+ and page views > 1000 | level 15+ and page views > 1000, or official account | allow |
| `/arcade/analytics` protected metrics (`direction_clicks`, `visit_verifications`, `distinct_visitors`) | omitted | omitted | omitted unless official account | allow |
| Private detail via `/arcade` | 404 | 404 | 404 | 404 |
| Private detail via `/arcade/draft` | deny | deny | allow | allow |
| Public-conversion XP preview | deny | deny | creator only | deny |
| My draft list/delete | deny | own drafts only | own drafts only | use specific draft route |
| Immediate wiki edits on public arcade | deny | allow | allow | allow |
| Arcade memo create/update/rollback | deny | authenticated users with arcade write access | authenticated users with arcade write access | authenticated users with arcade write access |
| Arcade notice create | deny | deny; level-30+ supporters may create unless another official account manages the arcade | official account may create only for an assigned arcade | allow |
| Arcade notice update/delete | deny | own authored notice only for level-30+ supporters | own authored notices and authorless legacy notices on assigned arcades | allow |
| Edit-report create | deny | allow for accessible changelog | allow | allow |
| Review queue and review decision | deny | deny | deny without review access | allow |
| Own feedback (`GET /user/feedback`) | deny | own records only | own records only | own records only |
| Support feedback queue (`GET /support_feedback`) | deny | deny | deny | active admin or moderator only |
| Bulk game version update (`POST /arcade/game/bulk_version`) | deny | deny | deny | allow |
| Latest subway map metadata and file bytes | allow | allow | allow | allow |
| Subway map create/update/delete | deny | deny | deny | allow |

Public arcade wiki edits have no level threshold for active authenticated users.
Private draft edits, photo uploads, flag/notice mutations, and rollbacks require
the draft creator or a `admin|moderator`. Aggregate mutations recheck this
against the current arcade record inside their transaction.

Unauthenticated (anonymous) callers of `GET /arcade` receive redacted sensitive payloads:
- When `expand=game`, each item has `tag: null`, `location: ""`, `updated: ""`, and `updated_by: ""`. `price` retains only representative price items (`represent=true`, falling back to the first item for legacy rows), sets `accept: null`, and marks `hasHiddenPrices=true` when additional items are hidden.
- When `expand=hour`, the response retains only today's schedule for the arcade's resolved timezone and `Note`, omitting all other weekday keys.

For `PUT /arcade/basic` the server always checks that the revision used to
merge the request is still current inside the write transaction. An optional
`base_basic_id` also guards the client's editing window. Either mismatch
returns `409` without saving a revision, history, or XP. Reload before retrying.

`PUT /arcade/basic` location changes use the authenticated editor's current
level, regardless of supporter benefits or staff assignments. Levels below 10 may move the
stored location by at most 1 km; levels 10-14 by at most 5 km; and levels
15-29 by at most 10 km. Level 30 and above may move it any distance only when
the destination resolves to the arcade's current country. The server enforces
these limits using the saved coordinates and its own country lookup; denied
moves return `403` with `location_move_distance_exceeded`,
`location_move_country_changed`, or `location_move_origin_missing`.

Fresh Core bootstrap includes the private `arcade_campaign` and
`arcade_campaign_check` collections. With no active campaigns, `GET /campaigns`
returns `200` with `{"items":[]}`. Full owns migrations for existing installations.

Update campaign checks use `POST /campaign/check`. An active authenticated user
may confirm whether a public/open campaign target is still old or updated. A
location-verified `still_old` result awards the configured campaign XP once per
user and campaign target; an unverified `still_old` result awards no XP. An updated
result awards the campaign XP atomically with the game-state mutation. The
default path requires a same-day verified arcade visit. The
optional `bypass_location=true` path is available at any level; it skips only the
visit-location check and does not relax campaign,
arcade, or target validation. An updated result through the bypass path awards
1 XP instead of the campaign's configured reward. Clients must show a two-step
warning confirmation before sending the bypass flag. Campaign checks are
append-only reports with a per-report location-verification flag. A user may
follow an unverified `still_old` report with a verified report to receive the
campaign reward; repeated verified reports do not award XP again. A
`still_old` report can revert the latest update for seven days after the
update, subject to the same campaign and visit/bypass validation. `GET
/campaign?id=...` returns the remaining old-version targets, current
`to_version` targets, newest-first report logs, per-target report history, and
the latest `still_old` reporter/time. The updated target view is derived from
the current public game state at the campaign's `to_version`, not only from
campaign `result=updated` checks, so machines already on the target version
are included. The report view includes only currently public/open arcades.

Arcade detail prompts (`GET /arcade/campaigns`) and anonymous presence
(`GET /arcade/campaigns/presence`) use a narrower target set: current
`from_version` machines plus current `to_version` machines within their report
review window. After the most recent `still_old` (Wrong) report, one
location-verified `updated` report or two unverified `updated` reports hide the
prompt immediately. A single unverified update starts a seven-day window.
A Wrong report resets the report counts and expiry anchor; old-version targets
remain visible until updated again. Updated targets expose `review_expires_at` (UTC RFC 3339) for
the detail countdown. Machines already on `to_version` without a campaign
update report never show a prompt. At expiry the prompt/presence disappears
on the next read, while the client countdown also hides the prompt at zero.
Expiry does not mutate the game, delete reports, or remove updated machines
from campaign overview statistics/history.

`GET /campaign/photo` is the automatic photo-update campaign discovery route.
It returns only public/open arcades whose current `arcade.photo` molecule has
no public atom (`photo_status=missing`) or whose newest public atom is at least
one year old (`photo_status=stale`). The newest timestamp is read from an
atom's EXIF `captured_at` when available and otherwise its immutable `created`
upload timestamp. Photo atoms removed from the current gallery do not keep an arcade
fresh. The response uses the standard `page`, `per_page`, `last_page`, `total`,
and `items` envelope; missing targets sort before stale targets, and stale
targets sort oldest first.

`GET /arcades/nearby` is the home-page campaign discovery aggregate. Its
response includes `campaigns` for active campaigns with pending targets in
the current filtered page, plus `items[].campaigns` with each arcade's target
counts. Campaign visibility therefore follows the nearby page's existing
address, country, distance, game, and pagination filters; no separate campaign
radius is applied.

The `GET /arcade` public endpoint MUST return `404`, rather than `403`, for every private id. A public/closed arcade remains readable through detail, search, and explicit nearby duplicate checks. Operating discovery, update, and visit flows exclude it.

Profile visit data is derived only from currently public arcades (open or
closed), so a venue that later becomes private cannot leak through a visitor's
profile. `visit_visibility` is `private`, `pending` or `public`; only `public`
exposes the profile's visit summary to others (one entry per arcade with its
count, last local visit day and complete local visit-day list). `private` and
`pending` omit it; the owner receives it through `GET /user/me`. No form exposes
raw GPS verification data, accuracy, XP, or visit-record ids. Arcade entries
are ordered by descending visit count and then descending most-recent visit.
Each entry may include `photo_url`, the first publicly readable photo in the
current arcade photo molecule, delivered only through the custom photo-file
route. Country counts, total visit count, distinct arcade count, and total travel
distance are calculated from that same visible arcade visit sequence. Travel
distance is the straight-line sum between consecutive current arcade
locations; a visit whose location is unavailable breaks the sequence rather
than joining the surrounding visits.

Profile countries are stored only through `PUT /user/countries` as an ordered
`user_info.countries` list of ISO 3166-1 alpha-2 codes together with
`country_mode=auto|manual|off`. `auto` is the default, and resolves one
representative country from public verified visits by total visit count, then
distinct arcade count, then most recent visit; a stable country-code tie break
keeps equal histories deterministic. The resolved Auto country is cached on
`user_info` and refreshed when a verified visit is recorded, so profile and
ranking reads do not re-scan a user's visit history. `manual` exposes the saved ordered list;
`off` exposes neither a country nor a primary country. Active contributors below level 15 may save one code;
contributors at level 15 or above may save up to three. This limit is based only
on level and does not depend on supporter benefits or staff assignments. A loss of level-15
access does not delete stored choices: public profile reads expose only the
first code while `GET /user/me` retains all saved codes. Compact user DTOs
expose only `primary_country`, and the client renders it with the Dashboard
country icon source in every nickname profile surface whenever a country is
present. The icon is ordered before any supporter or staff badge.

Active users edit their own `user_info` profile only through `PUT /user/profile`
and game series preferences only through `PUT /user/game-preferences`. The
`user_info` raw PocketBase update rule is locked in Core bootstrap. Profile
updates validate nickname, bio, SNS links, image files, and background position
on the server. Avatar deletion is explicit; omitted files remain unchanged.
Background upload, deletion, and position changes require level 15 based on
`user_level.exp`. Inactive or withdrawn accounts cannot use either mutation.
The preference route replaces the ordered series list, removes duplicates,
validates series IDs, and preserves `warp` when omitted.
Existing Full installations require their own guarded forward migration to
lock the existing `user_info` update rule before this API cutover.

`GET /rankings` always returns the public top 100. User metrics include explorer,
visits, XP, level, and photographer. For `metric=level` (all time only), `score`
is the smaller of the XP-derived level and an account-age cap. The cap is linearly
interpolated through day 0 = 10, day 30 = 50, day 45 = 75 and day 365 = 100,
with the fractional level discarded within each segment. After day 365, it is
`100 + floor((days - 365) * 90 / 365)`. Elapsed days are complete 24-hour periods
since `user.created` at the request's UTC time, clamped at zero.
Ranking and the top-100 cutoff use this capped level; equal levels share a rank,
with nickname and user ID providing stable display order. `profile.level` always
retains the uncapped XP-derived level. XP metrics, stored XP, profile levels and
feature permissions are unaffected. For `metric=xp`, `score` remains the period's net
XP and `stats.level_change` is `LevelFromExp(current XP) -
LevelFromExp(max(0, current XP - score))`. It describes actual level gain from the
period's starting XP, rather than converting the period XP from zero or showing
the current profile level. The same calculation applies to `viewer`. The `arcade_visits` metric returns public
arcades ranked by the total XP awarded by their completed visit-verification
records; the response displays the verification count separately and includes
the first publicly readable photo from the current photo molecule when one is
available. Public
closed arcades remain eligible as historical venues, while private arcades are excluded. For
explorer entries, `score` is the number of distinct public arcades and
`stats.travel_distance_km` is the rounded whole-kilometer straight-line distance
between consecutive period-visible arcade locations. A missing location breaks
the distance sequence.
A valid user token may add
only that user's own `viewer` entry, calculated with the same score, tie, and
visibility predicates as the public list; otherwise `viewer` is `null`. In
particular, `private` visit visibility excludes explorer and visit rankings,
including the authenticated user's own entry.

`GET /arcade/ranking?arcade=...&metric=total|edit|passport` returns up to five
users for one public arcade. `total` (also the default) ranks by visit XP plus
edit XP, `edit` by edit XP only, and `passport` by completed visit-verification
XP only. Edit XP comes from positive `xp:arcade-edit:<part>:<arcadeId>` grants for all supported
parts (`basic`, `game`, `hour`, `sns`, `gtk`, `photo`, and `memo`), plus positive
`xp:arcade-photo:<arcadeId>:<atomId>` grants. Existing per-photo grants count
without rewriting the ledger. Public closed
arcades remain eligible. Private arcades return `404`; visit XP from users with
`visit_visibility=private` is omitted, while their eligible arcade edit XP is
still ranked. Only positive edit grants count; corrections do not reduce a
contributor's earned XP. Withdrawn users are omitted. Each metric independently
selects its top five and computes tie ranks from its own score.

`GET /supporter/score` reports per-photo grants and historical
`xp:arcade-photo-submission:<arcadeId>` entries under `arcade` /
`photo_submission`. The arcade remains the target. Per-photo entries also
include `detail.atom_id`. Historical `xp:arcade-edit:photo` rows keep the
`photo` action and any edit grant key. Season photo points include signed
deltas from these three forms. Lifetime photo counts use positive grants.
The timeline preserves recorded amounts, including corrections and unknown
kinds, without recomputing past awards from current grant rules.

## Arcade aggregate and history

| Data | Source of truth | Mutation owner | Rules |
| --- | --- | --- | --- |
| `arcade` | aggregate root and current relation pointers | dedicated custom mutation handler | No client writes it through PocketBase REST. |
| `arcade_basic`, `hour`, `sns`, `gtk`, `photo` | versioned molecule for one aggregate section | corresponding `handlers/arcade/<part>` handler | A replacement molecule is created, then the root pointer changes in the same transaction. |
| `arcade.game_v2` | `arcade_game_history_batch` pointer | `PUT /arcade/game`, game rollback | One immutable batch contains all active revisions. `PUT /arcade/game` applies the public `add`/`modify`/`remove` delta after materializing the current batch; rollback changes only this pointer. The API wire fields remain `base_state_id` and `state_id`. |
| `arcade.memo` | `arcade_memo` pointer | `PUT /arcade/memo`, memo rollback | Each save creates an immutable Tiptap JSON revision. Rollback changes only this pointer; authenticated arcade write access is required. |
| `arcade_game_id` | durable installation identity | game mutation handler | `arcade`, `series`, and creator are immutable during normal mutations. Version/location/quantity never live here. Durable features such as `arcade_flag.game_id` reference this ID. The public API uses `modify[].id` and `remove[]`; `add[]` omits IDs. An inactive entry may be reused only for the same arcade, canonical series, and verified cabinet, preserving its flags. The guarded Full catalog migration may reparent `series` only after recording the exact prior row in `game_catalog_migration_origin`; the entry ID and all dependants remain unchanged. |
| `arcade_game_history` | immutable state for one entry in one batch | game mutation handler | `(batch, entry)` is unique. A known cabinet is unique by `(batch, version, cabinet)`; a current (non-imported) unverified cabinet is unique by `(batch, version)`. Historical imported rows may retain multiple unverified entries for one version because the legacy schema had no cabinet identity. Version must belong to entry.series. A missing entry from a batch is removed from that state. |
| `game_series_version_cabinet` | supported cabinet catalog for a canonical game version | guarded catalog migration and later custom catalog handlers | `(version, cabinet)` is unique. `price_default` is the source version's cabinet-specific snapshot when one exists; it may be empty when compatibility is known but no cabinet-specific source price exists. |
| atom collections | data inside a molecule or upload staging | owning part handler | Atoms cannot be directly CRUDed through raw REST. Published photo atoms are immutable. |
| `arcade_changelog` | append-only audit evidence | `arcadeinternal.UpdateArcadeFieldsTxWithLogs` or explicitly documented admin flow | Clients MUST NOT edit/delete rows. `by` is the server-authenticated editor. |
| `arcade_memo` | immutable memo document revision | `PUT /arcade/memo` | Records are never updated or deleted. The current revision is selected by `arcade.memo`; each pointer change writes `changed="memo"` with before/after revision ids. |
| `arcade_request_admin` | support and edit-review queue | custom request/report/review handlers | `reported_editor` is derived from cited changelog; review fields are server-written. |
| `arcade_analytics_event` | append-only public interaction and mutation markers | analytics handler or the owning mutation transaction | No IP, user-agent, or user identity is stored. Multi-series events share one `event_group`; raw REST is locked. |

GTK atom types are server-validated against the closed catalog used by the
fresh bootstrap schema. `SellFood` represents food available for purchase,
`SeatingArea` represents a place to sit within the arcade, and `SharedEarphones`
indicates that the arcade provides earphones for shared use. These boolean
atoms accept an optional `note` and do not use `Parking` metadata.

Rollback is a normal, immediate wiki action. When `report=true`, `POST /arcade/rollback` MUST atomically create the rollback changelog entry and a `rollback_report` linked to the cited prior changelog. A standalone `POST /arcade/edit_report` creates `edit_report`. Neither path bans a user nor performs an automatic rollback beyond the contributor's explicit rollback request.

Profile edit activity (`/user/changelog`) returns only `id`, `arcade`,
`arcade_name`, and `changed` to anonymous callers. An active authenticated user
also receives detailed evidence for rows allowed by the same arcade visibility
filter: public arcades, their own private arcades, or private arcades for strict
reviewers. An invalid bearer token cannot request details. Responses are private
and non-cacheable. The ID alone is pagination metadata.

For a withdrawn editor, guests and restricted accounts get
an empty page with zero totals. Active viewers can still trace and report
permitted edits by the original `by` ID. Withdrawal never restores profile
fields or changes the viewer's access to private arcades.

Authenticated `/arcade/changelog` and `/user/changelog` responses enrich immutable evidence
with scoped memo snapshots and currently accessible `photo_assets` references. Snapshot lookup
must verify the referenced record belongs to the changelog's arcade. Photo
references use the same current authorization as `/arcade/photo/file`; gallery
membership removal does not unpublish an immutable photo. Memo snapshot status
distinguishes absent revisions from unavailable evidence. Read enrichment never
rewrites logs. New rollback logs carry `source="rollback"` so clients do not
render revision-pointer changes as ordinary content diffs.

Game mutations require `base_state_id`; a stale value returns `409`. The public request is a delta with required `add`, `modify`, and `remove` arrays. `modify` is a complete replacement object, not a patch, and a single modify cannot delete other active entries. Same-series version changes retain the entry; a cross-series change is rejected. Removed entries remain durable for historical flags, which appear as `orphanFlags` while absent from the selected batch. Re-addition can reuse the newest inactive history match for the same canonical series and verified cabinet; unverified cabinets never cause automatic reuse. Optional `add[].restore_id` reserves an inactive entry in the same arcade and series before automatic matching, including for an unverified cabinet. It is forbidden on `modify`. The base batch defines activity, so removing and restoring the same entry in one request fails. `remove_reasons` may annotate IDs in `remove` with `gone`, `wrong` or `other`. Invalid annotations or restore requests fail atomically with 400.

For `PUT /arcade/game`, a `modify` object may omit `price` to preserve the
stored price exactly, including null or legacy values. All other replacement
fields retain their existing requirements. New `add` objects require price;
explicit null price is invalid. A location-only edit does not introduce a
price change in immutable history or `game_diff`.

Every game revision round-trips its canonical `game_cabinet` ID. A non-empty
cabinet is valid only when `game_series_version_cabinet` contains the submitted
version/cabinet pair. An empty cabinet means genuinely unverified cabinet
identity. Game edits and every state-cloning flow, including confirmation,
uncertain rollback, administrative bulk version changes, and generic game
rollback, MUST preserve the cabinet unless that request explicitly changes it.
The expanded `/arcade` game response returns the cabinet catalog object
`{id, en, kr, jp}` for verified revisions and `null` for unverified revisions.
The mutation and filter contracts continue to use the canonical cabinet ID.

`GET /game/catalog?locale=en-US|ko-KR|ja-JP` is the feature-neutral game
catalog read contract. It returns localized series and versions plus only the
explicitly compatible cabinets for each version. Every cabinet row carries its
canonical ID and the `game_series_version_cabinet.price_default` snapshot;
version-level `price_default` remains available as a fallback. Unverified
cabinet identity is intentionally not a catalog row and is represented only as
`null` in an arcade game entry or game mutation input.
Each series also includes its distinct compatible cabinets. Both that list and
each version's cabinet list are ordered by the earliest release date among all
active versions compatible with the cabinet, newest date first. Cabinets with
no dated compatible version follow dated cabinets, then localized name and ID
break ties. The protected catalog management response orders its cabinets by
the same active compatibility rule.

Fresh Core bootstrap persists `game_series.alias_of` as an optional single
self-reference, matching the catalog metadata stored by Full. Reapplying the
bootstrap preserves the relation and existing series IDs.

Both the public catalog and protected management catalog omit version records
with a non-empty `alias_of`. These source IDs remain stored for immutable
historical game revisions but are not selectable versions for editing, bulk
version changes, or campaign setup. Filtering uses alias identity, not matching
display names; distinct non-alias versions with equal names remain separate.

New game selections require an active series and an active, non-alias version.
Known cabinets must be active, belong to the same series and have an active
compatibility link. This applies to additions, changed version/cabinet pairs,
bulk destinations and campaign targets. Campaign creation, selection changes
and status transitions validate both versions and every named cabinet in the
save transaction. Pending targets are filtered by the same destination rule.
Creating, replacing or restoring compatibility links also checks these parents.

The web and bot game update handlers expand the newly saved records inside
the transaction. They return `502` and roll back on a failed catalog or report
read. An empty `game.items` on success means the resulting list is empty.

Edits to other fields on an existing installation may retain archived or
aliased IDs. A submitted pair must still have its original links. Untouched
entries, campaign report history and historical rollback targets retain their
IDs. An unavailable source version can be replaced by an active version in
the same series.

`/moderation/game/catalog` is the only game-catalog write boundary. An active
authenticated user with `admin` or `moderator` access, or a
user with active supporter benefits at level 30 or higher, may create or update
a manufacturer, game series, version, cabinet, or explicit version/cabinet
compatibility. Every request carries a UUID `operation_id`, a 10–500 character
`reason`, and (except creation) the current `expected_revision`; duplicate
operation IDs replay only an identical request from the same actor and stale
revisions return `409`.

Catalog records are never hard-deleted. Archive and restore are revisioned
operations. Archive fails when the record is referenced by a current arcade
installation, active child catalog relation, or non-ended campaign. Counts
include private and closed arcades and only revisions selected by
`arcade.game_v2`. Campaigns with `cabinet_scope=all` cover cabinets of the
campaign series. A compatibility link must also match a campaign endpoint
version. Drafts reserve their dependencies until ended. Every accepted
operation writes one immutable `game_catalog_changelog` record containing the
authenticated actor and a historical role projection, reason, before/after snapshots, and revisions.
`GET /moderation/game/catalog/changes` lists that evidence and a guarded
`POST /moderation/game/catalog/changes/revert` records a new revert operation;
it does not erase history. Full owns notifications for those log records.

The `POST /arcade/game/bulk_version` operation is an administrative version
swap for admin/moderator accounts. It applies the
same immutable batch and `changed="game"` changelog semantics per affected
arcade as a regular game mutation, does not award XP, and does not maintain any
separate review-state metadata. All selected entries must still be active
at the requested source version. Any stale selection returns `400` and rolls
back the entire request across all arcades.

Every user-initiated game-state mutation writes one immutable `arcade_changelog` row with `changed="game"`. Its `from` and `to` values are revision-batch IDs; log version 2 contains `state_from`, `state_to`, and an entry-level `before`/`after` snapshot including cabinet. The row's authenticated `by` and `created` are the canonical editor and timestamp for timeline UI. Legacy backfill does not create user-edit changelog rows. Full's legacy game-history import MUST preserve each source `arcade_game.id` as the corresponding history-batch ID so existing game changelog `from`/`to` values remain rollback targets; it must import every molecule and atom before cleanup. The one-time guarded Full game-catalog migration also has no authenticated editor and therefore MUST NOT invent a user changelog row: it preserves the selected batch and revisions, creates a complete immutable shadow batch, records source rows and pointer changes in the locked migration-origin catalog, and switches `arcade.game_v2` atomically.

The catalog cutover may assign a cabinet only from an explicit source-series mapping or an exact reviewed evidence rule. Mixed CHUNITHM rows are represented in the new selected shadow batch as separate Silver and Gold revisions whose quantities sum to the original; the original batch and revision remain untouched. Unknown or contradictory evidence keeps an empty cabinet. A Full release MUST NOT run the pointer-switch data migration until its pinned Core API can round-trip cabinet IDs and permit the same canonical version once per distinct cabinet.

An unresolved report is unique per `(arcade, changelog)` across report kinds. Report text and review notes are limited to 1,200 Unicode characters. The reviewer records `reviewed_by`, `reviewed_at`, `review_outcome`, and `review_note`; resolution only records a decision and MUST NOT silently mutate the cited content.

## API and PocketBase boundary

The PocketBase collection API is persistence infrastructure, not the application API.

`subwayMap` is a versioned public asset store outside the arcade aggregate. Public
clients read the latest regional version through `GET /subway/map` and download
only URLs returned by that response. A admin/moderator may create a new
version, update an explicitly selected version, or hard-delete one version. A
delete deliberately reveals the previous regional version as current. These
single-record operations do not write arcade changelog or XP rows.

- All arcade-domain `list`, `view`, `create`, `update`, and `delete` rules are locked (`nil`) by `1784200000_contract_v2.go`.
- `arcade_photo_atoms` retains only the narrow view rule `public = true && arcade.public = true`; its `photo` field is protected so PocketBase evaluates that rule before direct file delivery. List and mutation remain blocked. Clients MUST NOT treat this as a supported REST record API or construct `/api/files` URLs.
- Custom replacements are:

| Need | API v2 route |
| --- | --- |
| public arcade detail | `GET /arcade?id=...` |
| private creator/staff draft detail | `GET /arcade/draft?id=...` |
| public-conversion XP preview | `GET /arcade/public?arcade=...` |
| own drafts | `GET /arcade/drafts` |
| delete own draft | `DELETE /arcade/draft?id=...` |
| arcade memo | `GET /arcade/memo?arcade=...`, `PUT /arcade/memo` |
| changelog timeline | `GET /arcade/changelog?arcade=...` (optional `changed=basic|game|hour|sns|gtk|photo|memo`) |
| arcade contribution ranking | `GET /arcade/ranking?arcade=...` (optional `metric=total|edit|passport`, default `total`) |
| user-authored changelog timeline | `GET /user/changelog?user=...` (optional `changed=basic|game|hour|sns|gtk|photo|memo`) |
| arcade favorites | `PUT /arcade/favorite`; `PUT /arcade/favorite/order` persists an active owner's ordered arcade IDs, rejects duplicate/non-owned IDs, and appends omitted favorites in their existing order. New favorites append to the end. Owner profile reads include `favorite_arcades`, while public profile reads include it only when `favorite_visibility=public`; owners control this with `PUT /user/favorite-visibility` |
| photo atom list | `GET /arcade/photo/atoms?arcade=...` |
| photo bytes | `GET /arcade/photo/file?id=...` (the `file_url` returned for an atom; optional `thumb=96x96|384x384|680x0`) |
| delete pending own photo atom | `DELETE /arcade/photo/atom?id=...` |
| standalone edit report | `POST /arcade/edit_report` |
| reviewer queue | `GET /moderation/arcade/edit-reports` |
| reviewer decision | `PUT /moderation/arcade/edit-report` |
| arcade analytics | `GET /arcade/analytics?arcade=...` and `POST /arcade/analytics/event` |
| localized game/version/cabinet catalog | `GET /game/catalog?locale=en-US|ko-KR|ja-JP` |
| protected game catalog management | `GET|POST|PUT|DELETE /moderation/game/catalog`, `POST /moderation/game/catalog/restore`, `POST /moderation/game/catalog/compatibilities`, `GET /moderation/game/catalog/changes`, `POST /moderation/game/catalog/changes/revert`. Compatibility replacement validates the reviewed active revisions and atomically creates, restores, or archives its links. |
| campaign progress and report log | `GET /campaign?id=...` |
| latest regional subway map | `GET /subway/map?region=center|busan` |
| subway map file bytes | `GET /subway/map/file?id=...&field=lightSVG|darkSVG|image|file` (the `file_url` returned by the map response) |
| subway map version management | `POST /subway/map`, `PUT /subway/map`, `DELETE /subway/map?id=...` (admin/moderator only) |

New frontend code MUST NOT reintroduce collection names, PocketBase record rules, collection filters, raw REST pagination, or PocketBase file URL construction as a compatibility layer. Sitemap, changelog timeline, draft list/delete, and photo atom management migrate to these custom routes.

## Rich-text validation and denied notice mutations

Notice authorization denials terminate the handler before any save; the existing
403 JSON error body is preserved. A denied create, update, or delete never changes
persisted notice state.
JSON and multipart notice updates preserve omitted `link`/`until` fields; explicit
empty strings clear the link or expiration. Invalid expiration dates return 400
without persisting any part of the update.

Memo and notice writes validate nested document nodes, marks, text, and attributes
before persistence. Documents allow extension node names but have a maximum of
5000 nodes, 64 nested content levels, and 128 total JSON nesting levels; heading levels are integers 1–6 and each node allows at most 32 marks.
Malformed documents return 400 and do not create revisions or changelog entries.
Existing immutable history is not rewritten; consumers must validate stored
snapshots before rendering or editing them.

## State transitions and transactions

### Geo and publication

1. New arcade creation and an explicit location change call geo lookup before opening a database transaction.
2. Only successful, valid `country` and IANA `timezone` results enter the bounded geo cache. Failures never enter cache.
3. If geo lookup fails for a new arcade or location change, the request returns `503` and persists no location/aggregate mutation.
4. Public conversion validates the already stored country and IANA timezone. It MUST NOT call external geo HTTP or wait for a network response inside its transaction.
5. A missing or invalid stored geo result rejects public conversion. Repair the location through the normal basic update route first.

The lookup is served by the versioned GeoJSON boundaries embedded in the
application binary, as described in [`docs/offline-geo.md`](offline-geo.md).
`MUSECAT_GEO_DATA_DIR` is an optional deployment override for an unpacked
bundle. Valid country and IANA timezone boundaries resolve in-process. A missing
or invalid country code (including the bundled France/Norway `-99` sentinel)
uses BigDataCloud, then Nominatim, within an eight-second total budget, keeping
the offline timezone. Each provider response must have a two-letter uppercase
country code; invalid responses try the next provider. A missing or invalid bundle returns the same
`503` dependency failure. Admin areas and Passport cities are derived from the
embedded admin-area catalog and stored on `arcade`; see
[`docs/offline-geo.md`](offline-geo.md). They never block an arcade write.
Valid offline results do not enter the external HTTP cache; they are read from the
immutable in-memory bundle on every request. Successful country fallbacks use the
bounded 24-hour geo cache and coordinate-keyed singleflight; failures are not cached.
An exact country match takes precedence. If no country contains the coordinate,
one country exterior boundary within 1,000 metres may resolve a coastline
approximation gap. Country misses beyond that tolerance may use the external
country fallback. The resolver uses two narrow tie-breaks.

- Near Zhuhai, if no country contains the point and exactly two exterior
  boundaries are within 1,000 metres (`CN` and `MO`), choose `CN` only when
  `Asia/Shanghai` is the sole timezone containing the point.
- Once the offline country is `CN`, an overlap of exactly `Asia/Shanghai` and
  `Asia/Urumqi` resolves to `Asia/Shanghai` for venue schedules.

Overlapping country polygons, other proximity ties, missing timezones and
all other timezone overlaps fail. Timezone and city containment use the
original coordinate. External calls precede the mutation transaction.

### Cache, XP, and notifications

- Candidate snapshot builds are scoped to an invalidation generation. Each caller rechecks that generation before returning and retries if visibility changed during the build; post-invalidation requests cannot join an obsolete build.
- `/arcades`, `/search`, and `/arcades/nearby` MUST read the same public arcade candidate snapshot. The snapshot derives game membership only from the immutable batch selected by `arcade.game_v2` and retains revision-level `(series, cabinet)` pairs rather than independent sets.
- `/arcades/nearby` accepts grouped `game_filter` values for cabinet-aware filtering. Each repeated value is a JSON object with a `series` id and an optional `cabinet` id; omitting `cabinet` means all cabinets for that series, and separate series groups use AND semantics. Grouped and legacy game parameters cannot be mixed. The legacy `game_series`/`game_cabinet` pair remains supported for compatibility: series-only filters ignore cabinet identity, while repeated and comma-separated values preserve positional `(series, cabinet)` pairs and require equal lengths. Invalid grouped filters, cabinet-only legacy requests, or unequal legacy list lengths return `400`.
- Nearby defaults to operating public venues. A single `include_closed=true` on the canonical or bot route includes public historical venues in the filtered results, pagination, country totals and nearest-arcade summaries. The response echoes the flag only when true, even on an empty page. Explicit `false` preserves default discovery. Invalid or repeated values return 400. Closed venues never contribute campaign targets.
- Private arcades, historical unselected batches and unverified cabinet revisions for a cabinet-qualified pair MUST NOT affect either mode. Member-only game visibility and read policies apply to both modes.
- For an authenticated expanded nearby request, rank candidates by `distance_km - 3 * matching_quantity` before taking the 15-row page. Count each matching installation once. Ties use actual distance and then snapshot order. Unexpanded requests and country summaries use actual distance. Load game details and unresolved reports in batches only for the selected page. Apply the detail endpoint's viewer-specific vote, report and withdrawal rules, and charge only expanded arcade IDs to the read policy.
- Candidate invalidation follows changes to arcade/basic data, `arcade.game_v2`, current game entries/revisions, versions, cabinets, and version/cabinet compatibility records.
- `/arcades` is paginated `{page, per_page, last_page, total, items}` and includes only public/open candidates. Search intentionally includes public/closed candidates. Like `/arcades/nearby`, `/arcades` returns `game_series` and `game` only to authenticated users or to a request the deployment registers as a trusted server reader through `readpolicy.RegisterTrustedReader`; standalone Core registers none.
- `GET /arcade/public?arcade=...` is a creator-only, read-only XP estimate. It uses the same idempotent public and draft-backfill grant keys as `PUT /arcade/public`, writes no visibility or ledger state, and the successful PUT response is authoritative if the draft changes afterward. Public conversion grants 5 XP. Draft backfill is independent of the seven-day arcade-edit cooldown: each changed eligible area earns 2 XP once per arcade, regardless of how recently that area received normal edit XP.
- Public conversion remains creator-only and uses the creator's level snapshot at request time: levels 0-4 require game information, contact-or-hours, and facility-photo-or-location-verification; levels 5-9 require game information and facility-photo-or-location-verification; levels 10+ require game information only. Supporter benefits and staff assignments never bypass these requirements. The one-time publication location verification keeps its stricter 100-meter distance / 100-meter GPS-accuracy rule, is tied to the current `arcade.basic` revision, and is invalidated automatically when basic information changes. It does not create a Passport visit or award XP.
- XP ledger changes and aggregate mutations belong to the same transaction. No XP grant may survive a failed aggregate mutation.
- XP is available only after the authenticated user has a non-empty `username`. Before one-time username setup, XP-producing actions retain their normal mutation semantics where applicable but award `0`; they must not create `user_level` or `user_level_log` state, and public-conversion XP previews must report no eligible XP.
- Normal edit XP remains scoped by user, arcade, and part. Basic/hour/sns/gtk edits grant 2 XP with their existing seven-day cooldown. Photo atoms grant 4 XP each for a photo-campaign target (double the normal 2 XP) only when first published, with a rolling seven-day cap of 20 XP for a campaign target and 10 XP for another public arcade; upload-only, reorder, removal, and reuse of a published atom grant 0. Game edits use a rolling seven-day window of distinct durable `arcade_game_id` values: the target is `min(10, 2*n)` and each request receives only the increase over XP already granted in that window. Revisiting an entry already counted in the window grants 0; entries become eligible again after they leave the window. Administrative bulk game-version updates and public-conversion backfill do not use this scale.
- Passport visits grant 5 XP for a lifetime first visit to an arcade and 2 XP for a revisit. Attendance grants 1 XP per user and KST day. Self-signup records the first visit in the profile transaction and returns check_in. Both signup and POST /user/check-in use CheckInResult. Only granted sets checked_in, only a ledger duplicate sets already_checked_in. Both flags remain false for profile_incomplete and disabled (external contribution). With tz=Asia/Seoul, activity counts distinct ledger days even if a write crosses midnight. Other time zones use the recorded timestamp. Flag creation grants 5 XP; `issue_persist` reactions grant 2 XP, `fixed` reactions grant 3 XP, and `wrong` votes grant 0 XP. Deleting a rewarded reaction reverses the exact original ledger amount.
- Publishing an arcade does not send Telegram or Discord notifications.
- Core publishes successful record changes via PocketBase after commit. Full owns the operational message formats, the asynchronous queue and transport. Failure to deliver a Telegram or Discord notification MUST NOT roll back a completed user request.
- Review processing has no automated ban and no automated rollback.
- Public `GET /arcade` detail loads record one `page_view` event best-effort. The direction-click event route is anonymous and accepts only `direction_click`. Its JSON body is capped at 2 KiB and at most ten distinct series IDs. After validating the arcade, it applies the rate limit before game-series database validation, so rejected series IDs consume quota rather than creating a lookup-amplification path. It retains no client identity: a process-local limiter keyed by the Core app instance and PocketBase `RealIP()` accepts at most 20 events per client in a rolling ten minutes and one event per client/arcade every 30 seconds. Expired per-arcade cooldown entries are removed on the next client request, and the limiter evicts the least recently active client when its 4,096-client memory cap is reached. `RealIP()` uses proxy headers only when PocketBase trusted-proxy settings permit them; otherwise it uses the direct remote IP. Limit rejection returns `429` with `Retry-After`. This is intentionally best-effort across process restarts and separate instances, preserving the no-IP-storage analytics contract; edge-level rate limiting remains required when deployment-wide enforcement is needed.
- A successful flag creation records a `fault_report` marker in the same transaction; its flag id preserves cumulative counting after the user deletes the flag.
- Flag resolution is owned by Core. `arcade_flag.resolution_vote_state` is `idle|active`; the first current-round `fixed` reaction starts a round, while `issue_persist` before that point appends report history and starts the next report round semantics. During an active round, `fixed` and `wrong` are one mutually exclusive vote per user, with `level_snapshot` captured at creation. The score is the fixed snapshot-level sum minus the wrong snapshot-level sum. A fixed voter keeps a zero score active for 72 hours; a negative score or zero fixed voters closes the round. The delay is 15 minutes at 30+, 3 hours at 20–29, 24 hours at 10–19, 48 hours at 5–9, and 72 hours at 0–4. Every score-changing event calculates a candidate deadline from the server event time, but an active flag keeps the earlier of its existing `resolveAt` and that candidate so a vote can never postpone resolution. Successful flag reactions refresh the flag's `updated` activity timestamp. A flag with no reaction activity for 120 days is opened by the nightly stale sweep as a zero-score, 72-hour resolution window; this window is allowed to remain active without a user fixed vote until it receives a user vote or reaches its deadline. Legacy reactions remain stored with `resolution_context=legacy` and never enter new-round totals. Deadline reconciliation runs inside reaction transactions and the every-minute Core cron, while the 120-day stale sweep runs once per night; tagged-user immediate resolution is not supported.
- The flag read and reaction mutation responses include the authoritative `resolution` summary, `myVote`, and newest-first `reportHistory`. Clients may calculate only display countdown/progress from `resolveAt`; they MUST NOT infer score, thresholds, rounds, or solve state from raw reaction counts.
- Analytics responses include `page_views`, `fault_reports`, and `edit_count` for every caller. `page_views_by_source` and `series_filter_entries` are additionally available to authenticated users whose server-computed level is at least 15 when page views exceed 1,000, and remain available to official arcade accounts and `admin|moderator` callers. `direction_clicks`, `visit_verifications`, and `distinct_visitors` remain omitted unless the caller is an official arcade account or a `admin|moderator`. The web summary card remains staff-only; lower breakdowns display collecting for non-staff viewers until page views exceed 1,000, while staff see them immediately regardless of view count. Both states retain a September 30, 2026 collection-start caption.

## First-party Native sessions

Native app credentials are separate from Web JWTs, bot keys and partner grants.
The executable passes an exact client/callback allowlist in
`Config.NativeAuthClients`; an empty list registers no `/native` routes and binds
no Native authentication anywhere, so deployments without `MUSECAT_NATIVE_*`
behave exactly as before.

- `POST /native/session/code` needs an active Web session and issues a one-use
  code bound to the client, callback and an S256 PKCE challenge (120 seconds).
- `POST /native/session/exchange` consumes the code once and returns a 600-second
  access token and a 30-day refresh token for one device family.
- Exchange and refresh check the account and rotate credentials in one transaction.
  A policy denial returns 403 before consumption. Unknown or expired credentials
  return 401. Storage failures return 500 and do not signal session expiry.
  The response uses the committed credentials without a second database lookup.
- `POST /native/session/refresh` rotates both tokens. The account restriction is
  checked before the refresh token is consumed, so a temporarily restricted
  account keeps a usable refresh token. Replaying a consumed refresh token revokes
  only that device family. `POST /native/session/revoke` revokes it explicitly.
- Changing the account token key, withdrawing, or removing the client from the
  allowlist invalidates existing Native sessions.
- Shared first-party routes opt in per operation by binding
  `nativeauth.FirstPartyAuthentication`. Paths, payloads, permissions, rate
  limits and changelog/XP rules stay identical to the Web route. An invalid
  Native bearer never falls back to a Web cookie. Native responses are no-store.
- Raw collection APIs, bot routes and routes that were not selected do not accept
  Native tokens.
- Each code issuance prunes expired codes and expired or revoked sessions with
  their refresh tokens. The `idx_native_refresh_session` index supports cleanup
  by session ID. Consumed tokens of active sessions remain available for replay
  detection. The public exchange and refresh endpoints have default rate limits.
- GTK, hours and SNS updates accept an optional `base_*_id`. When present and
  different from the current section relation, the write returns 409 without
  changing relations, changelog or XP; omitting it keeps last-writer-wins.

### Native APNs push

APNs is another delivery channel of the existing notification fan-out, not a
parallel system. `Config.NativeAPNs` carries the topic and environment the
executable can deliver to; its zero value keeps
`GET /native/user/notifications/apns` at `{available:false}` and registers no
other APNs route. Core never loads keys or sends pushes; Backend Full owns the
provider, the delivery worker and the test-send route (`Config.NativeRoutes`).

- A registration is a private `user_notification_device` row whose endpoint is
  `apns://<environment>/<topic>/<token>` and whose subscription JSON records the
  native session family. Events, report preferences
  (`arcade_report_subscription.device`) and delivery receipts are shared with Web
  push devices unchanged.
- Re-registering in the same session keeps the device ID and its preferences. A
  token claimed by another account or session moves to the caller; the old row is
  deleted with its pending deliveries and preferences.
- Delivery and test sends require the registration's session family to be live
  and the account active; otherwise the device is deleted without sending. APNs
  410 and BadDeviceToken/DeviceTokenNotForTopic delete the device unless it was
  re-registered after the reported invalidation time.

## Core and Full migration boundary

Core's migrations define the reusable schema/API contract and are verified only
against a fresh Core bootstrap database. **Full MUST NOT import Core's bootstrap
migration package**: existing Full installations have an independent migration
history.

Core MUST NOT contain a migration that transforms existing production or Full
rows. If a release requires data backfill, catalog conversion, pointer changes,
or any other transformation of an existing Full database, Backend Full owns a
separate guarded forward migration for that operation. Core may document the
required preconditions and expose the API/schema needed by that migration, but
the data migration itself belongs in Full.

Schema-only contract changes in Core must remain safe for a fresh bootstrap and
must not be described as a Full migration. Full applies its own local schema or
data migration according to its independent deployment history; it must never
execute Core's bootstrap package or fabricate a Core migration record.

Deployment order is mandatory: first publish the Core release containing the
custom API/schema contract; then bump Full to that exact contract and apply any
required Full-owned forward migration. Full MUST NOT apply a data migration
until the pinned Core API can round-trip the new fields and enforce its
preconditions.

## Frontend response and error contract

| Endpoint class | Required behaviour |
| --- | --- |
| public detail/search | private ids are `404`; public/closed remains visible |
| operating discovery | excludes closed and private records |
| authenticated draft API | `401` for missing token, `404` for inaccessible private id, `403` only for an identified forbidden mutation |
| list pagination | clients consume `page`, `per_page`, `last_page`, `total`, and `items`; never infer a full dataset from one page |
| validation | `400` for malformed/invalid client input, `409` for state conflicts (published draft delete, duplicate report, published atom delete), `503` for required geo dependency failure |
| review | only `admin|moderator`; outcomes are `upheld`, `dismissed`, or `actioned` |

## AI change checklist

Before changing code, an AI agent MUST classify the change and complete every applicable item.

| Change type | Required work |
| --- | --- |
| route/request/response/status | update `docs/openapi.yaml`, this contract if policy changes, handler tests, and examples |
| visibility/role/read rule | update matrix, custom handler tests, raw REST regression tests, and OpenAPI `404/403` documentation |
| arcade schema/rules | update Core's fresh-bootstrap schema/API contract; specify any Full-owned forward/data migration separately; test Core on a fresh database |
| aggregate mutation | identify source of truth, transaction boundary, changelog effect, XP effect, and cache invalidation; add atomicity tests |
| geo/cache/network behaviour | prove no external request is inside the transaction; test cache hit/failure and persistence rollback |
| review workflow | validate parent arcade/changelog, derive editor server-side, enforce 1,200-char and duplicate rules, test strict reviewer authorization |
| frontend migration | link only custom endpoints and remove raw collection/rule/filter references |

Do not implement an ambiguous policy from inference. Record the decision in this document and OpenAPI before relying on it.


## Passport

`GET /user/passport?year=all|YYYY` and `GET /user/passport/stamps` accept an optional
`user` ID. Omit it for the authenticated active owner; an explicit ID also permits
anonymous reading according to that user's visibility. Both APIs are no-store and
use `LoadPassport`, as does legacy public `visit_stats`. Only current public arcades,
including closed venues, are included. Private venues disappear from every aggregate.

Stamp photos are resolved for the selected period in one query. Both the photo
list and its first available public file must belong to the same arcade. Arcade
detail batches visible photos and their author names in stored display order.
Missing or withdrawn authors receive the same anonymous representation. Rendering
a byline never requires assembling a user profile or a passport.

Anything other than `public` (`private`, or `pending` before the member has
answered) returns 404 to other viewers except active admins and moderators,
who receive the `full` projection. Banned and withdrawn staff have no override.
Active admins and moderators may also read the owner-level profile fields
(private series, favorites, visit statistics and settings) through `GET /user`
by ID or username. These responses are private and no-store. A `public` passport
exposes totals, country/city maps, period statistics, filters, venue stamps,
first/latest dates, every selected-period local visit date in `visit_dates` (newest
first; select `year=all` for all dates) and the year's `visit_sequence` (arcade and
day only). The owner has the same complete fields regardless of visibility. Raw GPS,
accuracy, precise timestamps and visit-record IDs remain private in every scope.

Publishing is a versioned opt-in. `PUT /user/visit-visibility` accepts `private` or
`public`; `public` requires `notice_version` equal to the current
`VisitVisibilityNoticeVersion` and records `visit_visibility_confirmed_at` and
`visit_visibility_notice` (409 otherwise). Legacy `full` is rejected with 409 and
legacy `summary` is stored as `private`; `pending` cannot be chosen. New accounts
start `pending`. The transition migration moves every stored value outside
`private`/`public`/`pending` (legacy `summary`, `full`, empty) to `pending`, is
rerun-safe, and a stored legacy `full` is read as `pending`. The record API cannot
set the visibility or consent fields for non-superusers.
`visibility` in the response (`owner` or `full`) tells the web which projection was applied.
`city_catalog_available=false` distinguishes missing reference data from zero cities.

Periods use stored local `visit_day`; active days deduplicate those date strings even
across countries. New discoveries use lifetime first chronological verification.
Distances use current locations, with both consecutive endpoints inside the selected
period; missing locations and excluded period records break a segment. Totals are
straight-line distances, not actual travel or play time. Month series include zero months.

Passport cities are the arcade's stored `city` key resolved against the embedded
catalog, so catalog names apply retrospectively. An empty or unknown key is
unclassified; those arcades remain in country and venue totals. `estimated`
cities come from the nearest-seat fallback for countries without city boundaries.
Rows missing admin1 are skipped during import. Address-based candidates require a
named alias and use coordinates only to reject distant homonyms (50 km sanity limit,
not a boundary). Every address candidate remains unapproved until operator review.
The catalog can be populated from the global allCountries extract; cities500 is a
smaller operational starting point and does not cover every settlement. GeoNames import and candidate review are explicit Full operations, outside requests and
transactions. Core's schema migration bootstraps only a fresh test database.

`POST /arcade/visit` additionally returns `first_visit_to_arcade`, true only for the newly
committed first visit; duplicate same-day requests return false and never award another
stamp or XP. Clients must acquire a fresh GPS position when the user explicitly starts a
Passport check rather than submitting persisted coordinates. The measured point must be
within 100 meters of the arcade (300 meters for staff or active supporter benefits), and reported GPS accuracy must be at most 150 meters.
The first visit awards 5 XP and a revisit awards 2 XP. Passport is GPS visit evidence, not play evidence.


### Feedback and small image upload limits

`POST /support_feedback` accepts a non-empty message up to 13,000 Unicode code points,
including any frontend classification or reply-email metadata. The frontend retains
its 1,200-character general and 12,000-character error-report input limits. Core's
fresh schema declares the stored limit explicitly; Full upgrades existing schemas
with its own guarded forward migration and preserves any larger operator limit.

`GET /user/feedback` requires an active user, always scopes createdBy to that token,
and returns that user's records (all statuses by default) newest first, with an
optional status filter. Foreign createdBy query parameters cannot change the scope.
Anonymous submissions cannot be claimed. Withdrawn and banned accounts are denied.
The existing admin/moderator queue remains separately protected. The own-history
DTO contains id, message, status, createdBy, photos (filenames), created and updated;
it does not change file authorization.

Flag uploads accept 3 images of 15,000,000 bytes and a 46,048,576-byte encoded body.
Notice create/update accepts 3 images of 5,242,880 bytes and a 16,777,216-byte body.
Both verify actual file contents and return 413 for file/body overflow; excessive
counts or non-images return 400. Files are multipart-only, never JSON file objects.
The frontend shares each feature's limits across UI, service and bounded BFF reader.
Existing stored attachments are preserved when updates omit photos. These checks do
not change arcade visibility, author/reviewer permissions, XP or history semantics.

### Profile background framing

`background_position` stores x/y cover anchors (0–100), optional zoom (1–4, default 1), and clockwise rotation (0/90/180/270, default 0). Anchors apply after rotation. Preserve the full image; these are rendering transforms. Legacy x/y-only JSON remains valid within the existing 128-byte field, so no schema migration or data backfill is required. Publish this Core contract before updating Full’s pinned Core dependency and deploying frontend transform writes.

## Year-end recap

`GET /user/recap?year=YYYY` returns the active owner's recap and share state;
`PUT /user/recap/share` creates or updates the owner's single share for that year
(`with_place` opt-in), and `DELETE /user/recap/share` removes it at any time. Reads
and share saves are open only from 2026-12-15 00:00 to 2027-02-01 00:00 KST
(`MUSECAT_RECAP_PREVIEW=1` overrides this for local/dev only). Public
`GET /recap/share/{id}` stays readable from 2026-12-15 with no end date and is
no-store. Banned or withdrawn owners return 404. Shares live in the locked
`user_recap_share` collection (unique user+year); ids are only ever returned to the owner.

The public card and `story` are built from an allowlist. They never carry arcade
ids, names or coordinates, visit dates or routes, username, level, per-domain XP,
ranks, views, own photos, community or service data, and hidden badges are reduced
to a count. Places are limited to cities (id, names, arcade count, city centre) and
only appear while `with_place` is set and the passport is `public`; when visibility
leaves `public`, `with_place` is cleared and needs a fresh opt-in. Photo counts are
uploaded public photo atoms, not gallery revisions. Rate limits apply to the public
share read, the owner read and share saves.

## Public aggregate execution

`GET /stats` caches successful public aggregate snapshots for 30 minutes per
application process. Expired successful snapshots remain available during a shared
background refresh for at most another 30 minutes. Failed background refreshes
retry after 30 seconds, without extending snapshot lifetime. Cold or more than
one-hour-old snapshots wait for a refresh and return an error if it fails. A
refresh has a 12-second database deadline and survives an individual viewer's
disconnect, while that viewer stops waiting immediately. The daily page-view
aggregate uses a partial covering date/group index and preserves public-only counts.

Both arcade-update aggregates remain uncached, propagate request cancellation
to SQLite, and cap database work at 12 seconds, below the web transport's
15-second timeout. Failed result iteration must not return a partial success.
History pages obtain their total from the same query as the selected blocks;
only an empty page needs a separate count. The aggregate connection is released
before detail enrichment borrows another connection.

## Public arcade summary timestamps

`ArcadeSummary.updated` exposes the persisted `arcade.updated` aggregate timestamp, including in `GET /arcades`. Content mutations and rollbacks save the aggregate root, so sitemap consumers can use this value as the page modification time. Candidate snapshot rebuilds and read requests never substitute the current clock time. The existing public/closed/private visibility rules are unchanged.

### Deployment visit policy extension

Core does not own deployment-specific abuse detection, sanctions, schemas, or API routes.
Full can register a visit policy evaluated inside the visit transaction, after the
same-day duplicate check and before XP or a visit is created. A returned restriction
code is committed and returned as a generic 403. Policy failures roll back the request.
Full can decorate new visit records and supply a trusted, server-owned aggregate SQL
condition for visit-derived rankings and counts; Core defaults to unrestricted visits.

Community post media accepts up to eight ordered JPEG/PNG/WebP/GIF files, each at most 10 MiB, through bounded multipart POST/PUT. Active profile achievement galleries apply author/flair/has_images filters before count and pagination; media has public originals and thumbnails, while translations continue to cache text only.

`price.list[].title` accepts a string or number, including numeric credit counts.
Game mutations preserve numeric titles in existing revisions and new requests.
Historical revisions remain immutable; an untouched numeric title does not count
as a changed entry for changelog or XP.

Delta mutations validate fields and catalog references only for submitted add/modify
items. Untouched active revisions are copied without revalidating their price,
tags, or cabinet compatibility. The resulting list still enforces durable-entry
and version/cabinet uniqueness, and base-state concurrency checks remain required.

## Arcade moderation tools

`GET /moderation/arcade/requests` lists all `arcade_request_admin` records,
including general inquiries, edit reports and rollback reports. Active users with
`admin` or `moderator` assignments may resolve a request through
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

## Home dashboard aggregates and history

`GET /stats` retains legacy `flag_count` (reports plus reactions) and adds
open/resolved report counts, verified visits respecting
deployment aggregate policy, and cumulative page views. All totals exclude private
arcades and include public closed venues. Page views deduplicate `event_group`
across game-series rows. `page_view_count` retains the cumulative total since
September 30, 2026. `page_views` contains exactly 30 daily UTC counts, from midnight
29 days before today through today, with zero for inactive days. Dates before that
window are never returned. `page_views_mode: "daily"` distinguishes this series from
the former cumulative response, so clients can support the transition.

`GET /arcades/updates` is the public Summary API: no query parameters are
accepted, and at most six latest distinct-arcade blocks are returned. If the six
newest are all KR and a non-KR arcade has history, the newest non-KR block replaces
the sixth entry. Results remain in descending activity order. Fewer are returned
when fewer eligible arcades exist; no foreign entry is invented if none exists.
Concurrent public summary reads share one bounded aggregate query, without a retained response cache. A canceled caller does not cancel other readers.

`GET /arcades/updates/history` requires user authentication and returns `items`,
`page`, `per_page`, `last_page`, `total` across chronological blocks, including
older blocks for the same arcade. Passport verifications are excluded before
block grouping and pagination. Both endpoints exclude private and closed arcades.
Blocks retain `id` as the arcade ID and expose `update_id` for activity identity.
The public endpoint cannot expose additional history through page/limit overrides.

`flag_reaction_count` separately counts reactions on public arcade reports while
`flag_count` continues to include both reports and reactions.

## Arcade analytics acquisition sources

Page views and direction clicks accept `direct`, `search` (site search),
`nearby`, `other`, `poster`, `google`, `naver`, and `bing`. Values are trimmed
and lowercased; missing or unrecognized values fall back to `direct`.
The web arcade-detail route prioritizes an explicit `source` query parameter
(e.g. `source=poster` for poster QR codes). Without it, the incoming Referer
hostname identifies Google (including country domains), Naver, or Bing and
passes the resolved source to both page-view and direction-click recording.
Missing, malformed, or unrecognized referrers remain `direct`. Raw referrers
and search terms are not stored, and historical `direct` events are not reclassified.

## User and support moderation

`GET /moderation/user/profile?user=<id>` is a private, no-store read for active
admins and moderators. The target may be active, restricted or withdrawn.
Look up the original account ID and keep this data out of public profiles.
Return the recorded signup and withdrawal times, current account restriction,
incoming report totals and open counts, and the first and last authored edits.
Omit unknown dates. Automatic withdrawal cooldowns are distinct from sanctions.
Edit totals follow the staff view of `/user/changelog`, including private drafts
and changes without an XP award. Closed reports do not imply wrongdoing.

XP uses the stored balance and uncapped level. Group positive grants and
reversals separately by activity, keeping unrecognized deltas under `other`.
Only direct publication, edit and photo XP is linked to existing arcades.
Visit XP is aggregate-only. Never include visit locations or times, grant
keys, former profile data, email or its hash, free-text reasons or reporter
identities. This read does not mutate the ledger or restore an account.

Active admins and moderators can list all user reports with
`GET /moderation/user/reports`, update their `waiting|processing|done` status
with `PUT /moderation/user/report`, and list/create/update/delete bans with
`GET /moderation/user/bans` and `POST|DELETE /moderation/user/ban`.
Bans use the user's ID and normalized email hash, preserving auth restrictions.
An omitted expiry is permanent; a supplied expiry must be a future RFC3339 timestamp.
`PUT /support_feedback` updates feedback status to `waiting|recognised|solved`.
These administrative mutations do not grant XP or write arcade content history.
`GET /subway/map/history` uses the existing active administrator guard and lists
all versions, optionally restricted to `center|busan`, newest release first.

## Test account creation

`POST /moderation/user/test-account` requires an active admin or moderator.
It accepts email, username (4–15 ASCII letters/digits), password (8–71
characters), and nickname (1–25 characters, no flag emoji). The user and matching
user_info are saved atomically with ordinary roles and standard profile visibility.
Email and case-insensitive username duplicates return 409. No password or new
session token is returned; the caller keeps their session. The endpoint does not
change collection-wide password authentication or verify the supplied email.

## Official arcade account creation

`POST /moderation/user/arcade-account` requires an active admin, moderator, or designer.
The designer role grants this provisioning capability only; strict reviewer routes remain
restricted to admins and moderators. The input follows the test-account fields and
adds a required `arcadeId` identifying an existing public arcade (open or closed).
Creation atomically saves the user, profile and an owner membership for the selected arcade.
Missing/private arcades return 404; duplicate email or username returns 409.
Client-supplied tags, ownership arrays, verification flags, and extra privileges are ignored.
The response contains id, email, username, nickname, and arcadeId, never a password or
session token; the caller keeps their session. This user provisioning does not edit arcade
content, award XP, or append arcade changelog rows.

Password authentication accepts email or username. Web official-account sign-in uses the
username identity and validates the resulting official role and arcade ownership before
issuing its session cookie. Normal web user sign-in continues to use Google OAuth.


## Official arcade account credential management

`PUT /user/arcade-account/credentials` is available only to active owners
with at least one existing arcade membership. It accepts
`currentPassword` and an optional `email` and/or `newPassword`; at least one must
actually change. Current and new passwords preserve whitespace. Email follows the
same normalization and uniqueness rules as account creation. The fresh user role,
restriction, current password, duplicate-email lookup and credential writes are
checked together in one transaction. Incorrect passwords return 401, duplicate
email 409, and invalid/no-op requests 400. Email changes clear verification and
email visibility. Both changes rotate the token key, invalidating all prior
sessions; no token, email or password is returned. The web client clears its session
cookie only after success and returns to official-account sign-in.

`POST /user/withdraw` requires the exact current password for official accounts,
even if they also have an OAuth link. The existing anonymization and 30-day
re-registration policy remains in effect. Withdrawal revokes all active staff roles and
arcade memberships atomically, releasing official management without deleting
arcades or contributions. Ordinary OAuth withdrawal retains its password-free flow.
These account operations do not award XP or write arcade content history.

## Official arcade profiles

Arcade detail and authorized draft detail include `admin.officialAccountIds`, an
ordered list of non-withdrawn users holding an active owner membership for
the arcade. Creation authorship alone does not establish official ownership.
Profile details continue to use the public `/user` projection.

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


## Photo capture dates

Photo atoms keep `created` as their actual upload timestamp and store optional
`captured_at` separately. The web client extracts EXIF DateTimeOriginal and
OffsetTimeOriginal before normalization and sends an index-aligned JSON array to
the photo upload endpoint. Offsetless camera times use the venue timezone, or UTC
if absent. Invalid and future capture dates are ignored. No file modification date
is used as evidence of capture. This metadata is user supplied, not verified proof.
Photo labels and automatic campaign freshness use captured_at then created;
updated is never evidence of a new photo. Gallery membership/order, pending-photo
list order, audit history, and XP event timestamps do not change. Full owns the
existing-data field migration and explicit offline, fill-only EXIF backfill. It
must not rewrite immutable changelogs or fabricate dates for stripped images.

## Arcade report destination and device alerts

`GET|PUT /arcade/report-settings` require an active `admin|moderator`, or an owner assigned to that arcade. Staff may manage private/closed arcades. Default mode is `internal`; `external` requires an HTTP(S) contact without URL credentials or a phone number. Settings are stored on the arcade aggregate in a short transaction. This operational configuration awards no XP and does not create a content revision/changelog.

Detail admin metadata exposes `reportSettings` and `canManageReports`. Game expansions suppress all flags/history while external reporting is enabled, including orphan flags. Existing flags, reactions and resolution timers are preserved. POST flag and reaction reject external mode with 409/REPORT_EXTERNAL, rechecked inside the transaction. Returning to internal mode shows only reports eligible under their current resolution state; it never resurrects solved reports. Hidden reports keep normal stale-resolution schedules (currently 120 days to start stale resolution).

`PUT|DELETE /arcade/report-subscription` store/remove a device per arcade and authenticated user. Repeated registration is idempotent; explicit registration transfers the browser endpoint away from other accounts on a shared device. DELETE may remove only the caller's subscription even after loss of ownership. Raw collection APIs remain locked. Browser subscription endpoints are restricted to HTTPS browser push providers, including Google FCM and the exact Chromium staging host `jmt17.google.com`; keys are validated before persistence. Endpoints and secrets are never public data.

`POST /arcade/report-subscription/status` reads only the authenticated manager's subscription for one arcade and device. It returns a private, no-store enabled boolean, never endpoint credentials. Full registers `POST /arcade/report-subscription/test` to send directly to that same registered device using its VAPID sender, with current ownership and internal-mode checks. Provider acceptance is distinct from notification display; expired registrations are removed. Neither operation writes a report, changelog or XP.

Report creation atomically inserts the account inbox event and one durable `user_notification_delivery` per eligible device with the flag and XP. `arcade_report_delivery` is a locked migration archive; no new writes or dispatch target it. External network delivery belongs to Full, outside transactions. Full rechecks current arcade ownership, withdrawn state, report mode and solved state, sends game/severity/message previews, records receipts, retries up to five times with exponential delays, and removes 404/410 endpoints. Delivery is at least once; notification tags collapse duplicate browser notifications. Revoked ownership and external mode cancel pending delivery. Configuration and VAPID keys are selected only by the executable.

## Unified user notifications

`user_notification` is a private, account-scoped inbox. `user_notification_device` stores one authenticated account per browser endpoint; `user_notification_delivery` is its durable per-device outbox. Raw collection access is locked. Core defines fresh-bootstrap schema; Full alone applies the guarded forward migration. Existing arcade report subscriptions are promoted idempotently without requesting browser permission again.

New arcade reports create inbox events for current official owners and explicitly subscribed managers. Reactions create an event for the report author, excluding the reacting author themselves. Event insertion and delivery enqueue happen in the originating content transaction. A unique `(user,event_key)` prevents duplicate event creation. Deleting a source report/reaction cascades to its inbox event and queued deliveries. No extra XP or arcade changelog is awarded.

The custom `/user/notifications` APIs require an active authenticated account. List/read/device operations never accept another user id. Lists are newest-first, use a before-id cursor (20 visible entries per response), expose an unread count, and recheck source visibility and management access. External-reporting arcades are suppressed. Read state is persistent; marking a foreign notification read is a no-op. Device endpoints stay in bounded request bodies, not URL queries or responses. Public VAPID configuration is supplied by the frontend server, never the private key.

Each inbox request resolves current staff and owner assignments once for
visibility. The account's unread count and page use the same SQL conditions
for access, announcement locale, live community sources and conversation
membership. A conversation contributes its highest received sequence, and a
community group contributes its latest live event. Both are selected before
filtering for unread state or applying the cursor. The count covers the
whole visible inbox, including groups beyond the page. The page query fetches
at most 21 rows in descending creation time and ID order. The 21st signals a
next page. Report, community and message details load in batches for the 20
returned items. Counting can still scan eligible events inside SQLite.

Read acknowledgements update only unread rows owned by the authenticated user.
A selected message covers its conversation through the displayed sequence.
A selected community event covers its group through the selected creation time
and ID. Marking the full inbox read uses one update and preserves timestamps,
event identities and push receipts. Each affected account gets a single
`notifications.changed` event after commit. Retries with no changes and rolled
back transactions send no invalidation.

Push is an explicit per-device browser opt-in; the in-app inbox is always enabled. Enabling through either the arcade compatibility API or the unified device API stores credentials only in `user_notification_device` and transfers a shared endpoint away from any previous account. `arcade_report_subscription` is a device relation with an enabled flag, not a second credential store. Disabling removes only that account/device, including its legacy arcade subscriptions and queued deliveries. Full validates current account/ownership/source visibility before dispatch, uses the existing VAPID sender outside transactions, retries up to five times (including failed expired-endpoint cleanup), removes expired endpoints, and dispatches only the unified outbox. Full consolidation maps every legacy receipt into that outbox before removing duplicate subscription credentials. Existing retries and completed/read state are preserved; source receipts remain archived. Pending reports from before inbox migration remain deliverable. Full's `/user/notifications/test` sends only to the caller's registered device and confirms provider acceptance, not OS display. The frontend polls unread state and refreshes on opening; it never prompts for browser permissions during a read.

## Private inquiry conversations

`support_feedback` preserves the original inquiry and photos. `support_feedback_message` stores immutable, chronological replies. `/user/feedback/thread` GET/POST/PATCH is restricted to the authenticated active inquiry author, current official account of the scoped arcade, or strict support staff (admin/moderator). Inaccessible ids return 404. The staff label and author are always server-derived. Replies contain up to 4000 characters and/or up to three images (15,000,000 bytes each; content-sniffed image validation matching initial inquiry uploads), and paged reads return the newest 50 in chronological order, with a private cursor for older messages.

Reply, inquiry status and `feedback_reply` notification/queue writes share one transaction. Staff replies notify the inquiry author; ordinary MUSECAT inquiry replies notify current strict staff. Arcade inquiry requester messages notify current official responders, with canonical explicit mentions additionally notifying staff; legacy/guest messages have no mention metadata. Senders and restricted accounts do not receive notifications. User follow-up returns status to waiting; staff reply changes it to recognised. Original guest submissions remain supported, but guests have no authenticated conversation or inbox. Existing status review remains available. Feedback notifications recheck ownership/strict staff permissions when listed or delivered; revoking staff access hides them. Arcade/flag notification relations are optional so private inquiries do not fabricate arcade references. Push uses generic copy without private inquiry text. Raw reply collection API rules remain locked.

### Arcade-scoped inquiries and push locale

`/support_feedback` submissions may set `arcade`; public arcade inquiries accept guests unless the current official account has enabled `loginRequired`. The arcade must be public or accessible to the submitting user. A nullable, non-cascading parent relation preserves inquiry history when the arcade is removed. Current official owners may access only inquiries for arcades they manage; ordinary MUSECAT inquiries remain author/staff only. Exact current `owns` plus official management policy is rechecked for every thread read, append, inbox list and push delivery. Current strict staff retain access. `/user/feedback?arcade=<id>` lists the user's authored and officially assigned inquiries; staff may read the arcade-scoped queue. Other owners see none. Original moderator/edit-report and closure history is retained in its existing queue; new contact submissions use conversations without exposing historical moderator submissions to newly added recipients.

New arcade inquiries create `feedback_created` notifications for current official accounts and strict staff. Replies by the requester notify current responders; official/staff replies notify the requester. The snapshot distinguishes staff and official replies; current authorization governs visibility independently of historical role labels. Each message can generate independent per-device deliveries. Devices sync locale through authenticated PATCH `/user/notifications/device`, which may update only an already registered endpoint for that account. It never opts a user in, transfers ownership or prompts for permission. Real and test pushes use the stored device locale.

### App beta interest

`/user/app-beta` records interest in the native app beta before recruitment opens. It stores one `app_beta_interest` row per active user with only the platform (`ios`/`android`), device model and OS version, plus a server-side level snapshot; store invitation emails are not collected at this stage. Registration requires level 15, re-checked on every write. Users below the level may store one `app_beta_level_alert`. A `user_level` update hook that crosses level 15 consumes that alert and creates one `app_beta_level` inbox notification (event key per user) with device deliveries in the same transaction as the experience change, so the notice is sent at most once. Both collections are locked; Full owns the production migration.

- A `fixed` flag reaction from a current admin/moderator or the official owner assigned to that arcade resolves immediately regardless of level. The reaction attribution and notification/XP transaction are preserved; other users retain the existing resolution-voting delay.

Inquiry participants can PATCH `/user/feedback/thread` with `status: solved` to resolve or `waiting` to reopen without posting a reply. Current access is rechecked inside the status transaction; foreign and revoked participants receive 404. This operational status change does not award XP or alter message history. Replies retain the existing waiting/recognised transitions.

### Arcade inquiry destination

`arcade.inquiry_settings` is independent from `report_settings`. `PUT /arcade/inquiry-settings`
accepts internal, external, or disabled mode and the validated HTTP(S)-URL/phone contact shape (guide up to
2000 characters). Only current assigned official owners and strict admin/moderator users
can configure it. Arcade detail returns `admin.inquirySettings` alongside current exact official
account IDs. Missing, empty, or invalid persisted inquiry mode defaults to disabled with
`configured: false`; saved internal/external/disabled modes return `configured: true`. This flag is
derived from persisted mode and is never stored or trusted from clients. Explicit OFF requires no
external contact. New arcade-scoped support submissions return 409 `INQUIRY_DISABLED` for disabled
mode or `INQUIRY_EXTERNAL` for external mode while an official account exists, checked in the creation transaction.
Existing conversations, replies, attachments, notifications and their access policy are retained.
Without a current official account, new inquiries target MUSECAT moderators and ignore a retained
external or disabled setting. Explicit moderator contact from the external destination opens a general private
MUSECAT inquiry, which is not shared with arcade owners. No historical private inquiries migrate.
Core defines fresh bootstrap only; Full owns the guarded forward schema migration.

Both destination settings accept a guide of up to 2000 Unicode code points and a contact
value of up to 2048. Their JSON fields allow 32768 bytes, including UTF-8 and JSON
escaping overhead. Full widens only the known 8192-byte predecessor or accepts the
already upgraded 32768-byte schema; unexpected field types or capacities fail closed.
Existing settings values are preserved. Both Core settings endpoints and their web BFF
routes accept at most 65536 request-body bytes, covering the settings plus JSON envelope.

### Private inquiry reply attachments

Reply POST retains JSON text compatibility and accepts bounded multipart `feedbackId`,
`message` and repeated `photos` fields. Empty text is allowed only with an image; blank
replies are rejected. Uploaded files use the existing image validation plus a private,
protected `support_feedback_message.photos` field. GET/POST reply DTOs include filename
arrays. `GET /user/feedback/thread/photo?id=<replyId>&file=<filename>` and
`GET /user/feedback/thread/photo?feedbackId=<inquiryId>&file=<filename>` recheck current
parent inquiry access and exact file membership before serving private, no-store bytes.
Exactly one record selector is required; ambiguous selectors return 400.
Raw PocketBase file delivery is denied; leaked filenames never grant access. Original
inquiry photos are protected by the same policy; filenames and stored files are unchanged.
Guest submission receipts grant no attachment read capability. Message persistence, status transitions and inbox/push
queue insertion remain one transaction, including image-only replies. Core defines fresh
bootstrap; Full's guarded forward migration preserves existing messages and locked rules.

Arcade inquiry settings include `loginRequired` (boolean, default false) in the existing
JSON configuration and public detail `admin.inquirySettings` capability. Only current
assigned official owners and strict staff may save it. New anonymous internal inquiries
return 401 `LOGIN_REQUIRED` when enabled, rechecked in the creation transaction. External
mode still returns 409 first; without a current official account, retained owner routing
and login preferences do not block moderator contact. Guests cannot create inquiries for
private arcades. Guest inquiries keep an empty `createdBy`, appear in the official/staff
queues, and notify current responders through the existing atomic inbox/push flow. Guest
receipt does not issue a conversation token, expose private reads, or introduce guest chat
or reply delivery. Existing historical access/status behavior is unchanged. No schema or
production data migration is needed for this optional JSON key.


Notification storage consolidation uses a guarded Full-only data migration. Core
bootstrap defines only the empty canonical schema. Endpoint owner conflicts, orphan
references, incompatible fields and unaccounted source deliveries abort the entire
transaction. Existing canonical credentials win over older same-owner key rotations;
conflicting legacy-only credentials fail closed. Historical events synthesized during
cutover start read, while existing inbox read state is unchanged. Explicit per-arcade
opt-outs affect report pushes only, leaving personal notifications and other arcades
on the same device enabled. Completed transport receipts are retained 90 days;
cleanup records archive completion proofs before deletion, and inbox event identity
continues to prevent duplicate enqueue. Unread inbox events and pending/exhausted
receipts are never retention-deleted. Inbox reads use indexed keyset batches plus
unread-only visibility scans, not a full read-history load.


`GET /user/arcade-inquiry-onboarding` requires an active authenticated user and reloads their current
role and ownership. Only current official accounts receive their currently owned
arcades, including already configured arcades as `{items: [{arcadeId, arcadeName, settings, reportSettings}]}`. Staff-only accounts receive an empty list.
Private names are available only within this ownership scope; missing arcades are skipped and missing
basic relations produce an empty name. The response is private/no-store. Existing explicitly configured internal/external/disabled choices are preserved without data rewrites.
The independent `reportSettings` is the current report routing settings read from each owned arcade.
This setup endpoint supports the notification-initiated dashboard funnel; login does not open a dialog.


The account-scoped `arcade_setup` notification invites every active official account to
set up the new admin dashboard, independently of saved reporting/inquiry modes. Its generic message
is `새 관리자 대시보드를 설정해주세요` and destination is `/account/arcade-dashboard/setup`.
`usernotification.EnsureArcadeSetupNoticeTx` rechecks the current user, withdrawal, current membership, and
active bans, then inserts at most one `arcade_dashboard_setup:v1` event per user with no actor or
arcade relation. Existing notices and their read state are untouched on reruns. Canonical registered
devices receive deliveries in the same transaction. Notification visibility rechecks the current
active owner role and is independent of OFF settings. Future official account provisioning inserts
this notice atomically. Core only defines fresh bootstrap schema; Full owns the existing-account
backfill migration. No inquiry/report settings are rewritten.

## Optional PASELI numeric prices

`price.accept` accepts `PASELI`. A numeric row (`gamemode`, `credit`, `song`, `time`, `custom_v1`, or legacy object-form `custom`) may include optional
`paseli_value` (> 0), in JPY and with PASELI acceptance. Omission means unknown,
not the base price. Base `value` may remain null for a PASELI-only price. Existing
prices and immutable history are not migrated. Representative guest rows retain
the PASELI amount alongside the base amount.

## Private messaging and shared inquiries

`service/messaging` owns conversation/party/message/read storage and the authenticated
`/user/conversations`, `/user/messaging/*`, `/user/messages/*/report`, and `/user/events`
contracts. These routes are deliberately excluded from delegated account APIs.
Raw collection rules remain locked. Core creates fresh schema only; Full invokes
`messaging.EnsureSchema` from its independently guarded migration and imports legacy
inquiry data there. Schema helpers reject incompatible existing definitions.

DM is one unique unordered user pair. Only those two active users can read its
messages/files/events; staff has no DM override. Inquiries are separate cases with
requester plus arcade or `team:musecat` inbox. Strict admin/moderator staff and
current official owners may access shared inquiries. Historical responders are not
permanent participants. Unscoped conversation lists retain every inquiry authorized
by current staff, requester or official-owner access, including unmentioned arcade
inquiries and earlier replies. The optional inbox scope narrows the list;
requesterOnly restricts public contact surfaces to the caller's own inquiries.
Mention metadata affects alerts, not conversation-list membership. Actual sender user and acting party are separately stored;
when a requester is also a responder they explicitly choose their sending identity.
Summaries expose `allowedSenderIdentities` and `allowedStatusTransitions` from the
same inquiry policy used by writes. Requesters can choose waiting/solved; current
responders can choose waiting/recognised/solved. `canManageStatus` remains a
compatibility field derived from the nonempty transition list. DM sender identities
are empty when current receive/block/account policy prevents sending.

Missing DM receive preference means everyone. Explicit opt-out remains nobody. Each new DM/send checks receiver preference,
both directed blocks, active account and current roles/ownership. Block/opt-out do
not delete old history. Repeating the effective preference or block state is a
no-op. Only a missing block makes removal succeed without a delete. Storage
failures in the DM settings API return 500. Delivery checks fail closed when
the preference store is unavailable. Conversation creation is limited to 10/minute for its
recorded `created_by` initiator; incoming conversations never consume that quota.
Reports require current message access and preserve a private
evidence snapshot without granting staff blanket DM access. Strict current staff can
review a bounded report list and each reported snapshot/its own photos through
`/moderation/messages/reports`; these routes never expose other thread messages.
Report submissions are limited to 20/minute; repeated reports return the same record. Receipt of an existing
idempotent response remains allowed after opt-out; it creates no new message.

Short transactions allocate a per-conversation sequence and persist the message,
latest pointer, inquiry status and recipient notification outbox together. Read cursors
are individual, monotonic and bounded by the latest committed sequence. Unread counts
exclude the reader's actual sender user and their party, including other staff acting for the same inbox. Status
changes do not reorder conversations. Latest summaries batch load parties/profiles,
messages, preferences, blocks and reads; no conversation-by-conversation HTTP or SQL
fanout is needed. Message text is stored once, on messaging_message.

Idempotency is unique per conversation/sender/clientMessageId. Payload comparison
uses normalized text, ordered photo byte digests, canonical mentions and the resolved acting identity;
a different payload returns 409. Messages without mentions retain the original payload
hash encoding, including imported/replayed messages. `mentions` is a bounded JSON
field (128 bytes); API inputs accept at most 16 entries, only `musecat`, canonicalized
to `[]` or `["musecat"]`. Nonempty mentions are rejected for DMs and team inquiries.
JSON and multipart initial/reply messages share validation; multipart `mentions` is a
JSON array string. Plain text never creates mention metadata. Accepted photo formats are JPEG/PNG/WebP/GIF with
three files of at most 15,000,000 bytes each. Photos are protected, and custom reads
revalidate conversation ownership and exact message/file membership. Existing legacy
storage remains in place and is read only through the authorized mapping adapter.

Existing authenticated support create/reply/status routes delegate to canonical
messaging and project their previous response shape. New authenticated inquiries do
not create another independent support_feedback message store. Guest receipt intake
and its staff queue stay on the legacy store. Full maps each historical authenticated
feedback independently, preserves the first message and replies in created/id order,
and records source collection/record/file references. It never converts guests into
synthetic users, never manufactures notifications, and initializes requester read to
the imported last sequence while preserving existing notification unread flags.
Message authors reference the current user through an optional, non-cascading
`sender_user` relation. Messages store no copied name, avatar, or role attributes.
Retry uniqueness applies only while a user or guest author reference exists, so
clearing multiple deleted authors cannot collide. Deleting an account preserves message content; a missing author displays as a
deleted user. Acting user, arcade, team, and guest identities remain separate.

Arcade requester messages notify current official responders by default. Platform
staff receive arcade notifications only with an explicit `musecat` mention; a staff
account that also qualifies as the current official owner retains ordinary owner
notifications. Inbox replies still notify the requester; an explicit mention also
adds active staff, excluding the sender. Team inquiries retain their existing staff
notification policy. Recipient accounts and bans are batch loaded, and at most 20
devices per recipient are selected in one bounded query. Notification/delivery rows
remain atomic with the message and use the existing durable delivery worker.
Queued messages recheck the same policy through `NotificationDeliverable`; existing
inbox rows retain access-only visibility. Legacy arcade/guest feedback has no mention
metadata and likewise notifies official responders, with
`FeedbackNotificationDeliverable` suppressing old queued staff-only pushes.
Notification policy does not narrow conversation access or SSE audiences.

The single-process SSE hub publishes invalidations after commit only. Conversation
audiences are resolved once per change and only their connected users are enqueued;
each recipient still receives a final current-ACL check before delivery. Each stream
receives a targeted resync when its staff or arcade membership changes,
including both accounts on reassignment after commit. A changed DM preference
invalidates the account and existing DM peers. Blocking or unblocking targets
the two accounts. Each affected device receives one resync per transaction.
Credential-only changes target the account. Unrelated arcade edits skip
invalidation. Shared display and inbox-visibility changes still resync all streams.
A native session lookup failure closes the stream without declaring expiry.
Every stream
has a 32-event queue; enqueue never waits on socket I/O. Overflow requests resync and
closes. At most four streams/user and 1024/process are accepted. Authorization and
current account state are rechecked before event delivery and every 15-second
heartbeat; streams expire after 25 minutes. No transaction/SQL rows are retained by
a stream. Reconnection catches up from persisted sequences, not Last-Event-ID. All
user_notification changes also invalidate the shared notification inbox. An external
multi-replica broker is deliberately outside the current single-container deployment.

## Announcement stories

`announcement` stores one locale-independent publication with separately authored
Korean, English and Japanese image stories. Staff (`admin|moderator`) use only
custom `/moderation/announcements` APIs. Drafts may be incomplete; publication
accepts an explicit nonempty subset of `ko|en|ja` and requires a title, 1–12 valid
PNG/JPEG/WebP images only in those selected locales. Image alt text is optional. Each slide may include a localized `link` with a 1–80-character label and an internal path or credential-free HTTPS URL (up to 2048 bytes). Links reject protocol-relative URLs, whitespace, controls and backslashes; omitted links preserve image-only behavior. Links are stored in the existing localization JSON and survive reorder and published edits. The selected
locale set becomes immutable after publication. Unselected variants
remain private to staff and never appear in public metadata or image reads.
Image text is never assumed to translate automatically. JSON metadata preserves
ordered image references; multipart replacements can combine retained file names
and per-locale `upload:N` indices. Omitted references remove old files. Files are
protected at the raw PocketBase boundary; custom image reads recheck publication
visibility. Staff may edit published content while preserving the selected locales,
publication timestamp, fan-out cursor, inbox snapshots and read/view identities.
Edits must retain complete content for every published locale and do not resend
notifications. Archived content cannot be edited. Archive is terminal and hides public
content and its inbox entries, without erasing deduplication or view identities.

Publication accepts optional `sendPush` (boolean, default true), persisted as
`suppress_device_push` for the fan-out worker. With `sendPush=false`, inbox
events are still created but no device deliveries are enqueued. Retrying publication
does not change its original push policy.
Publication captures a timestamp. Full registers the bounded fan-out worker even
when VAPID is disabled. Each transaction processes at most 100 non-withdrawn users
created no later than publication; the durable user-id cursor, one inbox identity
`announcement:<id>` per user, and matching-device outbox receipts commit together.
Restart, repeated publish or replayed batches cannot reset read/view state or
requeue existing events. Accounts created later see the public story but do not
receive historical broadcasts. Device delivery uses the existing bounded retry
worker and stable tag; OS delivery is at-least-once, not exactly-once. Each inbox
event snapshots only selected title/summary pairs. Inbox `locale=ko|en|ja` filters
announcement entries and unread counts without affecting other notification kinds.
Push queues only devices whose saved locale is selected, and rechecks that locale
before delivery; no foreign-language fallback is used. Deep links use the matching
route prefix.
No permission prompt or new device registration is triggered by publication.

`announcement_view` has a unique account/publication key, independent of locale,
device and inbox read status. `/announcements/unseen` considers only the latest
published story targeting the requested locale, rather than opening a backlog.
`/view` is idempotent. Public list/detail accept `locale=ko|en|ja` (default `ko`) and allow replay only of matching
publications; a mismatched detail request returns 404. The canonical deep link is
`/community/updates?announcement=<id>` and opens the same story dialog.

Retained legacy feedback notification links now directly target `/updates/feedback?thread=<id>`.
Setup links resolve the recipient's current owned arcade using the onboarding
endpoint's ownership rules and target `/arcade/<id>?setup=dashboard`; the legacy
redirect remains a fallback when no current owned arcade exists. Retained legacy
links remain valid frontend inputs. Neither kind needs an intermediate launcher.

Message notification inboxes project the latest received event per user/conversation,
including existing history, before keyset pagination and unread counting. Source
message/event/delivery identities remain immutable. Titles use the acting arcade or team, or the
sender's current nickname with a username fallback. Photo credits, delegated profiles
and message previews share the same masking for missing and withdrawn accounts.
Previews fetch display names without loading badges or roles solely for the title.
Previews normalize whitespace and truncate at 160
Unicode characters, with localized photo-only fallback. Access checks still precede
projection. Acknowledging one message notification clears events only through that
message sequence. Conversation read cursors also acknowledge corresponding inbox
events, without advancing beyond the displayed sequence.

Full message pushes wait at least five seconds from event creation, collapse older
queued events, and use a user/conversation tag. A successful delivery persists
`sent_at`; subsequent pushes to the same conversation/device wait at least two
minutes, retaining the newest pending message. Deferral does not consume retries.
Skipped receipts never start the cooldown. Delivery rechecks read cursors and
notification acknowledgement in addition to the existing recipient/access policy.
Only confirmed DMs include a message preview on the lock screen. Inquiries use
a localized reply notice. If classification fails, both title and body are generic.


### Inquiry status history

Only current strict staff or the current official arcade responder may mark an
inquiry status. Status values and history are internal to these responders. This is enforced by the shared summary/mutation policy, including
legacy and guest adapters. Requesters cannot read or change the internal state. Solved is not a
sending restriction: a requester follow-up reopens to waiting and a responder
follow-up changes to recognised.

Every new status transition persists server-authored `statusChange: {from, to}`
in the same transaction as the inquiry state. An explicit status action appends a
textless message with the actual sender, acting identity, timestamp and next
sequence. An automatic transition attaches the same metadata to its triggering
message. A same-status action is a no-op; message retries retain the original
transition without duplication. History, delta and realtime invalidation use the
existing conversation permissions and sequence. Status-only entries do not
create push notifications or requester SSE events, unread increments, sidebar preview changes or sorting changes. Requester history filters textless status entries before pagination, strips transition metadata from ordinary messages and send/retry responses, and returns null status and empty transitions. Legacy adapters follow the same projection. Prior history is preserved without inventing past
transitions. Full owns the guarded additive `status_change` JSON-field migration;
Core only bootstraps it for fresh databases.

Guest inquiries use the canonical messaging store and browser-scoped credentials, never synthetic user accounts. Current guest access survives intake-policy changes. Reply bots snapshot their owner configuration per inquiry; requester choices are validated and sequenced atomically. DM read cursors belong to each actual account and expose the counterpart cursor only for direct messages.

Direct-message conversations enter conversation lists only after the first message
is sent. Opening a peer DM may reuse an empty conversation without listing it for
either participant. Inquiry visibility is unchanged.

The optional boolean `visit_timeline_hidden` on `PUT /user/visit-visibility`
is independent of `visit_visibility`. It defaults to false, and omission
preserves the saved value. Profile responses return the saved flag. When true,
`GET /arcades/updates` excludes that account's existing and future visit entries;
profile Passport statistics, maps and stamps retain their existing visibility rules.
Private visits remain excluded regardless of this flag.

## Account-owned bot credentials

Personal bot keys are a distinct non-session credential for `/bot/v1` arcade
creation, information editing, notices, report/inquiry settings, automatic replies,
memo edits, analytics and conversation reads/replies/status. Issuance and use require
a completed username and current ownership, active supporter benefits, a designer assignment or staff access.
The live role is checked on each call. Owners retain list/revoke
access after losing eligibility. See [`bot-api.md`](bot-api.md) and the bot
operations in OpenAPI. A live key resolves the issuing account, rechecks
revocation, account token-key fingerprint and active-account policy, and uses the
existing handlers. Keys never authenticate web/session/raw collection APIs and
cannot issue credentials or reach moderation/account-management routes.
Official operations reuse current ownership and conversation ACL checks; removing
ownership immediately removes management access even while the key remains valid.
Public and ordinary-user reads/edits retain their existing visibility policy. Each key permits 60 calls
per minute; its quota and last use are stored atomically. Secrets are returned
once, hashed at rest, and excluded from history and list responses. Bot keys have
no automatic expiry; existing expiry timestamps are ignored. Every unrevoked key
counts toward the five-key account limit.

`service/contribution` wraps the request app and its nested transaction apps with
a verified source. Saves of new arcade, changelog and photo-atom records retain
an immutable `contribution_source` snapshot. `by`/`createdBy` remain the owner's
user ID. Bot names are private to the issuing account: custom history responses
omit the name for every other viewer, including staff. Raw record responses never
expose the stored attribution snapshot. Public UI uses an API badge without the name.
Normal records have a null source. Bot edits earn no XP; creation origins,
per-change backfill and photo eligibility preserve that policy across web/API
handoffs. Deferred rewards for actual web changes use their persisted origin,
including when a bot later publishes them. Legacy rewards are not reclassified.

Bot API rollout is independent of the developer console. Its keys confer no
authority over client registration, OAuth grants or Explorer selection.

### Deployment public-read policy

`service/readpolicy.Register` installs an optional, app-scoped check before public
game-expanded arcade detail (`expand=game` or `expand=all`), authenticated expanded nearby pages, and detailed arcade/user
history are written. It receives the actual exposed public arcade IDs; errors
abort the entire response. Core has no quota, CAPTCHA provider, or policy state.
Without registration the check is a no-op. Full owns deployment policy and routes.
Basic/location-only, photo-only and relation-ID responses do not consume game-detail quota; request rate limits still apply.

Anonymous `/arcades/nearby` responses omit `game_series` and `game`, including
`expand=true`. Guest campaign summaries are empty because they contain game
version/series bundles and machine counts. Series filtering remains available; cabinet filtering still
requires authentication. Authenticated expansion/ranking and 15-row pagination
are preserved. `/arcades` is a separate summary contract and is unchanged.

Passport stamps include the current public arcade `location` (lat/lon or null), allowing the passport map to render without per-arcade detail requests. Private arcades remain excluded.

## Aime recovery notification (retired)

The one-off 2026-11 ALL.Net recovery alert is retired. `/aime/status` and
`/user/notifications/aime` are removed, Full no longer probes, and fresh Core
bootstrap no longer creates `aime_status`, `aime_probe` or
`aime_recovery_subscription`; a Full forward migration drops them. Historic
`aime_recovery` inbox rows remain owner-only and keep their ko/en/ja rendering
(`AimeItem`) under the shared inbox lifecycle. Device registrations, inbox rows
and canonical delivery rows are never deleted to retire the feature.
`EnsureAimeSchema` stays only for Full's immutable historic migrations.

## Achievement activity and XP feedback

`GET /user/activity` includes `achievement_count` in each day and its totals.
Only the requested author's active `achievement` posts with at least one photo
count, grouped by their original `created` timestamp in the requested IANA timezone.
Existing posts contribute without a backfill. Deleted posts, other flairs and empty
media are excluded; edits do not move a post to another day. `total_count`, intensity
and `max_daily_count` include this source. Activity counts actual qualifying rows,
including posts beyond the XP cap; it never derives counts from the XP ledger.
The existing author/flair/created index bounds the query; no schema migration is required.

Achievement creation grants its actor 2 XP up to 10 XP per KST calendar day.
Comments/replies and likes on other users' achievement content share a separate
1 XP grant and 5 XP KST-day cap. Existing eligibility and stable event identities
are unchanged. Self interactions, unlike/re-like and repeated likes cannot grant
extra XP. Deleting content or cancelling a like revokes its original grant once using
`xp:community-revoke:<category>:<event>` compensation entries. Original grants
remain immutable and continue consuming their original KST-day cap; re-liking
never re-awards a revoked target. Post deletion also revokes hidden comments,
replies and likes; comment deletion preserves visible replies and their XP.
Revocation is atomic with the source mutation and applies to recipients even
when they are no longer eligible for new awards.

Successful POST post/comment and PUT like responses retain their existing top-level
fields and optionally add `xp_feedback` using the common XP feedback contract.
It is present only for a positive grant actually committed to the actor's ledger,
with previous/new balances read inside the mutation transaction, never from the
request's stale auth record. Caps, ineligible actors, self interactions, no-ops and
duplicates omit the field. Reads, edits and deletes never include feedback. Content,
XP, notification records and required state commit or roll back together; no external
notification delivery occurs in that transaction.

## Community notifications

Community mutations reuse `user_notification` and its device outbox atomically.
All seven post flairs support comments, replies and verified user mentions in
the post body. Top-level comments notify the post author. Replies notify
the author of the exact `reply_to` comment, including replies to another reply.
Self events and withdrawn recipients are excluded. Only achievement posts
generate `community_like` events. They are unique per recipient/post/actor,
never enqueue device push, and survive unlike/re-like without resetting read
state. Likes appear only while active on a current achievement.

`community_comment` groups by recipient and post. `community_reply` also groups
by the replied-to comment. Latest live event selection happens before pagination
and unread counting. Read acknowledges only that group's events through the
selected event, preserving newer arrivals. `groupKey` is stable across new events.
Retracted posts/comments disappear from inbox and queued delivery eligibility.
Queued delivery checks the current stored read state even if a worker loaded
the event before another session acknowledged it.

The server localizes `title`, `message` and group counts in Korean, English and
Japanese using the current post flair. Questions describe answers and achievements
retain their existing copy. Other flairs share the same message and use the
localized flair label as the title. Tips and news have distinct titles even
under the combined `info` filter. Missing or unknown flairs fall back to the
localized Feed title. Community notifications omit the original post title,
post body and comment text. Achievement XP, activity totals, arcade history
and report/DM preferences remain unchanged.

Full reuses its existing retry/expiry/device pipeline: the first unseen comment
push is immediate, then each recipient/post/device has a ten-minute cooldown
started only by a successful send. Queued bursts retain only the latest live
unread event. Each device is independent. No push is generated for likes.
`PUT/DELETE /community/post/view?id=...` accepts a caller-owned random `session`
(up to 64 alphanumeric/hyphen characters, body at most 1 KiB). Active account
required. PUT leases a visible detail for 45 seconds; clients renew every 20
seconds only while visible. DELETE releases just that session. Concurrent tabs
remain independent; expired leases are cleaned in bounded batches. Reading a
detail marks that account's post notifications read. Creation and delivery both
suppress pushes while any lease is live; inbox history remains available.

Notification links use `/community/{post}` or
`/community/{post}?comment={comment}#comment-{comment}`. Public original comment
reads allow the Web detail to fetch a linked older comment/thread outside the
first list page, reject cross-post targets, and focus the exact comment.

### Community post mentions

Achievement captions also maintain `community_post.arcades`, a server-derived, deduplicated multi-relation (maximum ten targets) from validated arcade mention nodes. Create and edit save the relation atomically with the post. Dashboard summary/history reads include active achievement posts with photos as `achievement` events at their original creation time, joined only to public open arcades. This activity does not mutate the arcade, award XP or create a changelog entry.

`GET /community/posts?arcade=ID` returns active photo achievements linked to one
public, non-closed arcade. The optional flair must be `achievement`. Empty or
repeated arcade parameters return 400. Missing, private and closed arcades all
return 404. A successful scoped response includes the current `arcade` ID and
canonical name even for an empty page. Clients verify this ID before rendering
results. Exact relation membership applies before sorting, counts, pagination and
game facets. A post with several tags appears once per matching venue. Text,
proximity and visit history do not establish a link or prove where a game was played.


`community_post.mentions` stores up to ten ordered UTF-16 ranges over the plain-text body, with kind, stable target ID and canonical label. The server verifies @label text, active users and public arcades; no HTML is accepted. User mentions create one durable `community_mention` inbox/outbox event per post and recipient in the post transaction. Self-mentions do not notify; edits and removal/readdition do not duplicate events. Removed mentions and inactive posts invalidate visibility and queued pushes. Arcade mentions create links without notifying owners. The ranges are a server-derived projection of canonical mention nodes for notification visibility checks.

`body_document` is the only stored caption source from launch. Its schema accepts paragraphs, text, hardBreak and stable-ID mention nodes, with limits of 64 KiB, 500 paragraphs, 2,000 inline nodes, 10,000 text characters and ten mentions. Formatting marks, HTML, embeds, links and arbitrary CSS are rejected. The response-only `body` and UTF-16 mention ranges are derived on the server. Legacy body/mention writes remain an input adapter; game/photo-only legacy edits preserve the existing document. The guarded Full forward migration converts and validates every row atomically before requiring the document and removing the legacy body column, preserving text, photos, timestamps, edit deadlines and event identities. Recovery uses the complete database/files snapshot. Author deadlines are unchanged and public translation remains disabled.

Admins may read another account's bot console through `GET /user/bot-keys?user=<id>` and `/user/changelog?user=<id>&bot=all|<key-id>`. Bot names remain owner-only; foreign key metadata omits the name and never includes secrets. Other roles cannot inspect foreign consoles. Issuance and revocation remain scoped to the authenticated owner. Public user-history summaries retain redacted bot attribution for activity badges without exposing edit details.

Community post and comment uploads validate JPEG/PNG/WebP/GIF metadata before saving. Each photo is limited to 10 MiB and 64,000,000 pixels. Header-only dimension validation avoids allocating the decoded image; ordinary 48MP photos remain supported. The pixel bound complements optimized thumbnails and does not re-encode the original.

## Hosted Explorer and developer console

`developerapp` owns the optional [developer console](developer-console.md).
Management requires an active account and the `developer_program` award.
Its grant, independent of the nickname badge selection, controls the owner's
management access. This includes the period before public badges launch.
An eligible staff member other than the owner reviews each application and
may pause selection, suspend the app or reinstate its previous status.
Revoking membership stops test access. Suspend an approved app separately.

Until first approval, only a development app in draft or pending review may
issue a test secret. Only its active owner and up to ten assigned active
testers can complete the configured flows. Editing that draft, rejection,
suspension or first approval retires the test credential and outstanding
authorizations and selections. Submitting the unchanged draft does not.
A first production configuration has no audience until approved. The last
approved snapshot remains authoritative during later edits and reviews or
rejection. Development access stays limited to the owner and named testers.

Version checks, the approved snapshot, events and capability invalidation
commit together before the registry changes. Secret rotation invalidates
outstanding selections and OAuth grants. A selection-only pause invalidates
launches and codes without affecting existing OAuth grants. Resuming cannot
revive an old selection. Withdrawal deletes owned apps and dependent grants
in the account transaction. Usage is limited to per-client daily counts.
Static OAuth clients retain their own scopes. Console clients cannot request
`arcade:read` or direct search access.

[Explorer](explorer.md) is a first-party Web surface. A browser, partner key,
bot or delegated token cannot assert its internal forwarding marker. A
marked request requires authenticated client IP forwarding and Full read
enforcement. Missing attribution, policies or guard responses stop the flow.
Search and nearby expose only counted open public summaries. The nearby
country summary cannot leak off-page IDs. Each detail is subject to the
same deployment read policy even without game expansion. Explorer never
receives a crawler or sitemap exception.

The optional picker requires an eligible client with selection enabled and
an exact redirect URI.
The server exchanges the launch handle for a browser-bound request. A
logged-in user must have been admitted to the selected detail recently and
explicitly confirm the selection. A cancellation may be anonymous. The
callback carries state with a single-use code or denial. Redemption checks
client credentials, PKCE, current app and account eligibility, and venue
visibility again in the consuming transaction. It yields only a public
venue ID, name and URL. This grants no user, directory or OAuth access.
Full owns the independent guarded migrations and read-access store.

## Provider connections and profile cards

`connections` owns the [inbound provider contract](profile-connections.md).
An operator registers providers separately from developer clients. Linking
never issues a delegated Musecat token. Authorization uses a session-bound,
single-use attempt, PKCE and a provider-specific redirect. A stable provider
subject cannot be claimed by another account. Encrypted provider credentials,
raw snapshots, grant scopes and historical comparisons remain owner-only.
Changing grants resets publication. Disconnect and account withdrawal remove
dependent state. A remote revoke failure cannot keep local access alive.

A public read only projects a fresh, eligible snapshot from storage. It cannot
contact the provider. It requires a public source, an active unblocked profile,
a non-development provider and a saved selection. Newly returned fields are
not selected implicitly. Changes check the owner and connection version.
The API filters private records and server-side identifiers, including on the
maishift detail route. Public charts are limited to explicitly shared Best
groups. The full history index, time series and chart search are private.
The Full deployment owns migration `1796900002_profile_connections.go`.
All underlying collections are closed to direct client access.

## Sign in with Musecat (OIDC pilot)

`delegation` owns confidential configured clients, consent requests, opaque grants,
registration epochs, one-use PKCE codes, rotating refresh families and optional RS256
OpenID identity tokens. `handlers/delegation` owns the HTTP surface and the projection
of account data. The wire contract is `developer-openapi.yaml`; `developer-api.md` and
`sign-in-with-musecat.md` describe the protocol and operator configuration.

The pilot scope set is read-only: `openid`, `profile`, `games:read`, `favorites:read`,
`visits:read`, `arcade:read`. Configuring any other scope fails startup. Consent
shares the account's own data regardless of its public visibility settings; the
consent response previews the values and flags private ones. Owner-only fields
(owned arcade IDs, warp, individual visit days, timeline) are never projected.
`arcade:read` covers single public arcade detail (`GET /developer/v1/arcade`) only and
runs as an anonymous reader. Nearby search is outside the pilot.

Each account route binds its authorization scope to the corresponding query.
A multi-scope token still loads only the requested resource. Profile and UserInfo
read identity, country and level without collecting awards or owner data. Games
use the stored series order, and favorites use the same ordered public-venue
query as the profile. Visits aggregate public venues in SQL, with only the most
recent local day per arcade and no photos or timeline. The consent preview reuses
these projections for its selected scopes and reads visibility settings once.

A grant is reused, not rotated, when the same account approves again under the same
client configuration: other sessions stay valid and scopes are widened. Revocation,
code or refresh replay, configuration changes, account restrictions and token-key
changes still invalidate the generation. Withdrawal deletes delegation state in the
same transaction. Full pins the exact Core revision and owns the guarded OAuth,
OIDC nonce and usage-ledger migrations; Core migrations initialize fresh databases only.

## Catalog language contract

The public catalog resolves names and supplies search terms from the managed series and version records. The management endpoint returns raw labels and aliases separately. A missing localized label falls back to English. Regional editions keep their own identity. An alias cannot change an installation or redirect an ID. Omitted optional fields survive older clients and legacy audit restores.
Notification device languages use ko, en, ja, zh-Hans, zh-Hant, vi and id. Editorial announcements retain their existing audience policy and use the English edition for the four additional languages.

Full queues historical active posts, comments and replies once when migrating to seven locales. Keep the existing cache readable for an unchanged source through retries. The worker never sends empty items. The normal edit deadline, active parent check, publication flags and optional date window still apply.
