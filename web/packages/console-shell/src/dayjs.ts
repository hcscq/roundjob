import dayjs, { type Dayjs } from 'dayjs';
import customParseFormat from 'dayjs/plugin/customParseFormat';
import 'dayjs/locale/zh-cn';
import type { FieldSchema } from './types';

dayjs.extend(customParseFormat);
dayjs.locale('zh-cn');

export { dayjs };
export type { Dayjs };

const RFC3339_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

export interface ResolvedDateFormat {
  wireFormat: string;
  displayFormat: string;
  itemFormat: string;
  sep: string;
}

export function resolveDateFormat(f: Pick<FieldSchema, 'type' | 'format'>): ResolvedDateFormat {
  const rawFmt = (f.format || '').trim();
  switch (f.type) {
    case 'month': {
      const fmt = rawFmt || 'YYYY-MM';
      return { wireFormat: fmt, displayFormat: fmt, itemFormat: fmt, sep: '' };
    }
    case 'datetime': {
      const wire = rawFmt || 'RFC3339';
      const display = wire === 'RFC3339' ? 'YYYY-MM-DD HH:mm:ss' : wire;
      return { wireFormat: wire, displayFormat: display, itemFormat: display, sep: '' };
    }
    case 'date_range': {
      const wire = rawFmt || 'YYYY-MM-DD,YYYY-MM-DD';
      if (wire === 'YYYY-MM-DD~YYYY-MM-DD') {
        return { wireFormat: wire, displayFormat: wire, itemFormat: 'YYYY-MM-DD', sep: '~' };
      }
      if (wire === 'YYYYMMDD-YYYYMMDD') {
        return { wireFormat: wire, displayFormat: wire, itemFormat: 'YYYYMMDD', sep: '-' };
      }
      return { wireFormat: wire, displayFormat: wire, itemFormat: 'YYYY-MM-DD', sep: ',' };
    }
    default: {
      const fmt = rawFmt || 'YYYY-MM-DD';
      return { wireFormat: fmt, displayFormat: fmt, itemFormat: fmt, sep: '' };
    }
  }
}

export const DEFAULT_MINUTE_RANGE_OPEN_TIME: [Dayjs, Dayjs] = [
  dayjs('00:00', 'HH:mm'),
  dayjs('23:59', 'HH:mm'),
];

export function toRFC3339Local(d: Dayjs): string {
  return d.format('YYYY-MM-DDTHH:mm:ssZ');
}

export function toRFC3339MsLocal(d: Dayjs): string {
  return d.format('YYYY-MM-DDTHH:mm:ss.SSSZ');
}

export function toRFC3339EndLocal(d: Dayjs): string {
  const adjusted = d.millisecond() > 0 ? d : d.millisecond(999);
  return toRFC3339MsLocal(adjusted);
}

export function toRFC3339MinuteStartLocal(d: Dayjs): string {
  return toRFC3339Local(d.second(0).millisecond(0));
}

export function toRFC3339MinuteEndLocal(d: Dayjs): string {
  return toRFC3339MsLocal(d.second(59).millisecond(999));
}

export function toInclusiveEndRFC3339(exclusiveEndIso?: string): string | undefined {
  if (!exclusiveEndIso) return undefined;
  const d = dayjs(exclusiveEndIso);
  if (!d.isValid()) return undefined;
  return toRFC3339MsLocal(d.subtract(1, 'millisecond'));
}

export function parseDateTimeRangeStrings(startRaw: string, endRaw: string): [Dayjs, Dayjs] | null {
  const sTrim = startRaw.trim();
  const eTrim = endRaw.trim();
  if (!sTrim || !eTrim) return null;
  const s = /^\d{4}-\d{2}-\d{2}$/.test(sTrim) ? dayjs(sTrim, 'YYYY-MM-DD', true).startOf('day') : dayjs(sTrim);
  const e = /^\d{4}-\d{2}-\d{2}$/.test(eTrim) ? dayjs(eTrim, 'YYYY-MM-DD', true).endOf('day') : dayjs(eTrim);
  if (!s.isValid() || !e.isValid() || s.isAfter(e)) return null;
  return [s, e];
}

export function parseStrictDate(raw: unknown, fmt: string): Dayjs | null {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const d = dayjs(trimmed, fmt, true);
  return d.isValid() ? d : null;
}

export function parseStrictDateTime(raw: unknown, wireFmt: string): Dayjs | null {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (wireFmt === 'RFC3339') {
    if (!RFC3339_RE.test(trimmed)) return null;
    const d = dayjs(trimmed);
    return d.isValid() ? d : null;
  }
  const d = dayjs(trimmed, wireFmt, true);
  return d.isValid() ? d : null;
}

export function parseStrictDateRange(
  raw: unknown,
  itemFmt: string,
  sep: string,
): [Dayjs, Dayjs] | null {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const parts = trimmed.split(sep);
  if (parts.length !== 2) return null;
  const s = parseStrictDate(parts[0], itemFmt);
  const e = parseStrictDate(parts[1], itemFmt);
  if (!s || !e || s.isAfter(e, 'day')) return null;
  return [s, e];
}
