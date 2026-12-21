import type { Attempt } from '../rpc';

export type RecordFilter = 'conversations' | 'history' | 'observations' | 'changes' | 'attention' | 'locked';
export type AgentFilter = '' | 'codex' | 'claude' | 'antigravity' | 'pi';
export type EntryFilter = '' | 'native' | 'orca' | 'bot';
export type SessionState =
  | 'discovered'
  | 'awaiting_content'
  | 'ready'
  | 'protected'
  | 'cancelled'
  | 'failed'
  | 'format_error'
  | 'identity_unverified';
export type StateFilter = '' | SessionState;

export type SessionActionKind = 'retry' | 'rebind' | 'adopt' | 'unlock';

export type SessionAction = {
  kind: string;
  eventId: string;
};

export type SessionCursor = {
  firstSeenAt: number;
  sessionKey: string;
};

export type SessionRecord = {
  sessionKey: string;
  firstSeenAt: number;
  lastSeenAt: number;
  agent: string;
  entry: string;
  sourceId?: string;
  historical: boolean;
  generation: number;
  verified: boolean;
  revision: string;
  state: string;
  reason: string;
  title: string;
  orcaTitle?: string;
  priorOrcaWrite?: boolean;
  protection: string;
  locked: boolean;
  eventId?: string;
  namingStatus: string;
  namingReason: string;
  nativeStatus: string;
  orcaStatus: string;
  recoveryStatus?: string;
  inboxReason?: string;
  actions?: SessionAction[];
  attempts?: Attempt[] | null;
  sessionId?: string;
  kind?: string;
  identityName?: string;
  orcaTitleOrigin?: string;
  syncError?: string;
  suggestedTitle?: string;
  failure?: { code: string; length?: number; limit?: number };
};

export type SessionListResponse = {
  items: SessionRecord[];
  total: number;
  attentionCount: number;
  next?: SessionCursor;
};

export type SessionBinding = {
  generation: number;
  nativeId: string;
  startedAt: number;
  endedAt: number | null;
};

export type SessionChange = {
  id: string;
  from: string;
  title: string;
  source: string;
  at?: string;
  found?: boolean;
  side?: string;
};

export type SessionDetailResponse = {
  session: SessionRecord;
  bindings: SessionBinding[];
  changes: SessionChange[];
  attempts?: Attempt[] | null;
};

export type SourceHealthStatus = 'waiting' | 'healthy' | 'degraded' | 'alert';

export type SessionSourceHealth = {
  sourceId: string;
  agent: string;
  entry: string;
  status: string;
  checkpointVersion: number;
  lastSuccessAt: number;
  lastFailureAt: number;
  consecutiveFailures: number;
  reason: string;
  nextRetryAt: number;
  alertKey: string;
  pending: number;
  oldestPendingAt: number;
};

export type ReconcileStatus = 'queued' | 'running' | 'completed' | 'failed';

export type SessionReconcile = {
  requestId: string;
  sourceId: string;
  status: string;
  requestedAt: number;
  updatedAt: number;
  reason: string;
};

export type SessionRecordsQueryParams = {
  limit: number;
  view?: RecordFilter;
  agent?: Exclude<AgentFilter, ''>;
  entry?: Exclude<EntryFilter, ''>;
  sourceId?: string;
  state?: Exclude<StateFilter, ''>;
  query?: string;
  before?: SessionCursor;
};
