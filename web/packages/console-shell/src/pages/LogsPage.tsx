import React, { useCallback, useEffect, useState } from 'react';
import { Button, Input, Select, Space, Switch, Table, Tag, Tooltip, Typography, message } from 'antd';
import { FileTextOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { LogStreamDrawer } from '../components/LogStreamDrawer';
import {
  TAG_NO_MARGIN,
  formatDateTime,
  formatDuration,
  handleStatusMeta,
  triggerStatusMeta,
} from '../utils';
import type { JobLogRecord, PluginManifestResponse } from '../types';

const { Text } = Typography;

interface LogFilterState {
  app: string;
  jobId: string;
  handleCode: string;
}

const emptyFilter: LogFilterState = { app: '', jobId: '', handleCode: '' };

export const LogsPage: React.FC<{
  manifest?: PluginManifestResponse;
  initialOpenLog?: JobLogRecord | null;
}> = ({ manifest, initialOpenLog }) => {
  const [items, setItems] = useState<JobLogRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  const [appInput, setAppInput] = useState('');
  const [jobIdInput, setJobIdInput] = useState('');
  const [handleCodeInput, setHandleCodeInput] = useState('');
  const [applied, setApplied] = useState<LogFilterState>(emptyFilter);

  const [autoRefresh, setAutoRefresh] = useState(false);
  const [loading, setLoading] = useState(false);
  const [activeLog, setActiveLog] = useState<JobLogRecord | null>(initialOpenLog || null);

  useEffect(() => {
    if (initialOpenLog) {
      setActiveLog(initialOpenLog);
    }
  }, [initialOpenLog]);

  const load = useCallback(
    async (targetPage = page, targetSize = pageSize, filter = applied) => {
      setLoading(true);
      try {
        const q = new URLSearchParams({ page: String(targetPage), pageSize: String(targetSize) });
        if (filter.app.trim()) q.set('app', filter.app.trim());
        if (filter.jobId.trim()) q.set('jobId', filter.jobId.trim());
        if (filter.handleCode) q.set('handleCode', filter.handleCode);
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
      handleCode: handleCodeInput,
    };
    setPage(1);
    setApplied(next);
  };

  const resetFilters = () => {
    setAppInput('');
    setJobIdInput('');
    setHandleCodeInput('');
    setPage(1);
    setApplied(emptyFilter);
  };

  const hasFilter = Boolean(appInput.trim() || jobIdInput.trim() || handleCodeInput || applied.app || applied.jobId || applied.handleCode);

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
            style={{ width: 160 }}
            placeholder="全部执行状态"
            value={handleCodeInput || undefined}
            onChange={(v) => {
              const nextVal = v || '';
              setHandleCodeInput(nextVal);
              setPage(1);
              setApplied({ app: appInput.trim(), jobId: jobIdInput.trim(), handleCode: nextVal });
            }}
            options={[
              { label: '执行中 (0)', value: '0' },
              { label: '成功 (200)', value: '200' },
              { label: '失败 (500)', value: '500' },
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
        loading={loading}
        dataSource={items}
        scroll={{ x: 'max-content' }}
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
          { title: 'LogID', dataIndex: 'id', width: 75 },
          { title: 'JobID', dataIndex: 'jobId', width: 75 },
          {
            title: '触发时间',
            dataIndex: 'triggerTime',
            width: 165,
            render: (v: string) => formatDateTime(v),
          },
          { title: 'AppName', dataIndex: 'appName' },
          {
            title: '类型',
            dataIndex: 'executorType',
            width: 85,
            render: (v: string) => (
              <Tag color="blue" style={TAG_NO_MARGIN}>
                {v || 'xxl'}
              </Tag>
            ),
          },
          { title: 'Handler', dataIndex: 'executorHandler', render: (v: string) => <code>{v}</code> },
          { title: '目标实例 / Node', dataIndex: 'executorAddress', ellipsis: true },
          { title: '触发方', dataIndex: 'triggeredBy', width: 110, render: (v?: string) => v || 'scheduler' },
          {
            title: '耗时',
            key: 'duration',
            width: 85,
            render: (_, r) => formatDuration(r.triggerTime, r.handleTime),
          },
          {
            title: '触发状态',
            dataIndex: 'triggerCode',
            width: 100,
            render: (c: number, r) => {
              const meta = triggerStatusMeta(c);
              const tag = (
                <Tag color={meta.color} style={TAG_NO_MARGIN}>
                  {meta.label}
                </Tag>
              );
              return r.triggerMsg ? <Tooltip title={r.triggerMsg}>{tag}</Tooltip> : tag;
            },
          },
          {
            title: '执行状态',
            dataIndex: 'handleCode',
            width: 105,
            render: (c: number, r) => {
              const meta = handleStatusMeta(c);
              const tag = (
                <Tag color={meta.color} style={TAG_NO_MARGIN}>
                  {meta.label}
                </Tag>
              );
              return r.handleMsg ? <Tooltip title={r.handleMsg}>{tag}</Tooltip> : tag;
            },
          },
          {
            title: '操作',
            width: 115,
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
