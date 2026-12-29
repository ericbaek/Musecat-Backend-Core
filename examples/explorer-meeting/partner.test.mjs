import assert from "node:assert/strict";
import { createHash, randomBytes } from "node:crypto";
import { once } from "node:events";
import test from "node:test";
import { createPartner } from "./partner.mjs";

const env = {
  API_ORIGIN: "http://127.0.0.1:9001", WEB_ORIGIN: "http://localhost:9002",
  CLIENT_ID: "local", CLIENT_SECRET: "test-only-secret",
};
const id = "local_arcade";
const choice = { id, name: "테스트 게임장", url: env.WEB_ORIGIN + "/arcade/" + id };
const opaque = () => randomBytes(32).toString("base64url");

async function fixture(t) {
  const fake = { now: Date.now(), calls: [], reply: () => Response.json(choice) };
  const server = createPartner(env, async (url, init) => {
    const body = JSON.parse(init.body);
    fake.calls.push({ url, init, body });
    if (url.endsWith("/requests")) return Response.json({ request: opaque(), expires_in: 600 });
    return fake.reply();
  }, () => fake.now);
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => server.close());
  const origin = "http://127.0.0.1:" + server.address().port;
  const request = (path, cookie, method = "GET", headers = {}) =>
    fetch(origin + "/meet/" + path, { method, redirect: "manual", headers: { cookie, ...headers } });
  const session = async () => (await request("", "")).headers.get("set-cookie").split(";")[0];
  const cookie = await session();
  const start = async () => {
    const r = await request("start", cookie, "POST", { origin });
    return { location: r.headers.get("location"), ...fake.calls.at(-1).body };
  };
  const finish = async (params, actor = cookie) =>
    (await request("callback?" + params, actor)).headers.get("location");
  const read = async () => (await request("place", cookie)).json();
  return { fake, origin, start, finish, read, request, session, cookie };
}

test("한 브라우저가 선택한 장소만 일회 교환하고 주소에서 코드를 지운다", async t => {
  const { fake, origin, start, finish, read, request, cookie, session } = await fixture(t);
  const html = await (await request("", cookie)).text();
  assert.match(html, /kr\/explorer\?game=maimai/);
  assert.doesNotMatch(html, /test-only-secret|postMessage|window\.opener|iframe/);
  assert.equal((await request("start", cookie, "POST", { origin: env.WEB_ORIGIN })).status, 403);
  const attempt = await start();
  const dest = new URL(attempt.location);
  assert.equal(dest.origin + dest.pathname, env.WEB_ORIGIN + "/kr/explorer/start");
  assert.deepEqual([...dest.searchParams.keys()].sort(), ["game", "request"]);
  assert.equal(dest.searchParams.get("game"), "maimai");
  assert.equal(attempt.redirect_uri, origin + "/meet/callback");
  assert.equal(attempt.code_challenge_method, "S256");
  const code = opaque(), q = "state=" + attempt.state + "&code=" + code;
  assert.equal(await finish(q, await session()), "/meet/invalid");
  for (const bad of [q + "&code=x", q + "&state=x", q + "&error=access_denied",
    q + "&next=elsewhere", "state=wrong&code=" + code, "state=" + attempt.state, "code=" + code])
    assert.equal(await finish(bad), "/meet/invalid");
  assert.equal(fake.calls.length, 1);
  assert.deepEqual((await Promise.all([finish(q), finish(q)])).sort(), ["/meet/done", "/meet/invalid"]);
  assert.equal(fake.calls.length, 2);
  const exchange = fake.calls[1];
  assert.equal(exchange.url, env.API_ORIGIN + "/explorer/exchange");
  assert.equal(exchange.body.redirect_uri, attempt.redirect_uri);
  assert.equal(exchange.body.code, code);
  assert.equal(createHash("sha256").update(exchange.body.code_verifier).digest("base64url"), attempt.code_challenge);
  for (const {init} of fake.calls) {
    assert.equal(init.redirect, "error");
    assert.equal(init.headers.Authorization, "Basic " + Buffer.from("local:test-only-secret").toString("base64"));
  }
  assert.deepEqual(await read(), { status:"chosen", place:{...choice, url: env.WEB_ORIGIN + "/kr/explorer/arcade/" + id + "?game=maimai"} });
});

test("창 닫기·새 시도·취소·만료·오류에 기존 장소를 보존한다", async t => {
  const { fake, start, finish, read } = await fixture(t);
  const approve = a => finish("state=" + a.state + "&code=" + opaque());
  await approve(await start());
  const previous = (await read()).place;
  const closed = await start();
  assert.deepEqual((await read()).place, previous);
  const cancel = await start();
  assert.equal(await approve(closed), "/meet/invalid");
  const denial = "state=" + cancel.state + "&error=access_denied";
  assert.equal(await finish(denial), "/meet/done");
  assert.equal(await finish(denial), "/meet/invalid");
  assert.deepEqual(await read(), { status:"cancelled", place:previous });
  const expired = await start();
  fake.now += 661_000;
  await approve(expired);
  assert.deepEqual(await read(), { status:"expired", place:previous });
  assert.equal(fake.calls.filter(c => c.url.endsWith("/exchange")).length, 1);
  for (const response of [new Response(null, {status:503}), Response.json({...choice,url:"javascript:invalid"})]) {
    fake.reply = () => response;
    const a = await start();
    await approve(a);
    assert.equal(await approve(a), "/meet/invalid");
    assert.deepEqual(await read(), { status:"error", place:previous });
  }
  fake.reply = () => new Response(null, {status:429,headers:{"Retry-After":"30"}});
  await approve(await start());
  const total = fake.calls.length;
  await start();
  assert.equal(fake.calls.length, total);
  assert.deepEqual(await read(), { status:"limited", place:previous });
});

test("운영 주소·외부 HTTP·경로가 포함된 서버 설정을 거부한다", () => {
  for (const url of ["https://musecat.app","http://example.org","http://localhost/a","http://u@127.0.0.1"])
    for (const key of ["API_ORIGIN","WEB_ORIGIN"]) assert.throws(() => createPartner({...env,[key]:url}));
});

test("다시 선택하면 앞선 교환이 늦게 끝나도 무시한다", async t => {
  const { fake, start, finish, read } = await fixture(t);
  const approve = a => finish("state=" + a.state + "&code=" + opaque());
  const first = await start();
  const started = Promise.withResolvers(), late = Promise.withResolvers();
  fake.reply = () => { started.resolve(); return late.promise; };
  const pending = approve(first);
  await started.promise;
  fake.reply = () => Response.json(choice);
  await approve(await start());
  late.resolve(Response.json({ ...choice, name: "이전 장소" }));
  assert.equal(await pending, "/meet/invalid");
  assert.equal((await read()).place.name, choice.name);
});
