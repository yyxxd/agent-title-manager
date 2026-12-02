import type { ApiProtocol, NativeProvider } from '../rpc';
import type { RecordsQueryParams } from '../records/recordsController';
import { pageCache } from './pageCache';

export const CACHE_KEYS = {
  plugins: 'plugins.list',
  settings: 'settings.get',
  recordCounts: 'records.counts',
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
export const recordsListKey = (params: RecordsQueryParams) =>
  `records.list:${JSON.stringify([
    params.filter,
    params.agent ?? '',
    params.query,
    params.before?.updated ?? 0,
    params.before?.rowId ?? 0,
    params.limit,
  ])}`;

export function invalidateRecordsRelated() {
  pageCache.invalidatePrefix('records.list:');
  pageCache.invalidate(CACHE_KEYS.recordCounts);
  pageCache.invalidatePrefix('stats.');
}
