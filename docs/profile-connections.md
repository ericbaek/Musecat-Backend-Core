# Profile connections and game records

Musecat acts as the OAuth client of a reviewed external service. A signed-in
member links their external account, selects games and chooses what appears
on their profile. Linking alone keeps records private. A first maishift link
can include a separate opt-in to share current maimai results.

This flow is independent of [Sign in with Musecat](sign-in-with-musecat.md),
[developer apps](developer-console.md) and [Explorer](explorer.md). Connecting
an account does not grant the provider any Musecat permissions. A partner that
also needs Musecat data must use its own approved client and obtain separate
user consent. Console registration cannot install a provider or change its URLs.

## Enable a deployment

1. Use matching Core and Full revisions. Existing installations need Full's
   forward migration `1796900002_profile_connections.go` even when the feature
   is disabled. Core bootstrap is for new Core databases only.
2. Set `MUSECAT_EXTERNAL_CONNECTION_KEY` on the backend to 32 random bytes
   encoded with standard Base64. Keep this key stable across restarts and
   replicas, separately backed up and out of client builds and logs. Replacing
   it without migrating encrypted data makes existing credentials and saved
   records unreadable.
3. Set `MUSECAT_EXTERNAL_PROVIDERS` on the backend to a JSON array of reviewed
   configurations. The executable reads it at startup. Invalid configuration
   fails startup. Leave both variables unset to omit the routes and jobs.
   A valid key with `[]` keeps account management and local disconnect
   available while disabling provider access.
4. Include `profile-connections` in Web's comma-separated `MUSECAT_FEATURES`.
   Keep the `Maishift_Musecat` plugin installed for the rich maishift view.
   Register `https://<web-host>/api/connections/callback/<provider-id>` exactly
   at the provider. Web verifies the current HTTPS origin and callback path.
   Disabling the Web feature returns 404 from its routes. It does not disable
   Core's endpoints, revoke grants or stop backend jobs.

There are at most 16 providers and 16 services across them. Provider IDs and
issuer strings must each be unique. Use `^[a-z][a-z0-9_-]{0,63}$` for provider,
service and metric keys. Use HTTPS endpoints with ASCII DNS hosts and port 443
or no explicit port. No IP literals, credentials, queries, fragments or raw
non-ASCII path characters. Use RFC 3986 percent-encoded paths. The default
outbound client checks resolved public addresses at dial time, ignores proxy
environment variables and refuses redirects.

### Common provider configuration

Supply these keys in each server-side JSON object. Do not put actual credentials
in examples, source control or browser configuration.

| Keys | Meaning |
| --- | --- |
| `id`, `name` | Stable provider ID and display name. The name is at most 128 UTF-8 bytes. |
| `client_id`, `client_secret`, `redirect_uri` | Provider-issued client ID (up to 256 bytes), server secret (1–4096 printable ASCII characters without whitespace) and exact Musecat Web callback. |
| `issuer`, `authorization_url`, `token_url`, `userinfo_url` | Reviewed OAuth authorization-code endpoints and exact issuer. An optional `revoke_url` enables best-effort remote revocation. |
| `client_auth_method` | `client_secret_basic` or `client_secret_post`. Choose the provider's actual method. |
| `subject_field`, `require_issuer` | UserInfo field containing a stable string subject, usually `sub`. Set `require_issuer` to true to require `iss` on callback. Whenever supplied, the issuer must match. |
| `scopes`, `services` | Base OAuth scope strings and available games. Each game has `id`, `name` and additional `scopes`. Each scope list contains at most 64 tokens of up to 256 bytes each. Use empty arrays for no entries. |
| `records_url` | Base URL for game records. For identity-only integrations omit this URL and use `services: []`. |
| `attribution` | Optional localized credit with required `en` and optional `ko` and `ja`. Each label is at most 64 UTF-8 bytes. |
| `development`, `allowed_user_ids` | Set `development: true` to restrict access to up to ten explicit Musecat user IDs. Include every tester, including the operator. An empty list admits nobody. Development grants cannot be published. Outside development the list does not restrict access. |

The provider must support S256 PKCE. Return a Bearer access token with a
positive `expires_in` of at most 366 days. If `scope` is returned, include all
requested scopes. UserInfo must return a nonblank subject of at most 256 bytes.
Issue refresh tokens for continued synchronization. A revoked grant or expired
access without a usable refresh token can remove the local connection.

Keep the issuer, client ID, endpoints, service definitions and other binding
settings stable. Changing the application secret alone preserves established
links. Editing the tester list changes eligibility without rebinding credentials.
Other configuration changes can make an existing link unavailable. The owner
can still disconnect using its current ID and revision.

### Built-in maishift configuration

