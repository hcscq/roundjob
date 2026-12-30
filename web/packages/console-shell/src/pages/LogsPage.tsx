import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Button, DatePicker, Select, Space, Switch, Table, Tag, Tooltip, Typography, message } from 'antd';
import { FileTextOutlined, LineChartOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { JobTrendDrawer, type JobTrendTarget } from '../components/JobTrendDrawer';
import { LogStreamDrawer } from '../components/LogStreamDrawer';
import {
  DEFAULT_MINUTE_RANGE_OPEN_TIME,
  dayjs,
  type Dayjs,
  parseDateTimeRangeStrings,
  toRFC3339MinuteEndLocal,
  toRFC3339MinuteStartLocal,
} from '../dayjs';
import {
  TAG_NO_MARGIN,
  formatDateTime,
  formatDuration,
  handleStatusMeta,
  logOutcomeMeta,
  triggerStatusMeta,
} from '../utils';
import type { AppRecord, JobLogRecord, JobRecord, PluginManifestResponse } from '../types';

const { Text } = Typography;

interface LogFilterState {
  app: string;
  jobId: string;
  statusFilter: string;
  startTime: string;
  endTime: string;
}

interface AppSelectOption {
  value: string;
  label: string;
  desc?: string;
}

interface JobSelectOption {
  value: string;
  label: string;
  searchText: string;
  job?: JobRecord;
  isCustom?: boolean;
  isFallback?: boolean;
}

const emptyFilter: LogFilterState = { app: '', jobId: '', statusFilter: '', startTime: '', endTime: '' };

function parseFilterFromSearch(search?: string): LogFilterState {
  const sp = new URLSearchParams(search || '');
  const app = (sp.get('app') || '').trim();
  const jobId = (sp.get('jobId') || '').trim();
  const status = (sp.get('status') || '').trim().toLowerCase();
  const handleCode = (sp.get('handleCode') || '').trim();
  const triggerCode = (sp.get('triggerCode') || '').trim();
  const startTime = (sp.get('startTime') || '').trim();
  const endTime = (sp.get('endTime') || '').trim();

  let statusFilter = '';
  if (status === 'failed' || status === 'running' || status === 'success') {
    statusFilter = status;
  } else if (handleCode === '500') {
    statusFilter = 'handle:500';
  } else if (handleCode === '502') {
    statusFilter = 'handle:502';
  } else if (handleCode === '200') {
    statusFilter = 'success';
  } else if (handleCode === '0') {
    statusFilter = 'running';
  } else if (triggerCode === '500') {
    statusFilter = 'trigger:500';
  }
  return { app, jobId, statusFilter, startTime, endTime };
}

function buildSearchFromFilter(f: LogFilterState): string {
  const q = new URLSearchParams();
  if (f.app.trim()) q.set('app', f.app.trim());
  if (f.jobId.trim()) q.set('jobId', f.jobId.trim());
  if (f.statusFilter === 'failed' || f.statusFilter === 'running' || f.statusFilter === 'success') {
    q.set('status', f.statusFilter);
  } else if (f.statusFilter === 'handle:500') {
    q.set('handleCode', '500');
  } else if (f.statusFilter === 'handle:502') {
    q.set('handleCode', '502');
  } else if (f.statusFilter === 'trigger:500') {
    q.set('triggerCode', '500');
  }
  if (f.startTime.trim()) q.set('startTime', f.startTime.trim());
  if (f.endTime.trim()) q.set('endTime', f.endTime.trim());
  const qs = q.toString();
  return qs ? `?${qs}` : '';
}

function appendFilterParams(q: URLSearchParams, filter: LogFilterState) {
  if (filter.app.trim()) q.set('app', filter.app.trim());
  if (filter.jobId.trim()) q.set('jobId', filter.jobId.trim());
  if (filter.statusFilter === 'failed' || filter.statusFilter === 'running' || filter.statusFilter === 'success') {
    q.set('status', filter.statusFilter);
  } else if (filter.statusFilter === 'handle:500') {
    q.set('handleCode', '500');
  } else if (filter.statusFilter === 'handle:502') {
    q.set('handleCode', '502');
  } else if (filter.statusFilter === 'trigger:500') {
    q.set('triggerCode', '500');
  }
  if (filter.startTime.trim()) q.set('startTime', filter.startTime.trim());
  if (filter.endTime.trim()) q.set('endTime', filter.endTime.trim());
}

export const LogsPage: React.FC<{
  manifest?: PluginManifestResponse;
  initialOpenLog?: JobLogRecord | null;
  search?: string;
  navSeq?: number;
  onSyncSearch?: (search: string) => void;
}> = ({ manifest, initialOpenLog, search, navSeq = 0, onSyncSearch }) => {
  const [items, setItems] = useState<JobLogRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  const [initialFilter] = useState<LogFilterState>(() => parseFilterFromSearch(search));
  const [timeRangeInput, setTimeRangeInput] = useState<[Dayjs, Dayjs] | null>(() =>
    parseDateTimeRangeStrings(initialFilter.startTime, initialFilter.endTime),
  );
  const [applied, setApplied] = useState<LogFilterState>(initialFilter);
  const prevNavSeqRef = useRef(navSeq);

  const [apps, setApps] = useState<AppRecord[]>([]);
  const [appsLoading, setAppsLoading] = useState(false);
  const [appSearchText, setAppSearchText] = useState('');
  const [jobs, setJobs] = useState<JobRecord[]>([]);
  const [jobsLoading, setJobsLoading] = useState(false);
  const [jobSearchText, setJobSearchText] = useState('');

  const [autoRefresh, setAutoRefresh] = useState(false);
  const [loading, setLoading] = useState(false);
  const [activeLog, setActiveLog] = useState<JobLogRecord | null>(initialOpenLog || null);
  const [trendTarget, setTrendTarget] = useState<JobTrendTarget | null>(null);

  useEffect(() => {
    if (initialOpenLog) {
      setActiveLog(initialOpenLog);
    }
  }, [initialOpenLog]);

  useEffect(() => {
    if (prevNavSeqRef.current === navSeq) return;
    prevNavSeqRef.current = navSeq;
    const next = parseFilterFromSearch(search);
    setTimeRangeInput(parseDateTimeRangeStrings(next.startTime, next.endTime));
    setPage(1);
    setApplied(next);
  }, [navSeq, search]);

  useEffect(() => {
    let cancelled = false;
    setAppsLoading(true);
    void (async () => {
      try {
        const res = await requestJSON<{ items: AppRecord[] }>('/api/apps');
        if (!cancelled) {
          setApps(res.items || []);
        }
      } catch {
        // Ignore dropdown lookup failures so /api/logs stays usable.
      } finally {
        if (!cancelled) {
          setAppsLoading(false);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    setJobsLoading(true);
    void (async () => {
      try {
        const base = new URLSearchParams({ page: '1', pageSize: '100' });
        if (applied.app) base.set('app', applied.app);
        const first = await requestJSON<{ items: JobRecord[]; total: number }>(`/api/jobs?${base.toString()}`);
        if (cancelled) return;
        const collected = [...(first.items || [])];
        const totalPages = Math.min(Math.ceil((first.total || 0) / 100), 5);
        for (let p = 2; p <= totalPages; p++) {
          const q = new URLSearchParams({ page: String(p), pageSize: '100' });
          if (applied.app) q.set('app', applied.app);
          const nextRes = await requestJSON<{ items: JobRecord[]; total: number }>(`/api/jobs?${q.toString()}`);
          if (cancelled) return;
          if (nextRes.items?.length) {
            collected.push(...nextRes.items);
          }
        }
        if (!cancelled) {
          setJobs(collected);
        }
      } catch {
        // Ignore dropdown lookup failures so /api/logs stays usable.
      } finally {
        if (!cancelled) {
          setJobsLoading(false);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [applied.app]);

  const load = useCallback(
    async (targetPage = page, targetSize = pageSize, filter = applied) => {
      setLoading(true);
      try {
        const q = new URLSearchParams({ page: String(targetPage), pageSize: String(targetSize) });
        appendFilterParams(q, filter);
        const res = await requestJSON<{ items: JobLogRecord[]; total: number }>(`/api/logs?${q.toString()}`);
        setItems(res.items || []);
        setTotal(res.total || 0);
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      } finally {
        setLoading(false);
      }
    },
    [page, pageSize, applied],
  );

  useEffect(() => {
    void load(page, pageSize, applied);
  }, [load, page, pageSize, applied]);

  useEffect(() => {
    if (!autoRefresh) return;
    const timer = window.setInterval(() => {
      void load(page, pageSize, applied);
    }, 5000);
    return () => window.clearInterval(timer);
  }, [autoRefresh, load, page, pageSize, applied]);

  const updateFilter = useCallback(
    (next: LogFilterState, nextRange?: [Dayjs, Dayjs] | null) => {
      if (nextRange !== undefined) {
        setTimeRangeInput(nextRange);
      }
      setPage(1);
      setApplied(next);
      onSyncSearch?.(buildSearchFromFilter(next));
    },
    [onSyncSearch],
  );

  const resetFilters = () => {
    setAppSearchText('');
    setJobSearchText('');
    updateFilter(emptyFilter, null);
  };

  const appOptions = useMemo<AppSelectOption[]>(() => {
    const opts: AppSelectOption[] = apps.map((a) => ({
      value: a.appName,
      label: a.appName,
      desc: a.title && a.title !== a.appName ? a.title : '',
    }));
    if (applied.app && !opts.some((o) => o.value === applied.app)) {
      opts.unshift({ value: applied.app, label: applied.app, desc: '历史 / 自定义' });
    }
    const trimmedSearch = appSearchText.trim();
    if (trimmedSearch && !opts.some((o) => o.value === trimmedSearch)) {
      opts.push({ value: trimmedSearch, label: trimmedSearch, desc: '按此名称精确过滤' });
    }
    return opts;
  }, [apps, applied.app, appSearchText]);

  const jobOptions = useMemo<JobSelectOption[]>(() => {
    const scopedJobs = applied.app ? jobs.filter((j) => j.appName === applied.app) : jobs;
    const opts: JobSelectOption[] = scopedJobs.map((j) => ({
      value: String(j.id),
      label: `#${j.id} · ${j.executorHandler || j.jobDesc || j.appName}`,
      searchText: `${j.id} #${j.id} ${j.appName} ${j.executorHandler} ${j.jobDesc}`.toLowerCase(),
      job: j,
    }));
    if (applied.jobId && !opts.some((o) => o.value === applied.jobId)) {
      opts.unshift({
        value: applied.jobId,
        label: `#${applied.jobId}`,
        searchText: `${applied.jobId} #${applied.jobId}`,
        isFallback: true,
      });
    }
    const trimmedSearch = jobSearchText.trim();
    if (/^#?\d+$/.test(trimmedSearch)) {
      const numId = trimmedSearch.replace(/^#/, '');
      if (Number(numId) > 0 && !opts.some((o) => o.value === numId)) {
        opts.push({
          value: numId,
          label: `#${numId}`,
          searchText: `${numId} #${numId}`,
          isCustom: true,
        });
      }
    }
    return opts;
  }, [jobs, applied.app, applied.jobId, jobSearchText]);

  const hasFilter = Boolean(
    timeRangeInput ||
      applied.app ||
      applied.jobId ||
      applied.statusFilter ||
      applied.startTime ||
      applied.endTime,
  );
  const parsedFilteredJobId = /^\d+$/.test(applied.jobId) ? Number(applied.jobId) : 0;
  const matchedFilteredJob = useMemo(
    () => (parsedFilteredJobId > 0 ? jobs.find((j) => j.id === parsedFilteredJobId) : undefined),
    [jobs, parsedFilteredJobId],
  );

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 12 }}>
        <Space wrap>
          <Select<string, AppSelectOption>
            allowClear
            showSearch
            loading={appsLoading}
            style={{ width: 160 }}
            popupMatchSelectWidth={false}
            dropdownStyle={{ minWidth: 220, maxWidth: 360 }}
            placeholder="全部 AppName"
            value={applied.app || undefined}
            options={appOptions}
            filterOption={(input, option) => {
              const kw = input.trim().toLowerCase();
              if (!kw) return true;
              return (
                (option?.value || '').toLowerCase().includes(kw) ||
                (option?.desc || '').toLowerCase().includes(kw)
              );
            }}
            optionRender={(oriOption) => {
              const data = oriOption.data as AppSelectOption;
              return (
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12 }}>
                  <span>{data.label}</span>
                  {data.desc ? (
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      {data.desc}
                    </Text>
                  ) : null}
                </div>
              );
            }}
            onSearch={setAppSearchText}
            onOpenChange={(open) => {
              if (!open) setAppSearchText('');
            }}
            onChange={(v) => {
              const nextApp = (v || '').trim();
              setAppSearchText('');
              let nextJobId = applied.jobId;
              if (nextApp && applied.jobId) {
                const curJob = jobs.find((j) => String(j.id) === applied.jobId);
                if (curJob && curJob.appName !== nextApp) {
                  nextJobId = '';
                }
              }
              updateFilter({ ...applied, app: nextApp, jobId: nextJobId });
            }}
          />
          <Select<string, JobSelectOption>
            allowClear
            showSearch
            loading={jobsLoading}
            style={{ width: 196 }}
            popupMatchSelectWidth={false}
            dropdownStyle={{ minWidth: 320, maxWidth: 480 }}
            placeholder={applied.app ? '选择该执行器任务' : '全部任务 (JobID)'}
            value={applied.jobId || undefined}
            options={jobOptions}
            filterOption={(input, option) =>
              (option?.searchText || '').includes(input.trim().toLowerCase())
            }
            optionRender={(oriOption) => {
              const data = oriOption.data as JobSelectOption;
              if (data.job) {
                const j = data.job;
                const sub = [!applied.app ? j.appName : '', j.jobDesc].filter(Boolean).join(' · ');
                return (
                  <div style={{ lineHeight: 1.35, padding: '2px 0' }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                      <Text strong style={{ fontSize: 12 }}>
                        #{j.id}
                      </Text>
                      <Text code style={{ fontSize: 12 }}>
                        {j.executorHandler}
                      </Text>
                    </div>
                    {sub ? (
                      <Text type="secondary" ellipsis style={{ fontSize: 12, display: 'block', marginTop: 2 }}>
                        {sub}
                      </Text>
                    ) : null}
                  </div>
                );
              }
              return (
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12 }}>
                  <Text strong>#{data.value}</Text>
                  <Text type="secondary" style={{ fontSize: 12 }}>
                    {data.isCustom ? '按 JobID 直接查询' : '当前筛选 JobID'}
                  </Text>
                </div>
              );
            }}
            onSearch={setJobSearchText}
            onOpenChange={(open) => {
              if (!open) setJobSearchText('');
            }}
            onChange={(v) => {
              setJobSearchText('');
              updateFilter({ ...applied, jobId: (v || '').trim() });
            }}
          />
          <Select
            allowClear
            style={{ width: 132 }}
            popupMatchSelectWidth={false}
            dropdownStyle={{ minWidth: 168 }}
            placeholder="全部状态"
            value={applied.statusFilter || undefined}
            onChange={(v) => updateFilter({ ...applied, statusFilter: v || '' })}
            options={[
              { label: '失败 (全部异常)', value: 'failed' },
              { label: '执行中', value: 'running' },
              { label: '成功', value: 'success' },
              { label: '仅执行失败 (500)', value: 'handle:500' },
              { label: '仅执行超时 (502)', value: 'handle:502' },
              { label: '仅触发失败 (500)', value: 'trigger:500' },
            ]}
          />
          <DatePicker.RangePicker
            showTime={{ format: 'HH:mm', defaultOpenValue: DEFAULT_MINUTE_RANGE_OPEN_TIME }}
            allowClear
            format="YYYY-MM-DD HH:mm"
            style={{ width: 296 }}
            placeholder={['触发开始时间', '触发结束时间']}
            value={timeRangeInput}
            presets={[
              { label: '近1小时', value: () => [dayjs().subtract(1, 'hour'), dayjs()] },
              { label: '今天', value: () => [dayjs().startOf('day'), dayjs().endOf('day')] },
              { label: '近24小时', value: () => [dayjs().subtract(24, 'hour'), dayjs()] },
              { label: '近7天', value: () => [dayjs().subtract(7, 'day').startOf('day'), dayjs().endOf('day')] },
              { label: '近30天', value: () => [dayjs().subtract(30, 'day').startOf('day'), dayjs().endOf('day')] },
            ]}
            onChange={(dates) => {
              const nextRange = dates && dates[0] && dates[1] ? ([dates[0], dates[1]] as [Dayjs, Dayjs]) : null;
              updateFilter(
                {
                  ...applied,
                  startTime: nextRange ? toRFC3339MinuteStartLocal(nextRange[0]) : '',
                  endTime: nextRange ? toRFC3339MinuteEndLocal(nextRange[1]) : '',
                },
                nextRange,
              );
            }}
          />
          {hasFilter ? <Button onClick={resetFilters}>重置</Button> : null}
          {parsedFilteredJobId > 0 ? (
            <Button
              icon={<LineChartOutlined />}
              onClick={() =>
                setTrendTarget({
                  id: parsedFilteredJobId,
                  appName: items[0]?.appName || matchedFilteredJob?.appName || applied.app || undefined,
                  jobDesc: matchedFilteredJob?.jobDesc,
                  executorHandler: items[0]?.executorHandler || matchedFilteredJob?.executorHandler,
                  executorType: items[0]?.executorType || matchedFilteredJob?.executorType,
                })
              }
            >
              任务 #{parsedFilteredJobId} 趋势
            </Button>
          ) : null}
          <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load(page, pageSize, applied)}>
            刷新
          </Button>
        </Space>
        <Space size={6}>
          <Text type="secondary" style={{ fontSize: 12 }}>
            自动刷新 (5s)
          </Text>
          <Switch size="small" checked={autoRefresh} onChange={setAutoRefresh} />
        </Space>
      </div>

      <Table<JobLogRecord>
        rowKey="id"
        size="middle"
        className="rj-single-line-table"
        loading={loading}
        dataSource={items}
        scroll={{ x: 1080 }}
        rowClassName={(r) => (logOutcomeMeta(r).isFailure ? 'rj-log-row-failed' : '')}
        pagination={{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          showTotal: (t) => `共 ${t} 条`,
          onChange: (p, ps) => {
            setPage(p);
            setPageSize(ps);
          },
        }}
        columns={[
          {
            title: '状态',
            key: 'status',
            width: 120,
            render: (_, r) => {
              const outcome = logOutcomeMeta(r);
              const tMeta = triggerStatusMeta(r.triggerCode);
              const hMeta = handleStatusMeta(r.handleCode, r.triggerCode);
              const tip = (
                <div style={{ fontSize: 12 }}>
                  <div>
                    触发状态: {tMeta.label}
                    {r.triggerMsg ? ` — ${r.triggerMsg}` : ''}
                  </div>
                  <div>
                    执行状态: {hMeta.label}
                    {r.handleMsg ? ` — ${r.handleMsg}` : ''}
                  </div>
                </div>
              );
              return (
                <Tooltip title={tip}>
                  <Tag color={outcome.color} style={TAG_NO_MARGIN}>
                    {outcome.label}
                  </Tag>
                </Tooltip>
              );
            },
          },
          {
            title: 'LogID',
            dataIndex: 'id',
            width: 64,
            render: (id: number) => <Text strong>{id}</Text>,
          },
          {
            title: 'JobID',
            dataIndex: 'jobId',
            width: 68,
            render: (id: number, r) => (
              <Tooltip title={`点击查看任务 #${id} 执行趋势`}>
                <Button
                  type="link"
                  size="small"
                  style={{ paddingInline: 0, height: 'auto' }}
                  onClick={() =>
                    setTrendTarget({
                      id,
                      appName: r.appName,
                      executorHandler: r.executorHandler,
                      executorType: r.executorType,
                    })
                  }
                >
                  {id}
                </Button>
              </Tooltip>
            ),
          },
          {
            title: '触发时间',
            dataIndex: 'triggerTime',
            width: 148,
            render: (v: string) => (
              <span style={{ fontVariantNumeric: 'tabular-nums', whiteSpace: 'nowrap', fontSize: 12 }}>
                {formatDateTime(v)}
              </span>
            ),
          },
          {
            title: 'AppName',
            dataIndex: 'appName',
            width: 134,
            ellipsis: { showTitle: false },
            render: (v: string) => (
              <Tooltip title={v}>
                <Text ellipsis style={{ maxWidth: '100%', display: 'block', fontSize: 13 }}>
                  {v}
                </Text>
              </Tooltip>
            ),
          },
          {
            title: '类型',
            dataIndex: 'executorType',
            width: 72,
            render: (v: string) => (
              <Tag color="blue" style={TAG_NO_MARGIN}>
                {v || 'xxl'}
              </Tag>
            ),
          },
          {
            title: 'Handler',
            dataIndex: 'executorHandler',
            ellipsis: { showTitle: false },
            render: (v: string) => (
              <Tooltip title={v}>
                <Text code ellipsis style={{ maxWidth: '100%', display: 'block', fontSize: 12 }}>
                  {v}
                </Text>
              </Tooltip>
            ),
          },
          {
            title: '节点',
            dataIndex: 'executorAddress',
            width: 124,
            ellipsis: { showTitle: false },
            render: (addr: string) => (
              <Tooltip title={addr || '-'}>
                <Text ellipsis style={{ maxWidth: '100%', display: 'block', fontSize: 13 }}>
                  {addr || '-'}
                </Text>
              </Tooltip>
            ),
          },
          {
            title: '耗时',
            key: 'duration',
            width: 74,
            render: (_, r) => (
              <Tooltip title={`触发方: ${r.triggeredBy || 'scheduler'}`}>
                <span style={{ fontVariantNumeric: 'tabular-nums', whiteSpace: 'nowrap', fontSize: 12 }}>
                  {formatDuration(r.triggerTime, r.handleTime)}
                </span>
              </Tooltip>
            ),
          },
          {
            title: '错误 / 回执摘要',
            key: 'summary',
            ellipsis: { showTitle: false },
            render: (_, r) => {
              const outcome = logOutcomeMeta(r);
              const msg = outcome.summaryMsg;
              if (outcome.isFailure) {
                return (
                  <Tooltip title={msg || outcome.label}>
                    <Text
                      type="danger"
                      ellipsis
                      style={{ maxWidth: '100%', display: 'block', cursor: 'pointer' }}
                      onClick={() => setActiveLog(r)}
                    >
                      {msg || outcome.label}
                    </Text>
                  </Tooltip>
                );
              }
              if (msg) {
                return (
                  <Tooltip title={msg}>
                    <Text type="secondary" ellipsis style={{ maxWidth: '100%', display: 'block' }}>
                      {msg}
                    </Text>
                  </Tooltip>
                );
              }
              return <Text type="secondary">-</Text>;
            },
          },
          {
            title: '操作',
            width: 106,
            fixed: 'right',
            render: (_, rec) => (
              <Button size="small" icon={<FileTextOutlined />} onClick={() => setActiveLog(rec)}>
                日志/控制
              </Button>
            ),
          },
        ]}
      />

      <LogStreamDrawer
        log={activeLog}
        open={Boolean(activeLog)}
        manifest={manifest}
        onClose={() => setActiveLog(null)}
        onRetried={(newLog) => {
          setActiveLog(newLog);
          setPage(1);
          void load(1, pageSize, applied);
        }}
        onChanged={() => void load(page, pageSize, applied)}
      />

      <JobTrendDrawer
        job={trendTarget}
        open={Boolean(trendTarget)}
        onClose={() => setTrendTarget(null)}
        onOpenLogs={(jobId, startTime, endTime) => {
          setTrendTarget(null);
          setAppSearchText('');
          setJobSearchText('');
          const next: LogFilterState = {
            app: '',
            jobId: String(jobId),
            statusFilter: '',
            startTime: startTime || '',
            endTime: endTime || '',
          };
          updateFilter(next, parseDateTimeRangeStrings(next.startTime, next.endTime));
        }}
      />
    </Space>
  );
};
