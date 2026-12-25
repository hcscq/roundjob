import type { CSSProperties } from 'react';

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

export function triggerStatusMeta(code: number): { color: string; label: string } {
  if (code === 200) return { color: 'green', label: '成功 (200)' };
  if (code === 0) return { color: 'blue', label: '待触发' };
  return { color: 'red', label: `失败 (${code})` };
}

export function handleStatusMeta(code: number): { color: string; label: string } {
  if (code === 0) return { color: 'processing', label: '执行中' };
  if (code === 200) return { color: 'green', label: '成功 (200)' };
  return { color: 'red', label: `失败 (${code})` };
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
