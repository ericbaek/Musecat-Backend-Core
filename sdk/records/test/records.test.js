import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import {
  createRecords,
  MAX_RECORD_BYTES,
  RECORD_SPEC,
  RecordsValidationError,
  serializeRecords,
  validateRecords,
} from "@musecat/records";

const readJSON = (file) => JSON.parse(readFileSync(new URL(file, import.meta.url), "utf8"));
const maimai = readJSON("../examples/maimai.json");
const orbit = readJSON("../examples/orbit-beat.json");
const minimal = {
  service: "new-game_2",
  sub: "external player 42",
  source: { name: "Example" },
  visibility: "private",
  updated_at: "2024-02-29T12:30:40Z",
};
const label = { en: "Score" };
const field = (type, value, key = "score") => ({ key, label, type, value });
const base = createRecords(minimal);
const full = () =>
  structuredClone({
    ...maimai,
    player: orbit.player,
    recent_plays: orbit.recent_plays,
    selection: [{ key: "fields.lamp", status: "no_data" }],
  });
const invalid = (envelope, path) =>
  assert.throws(
    () => validateRecords(envelope),
    path ? { name: "RecordsValidationError", path } : RecordsValidationError,
  );

test("both examples round-trip and the helper defaults only arrays and spec", () => {
  assert.equal(RECORD_SPEC, "musecat-records/v1");
  assert.equal(MAX_RECORD_BYTES, 262144);
  assert.deepEqual(base, { ...minimal, spec: RECORD_SPEC, fields: [], sections: [] });
  for (const payload of [maimai, orbit, full(), base]) {
    const { spec, ...data } = payload;
    assert.equal(spec, RECORD_SPEC);
    assert.deepEqual(createRecords(data), payload);
    assert.deepEqual(JSON.parse(serializeRecords(payload)), payload);
    const copy = validateRecords(payload, { sub: data.sub, service: data.service });
    assert.notEqual(copy.source, payload.source);
    assert.deepEqual(copy, payload);
  }
  assert.throws(() => createRecords(base), RecordsValidationError);
  assert.throws(() => createRecords({ ...minimal, fields: undefined }), RecordsValidationError);
  assert.throws(() => createRecords({ ...minimal, visibility: undefined }), RecordsValidationError);
});

test("service and opaque subject must match the verified account exactly", () => {
  for (const expected of [
    { sub: "other", service: minimal.service },
    { sub: minimal.sub, service: "other" },
    { sub: minimal.sub },
    null,
  ]) {
    assert.throws(() => validateRecords(base, expected), RecordsValidationError);
    assert.throws(() => serializeRecords(base, expected), RecordsValidationError);
  }
  for (const sub of [null, "", "  ", false, 1, "\u0085", "한".repeat(86)]) invalid({ ...base, sub }, "$.sub");
  for (const service of ["1", "a.b", "UPPER", "a/b", " x", "a".repeat(65)]) {
    invalid({ ...base, service }, "$.service");
  }
  invalid({ ...base, spec: "musecat-records/v2" }, "$.spec");
  invalid({ ...base, visibility: "friends" }, "$.visibility");
  invalid({ ...base, game_schema: orbit.game_schema }, "$.game_schema");
  validateRecords({ ...base, game_schema: "musecat-game/new-game_2/v1" });
});

test("required properties, unknown keys and non-JSON data are rejected at all levels", () => {
  for (const key of Object.keys(base)) {
    const copy = { ...base };
    delete copy[key];
    invalid(copy, `$.${key}`);
  }
  for (const target of [
    (d) => d,
    (d) => d.source,
    (d) => d.player,
    (d) => d.fields[0],
    (d) => d.fields[0].label,
    (d) => d.sections[0],
    (d) => d.sections[0].columns[0],
    (d) => d.selection[0],
    (d) => d.recent_plays,
    (d) => d.recent_plays.plays[0],
    (d) => d.recent_plays.plays[0].song,
    (d) => d.recent_plays.plays[0].chart,
    (d) => d.recent_plays.plays[0].fields[0],
  ]) {
    const d = full();
    target(d).extra = true;
    invalid(d);
  }
  for (const key of ["game_schema", "player", "selection", "recent_plays", "source", "sections", "fields"]) {
    invalid({ ...base, [key]: null });
  }
  for (const payload of [
    { ...base, source: {} },
    { ...base, fields: Array(2) },
    { ...base, updated_at: new Date() },
    { ...base, fields: [field("integer", undefined)] },
    { ...base, fields: [{ key: "n", type: "integer", label }] },
    { ...base, source: { name: "Example", url: null } },
    { ...base, recent_plays: { plays: [{ ...orbit.recent_plays.plays[0], fields: null }] } },
    {
      ...base,
      source: {
        get name() {
          throw new Error("should not run");
        },
      },
    },
    {
      ...base,
      toJSON() {
        throw new Error("should not run");
      },
    },
    { ...base, [Symbol()]: "hidden" },
  ])
    invalid(payload);
});

