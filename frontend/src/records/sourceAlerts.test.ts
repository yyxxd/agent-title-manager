import { describe, expect, it, vi } from 'vitest';
import { createSourceAlertTracker } from './sourceAlerts';
import { createSourcesController } from './sourcesController';
import type { SessionReconcile, SessionSourceHealth } from './types';

const makeSource = (patch: Partial<SessionSourceHealth> = {}): SessionSourceHealth => ({
  sourceId: 'a'.repeat(64),
  agent: 'pi',
  entry: 'bot',
  status: 'healthy',
  checkpointVersion: 1,
  lastSuccessAt: 1797290104000,
  lastFailureAt: 0,
  consecutiveFailures: 0,
  reason: '',
  nextRetryAt: 0,
  alertKey: '',
  pending: 0,
  oldestPendingAt: 0,
  ...patch,
});

const makeReconcile = (patch: Partial<SessionReconcile> = {}): SessionReconcile => ({
  requestId: '5HGB7WRR5RJEOM4T32BVCXTJJT',
  sourceId: 'a'.repeat(64),
  status: 'queued',
  requestedAt: 1797290110000,
  updatedAt: 1797290110000,
  reason: '',
  ...patch,
});

describe('createSourceAlertTracker', () => {
  it('deduplicates repeated alerts by alertKey and notifies once on recovery', () => {
    const tracker = createSourceAlertTracker();
    const alerting = makeSource({
      status: 'alert',
      consecutiveFailures: 2,
      reason: 'timeout',
      alertKey: 'ak-timeout-1',
    });

    const first = tracker.sync([alerting], { emitAlertToasts: true });
    expect(first.visibleAlerts).toHaveLength(1);
    expect(first.newAlertMessages).toEqual(['Pi（Bot）：读取或处理超时']);
    expect(first.recoveredMessages).toEqual([]);

    const duplicate = tracker.sync([alerting], { emitAlertToasts: true });
    expect(duplicate.visibleAlerts).toHaveLength(1);
    expect(duplicate.newAlertMessages).toEqual([]);

    expect(tracker.dismiss('ak-timeout-1')).toEqual([]);
    const stillAlerting = tracker.sync([alerting], { emitAlertToasts: true });
    expect(stillAlerting.visibleAlerts).toEqual([]);
    expect(stillAlerting.newAlertMessages).toEqual([]);

    const changedReason = tracker.sync(
      [{ ...alerting, reason: 'format_changed', alertKey: 'ak-format-2' }],
      { emitAlertToasts: true },
    );
    expect(changedReason.visibleAlerts).toHaveLength(1);
    expect(changedReason.newAlertMessages).toEqual(['Pi（Bot）：会话数据格式变化，无法解析']);

    const recovered = tracker.sync([makeSource({ status: 'healthy', alertKey: '' })], { emitAlertToasts: true });
    expect(recovered.visibleAlerts).toEqual([]);
    expect(recovered.recoveredMessages).toEqual(['Pi（Bot）来源已恢复正常']);

    const steady = tracker.sync([makeSource({ status: 'healthy', alertKey: '' })], { emitAlertToasts: true });
    expect(steady.recoveredMessages).toEqual([]);
  });
});

describe('createSourcesController', () => {
  it('proactively loads health, deduplicates alerts across events, and tracks reconcile lifecycle', async () => {
    let currentHealth: SessionSourceHealth[] = [makeSource({ status: 'healthy', alertKey: '' })];
    let currentReconcile = makeReconcile({ status: 'queued' });
    const fetchHealth = vi.fn(() => Promise.resolve(currentHealth));
    const requestReconcile = vi.fn(() => Promise.resolve(currentReconcile));
    const fetchReconcileStatus = vi.fn(() => Promise.resolve(currentReconcile));
    const onAlertToast = vi.fn();
    const onRecoveryToast = vi.fn();
    const onReconcileSettled = vi.fn();

    const ctrl = createSourcesController({
      fetchHealth,
      requestReconcile,
      fetchReconcileStatus,
      onAlertToast,
      onRecoveryToast,
      onReconcileSettled,
    });

    ctrl.start();
    await Promise.resolve();
    expect(fetchHealth).toHaveBeenCalledTimes(1);
    expect(ctrl.getSnapshot().visibleAlerts).toHaveLength(0);
    expect(onAlertToast).not.toHaveBeenCalled();

    currentHealth = [makeSource({ status: 'alert', consecutiveFailures: 2, reason: 'timeout', alertKey: 'ak-1' })];
    ctrl.onSourcesChanged({ reason: 'records.source.alert' });
    await Promise.resolve();
    expect(ctrl.getSnapshot().visibleAlerts).toHaveLength(1);
    expect(onAlertToast).toHaveBeenCalledTimes(1);

    ctrl.onSourcesChanged({ reason: 'records.source.alert' });
    await Promise.resolve();
    expect(onAlertToast).toHaveBeenCalledTimes(1);

    await ctrl.reconcile('a'.repeat(64));
    await ctrl.reconcile('a'.repeat(64));
    expect(requestReconcile).toHaveBeenCalledTimes(1);
    expect(ctrl.getSnapshot().reconciles['a'.repeat(64)].status).toBe('queued');

    currentHealth = [makeSource({ status: 'healthy', alertKey: '' })];
    currentReconcile = makeReconcile({ status: 'completed', updatedAt: 1797290120000 });
    ctrl.onRecordsChanged({ reason: 'records.reconcile' });
    await Promise.resolve();
    await Promise.resolve();

    expect(fetchReconcileStatus).toHaveBeenCalledWith('5HGB7WRR5RJEOM4T32BVCXTJJT', expect.any(Object));
    expect(ctrl.getSnapshot().reconciles['a'.repeat(64)].status).toBe('completed');
    expect(onReconcileSettled).toHaveBeenCalledTimes(1);
    expect(onRecoveryToast).toHaveBeenCalledTimes(1);
    ctrl.dispose();
  });
});
