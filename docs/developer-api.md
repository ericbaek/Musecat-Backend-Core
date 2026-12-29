# Musecat Developer API

"Sign in with Musecat" (OpenID Connect) plus read-only access to data the user
approves. The deployment owner configures static clients and may enable
self-managed registrations through the Musecat developer console.
The pilot grants read-only scopes.

## Scopes

| Scope | Gives | Endpoint |
|---|---|---|
| `openid` | App-specific stable `sub` (different for every app) | ID token, `/oauth/userinfo` |
| `profile` | `preferred_username`, `nickname`, `picture`, `profile` link, `musecat_level`, `musecat_country` | `/oauth/userinfo`, `GET /developer/v1/me` |
| `games:read` | Games the account plays | `GET /developer/v1/me/games` |
| `favorites:read` | Favorite arcades in the user's order (public arcades only, at most 100) | `GET /developer/v1/me/favorites` |
| `visits:read` | Per-arcade visit counts and latest visit day, per-country totals | `GET /developer/v1/me/visits` |
| `arcade:read` | Public arcade detail for approved static clients only, as an anonymous reader | `GET /developer/v1/arcade` |

`profile` requires `openid`. Email, the global user ID, bio, roles and credentials are
never shared. Once the user approves, the app receives these values even when the user
keeps them private on their public Musecat profile; the consent page says so next to
each such item. Individual visit days, times and the visit timeline are never shared.
The user approves or denies the whole request; there are no per-item checkboxes.

## Request a client

If the deployment offers the developer console, active
developer program members can register exact callback URLs and choose the
required capabilities. Console apps require `openid` for OAuth and cannot
request `arcade:read`. [Explorer selection](explorer.md) is a separate
capability and can be used without OAuth where enabled.

**Development.** Before first approval, save a development draft and issue a
test secret. Only the owner and up to ten named testers can authorize or
confirm a selection. Each person signs in and consents separately. Submitting
the unchanged draft keeps the test secret valid. Editing the form, a review
decision, suspension or loss of developer membership invalidates it.

**Production.** Register production callbacks and a privacy policy, disable
development mode and submit for independent staff review. Production access
requires approval. Issue a new secret after first approval and whenever an
approved change switches between development and production. An approved
development app still limits access to its owner and testers. Keep secrets
on the partner server. Rotation invalidates the previous secret, pending
selections and OAuth grants.

For static registration, send the following information to your Musecat contact.

- app name, one-sentence description, and an optional HTTPS logo URL
- exact HTTPS callback URLs (development clients can also use HTTP on `localhost`, `127.0.0.1` or `[::1]`)
- the scopes you need and why
- a privacy policy URL (required for production) and optional terms URL
- for a development client, the Musecat usernames of your test accounts

You receive a client ID and a secret through a private channel. A development client works
only for the listed test accounts; a production client works for every Musecat user. Key
your accounts on `sub`, not `preferred_username`: usernames can change.

## Static registration (operator)

The deployment owner registers each static client through `MUSECAT_OAUTH_CLIENTS` with a
unique ID, display name, stable server secret of at least 32 characters, exact
callback URLs, explicit scopes and a privacy policy URL (`policy_uri`, required for
production clients). Optional `logo_uri` and `tos_uri` appear on the consent page.
Keep secrets and opaque access/refresh tokens on the partner server. There is no
anonymous dynamic registration, password grant, implicit grant or browser-only client.

Production callbacks require exact HTTPS URLs. A configured development client
may use exact HTTP loopback callbacks and limits consent/token use to its explicit
`allowed_user_ids` audience. Configuration changes require fresh consent;
persistent registration epochs prevent removed and restored configurations from
resurrecting old tokens. Deploy the same configured registry on every instance.

## Authorization flow

1. Generate an unpredictable `state` bound to the current user session in your application.
   Generate a 43–128 character PKCE verifier and its base64url(SHA-256(verifier)) challenge.
2. Redirect the browser to the metadata's authorization endpoint with `response_type=code`,
   `client_id`, the exact registered `redirect_uri`, `scope` (for example `openid profile`), `nonce` when `openid` is requested, `state`,
   `code_challenge`, and `code_challenge_method=S256`.
