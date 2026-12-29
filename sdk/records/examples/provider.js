import { serializeRecords } from "@musecat/records";

const headers = {
  "Content-Type": "application/json; charset=utf-8",
  "Cache-Control": "private, no-store",
  Vary: "Authorization",
};

function error(status, code, extra = {}) {
  return new Response(JSON.stringify({ error: code }), {
    status,
    headers: { ...headers, ...extra },
  });
}

// Mount at GET {records_url}/services/{service}/records on your TLS server.
// verifyBearer must check the token's issuer, audience, validity and permission
// for THIS service. Return null for an invalid token, or { sub, canReadRecords }.
// readRecords receives only the verified subject and service. Return an envelope,
// { visibility: "private" } or null for an unsupported service or missing record.
export async function serveRecords(request, { verifyBearer, readRecords }) {
  const url = new URL(request.url);
  const route = /\/services\/([a-z][a-z0-9_-]{0,63})\/records$/.exec(url.pathname);
  if (!route || url.search || url.hash) return error(404, "not_found");
  if (request.method !== "GET") return error(405, "method_not_allowed", { Allow: "GET" });
  const service = route[1];
  const auth = /^Bearer +([A-Za-z0-9._~+/-]+=*)$/i.exec(request.headers.get("Authorization") ?? "");
  const unauthorized = () => error(401, "invalid_token", { "WWW-Authenticate": "Bearer" });
  if (!auth) return unauthorized();

  try {
    const identity = await verifyBearer(auth[1], service);
    if (
      typeof identity?.sub !== "string" ||
      !/\P{White_Space}/u.test(identity.sub) ||
      /[\uD800-\uDFFF]/u.test(identity.sub) ||
      new TextEncoder().encode(identity.sub).length > 256
    ) {
      return unauthorized();
    }
    if (identity.canReadRecords !== true) return error(403, "insufficient_scope");

    const account = Object.freeze({ service, sub: identity.sub });
    const data = await readRecords(account);
    if (data === null) return error(404, "not_found");
    if (data.visibility === "private") return error(403, "records_private");

    // Check both the requested service and the verified subject on every read.
    return new Response(serializeRecords(data, account), { status: 200, headers });
  } catch {
    // No partial results, raw validation errors or provider details in the response.
    return error(503, "temporarily_unavailable");
  }
}
