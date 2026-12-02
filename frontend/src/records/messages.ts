import { formatReasoningValue } from '../apiReasoning';
import { canAdoptTitle, formatTime, num, type Attempt, type RecordItem } from '../rpc';

export type RecordFilter = 'all' | 'changes' | 'attention' | 'locked';
export type AgentFilter = '' | 'codex' | 'claude' | 'antigravity' | 'pi';
export type PillTone = 'neutral' | 'accent' | 'warning' | 'danger';

export const failureMessages: Record<string, string> = {
  title_category: '生成的标题缺少分类前缀',
  title_separator: '生成的标题格式不完整',
  title_format: '生成的标题包含不支持的字符',
  invalid_response: '模型返回的内容无法识别',
  codex_login: 'Codex 尚未登录，请先完成登录',
  claude_login: '未检测到 Claude Code 登录状态',
  model_selection: '尚未选择命名模型，请前往「模型」页面设置',
  unauthorized: '接口鉴权未通过，请检查 API Key',
  forbidden: '当前账号或密钥无权访问该模型',
  rate_limited: '请求过于频繁，稍后会自动重试',
  quota_exhausted: '模型服务额度不足',
  timeout: '生成标题超时，可稍后重试',
  canceled: '本次命名请求已取消',
  request_failed: '模型服务连接失败',
  tool_rejected: '模型返回内容不符合预期，已忽略',
  naming_failed: '自动命名未完成，可稍后重试',
  legacy_title_validation: '生成的标题不符合命名格式',
  unrecorded: '自动命名未完成',
};

export const decisionMessages: Record<string, string> = {
  baseline_unverified: '会话内容已更新，本轮未覆盖标题',
  conditional_write_unavailable: '当前会话暂不支持自动同步标题',
  orca_title_protected: '已保留 Orca 中的现有标题',
  pending_proposal: '已有待确认的候选标题',
  manual_locked: '已手动修改标题，暂停自动命名',
  unknown_protected: '检测到已有标题，已自动保护',
  model_keep: '当前标题仍然合适，保持不变',
  model_keep_goal: '对话仍围绕原主题，保持原标题',
  model_keep_progress: '属于当前任务的后续进展，保持原标题',
  model_keep_unspecified: '保持原标题',
  empty_title: '本轮未生成新标题',
  confirmation_only: '本轮为简短确认，保持原标题',
  throttled: '短时间内无需重复命名',
  duplicate_turn: '对话内容无变化，保持原标题',
  no_content: '对话内容不足，暂不命名',
  title_collision: '与同项目已有会话重名，已跳过',
  same_title: '建议标题与当前一致，保持不变',
};

const attemptStates: Record<string, string> = {
  completed: '成功',
  failed: '失败',
  canceled: '已取消',
  interrupted: '已中断',
  running: '进行中',
  queued: '排队中',
  invalid_response: '响应无效',
  rejected_tool: '已忽略',
};

const syncLabels: Record<string, string> = {
  synced: '已同步至 Orca',
  unchanged: '与 Orca 一致',
  pending: '等待同步至 Orca',
  writing: '正在同步至 Orca',
  failed: 'Orca 同步失败',
  blocked: '同步待处理',
  protected: 'Orca 标题受保护',
  unbound: '未关联 Orca',
  stale: '同步已过期',
  skipped: '已跳过同步',
};

export function failureText(item: RecordItem): string | undefined {
  const failure = item.failure;
  if (!failure || (item.status !== 'failed' && item.status !== 'interrupted')) return undefined;
  if (failure.code === 'title_too_long' && failure.length !== undefined && failure.limit !== undefined) {
    return `标题超过长度上限（${failure.length}/${failure.limit} 字）`;
  }
  return Object.hasOwn(failureMessages, failure.code) ? failureMessages[failure.code] : failureMessages.naming_failed;
}

export function decisionText(reason?: string): string | undefined {
  if (!reason) return undefined;
  return Object.hasOwn(decisionMessages, reason) ? decisionMessages[reason] : undefined;
}

export function recordPrimaryBadge(item: RecordItem): { label: string; tone: PillTone } {
  if (item.status === 'failed' || item.status === 'interrupted') {
    return { label: '命名失败', tone: 'danger' };
  }
  if (item.syncStatus === 'failed') {
    return { label: '同步失败', tone: 'danger' };
  }
  if (item.syncStatus === 'blocked') {
    return { label: '同步待处理', tone: 'warning' };
  }
  if (canAdoptTitle(item) || item.status === 'needs_review') {
    return { label: '待确认', tone: 'warning' };
  }
  if (item.locked) {
    return { label: '已锁定', tone: 'warning' };
  }
  if (item.protected || item.syncStatus === 'protected') {
    return { label: '受保护', tone: 'warning' };
  }
  if (item.status === 'running' || item.syncStatus === 'writing') {
    return { label: '处理中', tone: 'accent' };
  }
  if (item.status === 'applied') {
    return { label: '已改名', tone: 'neutral' };
  }
  if (item.status === 'manual_change') {
    return { label: '手动改名', tone: 'neutral' };
  }
  if (item.status === 'observed_change') {
    return { label: '已同步改名', tone: 'neutral' };
  }
  if (item.status === 'native') {
    return { label: '已有标题', tone: 'neutral' };
  }
  if (item.status === 'queued') {
    return { label: '待处理', tone: 'neutral' };
  }
  return { label: '保持原标题', tone: 'neutral' };
}

