import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import test from "node:test";
import { createRecords } from "@musecat/records";
import { serveRecords } from "../examples/provider.js";

const identity = { sub: "verified-member", canReadRecords: true };
const account = { service: "maimai", sub: identity.sub };
const data = createRecords({
  ...account,
  visibility: "public",
  source: { name: "Fixture" },
  updated_at: "2025-01-02T03:04:05Z",
  player: { name: "Sample" },
});
const endpoint = "https://provider.example/musecat/services/maimai/records";
function request(url = endpoint, method = "GET") {
  return new Request(url, { method, headers: { Authorization: `Bearer ${randomUUID()}` } });
}
const verifyBearer = async () => identity;
const readRecords = async () => data;

async function failure(response, status, error) {
  assert.equal(response.status, status);
  assert.equal(response.headers.get("Cache-Control"), "private, no-store");
  assert.deepEqual(await response.json(), { error });
}

test("the provider uses only server-verified identity, returns validated JSON and prevents caching", async () => {
  let verified = false;
  let read = false;
  const input = request();
  const response = await serveRecords(input, {
    async verifyBearer(value, service) {
      assert.equal(service, account.service);
      assert.ok(input.headers.get("Authorization") === `Bearer ${value}`);
      verified = true;
      return identity;
    },
    async readRecords(subject) {
      assert.ok(verified);
      assert.deepEqual(subject, account);
      read = true;
      return data;
    },
  });
  assert.ok(read);
  assert.equal(response.status, 200);
  assert.equal(response.headers.get("Cache-Control"), "private, no-store");
  assert.equal(response.headers.get("Vary"), "Authorization");
  assert.deepEqual(await response.json(), data);
});

test("unauthenticated, unauthorized and malformed requests never load data", async () => {
  let reads = 0;
  const reader = () => {
    reads += 1;
    return data;
  };
  const cases = [
    [new Request(endpoint), identity, 401, "invalid_token"],
    [request(), null, 401, "invalid_token"],
    [request(), { ...identity, sub: " " }, 401, "invalid_token"],
    [request(), { ...identity, sub: "명".repeat(86) }, 401, "invalid_token"],
    [request(), { ...identity, canReadRecords: false }, 403, "insufficient_scope"],
    [request(), { sub: identity.sub }, 403, "insufficient_scope"],
    [request(`${endpoint}?sub=other`), identity, 404, "not_found"],
    [request(endpoint.replace("maimai", "Bad")), identity, 404, "not_found"],
    [request(endpoint, "POST"), identity, 405, "method_not_allowed"],
  ];
  for (const [input, user, status, code] of cases) {
    const response = await serveRecords(input, { verifyBearer: () => user, readRecords: reader });
    await failure(response, status, code);
  }
  assert.equal(reads, 0);
});

test("a private service returns records_private without any payload, while unsupported services return 404", async () => {
  for (const value of [{ visibility: "private" }, { ...data, visibility: "private" }]) {
    await failure(
      await serveRecords(request(), { verifyBearer, readRecords: () => value }),
      403,
      "records_private",
    );
  }
  await failure(await serveRecords(request(), { verifyBearer, readRecords: () => null }), 404, "not_found");
});

test("identity mismatches, invalid data and provider errors fail closed", async () => {
  const fail = () => {
    throw new Error("private error details");
  };
  for (const read of [
    () => ({ ...data, sub: "other" }),
    () => ({ ...data, service: "other" }),
    () => ({ ...data, fields: null }),
    fail,
  ]) {
    await failure(
      await serveRecords(request(), { verifyBearer, readRecords: read }),
      503,
      "temporarily_unavailable",
    );
  }
  await failure(
    await serveRecords(request(), { verifyBearer: fail, readRecords }),
    503,
    "temporarily_unavailable",
  );
});
