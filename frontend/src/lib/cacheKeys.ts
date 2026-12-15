import type { ApiProtocol, NativeProvider } from '../rpc';
import type { SessionRecordsQueryParams } from '../records/types';
import { pageCache } from './pageCache';

export const CACHE_KEYS = {
  plugins: 'plugins.list',
  settings: 'settings.get',
  recordCounts: 'records.counts',
  sourcesHealth: 'records.sources.health',
  desktop: 'desktop.get',
  update: 'desktop.update.get',
} as const;

export const STALE_TIME = {
  plugins: 15_000,
  settings: 30_000,
  recordCounts: 10_000,
  stats: 15_000,
  records: 10_000,
  subscriptionModels: 60_000,
  endpoints: 300_000,
  desktop: 30_000,
  update: 60_000,
} as const;

export const statsDailyKey = (date: string) => `stats.daily:${date}`;
export const statsRangeKey = (start: string, end: string) => `stats.range:${start}:${end}`;
export const subscriptionModelsKey = (provider: NativeProvider) => `providers.subscriptionModels:${provider}`;
export const endpointsKey = (protocol: ApiProtocol, baseUrl: string, apiModel = '') =>
  `providers.endpoints:${JSON.stringify([protocol, baseUrl, apiModel])}`;
export const sessionsListKey = (params: SessionRecordsQueryParams) =>
  `records.sessions.list:${JSON.stringify([
    params.view ?? 'all',
    params.agent ?? '',
    params.entry ?? '',
    params.sourceId ?? '',
    params.state ?? '',
    params.query ?? '',
    params.before?.firstSeenAt ?? 0,
    params.before?.sessionKey ?? '',
    params.limit,
  ])}`;

export const sessionDetailKey = (sessionKey: string) => `records.sessions.detail:${sessionKey}`;

export function invalidateRecordsRelated() {
  pageCache.invalidatePrefix('records.list:');
  pageCache.invalidatePrefix('records.sessions.');
  pageCache.invalidate(CACHE_KEYS.sourcesHealth);
  pageCache.invalidate(CACHE_KEYS.recordCounts);
  pageCache.invalidatePrefix('stats.');
}
