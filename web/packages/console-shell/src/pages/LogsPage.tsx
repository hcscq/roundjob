import React, { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Input, Select, Space, Switch, Table, Tag, Tooltip, Typography, message } from 'antd';
import { FileTextOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { LogStreamDrawer } from '../components/LogStreamDrawer';
import {
  TAG_NO_MARGIN,
  formatDateTime,
  formatDuration,
  handleStatusMeta,
  logOutcomeMeta,
  triggerStatusMeta,
} from '../utils';
import type { JobLogRecord, PluginManifestResponse } from '../types';

const { Text } = Typography;

interface LogFilterState {
  app: string;
  jobId: string;
  statusFilter: string;
}

const emptyFilter: LogFilterState = { app: '', jobId: '', statusFilter: '' };

function parseFilterFromSearch(search?: string): LogFilterState {
  const sp = new URLSearchParams(search || '');
  const app = (sp.get('app') || '').trim();
  const jobId = (sp.get('jobId') || '').trim();
  const status = (sp.get('status') || '').trim().toLowerCase();
  const handleCode = (sp.get('handleCode') || '').trim();
  const triggerCode = (sp.get('triggerCode') || '').trim();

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
  return { app, jobId, statusFilter };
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
  const [appInput, setAppInput] = useState(initialFilter.app);
  const [jobIdInput, setJobIdInput] = useState(initialFilter.jobId);
  const [statusInput, setStatusInput] = useState(initialFilter.statusFilter);
  const [applied, setApplied] = useState<LogFilterState>(initialFilter);
  const prevNavSeqRef = useRef(navSeq);

  const [autoRefresh, setAutoRefresh] = useState(false);
  const [loading, setLoading] = useState(false);
  const [activeLog, setActiveLog] = useState<JobLogRecord | null>(initialOpenLog || null);

  useEffect(() => {
    if (initialOpenLog) {
      setActiveLog(initialOpenLog);
    }
  }, [initialOpenLog]);

  useEffect(() => {
    if (prevNavSeqRef.current === navSeq) return;
    prevNavSeqRef.current = navSeq;
    const next = parseFilterFromSearch(search);
    setAppInput(next.app);
    setJobIdInput(next.jobId);
    setStatusInput(next.statusFilter);
    setPage(1);
    setApplied(next);
  }, [navSeq, search]);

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

  const applyFilters = () => {
    const next: LogFilterState = {
      app: appInput.trim(),
      jobId: jobIdInput.trim(),
      statusFilter: statusInput,
    };
    setPage(1);
    setApplied(next);
    onSyncSearch?.(buildSearchFromFilter(next));
  };

  const resetFilters = () => {
    setAppInput('');
    setJobIdInput('');
    setStatusInput('');
    setPage(1);
    setApplied(emptyFilter);
    onSyncSearch?.('');
  };

  const hasFilter = Boolean(
    appInput.trim() ||
      jobIdInput.trim() ||
      statusInput ||
      applied.app ||
      applied.jobId ||
      applied.statusFilter,
  );

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 12 }}>
        <Space wrap>
          <Input
            allowClear
            style={{ width: 180 }}
            placeholder="AppName 过滤"
            value={appInput}
            onChange={(e) => setAppInput(e.target.value)}
            onPressEnter={applyFilters}
          />
          <Input
            allowClear
            style={{ width: 130 }}
            placeholder="JobID 过滤"
            value={jobIdInput}
            onChange={(e) => setJobIdInput(e.target.value)}
            onPressEnter={applyFilters}
          />
          <Select
            allowClear
            style={{ width: 180 }}
            placeholder="全部状态"
            value={statusInput || undefined}
            onChange={(v) => {
              const nextVal = v || '';
              const next: LogFilterState = {
                app: appInput.trim(),
                jobId: jobIdInput.trim(),
                statusFilter: nextVal,
              };
              setStatusInput(nextVal);
              setPage(1);
              setApplied(next);
              onSyncSearch?.(buildSearchFromFilter(next));
            }}
            options={[
              { label: '失败 (全部异常)', value: 'failed' },
              { label: '执行中', value: 'running' },
              { label: '成功', value: 'success' },
              { label: '仅执行失败 (500)', value: 'handle:500' },
              { label: '仅执行超时 (502)', value: 'handle:502' },
              { label: '仅触发失败 (500)', value: 'trigger:500' },
            ]}
          />
          <Button type="primary" onClick={applyFilters}>
            查询
          </Button>
          {hasFilter ? <Button onClick={resetFilters}>重置</Button> : null}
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
        loading={loading}
        dataSource={items}
        scroll={{ x: 980 }}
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
            width: 124,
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
            title: 'ID',
            dataIndex: 'id',
            width: 78,
            render: (id: number, r) => (
              <div style={{ lineHeight: 1.35 }}>
                <Text strong>#{id}</Text>
                <div>
                  <Text type="secondary" style={{ fontSize: 12 }}>
                    Job #{r.jobId}
                  </Text>
                </div>
              </div>
            ),
          },
          {
            title: '任务',
            key: 'task',
            width: 245,
            ellipsis: { showTitle: false },
            render: (_, r) => (
              <div style={{ minWidth: 0, lineHeight: 1.4 }}>
                <Tooltip title={r.executorHandler}>
                  <Text code ellipsis style={{ maxWidth: '100%', display: 'block', fontSize: 12 }}>
                    {r.executorHandler}
                  </Text>
                </Tooltip>
                <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginTop: 3, minWidth: 0 }}>
                  <Tag
                    color="blue"
                    style={{ ...TAG_NO_MARGIN, fontSize: 11, lineHeight: '16px', paddingInline: 5, flexShrink: 0 }}
                  >
                    {r.executorType || 'xxl'}
                  </Tag>
                  <Tooltip title={r.appName}>
                    <Text type="secondary" ellipsis style={{ fontSize: 12, minWidth: 0 }}>
                      {r.appName}
                    </Text>
                  </Tooltip>
                </div>
              </div>
            ),
          },
          {
            title: '触发与耗时',
            key: 'timing',
            width: 168,
            render: (_, r) => {
              const dur = formatDuration(r.triggerTime, r.handleTime);
              const by = r.triggeredBy || 'scheduler';
              return (
                <div style={{ minWidth: 0, lineHeight: 1.4 }}>
                  <div style={{ fontVariantNumeric: 'tabular-nums', whiteSpace: 'nowrap', fontSize: 13 }}>
                    {formatDateTime(r.triggerTime)}
                  </div>
                  <Tooltip title={`耗时 ${dur} · 触发方: ${by}`}>
                    <Text type="secondary" ellipsis style={{ fontSize: 12, display: 'block', marginTop: 2 }}>
                      耗时 {dur} · {by}
                    </Text>
                  </Tooltip>
                </div>
              );
            },
          },
          {
            title: '节点',
            dataIndex: 'executorAddress',
            width: 130,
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
            width: 110,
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
    </Space>
  );
};