3. Musecat validates the application and redirect before creating a five-minute request.
   It redirects to the configured Musecat consent page with an opaque `request` handle.
4. The Musecat consent application signs the user in. Its server calls `GET /oauth/consent`
   with that handle and the user's Musecat session token. This returns the registered app
   identity and requested permission descriptions, and binds the attempt to that user/session.
   The response also carries the app's links, a `preview` of the user's actual values and
   `approved`, which is true when this account already granted every requested scope under
   the current client configuration. The Musecat UI then continues without asking again;
   otherwise it shows the preview and approves or denies the whole request with one button.
   The UI must require an explicit decision,
   protect its mutation with same-origin CSRF checks, prevent framing and send no referrers.
   The WebCore consent frontend lives at `/{locale}/oauth/authorize` (for example,
   `https://musecat.example/kr/oauth/authorize`) and reuses Musecat's Google sign-in popup.
   Configure that deployed HTTPS URL before enabling OAuth clients. Core serves the API,
   while WebCore supplies the login/consent page and same-origin BFF.
5. The consent application posts `{request, approve, scopes}` to `/oauth/consent` with the same
   session token. Approved scopes must be a nonempty subset of the request. Denial leaves the
   existing grant unchanged. Approving again under the same configuration keeps the user's other
   sessions with the app signed in and adds any newly approved scopes; each token keeps only the
   scopes it was issued with.
   The response's `redirect_uri` is constructed exclusively from the registered callback.
   Navigate there. Never accept a callback address supplied by the consent page or end user.
6. Your callback verifies the exact expected `state` and `iss` before exchanging the code.
   Codes expire after 90 seconds, are bound to the client, redirect URI and PKCE challenge,
   and can be redeemed once. A denied request returns `error=access_denied` and `state`.
7. Your server exchanges the code at `/oauth/token`. Use the returned opaque access token
   exclusively on `/developer/v1/*`. It is not a Musecat/PocketBase login session token.

Example browser redirect (encode each query value):

```text
GET /oauth/authorize?response_type=code&client_id=example_partner&redirect_uri=https%3A%2F%2Fpartner.example%2Foauth%2Fmusecat%2Fcallback&scope=openid%20profile&nonce=YOUR_RANDOM_NONCE&state=YOUR_RANDOM_SESSION_STATE&code_challenge=YOUR_S256_CHALLENGE&code_challenge_method=S256
```

The token response has `access_token`, `refresh_token`, `token_type: "Bearer"`, `expires_in`
and a space-separated `scope` reflecting only the permissions actually approved.

```sh
curl -u "$MUSECAT_CLIENT_ID:$MUSECAT_CLIENT_SECRET" \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  --data-urlencode 'grant_type=authorization_code' \
  --data-urlencode "code=$AUTHORIZATION_CODE" \
  --data-urlencode "redirect_uri=$REGISTERED_CALLBACK" \
  --data-urlencode "code_verifier=$PKCE_VERIFIER" \
  "$MUSECAT_OAUTH_ISSUER/oauth/token"
```

Use URL-form encoding for both HTTP Basic credentials before base64 encoding per OAuth 2.0.
The example assumes URL-safe client IDs/secrets. Reject duplicated callback parameters and
never log authorization codes, the verifier, client secrets or tokens.

## Refresh and revoke

Access tokens last at most ten minutes. Refresh tokens have a fixed absolute 30-day family
expiry and rotate on every successful use. Serialize refresh requests per linked account;
retrying a consumed refresh token revokes the current grant and requires new user consent.
A consumed authorization-code replay also revokes its current grant. Old tokens from an earlier
approval cannot revoke a later approval. A password/session-key reset invalidates all app grants.
No token is ever returned by a list or profile endpoint. The database stores only token hashes.

```sh
curl -u "$MUSECAT_CLIENT_ID:$MUSECAT_CLIENT_SECRET" \
  --data-urlencode 'grant_type=refresh_token' \
  --data-urlencode "refresh_token=$MUSECAT_REFRESH_TOKEN" \
  "$MUSECAT_OAUTH_ISSUER/oauth/token"

curl -u "$MUSECAT_CLIENT_ID:$MUSECAT_CLIENT_SECRET" \
  --data-urlencode "token=$MUSECAT_REFRESH_TOKEN" \
  "$MUSECAT_OAUTH_ISSUER/oauth/revoke"
```