Set both `id` and `adapter` to `maishift`. Supply `client_id`, `client_secret`
(the maishift application API key), `redirect_uri` and optional `region`
(`intl` by default, `jp` or `na`). The same development controls apply. Omit
the generic endpoints, auth method, subject field, issuer option, scopes and
services. Core pins the origin to `https://maimai.shiftpsh.com` and supplies
the name, attribution, endpoints and app-specific identity check.

| User choice | Requested external permissions |
| --- | --- |
| Identity only, `services: []` | `profile`, `offline.access` |
| `services: ["maimai"]` | `profile`, `records`, `offline.access` |
| Same service with `history: true` | The preceding permissions plus `history` |

History is optional. It authorizes private synchronization snapshots. It never
authorizes publishing them. New maishift grants require a refresh token.
The server periodically checks that the grant remains active, including for
private and identity-only accounts. A confirmed invalid user token or refresh
grant removes that connection and its dependent records. Transport failures,
app key errors, rate limits and local expiration alone cannot revoke a link.
A scan handles at most eight accounts per minute and waits 15 minutes between
passes. This is a fallback for revocations at maishift. Disconnecting directly
in Musecat deletes the data immediately.

### Optional sharing during the first maishift link

On the first link, the two-step setup offers to import history and to
share current profile achievements. Both controls start enabled. Explain the
audience and the selected scope before proceeding. Users can turn off either
option, link only their identity or cancel. The final action explicitly names
publication when enabled. Only after that action send the selected choices
to `POST /user/connections/start`. For both options enabled, send

```json
{"provider":"maishift","services":["maimai"],"history":true,"publish_current":true}
```

Omit `publish_current` or send `false` for the usual private flow. Only a new
production maishift link with the maimai service accepts `true`. An existing
link for this issuer returns 409. Other providers, development links and
identity-only requests cannot use this option. The choice is bound to the
five-minute PKCE attempt and consumed once. It is never accepted through
callback parameters or the completion body.

After saving the new private link, Musecat fetches the current card once.
Only a matching owner and public source snapshot may become visible. The
selection is limited to available values from the following groups.

- Region, rating, charts played, total and current-version plays, class, dan,
  stars and the number of estimated Best ratings.
- Achievement counts from AAA through SSS+, combo counts from FC through AP+
  and sync counts from FS through FDX+.
- The current new-song Best 15 and older-song Best 35 sections.

The owner can change or hide this selection later. New fields, other sections,
the player block and recent plays receive no automatic permission. An
independent `history: true` request loads the private snapshot index just as
an owner refresh would. Past snapshots, trends and controls stay private.

A private or mismatched source, rate limit, interrupted refresh or concurrent
change cannot grant publication on a subsequent retry. The link stays private
unless the owner explicitly changes it. Definitive credential revocation
still removes the link. A successful completion returns `{"ok":true}` for the
exchange. Read `GET /user/connections` for the final card, visibility and
version before any further action. Previously started attempts without the
option remain private.

## Musecat account flow

The [Core OpenAPI contract](openapi.yaml) defines the nine routes under the
**Profile connections** tag. Use an active Musecat `user` session for management.
Bot credentials, delegated OAuth tokens and native bearer sessions cannot manage
these links. Send no query parameters to management routes. POST requires a
single `application/json` object up to 16 KiB with only documented properties.
Responses carry `Cache-Control: private, no-store` and
`Referrer-Policy: no-referrer`. Redact callback queries, authorization URLs,
tokens and response bodies from access logs and analytics.

1. `GET /user/connections` returns `providers` eligible for this actor and
   `connections` they own. Use the listed service IDs. A provider removed from
   configuration may leave an account entry with empty scopes and services.
2. `POST /user/connections/start` accepts e.g.
   `{"provider":"maishift","services":["maimai"],"history":true}`. Redirect the
   same browser to `authorization_url` before `expires_at`. The five-minute
   attempt is bound to the account, session, provider and configuration.
   Starting again for the same account and issuer invalidates the earlier attempt.
3. The callback server posts `provider`, `state`, exactly one of `code` or `error`
   and any `iss` to `/user/connections/complete`. A denial consumes the attempt
   and returns 400. Restart after a failed exchange. A successful response is
   `{"ok":true}`. One Musecat account can link one identity per issuer. Switching
   identities requires disconnect. **Reauthorizing replaces all game grants,
   removes cached records and history, and resets publication to private.**
4. Read the owner list again. `POST /user/connections/refresh` takes `id`,
   `version` and `service`. Reload the list after each mutation, including a
   failed fetch. The revision is opaque and may also change during scheduled
   updates. Wait at least one minute between fetches per service and honor
   `record.retry_at`. A 200 can still mean `private` or `unsupported`.
