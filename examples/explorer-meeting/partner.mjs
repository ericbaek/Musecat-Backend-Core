import { createHash, randomBytes } from "node:crypto";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { pathToFileURL } from "node:url";

const page = readFileSync(new URL("./meeting.html", import.meta.url), "utf8");
const nonce = () => randomBytes(32).toString("base64url");
const opaque = /^[A-Za-z0-9_-]{43}$/;

// 로컬 테스트용 주소만 허용한다. 입력값을 콜백 주소로 사용하지 않는다.
function localOrigin(raw) {
  const url = URL.parse(raw);
  if (!url || !["http:", "https:"].includes(url.protocol) ||
      !["127.0.0.1", "localhost", "[::1]"].includes(url.hostname) ||
      ![url.origin, url.origin + "/"].includes(raw))
    throw new Error("테스트용 루프백 origin만 지정하세요.");
  return url.origin;
}

export function createPartner(env, send = fetch, now = Date.now) {
  const api = localOrigin(env.API_ORIGIN);
  const web = localOrigin(env.WEB_ORIGIN);
  const tls = env.PARTNER_ORIGIN && localOrigin(env.PARTNER_ORIGIN);
  if (tls && !tls.startsWith("https://")) throw new Error("로컬 TLS 프록시에는 HTTPS 주소를 지정하세요.");
  if (!env.CLIENT_ID || !env.CLIENT_SECRET) throw new Error("개발용 앱 자격 증명이 필요합니다.");
  const basic = Buffer.from(env.CLIENT_ID + ":" + env.CLIENT_SECRET).toString("base64");
  const sessions = new Map();
  let retryAt = 0;

  async function post(path, payload) {
    if (now() < retryAt) throw new Error();
    const response = await send(api + "/explorer/" + path, {
      method: "POST", redirect: "error", signal: AbortSignal.timeout(7000),
      headers: { Authorization: "Basic " + basic, "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    if (response.status === 429) {
      const value = response.headers.get("Retry-After");
      retryAt = /^\d+$/.test(value) ? now() + Number(value) * 1000 : Date.parse(value) || now() + 60_000;
    }
    if (!response.ok) throw new Error();
    return response.json();
  }

  return createServer(async (req, res) => {
    const origin = tls || "http://127.0.0.1:" + req.socket.localPort;
    const host = new URL(origin).host;
    const callback = origin + "/meet/callback";
    const token = nonce();
    res.setHeader("Cache-Control", "private, no-store");
    res.setHeader("Referrer-Policy", "no-referrer");
    res.setHeader("X-Content-Type-Options", "nosniff");
    res.setHeader("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; " +
      "script-src 'nonce-" + token + "'; style-src 'nonce-" + token + "'; connect-src 'self'; form-action 'self' " + web);
    const reply = (status, text = "", type = "text/plain") => {
      res.writeHead(status, { "Content-Type": type + "; charset=utf-8" });
      res.end(text);
    };
    const go = location => { res.writeHead(303, { Location: location }); res.end(); };
    const html = body => reply(200, body.replaceAll("NONCE", token), "text/html");
    if (req.headers.host !== host || !req.url.startsWith("/")) return reply(400);
    const get = req.method === "GET";
    if (get && req.url === "/") return go("/meet/");
    for (const [key, record] of sessions) if (record.until <= now()) sessions.delete(key);
    const cookies = (req.headers.cookie ?? "").split(/;\s*/).filter(c => c.startsWith("meet="));
    let session = cookies.length === 1 && sessions.get(cookies[0].slice(5));

    if (get && req.url === "/meet/") {
      if (!session) {
        if (sessions.size >= 256) return reply(503);
        const id = nonce();
        session = { until: now() + 1_800_000, place: null, status: "idle", turn: 0 };
        sessions.set(id, session);
        res.setHeader("Set-Cookie", "meet=" + id + "; Path=/meet/; HttpOnly; SameSite=Lax; Max-Age=1800" + (tls ? "; Secure" : ""));
      }
      return html(page.replace("WEB_ORIGIN", web));
    }
    if (get && ["/meet/done", "/meet/invalid"].includes(req.url)) {
      const message = req.url === "/meet/done" ? "모임 작성 탭에서 결과를 확인하세요." : "선택 요청이 유효하지 않습니다.";
      return html(`<!doctype html><html lang="ko"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
        <title>모임으로 돌아가기</title><p>${message} 이 창이 남아 있으면 닫고 이전 탭으로 돌아가세요.</p>
        <script nonce="NONCE">try{localStorage.setItem("meeting-refresh",String(Date.now()))}catch{} window.close()</script></html>`);
    }
    if (!session) return req.url === "/meet/place" ? reply(401) : go("/meet/invalid");
    if (get && req.url === "/meet/place") {
      if (session.pending?.until <= now()) {
        delete session.pending;
        session.status = "expired";
      }
      return reply(200, JSON.stringify({ place: session.place, status: session.status }), "application/json");
    }
    if (get && req.url === "/meet/open" && req.headers["sec-fetch-site"] === "same-origin") {
      // 새 창의 첫 문서에서 동일 출처 POST를 보낸다. 외부로는 referrer가 나가지 않는다.
      res.setHeader("Referrer-Policy", "same-origin");
      return html(`<!doctype html><html lang="ko"><meta charset="utf-8"><title>뮤즈캣 열기</title>
        <form method="post" action="/meet/start"><button>뮤즈캣 열기</button></form>
        <script nonce="NONCE">document.forms[0].submit()</script></html>`);
    }
    const fail = () => {
      session.status = retryAt > now() ? "limited" : "error";
      return go("/meet/done");
    };
    if (req.method === "POST" && req.url === "/meet/start") {
      if (req.headers.origin !== origin) return reply(403);
      const turn = ++session.turn;
      delete session.pending;
      const state = nonce();
      const verifier = nonce();
      session.status = "waiting";
      try {
        const { request, expires_in } = await post("requests", {
          redirect_uri: callback, state, code_challenge_method: "S256",
          code_challenge: createHash("sha256").update(verifier).digest("base64url"),
        });
        if (turn !== session.turn) return go("/meet/invalid");
        if (typeof request !== "string" || !opaque.test(request) ||
            !Number.isInteger(expires_in) || expires_in < 1 || expires_in > 600) return fail();
        session.pending = { state, verifier, callback, until: now() + (expires_in + 60) * 1000 };
        return go(web + "/kr/explorer/start?request=" + request + "&game=maimai");
      } catch { return turn === session.turn ? fail() : go("/meet/invalid"); }
    }
    if (!get || !req.url.startsWith("/meet/callback?")) return reply(404);
    const q = new URL(req.url, origin).searchParams;
    const attempt = session.pending;
    const code = q.get("code");
    const cancel = q.get("error") === "access_denied";
    if (q.size !== 2 || !attempt || q.get("state") !== attempt.state ||
        callback !== attempt.callback || (!cancel && (!code || !opaque.test(code)))) return go("/meet/invalid");

    // 첫 await 전에 소비한다. 취소와 실패도 재사용할 수 없다.
    delete session.pending;
    if (attempt.until <= now() || cancel) {
      session.status = attempt.until <= now() ? "expired" : "cancelled";
      return go("/meet/done");
    }
    const turn = session.turn;
    try {
      const { id, name, url } = await post("exchange", {
        code, code_verifier: attempt.verifier, redirect_uri: attempt.callback,
      });
      if (turn !== session.turn) return go("/meet/invalid");
      if (typeof id !== "string" || !/^[a-zA-Z0-9_-]{1,128}$/.test(id) ||
          typeof name !== "string" || !name.trim() || name.length > 300 ||
          ![web, "https://musecat.app"].some(base => url === base + "/arcade/" + id)) return fail();
      // 테스트 서버도 정식 URL을 반환한다. 이 예제의 링크는 로컬 웹에서만 연다.
      session.place = { id, name, url: web + "/kr/explorer/arcade/" + id + "?game=maimai" };
      session.status = "chosen";
      return go("/meet/done");
    } catch { return turn === session.turn ? fail() : go("/meet/invalid"); }
  });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const port = Number(process.env.PORT ?? 3418);
  const origin = process.env.PARTNER_ORIGIN ? localOrigin(process.env.PARTNER_ORIGIN) : "http://127.0.0.1:" + port;
  createPartner(process.env).listen(port, "127.0.0.1", () => console.log(origin + "/meet/"));
}
