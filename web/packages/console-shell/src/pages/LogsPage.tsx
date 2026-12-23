import React, { useEffect, useState } from 'react';
import { Button, Input, Space, Table, Tag, message } from 'antd';
import { FileTextOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { LogStreamDrawer } from '../components/LogStreamDrawer';
import type { JobLogRecord, PluginManifestResponse } from '../types';

export const LogsPage: React.FC<{
  manifest?: PluginManifestResponse;
  initialOpenLog?: JobLogRecord | null;
}> = ({ manifest, initialOpenLog }) => {
  const [items, setItems] = useState<JobLogRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [app, setApp] = useState('');
  const [jobId, setJobId] = useState('');
  const [loading, setLoading] = useState(false);
  const [activeLog, setActiveLog] = useState<JobLogRecord | null>(initialOpenLog || null);

  useEffect(() => {
    if (initialOpenLog) {
      setActiveLog(initialOpenLog);
    }
  }, [initialOpenLog]);

  const load = async (targetPage = page) => {
    setLoading(true);
    try {
      const q = new URLSearchParams({ page: String(targetPage), pageSize: '20' });
      if (app.trim()) q.set('app', app.trim());
      if (jobId.trim()) q.set('jobId', jobId.trim());
      const res = await requestJSON<{ items: JobLogRecord[]; total: number }>(`/api/logs?${q.toString()}`);
      setItems(res.items || []);
      setTotal(res.total || 0);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load(page);
  }, [page]);

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space wrap>
        <Input
          style={{ width: 180 }}
          placeholder="AppName 过滤"
          value={app}
          onChange={(e) => setApp(e.target.value)}
        />
        <Input
          style={{ width: 140 }}
          placeholder="JobID 过滤"
          value={jobId}
          onChange={(e) => setJobId(e.target.value)}
        />
        <Button
          type="primary"
          onClick={() => {
            setPage(1);
            void load(1);
          }}
        >
          查询
        </Button>
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load(page)}>
          刷新
        </Button>
      </Space>

      <Table
        rowKey="id"
        loading={loading}
        dataSource={items}
        pagination={{
          current: page,
          pageSize: 20,
          total,
          onChange: (p) => setPage(p),
        }}
        columns={[
          { title: 'LogID', dataIndex: 'id', width: 75 },
          { title: 'JobID', dataIndex: 'jobId', width: 75 },
          { title: 'AppName', dataIndex: 'appName' },
          {
            title: '类型',
            dataIndex: 'executorType',
            width: 85,
            render: (v: string) => <Tag color="blue">{v || 'xxl'}</Tag>,
          },
          { title: 'Handler', dataIndex: 'executorHandler' },
          { title: '目标实例 / Node', dataIndex: 'executorAddress', ellipsis: true },
          { title: '触发方', dataIndex: 'triggeredBy', width: 110 },
          {
            title: '触发状态',
            dataIndex: 'triggerCode',
            width: 90,
            render: (c: number) => <Tag color={c === 200 ? 'green' : c === 0 ? 'blue' : 'red'}>{c}</Tag>,
          },
          {
            title: '执行状态',
            dataIndex: 'handleCode',
            width: 95,
            render: (c: number) =>
              c === 0 ? <Tag color="processing">执行中</Tag> : <Tag color={c === 200 ? 'green' : 'red'}>{c}</Tag>,
          },
          {
            title: '操作',
            width: 110,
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
          void load(1);
        }}
        onChanged={() => void load(page)}
      />
    </Space>
  );
};
