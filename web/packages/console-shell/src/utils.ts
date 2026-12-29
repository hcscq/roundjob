import type { CSSProperties } from 'react';
import type { JobLogRecord } from './types';

export const TAG_NO_MARGIN: CSSProperties = { marginInlineEnd: 0 };

function pad2(n: number): string {
  return n < 10 ? `0${n}` : String(n);
}

export function formatDateTime(iso?: string | null): string {
  if (!iso) return '-';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '-';
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

export function formatUnixTime(unixSec?: number | null): string {
  if (typeof unixSec !== 'number' || !Number.isFinite(unixSec) || unixSec <= 0) {
    return '-';
  }
  return formatDateTime(new Date(unixSec * 1000).toISOString());
}

export function formatDuration(startIso?: string | null, endIso?: string | null): string {
  if (!startIso || !endIso) return '-';
  const startMs = Date.parse(startIso);
  const endMs = Date.parse(endIso);
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs < startMs) {
    return '-';
  }
  const diffMs = endMs - startMs;
  if (diffMs < 1000) return `${diffMs}ms`;
  const totalSec = Math.floor(diffMs / 1000);
  if (totalSec < 60) return `${totalSec}s`;
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  if (mins < 60) return `${mins}m ${secs}s`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return `${hours}h ${remMins}m`;
}

export function formatDurationMs(ms?: number | null): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) {
    return '-';
  }
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const sec = ms / 1000;
  if (sec < 10) return `${sec.toFixed(1)}s`;
  const totalSec = Math.round(sec);
  if (totalSec < 60) return `${totalSec}s`;
  const mins = Math.floor(totalSec / 60);
  const remSec = totalSec % 60;
  if (mins < 60) return `${mins}m ${remSec}s`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return `${hours}h ${remMins}m`;
}

export function triggerStatusMeta(code: number): { color: string; label: string } {
  if (code === 200) return { color: 'green', label: '成功 (200)' };
  if (code === 0) return { color: 'blue', label: '待触发' };
  return { color: 'red', label: `失败 (${code})` };
}

export function handleStatusMeta(code: number, triggerCode?: number): { color: string; label: string } {
  if (triggerCode !== undefined && triggerCode !== 0 && triggerCode !== 200 && code === 0) {
    return { color: 'default', label: '未执行' };
  }
  if (code === 0) return { color: 'processing', label: '执行中' };
  if (code === 200) return { color: 'green', label: '成功 (200)' };
  if (code === 502) return { color: 'red', label: '超时 (502)' };
  return { color: 'red', label: `失败 (${code})` };
}

export type LogOutcomeKind =
  | 'trigger_failed'
  | 'timeout'
  | 'handle_failed'
  | 'success'
  | 'pending'
  | 'running';

export interface LogOutcomeMeta {
  kind: LogOutcomeKind;
  color: string;
  label: string;
  shortLabel: string;
  isFailure: boolean;
  isRunning: boolean;
  summaryMsg: string;
}

export function logOutcomeMeta(
  log: Pick<JobLogRecord, 'triggerCode' | 'triggerMsg' | 'handleCode' | 'handleMsg'>,
): LogOutcomeMeta {
  const triggerCode = log.triggerCode ?? 0;
  const handleCode = log.handleCode ?? 0;
  const triggerMsg = (log.triggerMsg || '').trim();
  const handleMsg = (log.handleMsg || '').trim();

  if (triggerCode !== 0 && triggerCode !== 200) {
    return {
      kind: 'trigger_failed',
      color: 'red',
      label: `触发失败 (${triggerCode})`,
      shortLabel: '触发失败',
      isFailure: true,
      isRunning: false,
      summaryMsg: triggerMsg || handleMsg,
    };
  }
  if (handleCode === 502) {
    return {
      kind: 'timeout',
      color: 'red',
      label: '执行超时 (502)',
      shortLabel: '超时',
      isFailure: true,
      isRunning: false,
      summaryMsg: handleMsg || triggerMsg || 'execution timeout',
    };
  }
  if (handleCode !== 0 && handleCode !== 200) {
    return {
      kind: 'handle_failed',
      color: 'red',
      label: `执行失败 (${handleCode})`,
      shortLabel: '执行失败',
      isFailure: true,
      isRunning: false,
      summaryMsg: handleMsg || triggerMsg,
    };
  }
  if (triggerCode === 200 && handleCode === 200) {
    return {
      kind: 'success',
      color: 'green',
      label: '成功',
      shortLabel: '成功',
      isFailure: false,
      isRunning: false,
      summaryMsg: handleMsg,
    };
  }
  if (triggerCode === 0 && handleCode === 0) {
    return {
      kind: 'pending',
      color: 'blue',
      label: '待触发',
      shortLabel: '待触发',
      isFailure: false,
      isRunning: false,
      summaryMsg: triggerMsg,
    };
  }
  return {
    kind: 'running',
    color: 'processing',
    label: '执行中',
    shortLabel: '执行中',
    isFailure: false,
    isRunning: true,
    summaryMsg: handleMsg,
  };
}

export async function validateJSONObjectText(_rule: unknown, raw?: string): Promise<void> {
  if (!raw || !raw.trim()) return;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    throw new Error('JSON 格式不正确，请检查语法');
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('请输入有效的 JSON 对象（例如 {}）');
  }
}

// eslint-disable-next-line no-control-regex
const ANSI_ESCAPE_RE = /\x1B\][^\x07\x1B]*(?:\x07|\x1B\\)|\x1B\[[0-9;?]*[ -/]*[@-~]|\x1B/g;

export function stripAnsi(text: string): string {
  if (!text) return '';
  return text.replace(ANSI_ESCAPE_RE, '');
}

export function formatJSONText(raw?: string): { formatted: string; ok: boolean } {
  const src = (raw || '').trim();
  if (!src) {
    return { formatted: '{}', ok: true };
  }
  try {
    const parsed = JSON.parse(src);
    return { formatted: JSON.stringify(parsed, null, 2), ok: true };
  } catch {
    return { formatted: raw || '', ok: false };
  }
}