5. `POST /user/connections/visibility` takes the same three identifiers,
   `visibility` and the complete `fields` selection. Use `private` with `[]` to
   hide the game. Use `public` with 1–30 distinct selectors available on a fresh
   upstream-public card. Valid forms are `player`, `recent_plays`,
   `fields.rating` and `sections.best_new`, substituting the actual keys.
   A selected block or table includes all its contents. Newly added top-level
   metrics do not inherit permission.
6. `POST /user/connections/disconnect` takes only `id` and `version`. It cancels
   pending attempts and deletes local credentials, game grants, cards and
   imported history. Remote revocation is best effort. Check the external
   service's connected-app settings if a separate revocation is needed.

A 409 indicates an identity conflict, stale version or competing operation.
Refresh the owner list before changing state. A 429 indicates a request limit,
concurrent fetch or backoff. Wait for the reported retry time if present. A 502
indicates an account verification or provider failure. A 503 indicates unavailable
configuration or data. Avoid automatically replaying OAuth completions.

### Web boundary

The achievements page uses same-origin `/api/connections`. Owner requests carry
`X-Musecat-Profile` with the signed-in user ID. POST also carries
`X-Musecat-Locale` and an `action` of `connect`, `refresh`, `visibility` or
`disconnect`. Only the server callback can complete a link. It validates a
short-lived secure HttpOnly browser binding and returns to the same user's
localized achievements page without forwarding callback parameters.

Public cards use `GET /api/connections?user=<id>`. The plugin uses
`/api/plugins/Maishift_Musecat/records` with `X-Musecat-Profile: 1` for both
GET and POST. Its POST body limit is 2 KiB. These Web routes are first-party
UI endpoints. External services implement only the provider interface below.

## Visibility and freshness

`record.status` is `ok`, `private`, `unsupported` or `unavailable`. Only `ok`
carries a payload. An upstream `visibility: "private"` payload can be previewed
by its owner. An upstream HTTP 403 instead carries no preview. The separate
Musecat publication setting defaults to private.

`GET /user/records?user=<id>` returns `{"items":[]}` when an active profile has no
eligible cards. Readers can be anonymous. If credentials are sent they must
belong to an active user. A missing or inactive profile, invalid supplied
session or block in either direction yields 404. The owner receives the same
public projection here as every eligible visitor.

Public reads never initiate a provider request. They use snapshots fetched less
than 15 minutes ago, reapply the field allowlist and omit unavailable cards.
The general card projection drops external subjects, connection identifiers,
omission reasons, source links, image URLs and provider-local play, song and
chart IDs. It uses the configured provider name. It cannot redact arbitrary
text inside an authorized metric, so providers must exclude confidential data
from display values.

A bounded job considers published cards for refresh after ten minutes. Fetch
failures hide the card. Confirmed privacy changes, missing selections or lost
support clear publication and require new consent. A temporary error can retain
the selection for retry. A running private history import can also refresh its
source independently of profile visits.

## maishift detail and history

An expired or misconfigured application key must never disconnect a player.
When refreshing a card, a provider outage or app authentication failure hides
the stale public result until the next successful validation. A confirmed
player-token rejection on a bearer-authenticated endpoint or a revoked refresh
grant removes the link and its stored records. A missing or malformed error
body alone does not establish that a player revoked access.

`POST /user/connections/maishift` takes the owner's connection `id` and one
`action`. It uses camelCase for adapter fields. No caller-supplied player ID,
handle, cursor, provider URL or connection revision is accepted. Refresh the
`maimai` card first. A missing, stale or inaccessible source normally returns 404.

| Action | Input beyond `id` and `action` | Result |
| --- | --- | --- |
| `view` | None | Owner view with current scores, selected region, all summary fields and history controls. |
| `chart` | `chartId` | Saved synchronization points in chronological order and optional aggregate distribution. |
| `frame` | `snapshotId` | One known historical frame. Fetch and save it first if needed. |
| `more` | None | Load the next older index page when paused and `hasMore` is true. |
| `retry` | None | Retry failed work while paused or reload the index head. |
| `resume` | None | Start or resume background import of unfinished work. |
| `stop` | None | Pause without discarding saved frames. If the source has expired this may return `{"stopped":true}`. |

All actions except `view` and `chart` require the history grant. Except for
`frame`, `chart` and the stop acknowledgement, responses contain the updated
owner view. Check `problem` and `retryAt` even after success. `hasMore` refers
to index pagination. Each snapshot's `ready` flag means its full frame is saved.
A refresh with history consent can populate the index and save the latest
matching frame. The first refresh starts background import of any remaining
snapshots. After a stop, only `resume` restarts the import. The latest owner
view may include `ownerProfile` with game name, title, tier and recorded regions.
Friend codes, avatars and playlists are not stored. Stopping
pauses bulk import, while separate card refreshes can still update the head.
A sync is a snapshot, never an individual play. No recent-play timeline is
inferred from these data.

