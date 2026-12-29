export declare const RECORD_SPEC: "musecat-records/v1";
export declare const MAX_RECORD_BYTES: 262144;

export declare class RecordsValidationError extends TypeError {
  constructor(path: string, reason: string);
  readonly path: string;
}

export interface RecordSubject<Service extends string = string> {
  service: Service;
  sub: string;
}

export interface RecordLabel {
  en: string;
  ko?: string;
  ja?: string;
}

export interface RecordSource {
  name: string;
  url?: string;
}

export interface RecordPlayer {
  name?: string;
  title?: string;
  level?: number;
  team?: string;
}

type MetricValues = {
  integer: number;
  decimal: number;
  percent: number;
  string: string;
  datetime: string;
  date: string;
  rank: number | string;
};

export type RecordFieldType = keyof MetricValues;
export type RecordValue = MetricValues[RecordFieldType] | null;

export interface RecordColumn<K extends RecordFieldType = RecordFieldType> {
  key: string;
  type: K;
  label: RecordLabel;
}

/** The value type is determined by the field's type. Only metric values may be null. */
export type RecordField = {
  [K in RecordFieldType]: RecordColumn<K> & {
    value: MetricValues[K] | null;
    precision?: number;
  };
}[RecordFieldType];

export interface RecordSection {
  key: string;
  label: RecordLabel;
  columns: readonly RecordColumn[];
  rows: readonly (readonly RecordValue[])[];
  total?: number;
  more_url?: string;
}

export interface RecordSong {
  id?: string;
  title: string;
  artist?: string;
  image_url?: string;
}

export interface RecordChart {
  id?: string;
  difficulty: string;
  level?: string;
  mode?: string;
}

export interface RecordPlay {
  id?: string;
  played_at: string;
  song: RecordSong;
  chart: RecordChart;
  fields: readonly RecordField[];
}

export interface RecordRecentPlays {
  plays: readonly RecordPlay[];
  total?: number;
  more_url?: string;
}

export interface RecordSelection {
  key: "player" | "fields" | "sections" | "recent_plays" | `fields.${string}` | `sections.${string}`;
  status: "denied" | "no_data" | "unsupported";
}

/** Provider response for one verified account. Never send this object to a public profile. */
export interface RecordEnvelope<Service extends string = string> extends RecordSubject<Service> {
  spec: typeof RECORD_SPEC;
  visibility: "public" | "private";
  updated_at: string;
  source: RecordSource;
  game_schema?: `musecat-game/${Service}/v1`;
  player?: RecordPlayer;
  fields: readonly RecordField[];
  sections: readonly RecordSection[];
  recent_plays?: RecordRecentPlays;
  selection?: readonly RecordSelection[];
}

export type CreateRecordsInput<Service extends string = string> = Omit<
  RecordEnvelope<Service>,
  "spec" | "fields" | "sections"
> &
  Partial<Pick<RecordEnvelope<Service>, "fields" | "sections">>;

/** Set spec, default omitted fields and sections to [], and validate a detached copy. */
export declare function createRecords<Service extends string>(
  input: CreateRecordsInput<Service>,
): RecordEnvelope<Service>;

/** Validate a JSON object and return a detached copy. Optionally bind it to a verified identity. */
export declare function validateRecords(envelope: unknown): RecordEnvelope;
export declare function validateRecords<Service extends string>(
  envelope: unknown,
  expected: RecordSubject<Service>,
): RecordEnvelope<Service>;

/** Return validated compact UTF-8 JSON for the provider response. */
export declare function serializeRecords(envelope: unknown, expected?: RecordSubject): string;
