import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Col,
  Collapse,
  DatePicker,
  Drawer,
  Empty,
  Row,
  Segmented,
  Space,
  Spin,
  Statistic,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import {
  BarChartOutlined,
  CheckCircleOutlined,
  ClockCircleOutlined,
  ExclamationCircleOutlined,
  FileTextOutlined,
  LineChartOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { requestJSON } from '../api';
import { dayjs, type Dayjs, toInclusiveEndRFC3339 } from '../dayjs';
import { TAG_NO_MARGIN, formatDurationMs } from '../utils';
import type { JobTrendBucket, JobTrendResponse } from '../types';

const { Text } = Typography;

export interface JobTrendTarget {
  id: number;
  appName?: string;
  jobDesc?: string;
  executorHandler?: string;
  executorType?: string;
}

export interface JobTrendDrawerProps {
  job: JobTrendTarget | null;
  open: boolean;
  onClose: () => void;
  onOpenLogs?: (jobId: number, startTime?: string, endTime?: string) => void;
}

type RangePreset = '24h' | '7d' | '30d' | '90d' | 'custom';
type GranularityMode = 'auto' | 'hour' | 'day';

function getBrowserTimezone(): string {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (tz && tz.trim() && tz !== 'Local') return tz;
  } catch {
    // ignore
  }
  return 'UTC';
}

function niceCeil(rawMax: number): number {
  if (!Number.isFinite(rawMax) || rawMax <= 0) return 4;
  if (rawMax <= 4) return Math.max(2, Math.ceil(rawMax));
  const exp = Math.pow(10, Math.floor(Math.log10(rawMax)));
  const frac = rawMax / exp;
  let nice = 10;
  if (frac <= 1) nice = 1;
  else if (frac <= 2) nice = 2;
  else if (frac <= 5) nice = 5;
  return nice * exp;
}

function computeIntAxis(rawMax: number): { maxVal: number; ticks: number[] } {
  if (!Number.isFinite(rawMax) || rawMax <= 0) {
    return { maxVal: 4, ticks: [0, 1, 2, 3, 4] };
  }
  const ceilVal = Math.ceil(rawMax);
  if (ceilVal <= 5) {
    const m = Math.max(2, ceilVal);
    return { maxVal: m, ticks: Array.from({ length: m + 1 }, (_, i) => i) };
  }
  const step = Math.max(1, Math.round(niceCeil(ceilVal / 4)));
  const maxVal = Math.ceil(ceilVal / step) * step;
  const ticks: number[] = [];
  for (let v = 0; v <= maxVal; v += step) {
    ticks.push(v);
  }
  return { maxVal, ticks };
}

function computeTickIndices(length: number, maxTicks = 9): number[] {
  if (length <= 0) return [];
  if (length <= maxTicks) return Array.from({ length }, (_, i) => i);
  const step = Math.ceil((length - 1) / (maxTicks - 1));
  const out: number[] = [];
  for (let i = 0; i < length; i += step) {
    out.push(i);
  }
  if (out[out.length - 1] !== length - 1) {
    out.push(length - 1);
  }
  return out;
}

function useElementWidth(ref: React.RefObject<HTMLDivElement | null>, fallback = 780): number {
  const [width, setWidth] = useState(fallback);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => {
      const w = Math.floor(el.getBoundingClientRect().width);
      if (w > 240) setWidth(w);
    };
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const obs = new ResizeObserver(measure);
    obs.observe(el);
    return () => obs.disconnect();
  }, [ref]);
  return width;
}

