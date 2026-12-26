import React, { useCallback, useEffect, useState } from 'react';
import { Button, Descriptions, Drawer, Input, Select, Space, Table, Tag, Tooltip, Typography, message } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { TAG_NO_MARGIN, formatDateTime } from '../utils';
import type { AuditLogRecord } from '../types';

const { Text } = Typography;

interface AuditFilterState {
  actor: string;
  action: string;
  app: string;
  outcome: string;
}

const emptyAuditFilter: AuditFilterState = { actor: '', action: '', app: '', outcome: '' };

export const AuditLogsPage: React.FC = () => {
  const [items, setItems] = useState<AuditLogRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  const [actorInput, setActorInput] = useState('');
  const [actionInput, setActionInput] = useState('');
  const [appInput, setAppInput] = useState('');
  const [outcomeInput, setOutcomeInput] = useState('');
  const [applied, setApplied] = useState<AuditFilterState>(emptyAuditFilter);

  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<AuditLogRecord | null>(null);

  const load = useCallback(
    async (targetPage = page, targetSize = pageSize, filter = applied) => {
      setLoading(true);
      try {
        const q = new URLSearchParams({ page: String(targetPage), pageSize: String(targetSize) });
        if (filter.actor.trim()) q.set('actor', filter.actor.trim());
        if (filter.action.trim()) q.set('action', filter.action.trim());
        if (filter.app.trim()) q.set('app', filter.app.trim());
        if (filter.outcome) q.set('outcome', filter.outcome);
        const res = await requestJSON<{ items: AuditLogRecord[]; total: number }>(`/api/audit-logs?${q.toString()}`);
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

  const applyFilters = () => {
    setPage(1);
    setApplied({
      actor: actorInput.trim(),
      action: actionInput.trim(),
      app: appInput.trim(),
      outcome: outcomeInput,
    });
  };

  const resetFilters = () => {
    setActorInput('');
    setActionInput('');
    setAppInput('');
    setOutcomeInput('');
    setPage(1);
    setApplied(emptyAuditFilter);
  };

  const hasFilter = Boolean(
    actorInput.trim() ||
      actionInput.trim() ||
      appInput.trim() ||
      outcomeInput ||
      applied.actor ||
      applied.action ||
      applied.app ||
      applied.outcome,
  );

  const outcomeColor = (o: string) => (o === 'SUCCESS' ? 'green' : o === 'DENIED' ? 'red' : 'orange');

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space wrap>
        <Input
          allowClear
          style={{ width: 180 }}
          placeholder="操作者 (如 local:admin)"
          value={actorInput}
          onChange={(e) => setActorInput(e.target.value)}
          onPressEnter={applyFilters}
        />
        <Input
          allowClear
          style={{ width: 170 }}
          placeholder="Action (如 job.trigger)"
          value={actionInput}
          onChange={(e) => setActionInput(e.target.value)}
          onPressEnter={applyFilters}
        />
        <Input
          allowClear
          style={{ width: 150 }}
          placeholder="AppName 过滤"
          value={appInput}
          onChange={(e) => setAppInput(e.target.value)}
          onPressEnter={applyFilters}
        />
        <Select
          allowClear
          style={{ width: 135 }}
          placeholder="结果"
          value={outcomeInput || undefined}
          onChange={(v) => {
            const nextVal = v || '';
            setOutcomeInput(nextVal);
            setPage(1);
            setApplied({
              actor: actorInput.trim(),
              action: actionInput.trim(),
              app: appInput.trim(),
              outcome: nextVal,
            });
          }}
          options={[
            { label: 'SUCCESS', value: 'SUCCESS' },
            { label: 'DENIED', value: 'DENIED' },
            { label: 'ERROR', value: 'ERROR' },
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

      <Table<AuditLogRecord>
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
          { title: 'ID', dataIndex: 'id', width: 70 },
          {
            title: '时间',
            dataIndex: 'occurredAt',
            width: 170,
            render: (v: string) => <Tooltip title={v}>{formatDateTime(v)}</Tooltip>,
          },
          { title: '操作者', dataIndex: 'actorSubject' },
          {
            title: 'Action',
            dataIndex: 'action',
            render: (a: string) => (
              <Tag color="blue" style={TAG_NO_MARGIN}>
                {a}
              </Tag>
            ),
          },
          {
            title: '资源',
            render: (_, r) => `${r.resourceType}:${r.resourceId || '-'}`,
          },
          { title: 'App', dataIndex: 'appName', render: (v?: string) => v || '-' },
          {
            title: '结果',
            dataIndex: 'outcome',
            width: 100,
            render: (o: string) => (
              <Tag color={outcomeColor(o)} style={TAG_NO_MARGIN}>
                {o}
              </Tag>
            ),
          },
          {
            title: '详情',
            width: 90,
            fixed: 'right',
            render: (_, r) => (
              <Button size="small" onClick={() => setSelected(r)}>
                快照
              </Button>
            ),
          },
        ]}
      />

      <Drawer
        width={660}
        open={Boolean(selected)}
        title={selected ? `审计详情 #${selected.id} (${selected.action})` : '审计详情'}
        onClose={() => setSelected(null)}
      >
        {selected && (
          <Space direction="vertical" style={{ width: '100%' }} size="middle">
            <Descriptions
              bordered
              size="small"
              column={2}
              labelStyle={{ width: 96, whiteSpace: 'nowrap' }}
              contentStyle={{ minWidth: 0, wordBreak: 'break-word' }}
            >
              <Descriptions.Item label="时间">{formatDateTime(selected.occurredAt)}</Descriptions.Item>
              <Descriptions.Item label="结果">
                <Tag color={outcomeColor(selected.outcome)} style={TAG_NO_MARGIN}>
                  {selected.outcome}
                </Tag>
              </Descriptions.Item>
              <Descriptions.Item label="操作者">{selected.actorSubject}</Descriptions.Item>
              <Descriptions.Item label="角色">{selected.actorRole || '-'}</Descriptions.Item>
              <Descriptions.Item label="资源">
                {selected.resourceType}:{selected.resourceId || '-'}
              </Descriptions.Item>
              <Descriptions.Item label="App / Plugin">
                {[selected.appName, selected.pluginId].filter(Boolean).join(' / ') || '-'}
              </Descriptions.Item>
              <Descriptions.Item label="客户端 IP">{selected.clientIp || '-'}</Descriptions.Item>
              <Descriptions.Item label="RequestID">
                <Text code copyable={Boolean(selected.requestId)}>
                  {selected.requestId || '-'}
                </Text>
              </Descriptions.Item>
              <Descriptions.Item label="摘要说明" span={2}>
                {selected.detail || '-'}
              </Descriptions.Item>
            </Descriptions>
            <div>
              <Text strong style={{ display: 'block', marginBottom: 6 }}>
                Before
              </Text>
              <pre style={{ background: '#f8fafc', padding: 12, borderRadius: 6, overflow: 'auto', margin: 0 }}>
                {JSON.stringify(selected.beforeJson ?? null, null, 2)}
              </pre>
            </div>
            <div>
              <Text strong style={{ display: 'block', marginBottom: 6 }}>
                After
              </Text>
              <pre style={{ background: '#f8fafc', padding: 12, borderRadius: 6, overflow: 'auto', margin: 0 }}>
                {JSON.stringify(selected.afterJson ?? null, null, 2)}
              </pre>
            </div>
          </Space>
        )}
      </Drawer>
    </Space>
  );
};