export function recordIssueSummary(item: RecordItem): { text: string; tone: 'danger' | 'warning' } | null {
  const fail = failureText(item);
  if (fail) {
    return { text: fail, tone: 'danger' };
  }
  if (item.syncStatus === 'failed') {
    return { text: item.syncError?.trim() || 'Orca 标题同步失败，可点击重试', tone: 'danger' };
  }
  if (item.syncStatus === 'blocked') {
    return { text: '两端标题不一致，暂无法自动同步', tone: 'warning' };
  }
  if (item.syncStatus === 'protected') {
    return {
      text: item.orcaTitleOrigin === 'manual' ? 'Orca 标题已手动修改，已暂停覆盖' : '已保留 Orca 中的现有标题',
      tone: 'warning',
    };
  }
  if (item.locked) {
    return { text: '已手动锁定，暂停自动命名', tone: 'warning' };
  }
  if (item.protected) {
    return { text: '检测到已有标题，已暂停自动覆盖', tone: 'warning' };
  }
  return null;
}

export function syncStatusLabel(syncStatus?: string): string | undefined {
  if (!syncStatus) return undefined;
  return Object.hasOwn(syncLabels, syncStatus) ? syncLabels[syncStatus] : syncStatus;
}

export function attemptStatusLabel(status: string): string {
  return Object.hasOwn(attemptStates, status) ? attemptStates[status] : status;
}

export function attemptTierNote(attempt: Attempt): string | undefined {
  const req = attempt.requestedTier?.trim() ?? '';
  const act = attempt.actualTier?.trim() ?? '';
  const isDefaultReq = !req || req === 'default' || req === 'standard' || req === '默认';
  const hasActual = Boolean(act && act !== 'unknown');
  if (isDefaultReq && (!hasActual || act === 'default' || act === 'standard')) {
    return undefined;
  }
  if (!isDefaultReq && hasActual && act !== req) {
    return `档位 ${req} → ${act}`;
  }
  if (!isDefaultReq) {
    return `档位 ${req}`;
  }
  if (hasActual) {
    return `档位 ${act}`;
  }
  return undefined;
}

export type AttemptEffortInfo = {
  label: string;
  fallbackReason?: string;
  isFallback: boolean;
};

export function attemptEffortInfo(attempt: Attempt): AttemptEffortInfo | undefined {
  const req = attempt.requestedEffort?.trim() ?? '';
  const act = attempt.actualEffort?.trim() ?? '';
  const source = attempt.effortSource ?? null;

  if (attempt.requestedEffort == null && attempt.actualEffort == null && source == null) {
    return undefined;
  }

  if (source === 'fallback') {
    return {
      label: req ? `思考强度 ${formatReasoningValue(req)} → 默认` : '思考强度 已降级为默认',
      fallbackReason: attempt.effortFallbackReason?.trim() || '服务不支持所选思考强度，已改用默认值重试',
      isFallback: true,
    };
  }

  if (act) {
    const actualLabel = formatReasoningValue(act);
    if (req && req !== act) {
      return {
        label: `思考强度 ${formatReasoningValue(req)} → ${actualLabel}`,
        isFallback: false,
      };
    }
    return {
      label: `思考强度 ${actualLabel}`,
      isFallback: false,
    };
  }

  if (req) {
    if (source === 'default') {
      return {
        label: `思考强度 ${formatReasoningValue(req)} → 默认`,
        isFallback: false,
      };
    }
    return {
      label: `思考强度 ${formatReasoningValue(req)}`,
      isFallback: false,
    };
  }

  return undefined;
}

export function formatAttemptTokens(attempt: Attempt): string {
  const hasIn = typeof attempt.inputTokens === 'number';
  const hasOut = typeof attempt.outputTokens === 'number';
  if (!hasIn && !hasOut) return '—';
  const parts: string[] = [];
  if (hasIn) parts.push(`入 ${num(attempt.inputTokens!)}`);
  if (hasOut) parts.push(`出 ${num(attempt.outputTokens!)}`);
  if (typeof attempt.cachedTokens === 'number' && attempt.cachedTokens > 0) {
    parts.push(`缓 ${num(attempt.cachedTokens)}`);
  }
  return parts.join(' / ');
}

export function rowDisplayTime(item: RecordItem, filter: RecordFilter): string | undefined {
  if (filter === 'changes' || filter === 'locked') {
    return item.changedAt || item.checkedAt || item.updatedAt || undefined;
  }
  return item.checkedAt || item.changedAt || item.updatedAt || undefined;
}

export function formatCompactTime(value?: string, now = new Date()): string {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  const pad = (n: number) => String(n).padStart(2, '0');
  const hhmm = `${pad(date.getHours())}:${pad(date.getMinutes())}`;
  const sameYear = date.getFullYear() === now.getFullYear();
  if (sameYear && date.getMonth() === now.getMonth() && date.getDate() === now.getDate()) {
    return hhmm;
  }
  if (sameYear) {
    return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${hhmm}`;
  }
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${hhmm}`;
}

export function fullTimeTooltip(value?: string): string | undefined {
  return value ? formatTime(value) : undefined;
}