test("metric types, exact dates, precision and safe integer limits", () => {
  for (const [type, good, bad] of [
    ["integer", [0, Number.MIN_SAFE_INTEGER, Number.MAX_SAFE_INTEGER], ["5", true, 2.1, 2 ** 53, -(2 ** 53), 1n]],
    ["decimal", [1.23, -2.3], [Infinity, NaN, "1", 2 ** 53]],
    ["percent", [100.5, 0], ["100%", -Infinity]],
    ["string", ["", "🎶".repeat(64)], [42, "🎶".repeat(65), "\uD800"]],
    ["rank", ["SSS+", 5, "x".repeat(32)], ["x".repeat(33), 3.14, 2 ** 53]],
    ["date", ["2024-02-29"], ["2023-02-29", "2025-04-31", "2025-1-2"]],
    ["datetime", ["2024-01-01T12:00:00+09:00"], ["2024-01-01", "2024-01-01T12:00:00", "2024-01-01T24:00:00Z"]],
  ]) {
    for (const value of [...good, null]) validateRecords({ ...base, fields: [field(type, value)] });
    for (const value of bad) invalid({ ...base, fields: [field(type, value)] }, "$.fields[0].value");
  }
  invalid({ ...base, fields: [field("html", null)] }, "$.fields[0].type");
  for (const precision of [0, 6]) validateRecords({ ...base, fields: [{ ...field("percent", 101), precision }] });
  for (const precision of [-1, 7, null, 0.1, "3"])
    invalid({ ...base, fields: [{ ...field("decimal", 0), precision }] });
});

test("source, player, labels and play metadata obey UTF-8 limits", () => {
  for (const [key, max] of [
    ["name", 64],
    ["title", 128],
    ["team", 64],
  ]) {
    validateRecords({ ...base, player: { [key]: "🎶".repeat(max / 4) } });
    invalid({ ...base, player: { [key]: `${"🎶".repeat(max / 4)}x` } });
  }
  for (const level of [-1, 1_000_001, 2.5, "10", null]) invalid({ ...base, player: { level } });
  validateRecords({ ...base, player: { level: 1_000_000 } });
  for (const name of ["", " ", "x".repeat(129)]) invalid({ ...base, source: { name } });
  for (const badLabel of [{}, { ko: "점수" }, { en: " " }, { en: "a", ko: "한".repeat(22) }, { en: null }]) {
    invalid({ ...base, fields: [{ ...field("integer", 1), label: badLabel }] });
  }
  for (const change of [
    (p) => {
      p.id = "";
    },
    (p) => {
      p.id = "x".repeat(129);
    },
    (p) => {
      p.chart.level = 11;
    },
    (p) => {
      p.song.id = "한".repeat(43);
    },
    (p) => {
      p.song.title = "";
    },
    (p) => {
      p.song.artist = "a".repeat(257);
    },
    (p) => {
      p.chart.id = 5;
    },
    (p) => {
      p.chart.difficulty = "";
    },
    (p) => {
      p.chart.mode = "a".repeat(65);
    },
    (p) => {
      p.chart.level = "a".repeat(33);
    },
    (p) => {
      p.song.image_url = null;
    },
    (p) => {
      delete p.fields;
    },
    (p) => {
      delete p.played_at;
    },
    (p) => {
      delete p.song.title;
    },
  ]) {
    const d = full();
    change(d.recent_plays.plays[0]);
    invalid(d);
  }
});

