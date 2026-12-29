import {
  createRecords,
  serializeRecords,
  validateRecords,
  RecordsValidationError,
  type RecordEnvelope,
  type RecordField,
  type RecordSelection,
} from "@musecat/records";

const field: RecordField = {
  key: "achievement",
  label: { en: "Achievement" },
  type: "percent",
  value: 100.5,
  precision: 4,
};

const result: RecordEnvelope<"orbit-beat"> = createRecords({
  service: "orbit-beat",
  sub: "sample",
  visibility: "public",
  updated_at: "2025-01-01T12:00:00Z",
  game_schema: "musecat-game/orbit-beat/v1",
  source: { name: "Example" },
  fields: [field],
});

const raw: string = serializeRecords(result);
const checked: RecordEnvelope<"orbit-beat"> = validateRecords(JSON.parse(raw), {
  service: "orbit-beat",
  sub: result.sub,
});

function path(error: unknown): string | undefined {
  return error instanceof RecordsValidationError ? error.path : undefined;
}

// @ts-expect-error A string cannot represent an integer metric.
const wrongMetric: RecordField = { ...field, type: "integer", value: "100" };
// @ts-expect-error A game schema must match the declared service.
const wrongGame: RecordEnvelope<"orbit-beat"> = { ...result, game_schema: "musecat-game/other/v1" };
// @ts-expect-error Omission status is a closed vocabulary.
const wrongSelection: RecordSelection = { key: "fields.score", status: "hidden" };
// @ts-expect-error Identity must come from the verified account.
createRecords({
  service: "orbit-beat",
  visibility: "private",
  updated_at: result.updated_at,
  source: result.source,
});
// @ts-expect-error There is no default visibility.
createRecords({ service: "orbit-beat", sub: result.sub, updated_at: result.updated_at, source: result.source });

void [checked, path, wrongMetric, wrongGame, wrongSelection];
