# @musecat/records

Create `musecat-records/v1` responses on a game provider's server. The package ships ESM, TypeScript declarations and a [JSON Schema](./schema.json). It has no runtime dependencies and makes no requests.

## Serve a verified account

Expose `GET {records_url}/services/{service}/records` over HTTPS. Use the [Fetch API handler](./examples/provider.js) with your existing authentication and storage. Verify each `Authorization: Bearer` token's issuer, audience, expiry, revocation and permission for the requested service. Derive `sub` from that verified identity. Never take it from a browser, query parameter or display name.

```js
import { createRecords, serializeRecords } from "@musecat/records";

// account comes from server-side verification. row belongs to this service.
function responseBody(account, row) {
  const data = createRecords({
    service: row.service,
    sub: row.subject,
    visibility: row.visibility,
    updated_at: row.updatedAt,
    source: { name: "Sample Rhythm Club" },
    fields: [
      {
        key: "achievement",
        label: { en: "Achievement", ko: "달성률", ja: "達成率" },
        type: "percent",
        value: row.achievementPercent,
        precision: 4,
      },
    ],
    selection: [{ key: "recent_plays", status: "unsupported" }],
  });
  return serializeRecords(data, { service: account.service, sub: account.sub });
}
```

Send UTF-8 JSON with `Cache-Control: private, no-store`. Never log credentials or return a raw envelope with `sub` to public clients. Public visibility still requires the user's Musecat publishing consent.

| Situation | Provider behavior |
| --- | --- |
| No records API | Omit `records_url` from the integration. |
| Invalid or expired token | Return 401. |
| Missing service permission | Return 403 with `{"error":"insufficient_scope"}`. |
| Private records | Return 403 with `{"error":"records_private"}` and no profile data. The validator also accepts `visibility: "private"`. |
| Unsupported service or missing records | Return 404. |
| Partial data | Return 200 with only authorized values. Use `selection` to explain omitted items. |

## Build and validate

- `createRecords(input)` adds `spec` and defaults omitted `fields` and `sections` to empty arrays. Supply visibility and the source's actual update time explicitly.
- `validateRecords(object, expected?)` returns a detached validated copy. `serializeRecords(object, expected?)` returns compact JSON limited to 256 KiB. Pass the verified `{ service, sub }` on the response boundary.
- Both reject malformed data with `RecordsValidationError`. Its `path` identifies the invalid property. Unknown keys, type coercion, duplicate identifiers and unsafe integers are rejected.

The [maimai](./examples/maimai.json) and [Orbit Beat](./examples/orbit-beat.json) examples use fictional data. Any service matching `^[a-z][a-z0-9_-]{0,63}$` can use the optional `musecat-game/{service}/v1` schema name. The same identifier rule applies to field, table and column keys. Provider-local play, song and chart IDs are opaque.

Use up to 24 summary fields, four tables with 1–8 columns and up to 50 rows each, and up to 50 recent plays in newest-first order with 16 fields each. Keep percentages in displayed units, so `100.5` means 100.5%. Precision is 0–6. Only field values and table cells can be `null`. Use RFC 3339 timestamps with an explicit zone and `YYYY-MM-DD` dates.

Use `denied` for withheld data, `no_data` for an authorized but empty record and `unsupported` for an unavailable feature. Keys may be `player`, `fields`, `sections`, `recent_plays`, `fields.KEY` or `sections.KEY`. Omit the corresponding data, even if its value would have been null. Never fill a missing score with zero.

Optional URLs (`source.url`, `more_url` and `song.image_url`) must use `https://` with an ASCII DNS hostname and the default port (omitted or `:443`). Supply at least two labels, each 1–63 characters and at most 253 in total. IP addresses, local hosts, credentials, queries and fragments are invalid. The entire URL must fit in 2,048 bytes. The SDK never requests these links.

Use RFC 3986 paths. Encode each path segment in UTF-8 and percent-escape characters outside the permitted ASCII set. For example, `encodeURIComponent("노래|1")` gives `%EB%85%B8%EB%9E%98%7C1`. Keep the slash separators between segments and avoid double-encoding existing `%HH` escapes.

The schema describes the JSON structure. Use the runtime validator for UTF-8 byte counts, column alignment, chronological order, service and subject checks, and omissions.

## Local checks

Run `node --test test/*.test.js` from this directory with Node.js 20 or later. With TypeScript available, run `tsc --noEmit --strict --exactOptionalPropertyTypes --module nodenext --target es2022 test/types.ts`. The tests use local fixtures and in-memory requests.