test("links are checked on every supported property without dereferencing", () => {
  for (const url of [
    "https://music.example",
    "https://cdn.example:443/covers/7.png",
    "https://music.example/a%20b",
    "https://MUSIC.EXAMPLE:443/%EB%85%B8%EB%9E%98%7C1",
    "https://music.example//A_z-9.~!$&'()*+,;=:@/%2f%3f%23",
    "https://xn--bcher-kva.example/",
    `https://music.example/${"a".repeat(2048 - "https://music.example/".length)}`,
  ]) {
    const d = full();
    d.source.url = d.sections[0].more_url = d.recent_plays.more_url = d.recent_plays.plays[0].song.image_url = url;
    assert.deepEqual(validateRecords(d), d);
  }
  for (const prefix of [
    "http://music.example",
    "https://user@music.example",
    "https://@music.example",
    "https://name.123",
    "https://name.0x7f",
    "https://music.example:8443",
    "https://127.0.0.1",
    "https://127.1",
    "https://[::1]",
    "https://localhost",
    "https://demo.localhost",
    "https://intranet.local",
    "https://x..org",
    "https://bad-.org",
    "https://music.example/a b",
    "https://music.example/a\\b",
    "https://music.example/x?",
    "https://music.example/x#fragment",
    "https://music.example/%",
    "https://music.example/%F",
    "https://music.example/%FG",
    "https://music.example/노래",
    "https://music.example/a|b",
    "https://music.example/a[b]",
    "https://music.example/\n",
    "https://K.example/",
    "https://%6Dusic.example/",
    "https://music.LOcaL",
    "https://music.LOCALHOST",
    "https://music.0Xfa",
    "https://music.example:0443/",
    `https://${"x".repeat(64)}.example/`,
    `https://${"a".repeat(63)}.${"b".repeat(63)}.${"c".repeat(63)}.${"d".repeat(62)}`,
    `https://music.example/${"x".repeat(2048)}`,
    "javascript:void(0)",
    "",
  ]) {
    for (const apply of [
      (d) => {
        d.source.url = prefix;
      },
      (d) => {
        d.sections[0].more_url = prefix;
      },
      (d) => {
        d.recent_plays.more_url = prefix;
      },
      (d) => {
        d.recent_plays.plays[0].song.image_url = prefix;
      },
    ]) {
      const d = full();
      apply(d);
      invalid(d);
    }
  }
});

