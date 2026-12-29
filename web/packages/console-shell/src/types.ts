import type React from 'react';

export interface AuthProviderMeta {
  id: string;
  type: 'password' | 'oidc' | 'external' | string;
  displayName: string;
  loginPath?: string;
  logoutPath?: string;
  usesCookie?: boolean;
}

export interface UIMenuItem {
  key: string;
  label: string;
  labelEn?: string;
  icon?: string;
  path: string;
  group?: string;
  order: number;
  requiredPerm?: string;
}

export interface UIRouteMeta {
  path: string;
  componentId: string;
  title: string;
  titleEn?: string;
}

export interface UIManifest {
  pluginId: string;
  name: string;
  version: string;
  description?: string;
  menus?: UIMenuItem[];
  routes?: UIRouteMeta[];
  slots?: string[];
}

export interface PluginEntry {
  id: string;
  name: string;
  version: string;
  description: string;
  ui?: UIManifest;
}

export interface ExecutorInfo {
  type: string;
  pluginId: string;
  supportsLogStream: boolean;
}

export interface FieldOption {
  label: string;
  value: string;
  disabled?: boolean;
  group?: string;
  description?: string;
}

export interface FieldSchema {
  key: string;
  aliases?: string[];
  label: string;
  labelEn?: string;
  type:
    | 'string'
    | 'int'
    | 'number'
    | 'bool'
    | 'date'
    | 'datetime'
    | 'month'
    | 'date_list'
    | 'date_range'
    | 'enum'
    | 'string_list'
    | 'enum_list'
    | 'json'
    | string;
  format?: string;
  required?: boolean;
  default?: unknown;
  enum?: string[];
  min?: number;
  max?: number;
  pattern?: string;
  description?: string;
  sensitive?: boolean;
  timeWindowRole?: 'start' | 'end' | 'lookback_days' | string;
  optionsEndpoint?: string;
  allowCustom?: boolean;
}

export interface ParamSchema {
  version?: string;
  additionalAllowed?: boolean;
  fields?: FieldSchema[];
}

export interface TaskCapabilities {
  supportsParams: boolean;
  supportsDryRun: boolean;
  supportsKill: boolean;
  supportsLogStream: boolean;
  defaultTimeoutSec?: number;
  defaultConcurrency?: number;
  scopeParamKey?: string;
  scopeParamAliases?: string[];
  scopeSingleValue?: boolean;
}

export interface TaskDescriptor {
  pluginId: string;
  executorType: string;
  handler: string;
  displayName: string;
  description?: string;
  capabilities: TaskCapabilities;
  paramsSchema?: ParamSchema;
}

export interface PrincipalInfo {
  subject: string;
  username: string;
  displayName?: string;
  role: string;
  provider: string;
  isActive?: boolean;
  expiresAt?: string;
}

export interface PluginManifestResponse {
  version: string;
  auth?: AuthProviderMeta;
  plugins: PluginEntry[];
  executors: ExecutorInfo[];
  catalog: TaskDescriptor[];
  principal?: PrincipalInfo;
  capabilities: Record<string, boolean>;
}

export interface NumericBound {
  min?: number;
  max?: number;
}

export interface ParamBounds {
  allowedValues?: Record<string, string[]>;
  numericLimits?: Record<string, NumericBound>;
  maxTimeWindowDays?: number;
  boolConstraints?: Record<string, boolean>;
  requireExplicitKeys?: string[];
  forbidExtraKeys?: boolean;
}

export interface JobPolicy {
  maxConcurrency?: number;
  pinnedNodeId?: string;
  requiredNodeTags?: string[];
  pluginPolicy?: Record<string, unknown>;
}

export interface TriggerSpecResponse {
  jobId: number;
  appName: string;
  executorType: string;
  executorHandler: string;
  defaultParam: string;
  paramsSchema: ParamSchema;
  jsonSchema?: Record<string, unknown>;
  policy?: JobPolicy;
  capabilities?: TaskCapabilities;
  canTrigger: boolean;
  paramBounds?: ParamBounds;
}

export interface AppRecord {
  id: number;
  appName: string;
  title: string;
  executorType: string;
  addressType: number;
  addressList: string;
  sortOrder: number;
  createdAt: string;
  updatedAt: string;
}

export interface TargetInstance {
  address: string;
  ttlSeconds: number;
  lastUnix: number;
  static: boolean;
  labels?: Record<string, string>;
}

export interface JobRecord {
  id: number;
  appName: string;
  executorType: string;
  jobDesc: string;
  cron: string;
  routeStrategy: string;
  blockStrategy: string;
  executorHandler: string;
  executorParam: string;
  executorTimeout: number;
  failRetryCount: number;
  glueType: string;
  misfireStrategy: string;
  paramsSchema?: ParamSchema;
  policyJson?: JobPolicy;
  enabled: boolean;
  author: string;
  alarmEmail: string;
  createdAt: string;
  updatedAt: string;
}

