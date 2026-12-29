/** Provider-side musecat-records/v1. Works on JSON data, without network or storage access. */
export const RECORD_SPEC = "musecat-records/v1";
export const MAX_RECORD_BYTES = 256 * 1024;

const utf8 = new TextEncoder();
const keyPattern = /^[a-z][a-z0-9_-]{0,63}$/;
const kinds = new Set(["integer", "decimal", "string", "percent", "datetime", "date", "rank"]);
const omissions = new Set(["denied", "no_data", "unsupported"]);
const has = Object.hasOwn;
const zeroPlayTime = BigInt(Date.parse("0001-01-01T00:00:00Z")) * 1_000_000n;

export class RecordsValidationError extends TypeError {
  constructor(path, reason) {
    super(`${path}: ${reason}`);
    this.name = "RecordsValidationError";
    this.path = path;
  }
}

function fail(path, reason) {
  // Do not put the supplied value, subject or unknown property names into errors.
  throw new RecordsValidationError(path, reason);
}

// Reject values that JSON.stringify would silently change, omit or execute.
function dataKey(object, key, path) {
  const desc = Object.getOwnPropertyDescriptor(object, key);
  if (!desc?.enumerable || !has(desc, "value")) fail(path, "expected a JSON data property");
}

function shape(object, path, required, optional = []) {
  if (
    !object ||
    typeof object !== "object" ||
    Array.isArray(object) ||
    ![Object.prototype, null].includes(Object.getPrototypeOf(object))
  ) {
    fail(path, "expected a plain object");
  }
  for (const key of Reflect.ownKeys(object)) {
    if (!required.includes(key) && !optional.includes(key)) fail(path, "unknown property");
    dataKey(object, key, path);
  }
  for (const key of required) {
    if (!has(object, key)) fail(`${path}.${key}`, "required property");
  }
}

function list(items, path, max, visit, min = 0) {
  if (
    !Array.isArray(items) ||
    items.length < min ||
    items.length > max ||
    Reflect.ownKeys(items).length !== items.length + 1 ||
    Object.getPrototypeOf(items) !== Array.prototype
  ) {
    fail(path, `expected an array with ${min}–${max} items`);
  }
  for (let i = 0; i < items.length; i++) {
    const itemPath = `${path}[${i}]`;
    dataKey(items, i, itemPath);
    visit(items[i], itemPath, i);
  }
}

function text(value, path, max, allowBlank = false) {
  if (
    typeof value !== "string" ||
    value.length > max ||
    /[\uD800-\uDFFF]/u.test(value) ||
    (!allowBlank && !/\P{White_Space}/u.test(value)) ||
    utf8.encode(value).length > max
  ) {
    fail(path, `expected ${allowBlank ? "a" : "a nonblank"} string up to ${max} UTF-8 bytes`);
  }
}

function strings(object, path, limits) {
  for (const [key, max] of Object.entries(limits)) {
    if (has(object, key)) text(object[key], `${path}.${key}`, max);
  }
}

function label(value, path) {
  shape(value, path, ["en"], ["ko", "ja"]);
  strings(value, path, { en: 64, ko: 64, ja: 64 });
}