test("the URL schema and runtime agree on DNS length and every ASCII path character", () => {
  const pattern = new RegExp(readJSON("../schema.json").$defs.httpsUrl.pattern, "u");
  const check = (url, valid) => {
    assert.equal(pattern.test(url), valid, JSON.stringify(url));
    const envelope = { ...base, source: { name: "Music", url } };
    if (valid) assert.deepEqual(validateRecords(envelope), envelope);
    else invalid(envelope, "$.source.url");
  };
  const root = `${"e".repeat(63)}.${"a".repeat(63)}.${"b".repeat(63)}.${"c".repeat(61)}`;
  check(`https://${root}:443/music`, true);
  check(`https://${root}d/music`, false);
  for (let i = 0; i < 128; i++) {
    const ch = String.fromCharCode(i);
    check(`https://music.example/a${ch}b`, /[A-Za-z0-9._~!$&'()*+,;=:@/-]/.test(ch));
    check(`https://music.example/%${i.toString(16).padStart(2, "0")}`, true);
  }
  for (const url of [
    "https://K.example",
    "https://demo.LOCAL",
    "https://demo.0Xf",
    "https://demo.12",
    "https://music.example/노래",
    "https://music.example/a|b",
    "https://music.example/%GG",
  ]) {
    check(url, false);
  }
  check("https://music.example/%EB%85%B8%EB%9E%98%7C", true);
});

test("field, section, column, play and selection keys are unique within their group", () => {
  for (const change of [
    (d) => d.fields.push(d.fields[0]),
    (d) => d.sections.push(d.sections[0]),
    (d) => {
      d.sections[0].columns[0].key = "achievement";
    },
    (d) => d.selection.push(d.selection[0]),
    (d) => d.recent_plays.plays.push(d.recent_plays.plays[0]),
    (d) => {
      d.fields[0].key = "upper.Case";
    },
    (d) => {
      d.sections[0].key = "Hidden";
    },
    (d) => {
      d.sections[0].columns[0].key = "1";
    },
  ]) {
    const d = full();
    change(d);
    invalid(d);
  }
});

test("table rows follow the declared column count and types, and totals cover the returned rows", () => {
  for (const change of [
    (section) => {
      section.total = 0;
    },
    (section) => {
      section.total = 1.1;
    },
    (section) => {
      section.columns = [];
    },
    (section) => {
      section.columns[0].value = "Song";
    },
    (section) => {
      section.rows = [["Song"]];
    },
    (section) => {
      section.rows[0][2] = "100.5";
    },
    (section) => {
      section.columns = Array(9).fill(section.columns[0]);
    },
    (section) => {
      section.rows = Array(51).fill(section.rows[0]);
      section.total = 51;
    },
  ]) {
    const d = full();
    change(d.sections[0]);
    invalid(d);
  }
  const d = full();
  d.sections[0].rows[0] = [null, null, null];
  validateRecords(d);
});

test("fields, plays, selection and sections enforce independent collection bounds", () => {
  const fields = (count) => Array.from({ length: count }, (_, i) => field("integer", i, `k_${i}`));
  const d = full();
  d.fields = fields(24);
  d.recent_plays.plays[0].fields = fields(16);
  d.selection = Array.from({ length: 64 }, (_, i) => ({ key: `fields.omitted_${i}`, status: "unsupported" }));
  validateRecords(d);
  invalid({ ...d, fields: fields(25) });
  invalid({ ...d, selection: [...d.selection, { key: "fields.other", status: "denied" }] });
  invalid({ ...d, sections: Array.from({ length: 5 }, (_, i) => ({ ...d.sections[0], key: `s${i}` })) });
  d.recent_plays.plays[0].fields = fields(17);
  invalid(d);
  const plays = Array.from({ length: 50 }, (_, i) => ({ ...orbit.recent_plays.plays[0], id: String(i) }));
  validateRecords({ ...base, recent_plays: { plays } });
  invalid({ ...base, recent_plays: { plays, total: 49 } });
  invalid({ ...base, recent_plays: { plays: [...plays, { ...plays[0], id: "51" }] } });
});

test("timestamps use real instants and newest-first order including fractional seconds", () => {
  const plays = (times) => ({
    ...base,
    recent_plays: {
      plays: times.map((played_at, i) => ({ ...orbit.recent_plays.plays[0], id: String(i), played_at })),
    },
  });
  const future = new Date(Date.now() + 3_700_000).toISOString();
  for (const time of [future, "2023-02-29T00:00:00Z", "2025-01-01T12:34:56+24:00", "2025-01-01T12:60:00Z"]) {
    invalid({ ...base, updated_at: time });
    invalid(plays([time]));
  }
  invalid(plays(["0001-01-01T00:00:00Z"]));
  invalid(plays(["0001-01-01T09:00:00+09:00"]));
  validateRecords(plays(["2024-01-01T09:00:00+09:00", "2024-01-01T00:00:00Z"]));
  invalid(plays(["2024-01-01T08:59:59+09:00", "2024-01-01T00:00:00Z"]));
  invalid(plays(["2024-01-01T00:00:00.000000001Z", "2024-01-01T00:00:00.000000002Z"]));
});

test("selection cannot describe data sent, including a null field or an empty plays object", () => {
  const d = full();
  d.fields[0].value = null;
  d.recent_plays = { plays: [] };
  for (const key of [
    "player",
    "fields",
    "fields.region",
    "sections",
    "sections.highlights",
    "recent_plays",
    "player.title",
    "fields.a.b",
  ]) {
    invalid({ ...d, selection: [{ key, status: "denied" }] });
  }
  invalid({ ...base, selection: [{ key: "player", status: "unknown" }] });
  for (const status of ["no_data", "unsupported", "denied"]) {
    validateRecords({ ...base, selection: [{ key: "fields", status }] });
  }
});

test("the size ceiling counts bytes of the actual compact JSON response", () => {
  const columns = Array.from({ length: 8 }, (_, i) => ({ key: `c${i}`, type: "string", label }));
  const sections = Array.from({ length: 4 }, (_, i) => ({
    key: `s${i}`,
    columns,
    label,
    rows: Array.from({ length: 50 }, () => Array(8).fill("")),
  }));
  const payload = { ...base, sections, source: { name: "음악" } };
  let remaining = MAX_RECORD_BYTES - Buffer.byteLength(serializeRecords(payload));
  for (const section of sections)
    for (const row of section.rows)
      for (let i = 0; i < 8; i++) {
        row[i] = "a".repeat(Math.min(remaining, 256));
        remaining -= row[i].length;
      }
  assert.equal(Buffer.byteLength(serializeRecords(payload)), MAX_RECORD_BYTES);
  sections[3].rows[49][7] += "x";
  invalid(payload, "$");
});

test("the packaged JSON Schema has valid patterns, local references and the SDK's required keys", () => {
  const schema = readJSON("../schema.json");
  function check(node) {
    if (!node || typeof node !== "object") return;
    if (node.$ref) assert.ok(schema.$defs[node.$ref.replace(/^#\/\$defs\//, "")], node.$ref);
    if (node.pattern) assert.doesNotThrow(() => new RegExp(node.pattern, "u"));
    for (const child of Object.values(node)) check(child);
  }
  check(schema);
  assert.equal(schema.properties.spec.const, RECORD_SPEC);
  assert.deepEqual(schema.required.sort(), Object.keys(base).sort());
});
