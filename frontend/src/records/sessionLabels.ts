import type { PillTone } from './messages';
import type { SessionChange } from './types';

export type SideTone = 'neutral' | 'accent' | 'success' | 'warning' | 'danger';

export const entryLabels: Record<string, string> = { native: '原生', orca: 'Orca', bot: 'Bot' };

export const sessionStateLabels: Record<string, string> = {
  discovered: '已发现',
  awaiting_content: '待正文',
  ready: '已就绪',
  protected: '已保护',
  cancelled: '已取消',
  failed: '处理失败',
  format_error: '格式异常',
  identity_unverified: '绑定异常',
};

export const registryReasonMessages: Record<string, string> = {
  source_unavailable: '会话来源暂不可用',
  permission_denied: '无权访问会话来源',
  timeout: '读取或处理超时',
  format_changed: '会话数据格式变化，无法解析',
  identity_conflict: '检测到账号或会话身份冲突',
  path_unverified: '会话目录归属未通过核验',
  content_pending: '等待首轮对话正文写入',
  cancelled: '会话已取消处理',
  provider_failed: '来源服务响应异常',
  manual_lock: '已手动修改标题，暂停自动覆盖',
  legacy_unverified: '历史记录，待来源核验',
  write_unconfirmed: '标题写入尚未收到宿主确认',
  backlog: '待处理会话较多，正在排队',
  ingress_failed: '入队事件处理失败',
  ingress_protected: '入队时检测到受保护标题',
};

export const inboxReasonMessages: Record<string, string> = {
  external_forward_failed: '入队转发失败，未生成命名记录',
  observation_scope_unverified: '会话来源作用域未通过核验',
  stale_observation: '会话状态已变更，旧事件已过期',
  'legacy_retry_deadline:external_forward_failed': '历史入队转发失败（已过重试时限）',
  'historical_snapshot_unverified:external_forward_failed': '历史快照未核验，入队转发失败',
  terminal_failed: '入队事件处理失败',
  skipped_protected: '检测到已有标题，已暂停自动覆盖',
};

export const namingStatusLabels: Record<string, string> = {
  applied: '已命名',
  failed: '命名失败',
  interrupted: '已中断',
  kept: '保持原标题',
  running: '命名中',
  queued: '排队中',
  needs_review: '待确认',
  manual_change: '手动改名',
  observed_change: '外部改名',
  native: '已有标题',
};

export const nativeStatusMeta: Record<string, { label: string; tone: SideTone }> = {
  unobserved: { label: '未观察', tone: 'neutral' },
  legacy_applied: { label: '已写入', tone: 'neutral' },
  claimed: { label: '待写入', tone: 'accent' },
  readback_pending: { label: '待确认', tone: 'accent' },
  confirmed: { label: '已确认', tone: 'success' },
  not_synced: { label: '未同步', tone: 'warning' },
  failed: { label: '写入失败', tone: 'danger' },
  invalidated: { label: '绑定失效', tone: 'warning' },
};

export const orcaStatusMeta: Record<string, { label: string; tone: SideTone }> = {
  unobserved: { label: '未观察', tone: 'neutral' },
  synced: { label: '已同步', tone: 'success' },
  unchanged: { label: '已一致', tone: 'neutral' },
  pending: { label: '待同步', tone: 'accent' },
  writing: { label: '同步中', tone: 'accent' },
  failed: { label: '同步失败', tone: 'danger' },
  blocked: { label: '同步受阻', tone: 'warning' },
  protected: { label: '标题受保护', tone: 'warning' },
  unbound: { label: '未关联', tone: 'neutral' },
  stale: { label: '同步过期', tone: 'warning' },
  skipped: { label: '已跳过', tone: 'neutral' },
  readback_required: { label: '待读回确认', tone: 'warning' },
  recheck_required: { label: '待复核', tone: 'warning' },
};

export const sourceHealthMeta: Record<string, { label: string; tone: PillTone | 'success' }> = {
  waiting: { label: '待首轮扫描', tone: 'neutral' },
  healthy: { label: '正常', tone: 'success' },
  degraded: { label: '重试中', tone: 'warning' },
  alert: { label: '异常告警', tone: 'danger' },
  disabled: { label: '已停用', tone: 'neutral' },
};

export const reconcileMeta: Record<string, { label: string; tone: PillTone | 'success' }> = {
  queued: { label: '已排队', tone: 'accent' },
  running: { label: '对账中', tone: 'accent' },
  completed: { label: '已完成', tone: 'success' },
  failed: { label: '对账失败', tone: 'danger' },
};

export function changeSourceLabel(change: SessionChange): string {
  if (change.side === 'orca') return 'Orca 改名';
  if (change.source === 'manual') return '手动改名';
  if (change.source === 'observed') return '外部改名';
  return '自动改名';
}