const OutcomeTrendChart: React.FC<{
  buckets: JobTrendBucket[];
  onSelectBucket?: (b: JobTrendBucket) => void;
}> = ({ buckets, onSelectBucket }) => {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const svgWidth = useElementWidth(containerRef, 780);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const svgHeight = 220;
  const pad = { top: 14, right: 16, bottom: 28, left: 46 };
  const plotW = Math.max(120, svgWidth - pad.left - pad.right);
  const plotH = svgHeight - pad.top - pad.bottom;

  const { maxVal: maxTotal, ticks: yTickValues } = useMemo(() => {
    let m = 0;
    for (const b of buckets) {
      if (b.totalCount > m) m = b.totalCount;
    }
    return computeIntAxis(m);
  }, [buckets]);

  const tickIndices = useMemo(() => computeTickIndices(buckets.length, 9), [buckets.length]);
  const slotW = buckets.length > 0 ? plotW / buckets.length : plotW;
  const barW = Math.min(28, Math.min(slotW, Math.max(1, slotW * 0.68)));
  const hovered = hoverIdx !== null ? buckets[hoverIdx] : null;

  return (
    <div ref={containerRef} style={{ position: 'relative', width: '100%', userSelect: 'none' }}>
      <svg width={svgWidth} height={svgHeight} style={{ display: 'block', overflow: 'visible' }}>
        {yTickValues.map((val) => {
          const ratio = maxTotal > 0 ? val / maxTotal : 0;
          const y = pad.top + plotH * (1 - ratio);
          return (
            <g key={val}>
              <line
                x1={pad.left}
                x2={pad.left + plotW}
                y1={y}
                y2={y}
                stroke={val === 0 ? '#cbd5e1' : '#f1f5f9'}
                strokeWidth={1}
              />
              <text
                x={pad.left - 8}
                y={y + 4}
                textAnchor="end"
                fontSize={11}
                fill="#64748b"
                style={{ fontVariantNumeric: 'tabular-nums' }}
              >
                {val}
              </text>
            </g>
          );
        })}

        {buckets.map((b, i) => {
          const cx = pad.left + slotW * (i + 0.5);
          const x = cx - barW / 2;
          const isHover = hoverIdx === i;

          const hSuccess = (b.successCount / maxTotal) * plotH;
          const hRunning = (b.runningCount / maxTotal) * plotH;
          const hFailed = (b.failedCount / maxTotal) * plotH;

          const ySuccess = pad.top + plotH - hSuccess;
          const yRunning = ySuccess - hRunning;
          const yFailed = yRunning - hFailed;

          return (
            <g
              key={b.bucketStart}
              style={{ cursor: b.totalCount > 0 && onSelectBucket ? 'pointer' : 'default' }}
              onMouseEnter={() => setHoverIdx(i)}
              onMouseLeave={() => setHoverIdx(null)}
              onClick={() => {
                if (b.totalCount > 0) onSelectBucket?.(b);
              }}
            >
              <rect
                x={pad.left + slotW * i}
                y={pad.top}
                width={slotW}
                height={plotH}
                fill={isHover ? 'rgba(15, 118, 110, 0.06)' : 'transparent'}
              />
              {hSuccess > 0 ? (
                <rect
                  x={x}
                  y={ySuccess}
                  width={barW}
                  height={hSuccess}
                  fill="#10b981"
                  rx={hRunning === 0 && hFailed === 0 ? 2 : 0}
                />
              ) : null}
              {hRunning > 0 ? (
                <rect
                  x={x}
                  y={yRunning}
                  width={barW}
                  height={hRunning}
                  fill="#3b82f6"
                  rx={hFailed === 0 ? 2 : 0}
                />
              ) : null}
              {hFailed > 0 ? (
                <rect x={x} y={yFailed} width={barW} height={hFailed} fill="#ef4444" rx={2} />
              ) : null}
            </g>
          );
        })}

        {tickIndices.map((idx) => {
          const b = buckets[idx];
          if (!b) return null;
          const cx = pad.left + slotW * (idx + 0.5);
          return (
            <text
              key={`x-${idx}`}
              x={cx}
              y={svgHeight - 6}
              textAnchor="middle"
              fontSize={11}
              fill="#64748b"
            >
              {b.label}
            </text>
          );
        })}
      </svg>

      {hovered && hoverIdx !== null ? (
        <div
          style={{
            position: 'absolute',
            top: 8,
            left: Math.min(
              Math.max(pad.left, pad.left + slotW * (hoverIdx + 0.5) - 95),
              Math.max(pad.left, svgWidth - 220),
            ),
            pointerEvents: 'none',
            background: 'rgba(15, 23, 42, 0.92)',
            color: '#f8fafc',
            padding: '8px 10px',
            borderRadius: 6,
            fontSize: 12,
            lineHeight: 1.55,
            minWidth: 185,
            boxShadow: '0 4px 12px rgba(15, 23, 42, 0.22)',
            zIndex: 5,
          }}
        >
          <div style={{ fontWeight: 600, marginBottom: 4 }}>{hovered.label}</div>
          <div>总触发：{hovered.totalCount} 次</div>
          <div style={{ color: '#6ee7b7' }}>成功：{hovered.successCount}</div>
          <div style={{ color: '#fca5a5' }}>
            失败：{hovered.failedCount}
            {hovered.failedCount > 0
              ? ` (触发:${hovered.triggerFailedCount} / 执行:${hovered.handleFailedCount} / 超时:${hovered.timeoutCount})`
              : ''}
          </div>
          {hovered.runningCount > 0 ? (
            <div style={{ color: '#93c5fd' }}>执行中：{hovered.runningCount}</div>
          ) : null}
          {hovered.totalCount > 0 && onSelectBucket ? (
            <div style={{ color: '#94a3b8', fontSize: 11, marginTop: 2 }}>点击柱条查看该时段日志</div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
};

const DurationTrendChart: React.FC<{
  buckets: JobTrendBucket[];
  showAvg: boolean;
  showP95: boolean;
  showMax: boolean;
  onSelectBucket?: (b: JobTrendBucket) => void;
}> = ({ buckets, showAvg, showP95, showMax, onSelectBucket }) => {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const svgWidth = useElementWidth(containerRef, 780);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const svgHeight = 220;
  const pad = { top: 14, right: 16, bottom: 28, left: 56 };
  const plotW = Math.max(120, svgWidth - pad.left - pad.right);
  const plotH = svgHeight - pad.top - pad.bottom;

  const maxMs = useMemo(() => {
    let m = 0;
    for (const b of buckets) {
      if (showAvg && b.avgDurationMs !== null && b.avgDurationMs > m) m = b.avgDurationMs;
      if (showP95 && b.p95DurationMs !== null && b.p95DurationMs > m) m = b.p95DurationMs;
      if (showMax && b.maxDurationMs !== null && b.maxDurationMs > m) m = b.maxDurationMs;
    }
    return niceCeil(m);
  }, [buckets, showAvg, showP95, showMax]);

  const xAt = useCallback(
    (idx: number) => {
      if (buckets.length <= 1) return pad.left + plotW / 2;
      const slotW = plotW / buckets.length;
      return pad.left + slotW * (idx + 0.5);
    },
    [buckets.length, pad.left, plotW],
  );

  const yAt = useCallback(
    (ms: number) => pad.top + plotH * (1 - Math.min(1, Math.max(0, ms / maxMs))),
    [maxMs, pad.top, plotH],
  );

  const buildSegments = (getter: (b: JobTrendBucket) => number | null) => {
    const segments: Array<Array<{ x: number; y: number; val: number; idx: number }>> = [];
    let cur: Array<{ x: number; y: number; val: number; idx: number }> = [];
    buckets.forEach((b, idx) => {
      const val = getter(b);
      if (val === null || !Number.isFinite(val)) {
        if (cur.length > 0) {
          segments.push(cur);
          cur = [];
        }
      } else {
        cur.push({ x: xAt(idx), y: yAt(val), val, idx });
      }
    });
    if (cur.length > 0) segments.push(cur);
    return segments;
  };

  const avgSegs = useMemo(
    () => (showAvg ? buildSegments((b) => b.avgDurationMs) : []),
    [showAvg, buckets, xAt, yAt],
  );
  const p95Segs = useMemo(
    () => (showP95 ? buildSegments((b) => b.p95DurationMs) : []),
    [showP95, buckets, xAt, yAt],
  );
  const maxSegs = useMemo(
    () => (showMax ? buildSegments((b) => b.maxDurationMs) : []),
    [showMax, buckets, xAt, yAt],
  );

  const tickIndices = useMemo(() => computeTickIndices(buckets.length, 9), [buckets.length]);
  const slotW = buckets.length > 0 ? plotW / buckets.length : plotW;
  const hovered = hoverIdx !== null ? buckets[hoverIdx] : null;
  const yTicks = [0, 0.25, 0.5, 0.75, 1];

  const renderSeries = (
    segs: Array<Array<{ x: number; y: number; val: number; idx: number }>>,
    color: string,
    dash?: string,
    fillArea?: boolean,
  ) =>
    segs.map((seg, sIdx) => {
      const pts = seg.map((p) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(' ');
      const baseline = pad.top + plotH;
      const areaPts =
        fillArea && seg.length > 1
          ? `${seg[0].x.toFixed(1)},${baseline} ${pts} ${seg[seg.length - 1].x.toFixed(1)},${baseline}`
          : '';
      return (
        <g key={`${color}-${sIdx}`}>
          {areaPts ? <polygon points={areaPts} fill={color} fillOpacity={0.09} /> : null}
          {seg.length > 1 ? (
            <polyline
              fill="none"
              stroke={color}
              strokeWidth={2}
              strokeDasharray={dash}
              strokeLinejoin="round"
              strokeLinecap="round"
              points={pts}
            />
          ) : null}
          {seg.map((p) => (
            <circle
              key={p.idx}
              cx={p.x}
              cy={p.y}
              r={hoverIdx === p.idx ? 4.5 : seg.length === 1 ? 3.5 : 2.3}
              fill={color}
              stroke="#fff"
              strokeWidth={1.2}
            />
          ))}
        </g>
      );
    });

  return (
    <div ref={containerRef} style={{ position: 'relative', width: '100%', userSelect: 'none' }}>
      <svg width={svgWidth} height={svgHeight} style={{ display: 'block', overflow: 'visible' }}>
        {yTicks.map((ratio) => {
          const val = maxMs * ratio;
          const y = pad.top + plotH * (1 - ratio);
          return (
            <g key={ratio}>
              <line
                x1={pad.left}
                x2={pad.left + plotW}
                y1={y}
                y2={y}
                stroke={ratio === 0 ? '#cbd5e1' : '#f1f5f9'}
                strokeWidth={1}
              />
              <text
                x={pad.left - 8}
                y={y + 4}
                textAnchor="end"
                fontSize={11}
                fill="#64748b"
                style={{ fontVariantNumeric: 'tabular-nums' }}
              >
                {ratio === 0 ? '0' : formatDurationMs(val)}
              </text>
            </g>
          );
        })}

        {hoverIdx !== null ? (
          <line
            x1={xAt(hoverIdx)}
            x2={xAt(hoverIdx)}
            y1={pad.top}
            y2={pad.top + plotH}
            stroke="#94a3b8"
            strokeWidth={1}
            strokeDasharray="3 3"
          />
        ) : null}

        {renderSeries(maxSegs, '#7c3aed', '2 3', false)}
        {renderSeries(p95Segs, '#d97706', '5 3', false)}
        {renderSeries(avgSegs, '#0f766e', undefined, true)}

        {buckets.map((b, i) => (
          <rect
            key={`hit-${b.bucketStart}`}
            x={pad.left + slotW * i}
            y={pad.top}
            width={slotW}
            height={plotH}
            fill="transparent"
            style={{ cursor: b.totalCount > 0 && onSelectBucket ? 'pointer' : 'default' }}
            onMouseEnter={() => setHoverIdx(i)}
            onMouseLeave={() => setHoverIdx(null)}
            onClick={() => {
              if (b.totalCount > 0) onSelectBucket?.(b);
            }}
          />
        ))}

        {tickIndices.map((idx) => {
          const b = buckets[idx];
          if (!b) return null;
          return (
            <text
              key={`dx-${idx}`}
              x={xAt(idx)}
              y={svgHeight - 6}
              textAnchor="middle"
              fontSize={11}
              fill="#64748b"
            >
              {b.label}
            </text>
          );
        })}
      </svg>

      {hovered && hoverIdx !== null ? (
        <div
          style={{
            position: 'absolute',
            top: 8,
            left: Math.min(
              Math.max(pad.left, xAt(hoverIdx) - 105),
              Math.max(pad.left, svgWidth - 235),
            ),
            pointerEvents: 'none',
            background: 'rgba(15, 23, 42, 0.92)',
            color: '#f8fafc',
            padding: '8px 10px',
            borderRadius: 6,
            fontSize: 12,
            lineHeight: 1.55,
            minWidth: 205,
            boxShadow: '0 4px 12px rgba(15, 23, 42, 0.22)',
            zIndex: 5,
          }}
        >
          <div style={{ fontWeight: 600, marginBottom: 4 }}>
            {hovered.label}（完成 {hovered.completedCount} 次）
          </div>
          {hovered.completedCount > 0 ? (
            <>
              <div style={{ color: '#5eead4' }}>平均：{formatDurationMs(hovered.avgDurationMs)}</div>
              <div>P50：{formatDurationMs(hovered.p50DurationMs)}</div>
              <div style={{ color: '#fcd34d' }}>P95：{formatDurationMs(hovered.p95DurationMs)}</div>
              <div style={{ color: '#c4b5fd' }}>
                最大 / 最小：{formatDurationMs(hovered.maxDurationMs)} / {formatDurationMs(hovered.minDurationMs)}
              </div>
            </>
          ) : (
            <div style={{ color: '#94a3b8' }}>该时段暂无已完成执行记录</div>
          )}
        </div>
      ) : null}
    </div>
  );
};

export const JobTrendDrawer: React.FC<JobTrendDrawerProps> = ({
  job,
  open,
  onClose,
  onOpenLogs,
}) => {
  const [rangePreset, setRangePreset] = useState<RangePreset>('7d');
  const [customRange, setCustomRange] = useState<[Dayjs, Dayjs] | null>(null);
  const [granularity, setGranularity] = useState<GranularityMode>('auto');
  const [loading, setLoading] = useState(false);
  const [data, setData] = useState<JobTrendResponse | null>(null);
  const [errorMsg, setErrorMsg] = useState('');

  const [showAvg, setShowAvg] = useState(true);
  const [showP95, setShowP95] = useState(true);
  const [showMax, setShowMax] = useState(true);
  const reqSeqRef = useRef(0);

  useEffect(() => {
    reqSeqRef.current += 1;
    setData(null);
    setErrorMsg('');
  }, [job?.id]);

  const customSpanDays = useMemo(() => {
    if (!customRange) return 0;
    return customRange[1].startOf('day').diff(customRange[0].startOf('day'), 'day') + 1;
  }, [customRange]);

  const hourDisabled = useMemo(() => {
    if (rangePreset === '30d' || rangePreset === '90d') return true;
    if (rangePreset === 'custom' && customSpanDays > 7) return true;
    return false;
  }, [rangePreset, customSpanDays]);

  const effectiveGranularity: GranularityMode =
    hourDisabled && granularity === 'hour' ? 'auto' : granularity;

  useEffect(() => {
    if (hourDisabled && granularity === 'hour') {
      setGranularity('auto');
    }
  }, [hourDisabled, granularity]);

  const fetchTrends = useCallback(async () => {
    if (!open || !job) return;
    if (rangePreset === 'custom' && !customRange) return;

    const seq = ++reqSeqRef.current;
    setLoading(true);
    setErrorMsg('');
    try {
      const q = new URLSearchParams();
      q.set('tz', getBrowserTimezone());
      q.set('granularity', effectiveGranularity);
      if (rangePreset === 'custom' && customRange) {
        q.set('startTime', customRange[0].format('YYYY-MM-DD'));
        q.set('endTime', customRange[1].format('YYYY-MM-DD'));
      } else {
        q.set('range', rangePreset === 'custom' ? '7d' : rangePreset);
      }
      const res = await requestJSON<JobTrendResponse>(
        `/api/jobs/${job.id}/trends?${q.toString()}`,
      );
      if (seq !== reqSeqRef.current) return;
      setData(res);
    } catch (err) {
      if (seq !== reqSeqRef.current) return;
      const msg = err instanceof Error ? err.message : String(err);
      setErrorMsg(msg);
      message.error(msg);
    } finally {
      if (seq === reqSeqRef.current) {
        setLoading(false);
      }
    }
  }, [open, job?.id, rangePreset, customRange, effectiveGranularity]);

  useEffect(() => {
    void fetchTrends();
  }, [fetchTrends]);

  const nonEmptyBuckets = useMemo(
    () => (data?.buckets || []).filter((b) => b.totalCount > 0).slice().reverse(),
    [data?.buckets],
  );

  const summary = data?.summary;
  const successRateText =
    summary?.successRate !== null && summary?.successRate !== undefined
      ? `${summary.successRate.toFixed(1)}%`
      : '-';

  const displayAppName = job?.appName || data?.appName;
  const displayHandler = job?.executorHandler || data?.executorHandler;
  const displayDesc = job?.jobDesc || data?.jobDesc;
  const openBucketLogs = (startIso?: string, endIso?: string) => {
    if (!job || !onOpenLogs) return;
    onOpenLogs(job.id, startIso, toInclusiveEndRFC3339(endIso));
  };

  return (
    <Drawer
      width={940}
      open={open}
      onClose={onClose}
      styles={{ body: { padding: '16px 20px' } }}
      title={
        job ? (
          <Space size={8} wrap>
            <LineChartOutlined style={{ color: '#0f766e' }} />
            <span>任务 #{job.id} 执行趋势观测</span>
            {displayAppName ? (
              <Tag color="blue" style={TAG_NO_MARGIN}>
                {displayAppName}
              </Tag>
            ) : null}
            {displayHandler ? (
              <Text code style={{ fontSize: 12 }}>
                {displayHandler}
              </Text>
            ) : null}
          </Space>
        ) : (
          '任务执行趋势观测'
        )
      }
      extra={
        <Space size={8}>
          {job && onOpenLogs ? (
            <Button
              size="small"
              icon={<FileTextOutlined />}
              onClick={() => openBucketLogs(data?.startTime, data?.endTime)}
            >
              查看时段日志
            </Button>
          ) : null}
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void fetchTrends()}>
            刷新
          </Button>
        </Space>
      }
    >
      <Space direction="vertical" style={{ width: '100%' }} size="middle">
        {displayDesc ? (
          <Text type="secondary" style={{ fontSize: 13 }}>
            任务描述：{displayDesc}
          </Text>
        ) : null}

        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            flexWrap: 'wrap',
            gap: 10,
            padding: '10px 12px',
            background: '#f8fafc',
            border: '1px solid #e2e8f0',
            borderRadius: 6,
          }}
        >
          <Space wrap size={8}>
            <Segmented
              size="small"
              value={rangePreset}
              options={[
                { label: '近24小时', value: '24h' },
                { label: '近7天', value: '7d' },
                { label: '近30天', value: '30d' },
                { label: '近90天', value: '90d' },
                { label: '自定义', value: 'custom' },
              ]}
              onChange={(v) => {
                const next = v as RangePreset;
                setRangePreset(next);
                if (next === 'custom' && !customRange) {
                  setCustomRange([dayjs().subtract(6, 'day').startOf('day'), dayjs().startOf('day')]);
                }
              }}
            />
            <DatePicker.RangePicker
              size="small"
              format="YYYY-MM-DD"
              allowClear
              value={customRange}
              placeholder={['自定义开始', '自定义结束']}
              onChange={(dates) => {
                if (dates && dates[0] && dates[1]) {
                  setCustomRange([dates[0], dates[1]]);
                  setRangePreset('custom');
                } else {
                  setCustomRange(null);
                  if (rangePreset === 'custom') {
                    setRangePreset('7d');
                  }
                }
              }}
            />
          </Space>

          <Space size={8} align="center">
            <Text type="secondary" style={{ fontSize: 12 }}>
              粒度:
            </Text>
            <Segmented
              size="small"
              value={effectiveGranularity}
              options={[
                { label: '自动', value: 'auto' },
                { label: '按小时', value: 'hour', disabled: hourDisabled },
                { label: '按天', value: 'day' },
              ]}
              onChange={(v) => setGranularity(v as GranularityMode)}
            />
            {data?.timezone ? (
              <Tag style={TAG_NO_MARGIN}>{data.timezone}</Tag>
            ) : null}
          </Space>
        </div>

        {errorMsg ? <Alert type="error" showIcon message={errorMsg} /> : null}

        <Spin spinning={loading}>
          <Space direction="vertical" style={{ width: '100%' }} size="middle">
            <Row gutter={[12, 12]}>
              <Col xs={12} sm={8} md={4}>
                <Card size="small">
                  <Statistic
                    title="总触发"
                    value={summary?.totalCount ?? 0}
                    prefix={<ThunderboltOutlined style={{ color: '#2563eb' }} />}
                  />
                </Card>
              </Col>
              <Col xs={12} sm={8} md={5}>
                <Card size="small">
                  <Tooltip
                    title={
                      summary
                        ? `成功 ${summary.successCount} · 失败 ${summary.failedCount}（触发失败 ${summary.triggerFailedCount} / 执行失败 ${summary.handleFailedCount} / 超时 ${summary.timeoutCount}）· 执行中 ${summary.runningCount}`
                        : ''
                    }
                  >
                    <Statistic
                      title="成功 / 失败"
                      value={`${summary?.successCount ?? 0} / ${summary?.failedCount ?? 0}`}
                      prefix={
                        (summary?.failedCount ?? 0) > 0 ? (
                          <ExclamationCircleOutlined style={{ color: '#ef4444' }} />
                        ) : (
                          <CheckCircleOutlined style={{ color: '#10b981' }} />
                        )
                      }
                      valueStyle={{
                        fontSize: 20,
                        color: (summary?.failedCount ?? 0) > 0 ? '#cf1322' : undefined,
                      }}
                    />
                  </Tooltip>
                </Card>
              </Col>
              <Col xs={12} sm={8} md={5}>
                <Card size="small">
                  <Statistic
                    title="成功率"
                    value={successRateText}
                    valueStyle={{
                      color:
                        summary?.successRate !== null &&
                        summary?.successRate !== undefined &&
                        summary.successRate < 90
                          ? '#d97706'
                          : '#0f766e',
                    }}
                  />
                </Card>
              </Col>
              <Col xs={12} sm={12} md={5}>
                <Card size="small">
                  <Tooltip title={`P50 中位耗时: ${formatDurationMs(summary?.p50DurationMs)} · 最小: ${formatDurationMs(summary?.minDurationMs)}`}>
                    <Statistic
                      title="平均耗时 (P50)"
                      value={formatDurationMs(summary?.avgDurationMs)}
                      suffix={
                        summary?.p50DurationMs !== null && summary?.p50DurationMs !== undefined ? (
                          <Text type="secondary" style={{ fontSize: 12 }}>
                            ({formatDurationMs(summary.p50DurationMs)})
                          </Text>
                        ) : undefined
                      }
                      prefix={<ClockCircleOutlined style={{ color: '#0f766e' }} />}
                      valueStyle={{ fontSize: 20 }}
                    />
                  </Tooltip>
                </Card>
              </Col>
              <Col xs={12} sm={12} md={5}>
                <Card size="small">
                  <Tooltip title={`最大耗时: ${formatDurationMs(summary?.maxDurationMs)}`}>
                    <Statistic
                      title="P95 耗时 (Max)"
                      value={formatDurationMs(summary?.p95DurationMs)}
                      suffix={
                        summary?.maxDurationMs !== null && summary?.maxDurationMs !== undefined ? (
                          <Text type="secondary" style={{ fontSize: 12 }}>
                            ({formatDurationMs(summary.maxDurationMs)})
                          </Text>
                        ) : undefined
                      }
                      valueStyle={{ fontSize: 20 }}
                    />
                  </Tooltip>
                </Card>
              </Col>
            </Row>

            <Card
              size="small"
              title={
                <Space size={8}>
                  <BarChartOutlined style={{ color: '#0f766e' }} />
                  <span>成功 / 失败 执行次数趋势</span>
                  <Tag style={TAG_NO_MARGIN}>
                    {data?.granularity === 'hour' ? '按小时聚合' : '按天聚合'}
                  </Tag>
                </Space>
              }
              extra={
                <Space size={10}>
                  <span style={{ fontSize: 12, display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                    <span style={{ width: 10, height: 10, background: '#10b981', borderRadius: 2, display: 'inline-block' }} />
                    成功
                  </span>
                  <span style={{ fontSize: 12, display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                    <span style={{ width: 10, height: 10, background: '#ef4444', borderRadius: 2, display: 'inline-block' }} />
                    失败
                  </span>
                  <span style={{ fontSize: 12, display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                    <span style={{ width: 10, height: 10, background: '#3b82f6', borderRadius: 2, display: 'inline-block' }} />
                    执行中
                  </span>
                </Space>
              }
            >
              {data?.buckets && data.buckets.length > 0 && (summary?.totalCount ?? 0) > 0 ? (
                <OutcomeTrendChart
                  buckets={data.buckets}
                  onSelectBucket={(b) => openBucketLogs(b.bucketStart, b.bucketEnd)}
                />
              ) : (
                <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="所选时间范围内暂无触发记录" />
              )}
            </Card>

            <Card
              size="small"
              title={
                <Space size={8}>
                  <ClockCircleOutlined style={{ color: '#0f766e' }} />
                  <span>执行耗时趋势（基于已完成触发）</span>
                </Space>
              }
              extra={
                <Space size={6}>
                  <Tag
                    color={showAvg ? 'cyan' : 'default'}
                    style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }}
                    onClick={() => setShowAvg((v) => !v)}
                  >
                    平均耗时
                  </Tag>
                  <Tag
                    color={showP95 ? 'orange' : 'default'}
                    style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }}
                    onClick={() => setShowP95((v) => !v)}
                  >
                    P95 耗时
                  </Tag>
                  <Tag
                    color={showMax ? 'purple' : 'default'}
                    style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }}
                    onClick={() => setShowMax((v) => !v)}
                  >
                    最大耗时
                  </Tag>
                </Space>
              }
            >
              {data?.buckets && data.buckets.length > 0 && (summary?.completedCount ?? 0) > 0 ? (
                <DurationTrendChart
                  buckets={data.buckets}
                  showAvg={showAvg}
                  showP95={showP95}
                  showMax={showMax}
                  onSelectBucket={(b) => openBucketLogs(b.bucketStart, b.bucketEnd)}
                />
              ) : (
                <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="所选时间范围内暂无已完成执行的耗时数据" />
              )}
            </Card>

            <Collapse
              size="small"
              items={[
                {
                  key: 'breakdown',
                  label: `分段明细表（${nonEmptyBuckets.length} 个有执行记录的时段）`,
                  children: (
                    <Table<JobTrendBucket>
                      rowKey="bucketStart"
                      size="small"
                      dataSource={nonEmptyBuckets}
                      pagination={{ pageSize: 8, hideOnSinglePage: true }}
                      scroll={{ x: 760 }}
                      columns={[
                        { title: '时段', dataIndex: 'label', width: 120 },
                        { title: '总触发', dataIndex: 'totalCount', width: 72 },
                        {
                          title: '成功',
                          dataIndex: 'successCount',
                          width: 68,
                          render: (v: number) => <Text style={{ color: '#059669' }}>{v}</Text>,
                        },
                        {
                          title: '失败',
                          dataIndex: 'failedCount',
                          width: 68,
                          render: (v: number) => (
                            <Text type={v > 0 ? 'danger' : 'secondary'}>{v}</Text>
                          ),
                        },
                        {
                          title: '成功率',
                          key: 'rate',
                          width: 78,
                          render: (_, b) => {
                            const done = b.successCount + b.failedCount;
                            if (done <= 0) return '-';
                            return `${((b.successCount * 100) / done).toFixed(1)}%`;
                          },
                        },
                        {
                          title: '平均耗时',
                          dataIndex: 'avgDurationMs',
                          width: 92,
                          render: (v: number | null) => formatDurationMs(v),
                        },
                        {
                          title: 'P95',
                          dataIndex: 'p95DurationMs',
                          width: 84,
                          render: (v: number | null) => formatDurationMs(v),
                        },
                        {
                          title: '最大耗时',
                          dataIndex: 'maxDurationMs',
                          width: 92,
                          render: (v: number | null) => formatDurationMs(v),
                        },
                        {
                          title: '操作',
                          key: 'logs',
                          width: 74,
                          fixed: 'right',
                          render: (_, b) =>
                            job && onOpenLogs ? (
                              <Button
                                size="small"
                                type="link"
                                style={{ paddingInline: 0 }}
                                onClick={() => openBucketLogs(b.bucketStart, b.bucketEnd)}
                              >
                                日志
                              </Button>
                            ) : (
                              '-'
                            ),
                        },
                      ]}
                    />
                  ),
                },
              ]}
            />
          </Space>
        </Spin>
      </Space>
    </Drawer>
  );
};