Revoking an access or refresh token revokes the app grant. Unknown tokens, including another
client's token, return 200 without revealing their validity. A user may list and revoke apps via
`GET /user/authorizations` and `DELETE /user/authorizations/{id}` with a Musecat session token.
These management endpoints are for the Musecat UI/BFF, not delegated applications. They remain
available when new authorization is disabled. Revocation cancels bound pending attempts;
withdrawal deletes grants, codes, tokens and user-bound pending requests transactionally.

## Errors and limits

OAuth endpoints return `{error}` with standard codes such as `invalid_request`, `invalid_client`,
`invalid_scope`, `invalid_grant`, `unsupported_grant_type`, `access_denied`, or
`temporarily_unavailable`. Invalid clients return 401 with a Basic challenge. Resource endpoints
return 401 `invalid_token` or 403 `insufficient_scope` with a Bearer challenge; domain errors keep
their existing API contract. Unregistered paths return 404/405. OAuth and personal responses send no-store/no-referrer headers.
Protocol errors return to a verified registered callback with `error`, `state` and `iss`. Invalid
clients, callbacks, malformed state and ambiguous parameters remain local errors without redirecting.
Never redirect the user to an unvalidated callback when handling an authorization error.

Default per-IP limits: authorize 30/10 minutes (per end-user IP), consent read 60/10 minutes,
consent decision 20/10 minutes; server-to-server calls token 300/minute, revoke 300/minute,
userinfo 600/minute, developer resources 600/minute (per partner server IP).
Existing operator limits and exemptions take precedence. Quotas may therefore differ in a
deployment; handle HTTP 429 without automatically restarting an authorization or token exchange.

## Operator configuration

The executable reads `MUSECAT_OAUTH_CLIENTS`, `MUSECAT_OAUTH_ISSUER` (HTTPS backend origin), and
`MUSECAT_OAUTH_CONSENT_URL` (HTTPS Musecat consent page without query/fragment).
Missing configuration disables authorization/token/resource endpoints. Invalid supplied
configuration fails startup without printing secret values.

```json
[
  {
    "id": "example_partner",
    "name": "Example partner",
    "description": "Shows your Musecat profile and favorite arcades.",
    "secret": "REPLACE_WITH_A_RANDOM_SERVER_SECRET_AT_LEAST_32_CHARACTERS",
    "redirect_uris": ["https://partner.example/oauth/musecat/callback"],
    "scopes": ["openid", "profile", "favorites:read"],
    "logo_uri": "https://partner.example/logo.png",
    "policy_uri": "https://partner.example/privacy",
    "tos_uri": "https://partner.example/terms"
  }
]
```

Discovery: `/.well-known/oauth-authorization-server`. Public reference: `/developer`.
Machine-readable contract: `/developer/openapi.yaml`. HTTPS termination and trusted ingress IP
forwarding must be configured; do not expose development HTTP or a fake consent page in production.
Core supplies the fresh schema; Full owns the guarded existing-database migration. Apply and
validate the Full migration on a disposable copy before deployment, never by running Core against
an existing Full database. The executables clean expired requests, codes and token families every
five minutes in bounded batches. No production database is modified by the test suite.

Security basis: [OAuth 2.0](https://www.rfc-editor.org/rfc/rfc6749),
[PKCE](https://www.rfc-editor.org/rfc/rfc7636),
[OAuth security best practices](https://www.rfc-editor.org/rfc/rfc9700),
[revocation](https://www.rfc-editor.org/rfc/rfc7009),
[authorization server metadata](https://www.rfc-editor.org/rfc/rfc8414).

### Arcade discovery

`arcade:read` resources run as an anonymous reader: a token never unlocks the account's
private arcades or owner/staff fields. Bulk arcade enumeration and nearby search are not part of
the pilot API; only individual public arcade detail is available.
