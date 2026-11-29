export type JsonObject = Record<string, unknown>;

export interface Event {
  id: string;
  namespace: string;
  type: string;
  user_id?: string;
  timestamp: string;
  properties: JsonObject;
  version: number;
  deleted?: boolean;
  received_at: string;
  updated_at: string;
}

export interface EventInput {
  id?: string;
  namespace?: string;
  type: string;
  /** Alias for user_id; both are accepted. */
  userId?: string;
  user_id?: string;
  timestamp?: Date | string;
  properties?: JsonObject;
}

export interface Patch {
  type?: string;
  namespace?: string;
  userId?: string;
  user_id?: string;
  timestamp?: Date | string;
  properties?: JsonObject;
}

export interface ListParams {
  namespace?: string;
  type?: string;
  userId?: string;
  user_id?: string;
  from?: Date | string;
  to?: Date | string;
  limit?: number;
  offset?: number;
}

export interface ListResult {
  events: Event[];
  limit: number;
  offset: number;
}

export interface CountParams {
  namespace?: string;
  type?: string;
  userId?: string;
  user_id?: string;
  from?: Date | string;
  to?: Date | string;
  groupBy?: "type" | "namespace" | "user_id";
  limit?: number;
}

export interface GroupCount {
  key: string;
  count: number;
}

export interface CountResult {
  group_by: "type" | "namespace" | "user_id";
  from: string;
  to: string;
  total: number;
  rows: GroupCount[];
  pending_dirty?: number;
}

export interface ClientConfig {
  baseUrl?: string;
  apiKey?: string;
  namespace?: string;
  timeoutMs?: number;
  fetch?: typeof globalThis.fetch;
}

export class RDatabaseError extends Error {
  readonly status: number;
  readonly code: string;
  readonly field?: string;
  readonly requestId?: string;
}

export class RDatabaseClient {
  constructor(config?: ClientConfig);
  capture(input: EventInput): Promise<Event>;
  captureBatch(events: EventInput[]): Promise<{ events: Event[] }>;
  get(id: string): Promise<Event>;
  update(id: string, patch: Patch, version?: number): Promise<Event>;
  delete(id: string, version?: number): Promise<void>;
  list(params?: ListParams): Promise<ListResult>;
  count(params?: CountParams): Promise<CountResult>;
  flush(): Promise<unknown>;
}

export default RDatabaseClient;
