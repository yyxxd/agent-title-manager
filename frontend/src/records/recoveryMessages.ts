import type { PillTone } from './messages';
import type { SessionRecord } from './types';

export type RecoveryBadge = {
  label: string;
  tone: PillTone | 'success';
  summary?: string;
};

const recoveryLabels: Record<string, string> = {
  reading: '读取恢复上下文',
  content_pending: '恢复待正文',
  format_error: '格式异常',
  queued: '恢复已入队',
  delivery_retry: '恢复投递重试中',
  delivery_failed: '恢复投递失败',
  protected: '已保护',
  naming_pending: '恢复等待命名',
  naming_failed: '恢复命名失败',
  kept: '保持原标题',
  awaiting_native_host: '等待宿主写回',
  native_readback_pending: '待原生读回',
  orca_readback_pending: '待 Orca 读回',
  orca_failed: 'Orca 同步失败',
  binding_changed: '绑定已变化',
  completed: '恢复完成',
};

export function recoveryStatusLabel(status?: string, agent?: string): string | undefined {
  const code = status?.trim() ?? '';
  if (!code) return undefined;
  if (code === 'awaiting_native_host') {
    if (agent === 'claude') return '待 Claude Hook';
    if (agent === 'pi') return '待 Pi 扩展恢复';
    return '待宿主写回';
  }
  return Object.hasOwn(recoveryLabels, code) ? recoveryLabels[code] : '恢复状态待确认';
}

export function recoveryStatusBadge(item: Pick<SessionRecord, 'recoveryStatus' | 'agent'>): RecoveryBadge | null {
  const code = item.recoveryStatus?.trim() ?? '';
  if (!code) return null;

  switch (code) {
    case 'format_error':
      return { label: '格式异常', tone: 'danger', summary: '恢复读取时检测到会话格式变化' };
    case 'delivery_failed':
      return { label: '投递失败', tone: 'danger', summary: '恢复事件投递失败，尚未进入命名' };
    case 'naming_failed':
      return { label: '命名失败', tone: 'danger', summary: '恢复命名未完成' };
    case 'orca_failed':
      return { label: 'Orca 同步失败', tone: 'danger', summary: '原生已完成，Orca 标题同步失败' };
    case 'binding_changed':
      return { label: '绑定已变化', tone: 'warning', summary: '会话归属绑定已变化，已停止本次恢复' };
    case 'protected':
      return { label: '已保护', tone: 'warning', summary: '检测到受保护标题，已暂停自动恢复' };
    case 'awaiting_native_host':
      if (item.agent === 'claude') {
        return { label: '待 Claude Hook', tone: 'accent', summary: '等待下一次 Claude Hook 写入标题' };
      }
      if (item.agent === 'pi') {
        return { label: '待 Pi 扩展恢复', tone: 'accent', summary: '等待 Pi 扩展恢复写回标题' };
      }
      return { label: '待宿主写回', tone: 'accent', summary: '已生成标题，等待宿主写回' };
    case 'native_readback_pending':
      return { label: '待原生读回', tone: 'accent', summary: '已提交写回，等待原生宿主读回确认' };
    case 'orca_readback_pending':
      return { label: '待 Orca 读回', tone: 'accent', summary: '原生已确认，等待 Orca 同步与读回确认' };
    case 'content_pending':
      return { label: '待正文', tone: 'accent', summary: '等待完整对话正文写入后恢复' };
    case 'reading':
    case 'queued':
    case 'delivery_retry':
    case 'naming_pending':
      return {
        label: '恢复处理中',
        tone: 'accent',
        summary: code === 'delivery_retry' ? '恢复投递重试中' : '正在恢复并等待命名处理',
      };
    case 'kept':
      return { label: '保持原标题', tone: 'neutral', summary: '恢复检查完成，当前标题保持不变' };
    case 'completed':
      return { label: '已恢复', tone: 'neutral' };
    default:
      return { label: '恢复处理中', tone: 'accent' };
  }
}