Public eligibility requires matching authorized and public maishift snapshots
and confirmation of the same account. The public check uses no player bearer
token on the external public endpoints. A missing public handle or differing
scores prevents publication. The owner can still have a private preview.

- `GET /user/records/maishift?user=<id>` returns selected metrics and only the
  charts included by `sections.best_new` (up to 15) and `sections.best_old`
  (up to 35). The `region` string is empty unless `fields.region` is selected.
  The general public card uses `maimai DX` for its service name, even when
  the owner-facing provider configuration names a specific edition.
  `snapshots` is empty and `history`, `running` and `hasMore` are false.
- Add `&chart=<positive-decimal-id>` to read a public chart. The chart must
  appear in the exposed records or cached difficulties of an exposed song.
  A sibling difficulty never grants access to the player's other scores.
  Public `points` is always empty. A missing cached distribution is omitted.
  An absent public card or
  inaccessible detail returns 404.
- Personal achievement uses integer units of 0.0001 percentage points.
  `1007840` displays as 100.7840%. `internalLevel` is in tenths. Keep the
  provider's Best ordering, distinguish estimated ratings and treat unavailable
  data as missing. A chart summary is not a play count.
- Aggregate rating bands use exact counts. Suppressed bands and bands with
  fewer than five players have null `players` and `counts`. Use the published
  player count as the denominator. Score buckets may sum to less than the
  total. Never reconstruct missing counts or treat them as zero.
- Retain the supplied maishift credit and SEGA non-affiliation notice.
  Song metadata and aggregate data can be absent. The optional allowlisted
  jacket URL is an exception to generic card link stripping. Web requests it
  directly in the browser without a referrer for visible thumbnails and the
  song view. Never proxy or rehost the artwork. The browser contacts the
  original image host and exposes its network address. Failed or missing
  jackets use a local placeholder and never prevent reading the scores.

## Implement a game provider

Use the [records SDK](../sdk/records/README.md) on the provider server. The
dependency-free ESM package `@musecat/records` includes TypeScript declarations,
a [JSON Schema](../sdk/records/schema.json), a [Fetch API handler](../sdk/records/examples/provider.js)
and fictional [maimai](../sdk/records/examples/maimai.json) and
[Orbit Beat](../sdk/records/examples/orbit-beat.json) payloads. Using the same
game schema does not grant access to the built-in maishift adapter.

Serve `GET {records_url}/services/{service}/records` over HTTPS. Verify the
Bearer token's issuer, audience, expiry, revocation and permission for the
requested service. Derive the subject from that authenticated identity. Read
only data for the same service and subject, then validate both again before
serialization. Never accept a browser-provided subject.

```js
import { createRecords, serializeRecords } from "@musecat/records";

// Call only after verifying the account and loading its authorized row.
function bodyFor(account, row) {
  const card = createRecords({
    sub: row.subject,
    service: row.service,
    source: { name: "Example Rhythm Club" },
    visibility: row.visibility,
    updated_at: row.syncedAt,
    fields: [
      { key: "rating", label: { en: "Rating" }, type: "integer", value: row.rating },
    ],
    selection: [{ key: "recent_plays", status: "unsupported" }],
  });
  return serializeRecords(card, { sub: account.sub, service: account.service });
}
```

Return UTF-8 JSON with `Cache-Control: private, no-store`. The SDK adds
`spec: "musecat-records/v1"` and defaults omitted `fields` and `sections` to
empty arrays. `game_schema` may be `musecat-game/{service}/v1`. A service
can supply up to 24 metrics, four tables of at most 50 rows and eight columns,
and 50 recent plays in newest-first order. The entire body must fit in 256 KiB.
Use only supported scalar metric types. Only metric values and cells may be
null. Percent values in this common envelope use display units such as `100.5`.
Use `selection` for omitted groups or keys with `denied`, `no_data` or
`unsupported`. Never include raw secrets or private account data in labels,
player attributes, table cells or URLs.

| Provider result | Musecat behavior |
| --- | --- |
| 200 valid public card | Eligible for user-selected publication. |
| 200 valid private card | Owner preview only. |
| 401 invalid authorization | Existing grant may be removed. |
| 403 `records_private` or `insufficient_scope` | No data. Record status is `private`. |
| 404 unsupported or absent records | Record status is `unsupported`. |
| 429 with `Retry-After` | Hide the card and back off. |
| Invalid data, mismatched subject or failed fetch | No new card is published. |

Never send a raw provider envelope to a public client. Musecat verifies and
removes `sub` before saving the display payload. A provider that only supports
account linking can omit records entirely.