export interface JobLogRecord {
  id: number;
  jobId: number;
  appName: string;
  executorType: string;
  triggeredBy?: string;
  executorAddress: string;
  executorHandler: string;
  executorParam: string;
  executorTimeout: number;
  triggerTime: string;
  triggerTimeMs: number;
  triggerCode: number;
  triggerMsg: string;
  handleTime?: string;
  handleCode: number;
  handleMsg: string;
  routeStrategy: string;
  attempt: number;
  createdAt: string;
}

export interface LogChunk {
  fromLineNum: number;
  toLineNum: number;
  logContent: string;
  isEnd: boolean;
}

export interface LogStreamEvent {
  seq?: number;
  lines?: string[];
  done?: boolean;
  status?: string;
  error?: string;
}

export interface WSAgentNode {
  nodeId: string;
  appName: string;
  podId: string;
  hostname?: string;
  os?: string;
  arch?: string;
  version?: string;
  labels?: Record<string, string>;
  handlers?: string[];
  activeLogIds?: number[];
  status: string;
  connectedAt: string;
  lastSeenAt: string;
  ttlSeconds?: number;
}

export interface K8sCluster {
  id: number;
  name: string;
  apiServer: string;
  kubeconfigPath: string;
  inCluster: boolean;
  namespaceAllowlist: string;
  createdAt: string;
  updatedAt: string;
}

export interface K8sCronJob {
  namespace: string;
  name: string;
  schedule: string;
  suspend: boolean;
  concurrencyPolicy: string;
  startingDeadlineSeconds?: number;
  successfulJobsHistoryLimit?: number;
  failedJobsHistoryLimit?: number;
  lastScheduleTime?: string;
  activeCount: number;
}

export interface UserRecord {
  id: number;
  username: string;
  role: string;
  provider: string;
  externalSubject?: string;
  displayName?: string;
  isActive: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface UserGrantRecord {
  id: number;
  provider: string;
  subject: string;
  pluginId: string;
  appPattern: string;
  jobPattern: string;
  actions: string[];
  paramBoundsJson: ParamBounds;
  enabled: boolean;
  expiresAt?: string;
  note?: string;
  createdBy?: string;
  createdAt: string;
  updatedAt: string;
}

export interface AuditLogRecord {
  id: number;
  occurredAt: string;
  actorSubject: string;
  actorRole: string;
  action: string;
  resourceType: string;
  resourceId: string;
  pluginId?: string;
  appName?: string;
  outcome: string;
  beforeJson?: unknown;
  afterJson?: unknown;
  detail?: string;
  clientIp?: string;
  requestId?: string;
  instanceId?: string;
}

export interface StatsResponse {
  apps: number;
  jobs: number;
  enabledJobs: number;
  registryInstances: number;
  triggers24h: number;
  failures24h: number;
  lockConflicts: number;
  triggerFailures: number;
  instanceId: string;
  version: string;
}

export interface ConsolePluginRouteProps {
  manifest: PluginManifestResponse;
  principal: PrincipalInfo;
  navigate: (path: string) => void;
}

export interface ConsolePluginExtension {
  pluginId: string;
  routes: Record<string, React.ComponentType<ConsolePluginRouteProps>>;
  fallbackMenus?: UIMenuItem[];
  fallbackRoutes?: UIRouteMeta[];
}

export interface ConsoleBranding {
  title?: string;
  subtitle?: string;
  footer?: string;
}

export interface JobTrendSummary {
  totalCount: number;
  successCount: number;
  failedCount: number;
  runningCount: number;
  timeoutCount: number;
  triggerFailedCount: number;
  handleFailedCount: number;
  successRate: number | null;
  completedCount: number;
  avgDurationMs: number | null;
  p50DurationMs: number | null;
  p95DurationMs: number | null;
  maxDurationMs: number | null;
  minDurationMs: number | null;
}

export interface JobTrendBucket {
  bucketStart: string;
  bucketEnd: string;
  label: string;
  totalCount: number;
  successCount: number;
  failedCount: number;
  runningCount: number;
  timeoutCount: number;
  triggerFailedCount: number;
  handleFailedCount: number;
  completedCount: number;
  avgDurationMs: number | null;
  p50DurationMs: number | null;
  p95DurationMs: number | null;
  maxDurationMs: number | null;
  minDurationMs: number | null;
}

export interface JobTrendResponse {
  jobId: number;
  appName: string;
  jobDesc: string;
  executorHandler: string;
  executorType: string;
  range: string;
  granularity: 'hour' | 'day';
  timezone: string;
  startTime: string;
  endTime: string;
  summary: JobTrendSummary;
  buckets: JobTrendBucket[];
}
