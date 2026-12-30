import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, DatePicker, Descriptions, Drawer, Input, Select, Space, Table, Tag, Tooltip, Typography, message } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import {
  DEFAULT_MINUTE_RANGE_OPEN_TIME,
  dayjs,
  type Dayjs,
  toRFC3339MinuteEndLocal,
  toRFC3339MinuteStartLocal,
} from '../dayjs';
import { TAG_NO_MARGIN, formatDateTime } from '../utils';
import type { AppRecord, AuditLogRecord } from '../types';

const { Text } = Typography;

interface AppSelectOption {
  value: string;
  label: string;
  desc?: string;
}

interface AuditFilterState {
  actor: string;
  action: string;
  app: string;
  outcome: string;
  startTime: string;
  endTime: string;
}

const emptyAuditFilter: AuditFilterState = {
  actor: '',
  action: '',
  app: '',
  outcome: '',
  startTime: '',
  endTime: '',
};

export const AuditLogsPage: React.FC = () => {
  const [items, setItems] = useState<AuditLogRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  const [actorInput, setActorInput] = useState('');
  const [actionInput, setActionInput] = useState('');
  const [appInput, setAppInput] = useState('');
  const [outcomeInput, setOutcomeInput] = useState('');
  const [timeRangeInput, setTimeRangeInput] = useState<[Dayjs, Dayjs] | null>(null);
  const [applied, setApplied] = useState<AuditFilterState>(emptyAuditFilter);

  const [apps, setApps] = useState<AppRecord[]>([]);
  const [appsLoading, setAppsLoading] = useState(false);
  const [appSearchText, setAppSearchText] = useState('');

  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<AuditLogRecord | null>(null);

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
        // Ignore dropdown lookup failures so /api/audit-logs stays usable.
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

  const load = useCallback(
    async (targetPage = page, targetSize = pageSize, filter = applied) => {
      setLoading(true);
      try {
        const q = new URLSearchParams({ page: String(targetPage), pageSize: String(targetSize) });
        if (filter.actor.trim()) q.set('actor', filter.actor.trim());
        if (filter.action.trim()) q.set('action', filter.action.trim());
        if (filter.app.trim()) q.set('app', filter.app.trim());
        if (filter.outcome) q.set('outcome', filter.outcome);
        if (filter.startTime) q.set('startTime', filter.startTime);
        if (filter.endTime) q.set('endTime', filter.endTime);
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
      startTime: timeRangeInput ? toRFC3339MinuteStartLocal(timeRangeInput[0]) : '',
      endTime: timeRangeInput ? toRFC3339MinuteEndLocal(timeRangeInput[1]) : '',
    });
  };

  const resetFilters = () => {
    setActorInput('');
    setActionInput('');
    setAppInput('');
    setAppSearchText('');
    setOutcomeInput('');
    setTimeRangeInput(null);
    setPage(1);
    setApplied(emptyAuditFilter);
  };

  const appOptions = useMemo<AppSelectOption[]>(() => {
    const opts: AppSelectOption[] = apps.map((a) => ({
      value: a.appName,
      label: a.appName,
      desc: a.title && a.title !== a.appName ? a.title : '',
    }));
    if (appInput && !opts.some((o) => o.value === appInput)) {
      opts.unshift({ value: appInput, label: appInput, desc: '历史 / 自定义' });
    }
    const trimmedSearch = appSearchText.trim();
    if (trimmedSearch && !opts.some((o) => o.value === trimmedSearch)) {
      opts.push({ value: trimmedSearch, label: trimmedSearch, desc: '按此名称精确过滤' });
    }
    return opts;
  }, [apps, appInput, appSearchText]);

  const hasFilter = Boolean(
    actorInput.trim() ||
      actionInput.trim() ||
      appInput.trim() ||
      outcomeInput ||
      timeRangeInput ||
      applied.actor ||
      applied.action ||
      applied.app ||
      applied.outcome ||
      applied.startTime ||
      applied.endTime,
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
        <Select<string, AppSelectOption>
          allowClear
          showSearch
          loading={appsLoading}
          style={{ width: 160 }}
          popupMatchSelectWidth={false}
          dropdownStyle={{ minWidth: 210, maxWidth: 360 }}
          placeholder="全部 AppName"
          value={appInput || undefined}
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
            const nextVal = (v || '').trim();
            setAppSearchText('');
            setAppInput(nextVal);
            setPage(1);
            setApplied((prev) => ({
              ...prev,
              actor: actorInput.trim(),
              action: actionInput.trim(),
              app: nextVal,
              outcome: outcomeInput,
            }));
          }}
        />
        <Select
          allowClear
          style={{ width: 120 }}
          popupMatchSelectWidth={false}
          dropdownStyle={{ minWidth: 140 }}
          placeholder="结果"
          value={outcomeInput || undefined}
          onChange={(v) => {
            const nextVal = v || '';
            setOutcomeInput(nextVal);
            setPage(1);
            setApplied((prev) => ({
              ...prev,
              actor: actorInput.trim(),
              action: actionInput.trim(),
              app: appInput.trim(),
              outcome: nextVal,
            }));
          }}
          options={[
            { label: 'SUCCESS', value: 'SUCCESS' },
            { label: 'DENIED', value: 'DENIED' },
            { label: 'ERROR', value: 'ERROR' },
          ]}
        />
        <DatePicker.RangePicker
          showTime={{ format: 'HH:mm', defaultOpenValue: DEFAULT_MINUTE_RANGE_OPEN_TIME }}
          allowClear
          format="YYYY-MM-DD HH:mm"
          style={{ width: 296 }}
          placeholder={['审计开始时间', '审计结束时间']}
          value={timeRangeInput}
          presets={[
            { label: '今天', value: () => [dayjs().startOf('day'), dayjs().endOf('day')] },
            { label: '近24小时', value: () => [dayjs().subtract(24, 'hour'), dayjs()] },
            { label: '近7天', value: () => [dayjs().subtract(7, 'day').startOf('day'), dayjs().endOf('day')] },
            { label: '近30天', value: () => [dayjs().subtract(30, 'day').startOf('day'), dayjs().endOf('day')] },
          ]}
          onChange={(dates) => {
            const nextRange = dates && dates[0] && dates[1] ? ([dates[0], dates[1]] as [Dayjs, Dayjs]) : null;
            setTimeRangeInput(nextRange);
            setPage(1);
            setApplied({
              actor: actorInput.trim(),
              action: actionInput.trim(),
              app: appInput.trim(),
              outcome: outcomeInput,
              startTime: nextRange ? toRFC3339MinuteStartLocal(nextRange[0]) : '',
              endTime: nextRange ? toRFC3339MinuteEndLocal(nextRange[1]) : '',
            });
          }}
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
