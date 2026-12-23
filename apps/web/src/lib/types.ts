// JSON shapes of the kairos.v1 messages the dashboard reads (proto3 JSON
// mapping: camelCase fields, enums as names, int64 as strings, timestamps as
// RFC 3339 strings, durations as "1.5s"). Omitted fields are absent.

export type JobState =
  | "JOB_STATE_BLOCKED"
  | "JOB_STATE_SCHEDULED"
  | "JOB_STATE_READY"
  | "JOB_STATE_LEASED"
  | "JOB_STATE_SUCCEEDED"
  | "JOB_STATE_SKIPPED"
  | "JOB_STATE_DEAD"
  | "JOB_STATE_CANCELLED";

export interface Queue {
  id: string;
  name: string;
  system?: boolean;
  weight?: number;
  maxConcurrency?: number;
  rateLimitPerSec?: number;
  defaultMaxAttempts?: number;
  defaultTimeoutSeconds?: number;
  backoffBaseMs?: number;
  backoffMaxMs?: number;
  paused?: boolean;
}

export interface QueueStats {
  depthByState?: Record<string, string>;
  inflight?: number;
  oldestReadyLag?: string;
  dispatchedPerSec?: number;
  fairnessShare?: number;
  weightShare?: number;
}

export interface Job {
  id: string;
  queue: string;
  kind: string;
  payload?: unknown;
  priority?: number;
  state: JobState;
  runAt?: string;
  attempts?: number;
  maxAttempts?: number;
  timeoutSeconds?: number;
  deadline?: string;
  idempotencyKey?: string;
  concurrencyKey?: string;
  result?: unknown;
  lastError?: string;
  workflowRunId?: string;
  workflowNode?: string;
  partitionId?: number;
  leaseExpiresAt?: string;
  leaseWorkerId?: string;
  createdAt?: string;
  finishedAt?: string;
  payloadSensitive?: boolean;
  nodeKind?: string;
  errorSignature?: string;
  fingerprint?: string;
}

export interface Attempt {
  attempt: number;
  workerId?: string;
  nodeId?: string;
  epoch?: string;
  startedAt?: string;
  finishedAt?: string;
  outcome?: string;
  error?: string;
}

export interface JobEvent {
  id: string;
  fromState?: JobState;
  toState?: JobState;
  nodeId?: string;
  epoch?: string;
  workerId?: string;
  actor?: string;
  at?: string;
}

export interface ClusterNode {
  id: string;
  rpcAddress?: string;
  startedAt?: string;
  heartbeatAt?: string;
  live?: boolean;
  partitionsOwned?: number;
}

export interface Partition {
  id?: number;
  ownerNode?: string;
  epoch?: string;
  leaseExpiresAt?: string;
  dueCount?: string;
}

export interface ClusterEvent {
  id: string;
  kind: string;
  partitionId?: number;
  nodeId?: string;
  epoch?: string;
  detail?: string;
  at?: string;
}

export interface Worker {
  id: string;
  queues?: string[];
  sdk?: string;
  sdkVersion?: string;
  lastSeenAt?: string;
  live?: boolean;
  inflight?: number;
}

export interface Schedule {
  id: string;
  name: string;
  queue: string;
  cronExpr: string;
  timezone?: string;
  jobTemplate?: { kind?: string; payload?: unknown; priority?: number; maxAttempts?: number; timeoutSeconds?: number };
  misfirePolicy?: string;
  nextFireAt?: string;
  paused?: boolean;
}

export interface Workflow {
  id: string;
  name: string;
  version?: number;
  definitionJson?: string;
  topoOrder?: string[];
  createdAt?: string;
}

export interface RunNode {
  node: string;
  jobId?: string;
  state?: JobState;
  kind?: string;
  dependsOn?: string[];
  when?: string;
  runAt?: string;
}

export interface WorkflowRun {
  id: string;
  workflowId?: string;
  workflowName?: string;
  state?: string;
  failurePolicy?: string;
  input?: unknown;
  startedAt?: string;
  finishedAt?: string;
  nodes?: RunNode[];
}

export interface ApiKey {
  id: string;
  name: string;
  prefix: string;
  scope?: string;
  createdAt?: string;
  lastUsedAt?: string;
  revokedAt?: string;
}

// ---- AI layer (kairos.v1.AiService). int64 fields arrive as strings. ----

export interface Citation {
  type: string;
  id: string;
  label?: string;
}

export interface Triage {
  jobId: string;
  fingerprintId: string;
  summary: string;
  suspectedCause: string;
  confidence: "low" | "medium" | "high";
  citations?: Citation[];
  removedCitations?: number;
  reusedFromJobId?: string;
  model?: string;
  createdAt?: string;
  helpfulVotes?: number;
  unhelpfulVotes?: number;
  myVoteHelpful?: boolean;
  voted?: boolean;
}

export type TriageStatus = "ready" | "pending" | "failed" | "unavailable" | "disabled" | "not_dead";

export interface AiSettingsT {
  enabled?: boolean;
  externalProviderAllowed?: boolean;
  monthlyTokenBudget?: string;
  sendPayloadFields?: string[];
  provider?: string;
  model?: string;
}

export interface FeatureUsage {
  feature: string;
  requests?: string;
  tokensIn?: string;
  tokensOut?: string;
  costMicros?: string;
  cacheHits?: string;
}

export interface FailureGroup {
  id: string;
  kind: string;
  queue: string;
  fingerprint: string;
  signature: string;
  sampleJobId: string;
  occurrences?: string;
  firstSeenAt?: string;
  lastSeenAt?: string;
  dailyCounts?: string[];
}

export interface IncidentNote {
  id: string;
  fingerprintId?: string;
  title: string;
  body: string;
  resolution?: string;
  authorUserId: string;
  createdAt?: string;
}

export interface SearchHit {
  chunkId: string;
  documentId: string;
  title: string;
  sourceType: string;
  sourceRef: string;
  headingPath?: string;
  snippet: string;
  vectorRank?: number;
  textRank?: number;
  rrfScore?: number;
}

export interface KnowledgeDocument {
  id: string;
  title: string;
  sourceType: string;
  sourceRef: string;
  global?: boolean;
  chunks?: number;
  embeddedChunks?: number;
  updatedAt?: string;
}

export interface ToolCall {
  name: string;
  inputJson?: string;
  summary?: string;
  durationMs?: number;
  error?: boolean;
}

export interface ActionCard {
  action: string;
  target: string;
  reason: string;
  procedure: string;
  requestJson: string;
  requiredRole: "viewer" | "developer" | "operator" | "admin";
}

export interface CopilotMessage {
  id: string;
  role: "user" | "assistant";
  content: string;
  citations?: Citation[];
  toolCalls?: ToolCall[];
  actions?: ActionCard[];
  removedCitations?: number;
  createdAt?: string;
}

export interface CopilotSession {
  id: string;
  title?: string;
  createdAt?: string;
}

export interface ScheduleDraft {
  cronExpr: string;
  timezone: string;
  misfirePolicy: string;
  explanation: string;
  assumptions?: string[];
  nextFires?: string[];
  wallTimes?: string[];
  dstWarnings?: string[];
  repaired?: boolean;
}
