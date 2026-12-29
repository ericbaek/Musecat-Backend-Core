# Developer console

The optional console lets a signed-in Musecat developer program member request a confidential
server client. Staff review its display name, purpose, contact address, privacy
policy, audience, exact callback URLs and requested capabilities. The owner
cannot review their own app, including when they are a moderator or admin.

The active `developer_program` award identifies members. Hiding a badge does
not remove membership. Without membership the developer page offers the
application form. Staff can still review other applications independently.
Membership changes affect management access. Use suspension to stop a
previously approved app.

## Enabling a deployment

1. Use the matching Core revision and apply Full's guarded forward migrations for
   developer apps and Explorer. Both ledgers are required even with the features
   disabled. Core bootstrap migrations are only for fresh Core databases.
2. Set `MUSECAT_DEVELOPER_CONSOLE=1` to expose management routes. Leave it
   unset to keep the deployment's existing static OAuth configuration only.
   The two registries share a limit of 128 active OAuth clients. Reserve
   `mc_<15-character app ID>` for console registrations.
3. For OAuth login and read access, configure the issuer, consent URL and
   persistent signing keys in the [OIDC guide](sign-in-with-musecat.md).
   Supply `MUSECAT_OAUTH_CLIENTS=[]` when there are no static clients.
   Approving or issuing a credential for a login app requires OIDC.
   A selection-only app uses an empty scope list and needs no OIDC key.
4. To allow selection, enable `MUSECAT_EXPLORER_PICK=1` separately. Full
   requires `MUSECAT_READ_ACCESS_MODE=enforce`, working read-guard and
   Turnstile settings and authenticated client-IP forwarding. Keep these checks
   enabled on every instance. See the [Explorer guide](explorer.md).

Turning the console off and restarting removes management routes, prevents
new selections and disables dynamic OAuth registrations. Disable the pick
flag at the same time. Previously issued OAuth grants stay invalid after
re-enabling. To revoke a specific app immediately, suspend it. Suspension
invalidates its pending selections, authorization codes and delegated tokens.

## Review and release

An owner can create up to eight apps. Register one to eight exact callbacks.
Use HTTPS. A development client may use HTTP on `localhost`, `127.0.0.1` or
`[::1]`. Supply a public HTTPS privacy policy for production. Callbacks
and policy URLs reject wildcards, user information, queries and fragments.
Verify ownership of each callback and review its handling of redirects
before approving it.

Choose the minimum permissions needed for the app.

- **Explorer selection** allows one explicitly chosen public arcade per
  completed request. Search, nearby results and arcade detail stay on
  Musecat. The partner starts the browser flow at a localized path such as
  `/kr/explorer/start?request=<handle>&game=maimai`. The game is optional.
- **Sign in with Musecat** requires `openid` and accepts optional `profile`,
  `games:read`, `favorites:read` and `visits:read`. Console apps cannot request
  `arcade:read`. The app must still request each grant from the end user.

A development app is limited to the owner and up to ten additional active
users. Save the current usernames in the console. The server records stable
user IDs so renaming an account cannot transfer a tester slot.

Before the first approval, a development draft can issue a test secret.
Only the owner and up to ten explicitly registered testers can authorize or
confirm a selection. Each person signs in and consents separately. The same
restrictions apply while the application is under review. Editing the draft,
a review decision or suspension invalidates the test credential. A production
draft cannot issue credentials before approval.

For general availability, register production callbacks and a privacy policy,
disable development mode and submit the draft for independent review. Rejection and suspension require
an owner-visible reason. Saving edits replaces an outstanding submission
with a draft. The last approval continues to control access during editing,
review and rejection. Suspension blocks both configurations. Reinstatement
restores the exact prior status. Switching between development and production
requires a new secret after approval.

Issue the secret after approval and store it immediately on the partner
server. Only its digest persists. Rotation invalidates the old secret,
pending selections and OAuth grants. The same credential authenticates an
app with both capabilities, but a selection never grants account access.

## Pause selection for one app

When only selection needs to stop, an independent staff reviewer can send
`POST /moderation/developer/apps/{id}/pause-pick` with the current `version`
and a required owner-visible `note`. This works whenever the approved form
includes Explorer selection and the app is outside full suspension. The
console shows `pick_paused` and records a `pick_paused` event. Existing
Sign in with Musecat grants, credentials and usage counters remain intact.
New selection requests are blocked and pending requests and unredeemed
codes are invalidated immediately.

The pause survives approval changes, secret rotation and a full suspension
followed by reinstatement. Only an explicit
`POST /moderation/developer/apps/{id}/resume-pick` with the current `version`
and an optional `note` permits new requests. The resulting `pick_resumed`
event does not revive earlier requests or codes.

## API and privacy

The [Core contract](openapi.yaml) defines the private `/developer/apps` and
`/moderation/developer/apps` endpoints. They require an active Musecat account
session. All changes after creation require the version returned by the most
recent read. On HTTP 409, refresh the app and inspect its current state before
retrying. Each committed change appends one event in the same transaction.

Details include the last 25 changes and daily totals for the last 14 UTC
days. Counts cover OAuth API calls, code exchanges, refreshes and errors,
plus Explorer launches and successful exchanges. The console has no end-user
grant list, selected locations, search queries or request history. Account
withdrawal removes the owner's apps, registration data and associated grants.
