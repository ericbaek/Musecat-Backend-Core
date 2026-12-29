# Musecat Explorer

Use Explorer when someone needs to find a nearby arcade, check its machines
or choose a place to meet. Musecat hosts the entire search and detail view.
An app can offer browsing with a link. Returning one choice also requires
a registered application, a server backend and the user's confirmation.
Production access requires review.

## Open a browser

Try the [meeting app example](../examples/explorer-meeting/README.md) locally
to see browsing, confirmation and cancellation without losing a draft.

Open `https://musecat.app/kr/explorer?game=maimai` in a top-level browser.
Use `kr`, `en` or `jp`. Omit `game` for all games. The user may grant location
access to Musecat or search manually. A normal link never calls your server
back. Do not embed the page, inspect its contents or proxy the browsing
session. Mobile apps should use the system browser.

## Ask for one arcade

1. In the Musecat developer console, register a server client, request
   **Explorer selection**, enter an exact HTTPS callback and submit the app.
   For local development you can register an HTTP loopback callback and
   designate testers. No OAuth scope is required for selection.
2. For a new development app, issue a test secret from the saved draft. Only
   the owner and up to ten named testers can confirm choices before approval.
   Production clients must wait for approval and issue a fresh secret.
   Store each secret on your server. Use the API
   origin supplied by your deployment for both POSTs below. Use HTTPS,
   HTTP Basic with the client ID and secret, JSON and no query parameters.
   Do not expose the secret, the verifier or the user's location in a link.
3. For each attempt generate an independent, unpredictable `state` (22–128
   URL-safe unreserved characters) and a PKCE verifier (43–128 unreserved
   characters). Keep these with the exact callback in a short-lived,
   single-use record bound to the initiating browser session.

Server example for Node.js, with `saveAttempt` provided by your application.

```js
import { createHash, randomBytes } from "node:crypto"

const { API_ORIGIN, CLIENT_ID, CLIENT_SECRET, REDIRECT_URI } = process.env
async function post(path, data) {
  const credentials = Buffer.from(CLIENT_ID + ":" + CLIENT_SECRET).toString("base64")
  const response = await fetch(new URL(path, API_ORIGIN), {
    method: "POST",
    redirect: "error",
    headers: {
      "Content-Type": "application/json",
      Authorization: "Basic " + credentials
    },
    body: JSON.stringify({ redirect_uri: REDIRECT_URI, ...data })
  })
  if (!response.ok) throw new Error("Explorer request failed (" + response.status + ")")
  return response.json()
}

async function start(session) {
  const state = randomBytes(32).toString("base64url")
  const verifier = randomBytes(32).toString("base64url")
  const { request, expires_in } = await post("/explorer/requests", {
    state,
    code_challenge_method: "S256",
    code_challenge: createHash("sha256").update(verifier).digest("base64url")
  })
  await saveAttempt(session, state, verifier, REDIRECT_URI, expires_in + 60)
  const destination = new URL("https://musecat.app/kr/explorer/start")
  destination.searchParams.set("request", request)
  destination.searchParams.set("game", "maimai")
  return destination.href
}
```

Send the browser to that destination. The request expires after ten minutes.
The first visit binds it to one browser. The user can browse, sign in to
Musecat, inspect the recipient and confirm a visible, open arcade. A
development client can only receive choices from its owner or named testers.

## Handle the callback

Reject missing or duplicate parameters. Verify and atomically consume the
saved state for the current session and exact callback on both outcomes.
A cancellation sends `error=access_denied` and `state`. A confirmation sends
`code` and `state`. Discard unexpected combinations. Keep these values out of
analytics, logs and referrers, then redirect the browser to a clean page.

Exchange the code once, within 60 seconds, on the same server using the
original verifier and callback.

```js
const arcade = await post("/explorer/exchange", {
  code: approvedCode,
  code_verifier: savedAttempt.verifier
})
```

A success returns exactly three fields.

```json
{"id":"examplevenue001","name":"Example Arcade","url":"https://musecat.app/arcade/examplevenue001"}
```

This is a single choice. It grants no login, user identifier, access token,
coordinates, machine list, nearby results or search permission. Request
Sign in with Musecat separately if your app needs account access.

Invalid, expired, suspended, paused or reused requests can fail with 400.
A private or closed venue cannot be returned. Respect 429 and any
`Retry-After` header. On 503 or an interrupted flow, leave the choice empty
and let the user start again. Never poll or retry an exchange in a loop.
