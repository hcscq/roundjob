import React, { useEffect, useState } from 'react';
import { Button, Drawer, Input, Space, Table, Tag, message } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import type { AuditLogRecord } from '../types';

export const AuditLogsPage: React.FC = () => {
  const [items, setItems] = useState<AuditLogRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [actor, setActor] = useState('');
  const [action, setAction] = useState('');
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<AuditLogRecord | null>(null);

  const load = async (targetPage = page) => {
    setLoading(true);
    try {
      const q = new URLSearchParams({ page: String(targetPage), pageSize: '20' });
      if (actor.trim()) q.set('actor', actor.trim());
      if (action.trim()) q.set('action', action.trim());
      const res = await requestJSON<{ items: AuditLogRecord[]; total: number }>(`/api/audit-logs?${q.toString()}`);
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
        <Input style={{ width: 180 }} placeholder="Actor 过滤 (local:admin)" value={actor} onChange={(e) => setActor(e.target.value)} />
        <Input style={{ width: 180 }} placeholder="Action 过滤 (job.trigger)" value={action} onChange={(e) => setAction(e.target.value)} />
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
          { title: 'ID', dataIndex: 'id', width: 70 },
          { title: '时间 (UTC)', dataIndex: 'occurredAt', width: 195 },
          { title: '操作者', dataIndex: 'actorSubject' },
          { title: 'Action', dataIndex: 'action', render: (a: string) => <Tag color="blue">{a}</Tag> },
          {
            title: '资源',
            render: (_, r) => `${r.resourceType}:${r.resourceId || '-'}`,
          },
          { title: 'App', dataIndex: 'appName' },
          {
            title: '结果',
            dataIndex: 'outcome',
            render: (o: string) => <Tag color={o === 'SUCCESS' ? 'green' : o === 'DENIED' ? 'red' : 'orange'}>{o}</Tag>,
          },
          {
            title: '详情',
            render: (_, r) => (
              <Button size="small" onClick={() => setSelected(r)}>
                快照
              </Button>
            ),
          },
        ]}
      />

      <Drawer
        width={620}
        open={Boolean(selected)}
        title={selected ? `审计详情 #${selected.id} (${selected.action})` : '审计详情'}
        onClose={() => setSelected(null)}
      >
        {selected && (
          <Space direction="vertical" style={{ width: '100%' }}>
            <div>
              <strong>Detail:</strong> {selected.detail || '-'}
            </div>
            <div>
              <strong>RequestID:</strong> {selected.requestId || '-'} | <strong>IP:</strong> {selected.clientIp || '-'}
            </div>
            <div>
              <strong>Before:</strong>
              <pre style={{ background: '#f8fafc', padding: 12, borderRadius: 6, overflow: 'auto' }}>
                {JSON.stringify(selected.beforeJson ?? null, null, 2)}
              </pre>
            </div>
            <div>
              <strong>After:</strong>
              <pre style={{ background: '#f8fafc', padding: 12, borderRadius: 6, overflow: 'auto' }}>
                {JSON.stringify(selected.afterJson ?? null, null, 2)}
              </pre>
            </div>
          </Space>
        )}
      </Drawer>
    </Space>
  );
};