// Match the original ASCII authority and RFC 3986 path before any URL
// parser can normalize an alternate host or silently escape invalid input.
const httpsURL =
  /^https:\/\/([A-Za-z0-9.-]{1,253})(?::443)?(?:\/(?:[A-Za-z0-9._~!$&'()*+,;=:@/-]|%[A-Fa-f0-9]{2})*)?$/;

function link(object, key, parent) {
  if (!has(object, key)) return;
  const path = `${parent}.${key}`;
  const value = object[key];
  text(value, path, 2048);
  const match = httpsURL.exec(value);
  if (!match) fail(path, "expected HTTPS, an ASCII DNS hostname and a percent-encoded path");
  const labels = match[1].toLowerCase().split(".");
  const last = labels[labels.length - 1];
  if (
    labels.length < 2 ||
    last === "localhost" ||
    last === "local" ||
    /^(?:[0-9]+|0x[0-9a-f]*)$/.test(last) ||
    labels.some((part) => !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(part))
  ) {
    fail(path, "expected a DNS hostname");
  }
}

function integer(value, path, min = Number.MIN_SAFE_INTEGER, max = Number.MAX_SAFE_INTEGER) {
  if (!Number.isSafeInteger(value) || value < min || value > max) fail(path, "invalid integer");
}

function identifier(value, path) {
  if (typeof value !== "string" || !keyPattern.test(value)) fail(path, "invalid identifier");
}

function unique(set, value, path) {
  if (set.has(value)) fail(path, "duplicate key or ID");
  set.add(value);
}

function date(value, path) {
  if (typeof value !== "string" || !/^\d{4}-\d\d-\d\d$/.test(value)) fail(path, "expected YYYY-MM-DD");
  const milliseconds = Date.parse(`${value}T00:00:00Z`);
  if (!Number.isFinite(milliseconds) || new Date(milliseconds).toISOString().slice(0, 10) !== value) {
    fail(path, "invalid calendar date");
  }
}

// Compare instants across time zones without losing sub-millisecond play order.
function timestamp(value, path, latest) {
  const match =
    typeof value === "string" &&
    /^(\d{4}-\d\d-\d\d)T((?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d)(?:\.(\d{1,9}))?(Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$/.exec(
      value,
    );
  if (!match) fail(path, "invalid RFC 3339 timestamp");
  date(match[1], path);
  const milliseconds = Date.parse(`${match[1]}T${match[2]}${match[4]}`);
  if (!Number.isFinite(milliseconds)) fail(path, "invalid timestamp");
  const instant = BigInt(milliseconds) * 1_000_000n + BigInt((match[3] ?? "").padEnd(9, "0"));
  if (latest !== undefined && instant > latest) fail(path, "time is over an hour in the future");
  return instant;
}

function metric(type, value, path) {
  if (value === null) return;
  switch (type) {
    case "rank":
      if (typeof value === "string") return text(value, path, 32, true);
      return integer(value, path);
    case "integer":
      return integer(value, path);
    case "string":
      return text(value, path, 256, true);
    case "date":
      return date(value, path);
    case "datetime":
      return timestamp(value, path);
    case "decimal":
    case "percent":
      if (!Number.isFinite(value) || Math.abs(value) > Number.MAX_SAFE_INTEGER) fail(path, "invalid number");
      return;
    default:
      fail(path, "unknown metric type");
  }
}

function fields(items, path, max, columns = false) {
  const keys = new Set();
  list(
    items,
    path,
    max,
    (field, at) => {
      if (columns) shape(field, at, ["key", "label", "type"]);
      else shape(field, at, ["key", "label", "type", "value"], ["precision"]);
      identifier(field.key, `${at}.key`);
      unique(keys, field.key, `${at}.key`);
      label(field.label, `${at}.label`);
      if (!kinds.has(field.type)) fail(`${at}.type`, "unknown metric type");
      if (!columns) metric(field.type, field.value, `${at}.value`);
      if (has(field, "precision")) integer(field.precision, `${at}.precision`, 0, 6);
    },
    columns ? 1 : 0,
  );
  return keys;
}

function pagination(object, path, returned) {
  if (has(object, "total")) integer(object.total, `${path}.total`, returned);
  link(object, "more_url", path);
}

function sections(items) {
  const keys = new Set();
  list(items, "$.sections", 4, (section, at) => {
    shape(section, at, ["key", "label", "columns", "rows"], ["total", "more_url"]);
    identifier(section.key, `${at}.key`);
    unique(keys, section.key, `${at}.key`);
    label(section.label, `${at}.label`);
    fields(section.columns, `${at}.columns`, 8, true);
    const width = section.columns.length;
    list(section.rows, `${at}.rows`, 50, (row, rowAt) => {
      list(row, rowAt, width, (cell, cellAt, index) => metric(section.columns[index].type, cell, cellAt), width);
    });
    pagination(section, at, section.rows.length);
  });
  return keys;
}

function recentPlays(recent, latest) {
  const at = "$.recent_plays";
  shape(recent, at, ["plays"], ["total", "more_url"]);
  const ids = new Set();
  let previous;
  list(recent.plays, `${at}.plays`, 50, (play, path) => {
    shape(play, path, ["played_at", "song", "chart", "fields"], ["id"]);
    if (has(play, "id")) {
      text(play.id, `${path}.id`, 128);
      unique(ids, play.id, `${path}.id`);
    }
    const time = timestamp(play.played_at, `${path}.played_at`, latest);
    if (time === zeroPlayTime) fail(`${path}.played_at`, "missing play time");
    if (previous !== undefined && time > previous) fail(`${path}.played_at`, "expected newest play first");
    previous = time;
    shape(play.song, `${path}.song`, ["title"], ["id", "artist", "image_url"]);
    strings(play.song, `${path}.song`, { id: 128, title: 256, artist: 256 });
    link(play.song, "image_url", `${path}.song`);
    shape(play.chart, `${path}.chart`, ["difficulty"], ["id", "level", "mode"]);
    strings(play.chart, `${path}.chart`, { id: 128, difficulty: 64, level: 32, mode: 64 });
    fields(play.fields, `${path}.fields`, 16);
  });
  pagination(recent, at, recent.plays.length);
}

function selection(envelope, fieldKeys, sectionKeys) {
  const seen = new Set();
  const present = new Set();
  if (has(envelope, "player")) present.add("player");
  if (has(envelope, "recent_plays")) present.add("recent_plays");
  if (fieldKeys.size) present.add("fields");
  if (sectionKeys.size) present.add("sections");
  for (const key of fieldKeys) present.add(`fields.${key}`);
  for (const key of sectionKeys) present.add(`sections.${key}`);
  list(envelope.selection, "$.selection", 64, (item, path) => {
    shape(item, path, ["key", "status"]);
    if (!omissions.has(item.status)) fail(`${path}.status`, "invalid omission status");
    if (
      typeof item.key !== "string" ||
      !/^(?:player|fields|sections|recent_plays|(?:fields|sections)\.[a-z][a-z0-9_-]{0,63})$/.test(item.key)
    ) {
      fail(`${path}.key`, "invalid selection key");
    }
    unique(seen, item.key, `${path}.key`);
    if (present.has(item.key)) fail(`${path}.key`, "omitted data is also present");
  });
}

const required = ["service", "sub", "visibility", "updated_at", "source"];
const optional = ["game_schema", "player", "recent_plays", "selection"];

export function serializeRecords(envelope, expected) {
  shape(envelope, "$", [...required, "spec", "fields", "sections"], optional);
  if (envelope.spec !== RECORD_SPEC) fail("$.spec", "unsupported specification");
  identifier(envelope.service, "$.service");
  text(envelope.sub, "$.sub", 256);
  if (expected !== undefined) {
    shape(expected, "expected", ["service", "sub"]);
    if (expected.service !== envelope.service) fail("$.service", "service mismatch");
    if (expected.sub !== envelope.sub) fail("$.sub", "subject mismatch");
  }
  if (envelope.visibility !== "public" && envelope.visibility !== "private")
    fail("$.visibility", "unknown visibility");
  if (has(envelope, "game_schema") && envelope.game_schema !== `musecat-game/${envelope.service}/v1`) {
    fail("$.game_schema", "must match the service");
  }
  const latest = BigInt(Date.now() + 3_600_000) * 1_000_000n;
  timestamp(envelope.updated_at, "$.updated_at", latest);
  shape(envelope.source, "$.source", ["name"], ["url"]);
  text(envelope.source.name, "$.source.name", 128);
  link(envelope.source, "url", "$.source");
  if (has(envelope, "player")) {
    const player = envelope.player;
    shape(player, "$.player", [], ["name", "title", "level", "team"]);
    strings(player, "$.player", { name: 64, title: 128, team: 64 });
    if (has(player, "level")) integer(player.level, "$.player.level", 0, 1_000_000);
  }
  const fieldKeys = fields(envelope.fields, "$.fields", 24);
  const sectionKeys = sections(envelope.sections);
  if (has(envelope, "recent_plays")) recentPlays(envelope.recent_plays, latest);
  if (has(envelope, "selection")) selection(envelope, fieldKeys, sectionKeys);
  const wire = JSON.stringify(envelope);
  if (utf8.encode(wire).length > MAX_RECORD_BYTES) fail("$", "response exceeds 256 KiB");
  return wire;
}

export function validateRecords(envelope, expected) {
  return JSON.parse(serializeRecords(envelope, expected));
}

export function createRecords(input) {
  shape(input, "$", required, [...optional, "fields", "sections"]);
  return validateRecords({ spec: RECORD_SPEC, fields: [], sections: [], ...input });
}
