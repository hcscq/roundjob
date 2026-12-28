import React, { useCallback, useEffect, useState } from 'react';
import {
  Button,
  Card,
  Col,
  Divider,
  Empty,
  Row,
  Space,
  Statistic,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import {
  CheckCircleOutlined,
  CloudServerOutlined,
  ClusterOutlined,
  ExclamationCircleOutlined,
  FileTextOutlined,
  InfoCircleOutlined,
  ReloadOutlined,
  RightOutlined,
  ScheduleOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { requestJSON } from '../api';
import { LogStreamDrawer } from '../components/LogStreamDrawer';
import {
  TAG_NO_MARGIN,
  formatDateTime,
  handleStatusMeta,
  logOutcomeMeta,
  triggerStatusMeta,
} from '../utils';
import type { JobLogRecord, PluginEntry, PluginManifestResponse, StatsResponse } from '../types';

const { Text } = Typography;

function formatAuthTypeLabel(manifest: PluginManifestResponse): string {
  const authType = manifest.auth?.type;
  if (authType === 'password') return '账号密码';
  if (authType === 'oidc') return 'OIDC 单点登录';
  if (authType) return '外部单点登录 (SSO)';
  return manifest.principal?.provider || 'local';
}

export const DashboardPage: React.FC<{ manifest: PluginManifestResponse; onNavigate: (p: string) => void }> = ({
  manifest,
  onNavigate,
}) => {
  const [stats, setStats] = useState<StatsResponse | null>(null);
  const [logs, setLogs] = useState<JobLogRecord[]>([]);
  const [loading, setLoading] = useState(false);
  const [lastUpdatedAt, setLastUpdatedAt] = useState<string>('');
  const [activeLog, setActiveLog] = useState<JobLogRecord | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [s, l] = await Promise.all([
        requestJSON<StatsResponse>('/api/stats'),
        requestJSON<{ items: JobLogRecord[] }>('/api/logs?page=1&pageSize=8'),
      ]);
      setStats(s);
      setLogs(l.items || []);
      setLastUpdatedAt(new Date().toISOString());
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const plugins = manifest.plugins || [];
  const executors = manifest.executors || [];
  const catalogCount = manifest.catalog?.length || 0;
  const caps = manifest.capabilities || {};
  const hasWSAgent = plugins.some((p) => p.id === 'wsagent');
  const authProviderId = manifest.auth?.id || manifest.principal?.provider || 'local';

  const firstPluginMenuPath = (p: PluginEntry): string | undefined => {
    const m = (p.ui?.menus || []).find((item) => !item.requiredPerm || Boolean(caps[item.requiredPerm]));
    return m?.path;
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <div
        style={{
          display: 'flex',
          justifyContent: 'space-between',
          alignItems: 'center',
          flexWrap: 'wrap',
          gap: 12,
          padding: '8px 12px',
          background: '#f8fafc',
          border: '1px solid #e2e8f0',
          borderRadius: 6,
        }}
      >
        <Space size={8} align="center">
          <span
            style={{
              width: 8,
              height: 8,
              borderRadius: '50%',
              background: '#10b981',
              display: 'inline-block',
              flexShrink: 0,
            }}
          />
          <Text style={{ fontSize: 13 }}>无状态多副本调度集群 · PostgreSQL &amp; Redis 共享状态</Text>
          <Tooltip title="所有实例共享 PostgreSQL 状态与 Redis 锁/游标；下方锁冲突与触发异常计数反映当前接入副本的本地指标。">
            <InfoCircleOutlined style={{ color: '#64748b', cursor: 'help' }} />
          </Tooltip>
        </Space>
        <Space size={12} align="center">
          {lastUpdatedAt ? (
            <Text type="secondary" style={{ fontSize: 12 }}>
              上次刷新 {formatDateTime(lastUpdatedAt).slice(11)}
            </Text>
          ) : null}
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
            刷新
          </Button>
        </Space>
      </div>

      <Row gutter={[16, 16]}>
        <Col xs={12} sm={8} xl={4}>
          <Card size="small" hoverable onClick={() => onNavigate('/apps')}>
            <Statistic
              title="执行器组"
              value={stats?.apps ?? 0}
              prefix={<ClusterOutlined style={{ color: '#0f766e', fontSize: 16 }} />}
            />
          </Card>
        </Col>
        <Col xs={12} sm={8} xl={4}>
          <Card size="small" hoverable onClick={() => onNavigate('/jobs')}>
            <Statistic
              title="任务总数"
              value={stats?.jobs ?? 0}
              prefix={<ScheduleOutlined style={{ color: '#2563eb', fontSize: 16 }} />}
            />
          </Card>
        </Col>
        <Col xs={12} sm={8} xl={4}>
          <Card size="small" hoverable onClick={() => onNavigate('/jobs')}>
            <Statistic
              title="启用任务"
              value={stats?.enabledJobs ?? 0}
              prefix={<CheckCircleOutlined style={{ color: '#16a34a', fontSize: 16 }} />}
            />
          </Card>
        </Col>
        <Col xs={12} sm={8} xl={4}>
          <Card
            size="small"
            hoverable
            onClick={() => onNavigate(hasWSAgent ? '/plugins/wsagent/nodes' : '/apps')}
          >
            <Statistic
              title="在线注册实例"
              value={stats?.registryInstances ?? 0}
              prefix={<CloudServerOutlined style={{ color: '#0284c7', fontSize: 16 }} />}
            />
          </Card>
        </Col>
        <Col xs={12} sm={8} xl={4}>
          <Card size="small" hoverable onClick={() => onNavigate('/logs?status=failed')}>
            <Statistic
              title="24h 触发次数"
              value={stats?.triggers24h ?? 0}
              prefix={<ThunderboltOutlined style={{ color: '#7c3aed', fontSize: 16 }} />}
            />
          </Card>
        </Col>
        <Col xs={12} sm={8} xl={4}>
          <Card size="small" hoverable onClick={() => onNavigate('/logs?status=failed')}>
            <Statistic
              title="24h 失败次数"
              value={stats?.failures24h ?? 0}
              prefix={
                <ExclamationCircleOutlined
                  style={{ color: (stats?.failures24h ?? 0) > 0 ? '#cf1322' : '#64748b', fontSize: 16 }}
                />
              }
              valueStyle={{ color: (stats?.failures24h ?? 0) > 0 ? '#cf1322' : undefined }}
            />
          </Card>
        </Col>
      </Row>

      <Row gutter={[16, 16]}>
        <Col xs={24} lg={10}>
          <Card
            title="运行环境与已装配能力"
            size="small"
            style={{ height: '100%' }}
            extra={
              <Tag color="cyan" style={TAG_NO_MARGIN}>
                内核 v{manifest.version || '-'}
              </Tag>
            }
          >
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(2, minmax(0, 1fr))',
                gap: 8,
              }}
            >
              <div
                style={{
                  background: '#f8fafc',
                  border: '1px solid #f1f5f9',
                  borderRadius: 6,
                  padding: '8px 12px',
                  minWidth: 0,
                }}
              >
                <Text type="secondary" style={{ fontSize: 12, display: 'block' }}>
                  当前副本
                </Text>
                <Tooltip title={stats?.instanceId || '-'}>
                  <Text code ellipsis style={{ maxWidth: '100%', display: 'block', marginTop: 2 }}>
                    {stats?.instanceId || '-'}
                  </Text>
                </Tooltip>
              </div>
              <div
                style={{
                  background: '#f8fafc',
                  border: '1px solid #f1f5f9',
                  borderRadius: 6,
                  padding: '8px 12px',
                  minWidth: 0,
                }}
              >
                <Text type="secondary" style={{ fontSize: 12, display: 'block' }}>
                  认证方式
                </Text>
                <Tooltip title={`Provider: ${authProviderId}`}>
                  <Text strong ellipsis style={{ maxWidth: '100%', display: 'block', marginTop: 2, fontSize: 13 }}>
                    {formatAuthTypeLabel(manifest)}
                  </Text>
                </Tooltip>
              </div>
              <div
                style={{
                  background: '#f8fafc',
                  border: '1px solid #f1f5f9',
                  borderRadius: 6,
                  padding: '8px 12px',
                }}
              >
                <Text type="secondary" style={{ fontSize: 12, display: 'block' }}>
                  锁冲突 (本副本)
                </Text>
                <Text
                  strong
                  style={{
                    fontSize: 14,
                    color: (stats?.lockConflicts ?? 0) > 0 ? '#d97706' : '#0f172a',
                  }}
                >
                  {stats?.lockConflicts ?? 0}
                </Text>
              </div>
              <div
                style={{
                  background: '#f8fafc',
                  border: '1px solid #f1f5f9',
                  borderRadius: 6,
                  padding: '8px 12px',
                }}
              >
                <Text type="secondary" style={{ fontSize: 12, display: 'block' }}>
                  触发异常 (本副本)
                </Text>
                <Text
                  strong
                  style={{
                    fontSize: 14,
                    color: (stats?.triggerFailures ?? 0) > 0 ? '#cf1322' : '#0f172a',
                  }}
                >
                  {stats?.triggerFailures ?? 0}
                </Text>
              </div>
            </div>

            <Divider style={{ margin: '12px 0' }} />

            <div style={{ marginBottom: 8, display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <Text type="secondary" style={{ fontSize: 12 }}>
                已启用插件 ({plugins.length})
              </Text>
            </div>
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fill, minmax(170px, 1fr))',
                gap: 8,
              }}
            >
              {plugins.map((p) => {
                const targetPath = firstPluginMenuPath(p);
                return (
                  <Tooltip key={p.id} title={p.description || p.name || p.id}>
                    <div
                      role={targetPath ? 'button' : undefined}
                      tabIndex={targetPath ? 0 : undefined}
                      onClick={targetPath ? () => onNavigate(targetPath) : undefined}
                      onKeyDown={
                        targetPath
                          ? (e) => {
                              if (e.key === 'Enter' || e.key === ' ') {
                                e.preventDefault();
                                onNavigate(targetPath);
                              }
                            }
                          : undefined
                      }
                      style={{
                        background: '#f8fafc',
                        border: '1px solid #e2e8f0',
                        borderRadius: 6,
                        padding: '8px 10px',
                        cursor: targetPath ? 'pointer' : 'default',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 8,
                        minWidth: 0,
                        transition: 'border-color 0.2s, background-color 0.2s',
                      }}
                    >
                      <div style={{ minWidth: 0, flex: 1 }}>
                        <Text
                          strong
                          ellipsis
                          style={{ fontSize: 13, display: 'block', lineHeight: 1.35 }}
                        >
                          {p.name || p.id}
                        </Text>
                        <Text
                          type="secondary"
                          ellipsis
                          style={{ fontSize: 11, display: 'block', marginTop: 2 }}
                        >
                          {p.id} · v{p.version}
                        </Text>
                      </div>
                      {targetPath ? (
                        <RightOutlined style={{ fontSize: 11, color: '#94a3b8', flexShrink: 0 }} />
                      ) : null}
                    </div>
                  </Tooltip>
                );
              })}
            </div>

            <Divider style={{ margin: '12px 0' }} />

            <div style={{ marginBottom: 8, display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <Text type="secondary" style={{ fontSize: 12 }}>
                支持执行器类型 ({executors.length})
              </Text>
              {catalogCount > 0 ? (
                <Text type="secondary" style={{ fontSize: 12 }}>
                  任务契约 {catalogCount} 个
                </Text>
              ) : null}
            </div>
            <Space wrap size={[6, 6]}>
              {executors.map((e) => (
                <Tooltip
                  key={e.type}
                  title={e.supportsLogStream ? '支持 SSE 实时日志流' : '支持 Pull 轮询日志'}
                >
                  <Tag color="cyan" style={TAG_NO_MARGIN}>
                    {e.type}
                    {e.supportsLogStream ? (
                      <span style={{ marginLeft: 4, opacity: 0.75, fontSize: 11 }}>SSE</span>
                    ) : null}
                  </Tag>
                </Tooltip>
              ))}
            </Space>
          </Card>
        </Col>

        <Col xs={24} lg={14}>
          <Card
            title="最近调度记录"
            size="small"
            style={{ height: '100%' }}
            extra={<a onClick={() => onNavigate('/logs')}>查看全部日志</a>}
          >
            <Table<JobLogRecord>
              rowKey="id"
              size="small"
              className="rj-single-line-table"
              loading={loading}
              pagination={false}
              scroll={{ x: 580 }}
              rowClassName={(r) => (logOutcomeMeta(r).isFailure ? 'rj-log-row-failed' : '')}
              locale={{
                emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无调度记录" />,
              }}
              dataSource={logs}
              columns={[
                {
                  title: '状态',
                  key: 'status',
                  width: 112,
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
                  width: 52,
                  render: (id: number) => `#${id}`,
                },
                {
                  title: 'Handler',
                  dataIndex: 'executorHandler',
                  ellipsis: { showTitle: false },
                  render: (h: string, r) => (
                    <Tooltip title={`${r.appName} (${r.executorType || 'xxl'}) · ${h}`}>
                      <Text code ellipsis style={{ maxWidth: '100%', display: 'block', fontSize: 12 }}>
                        {h}
                      </Text>
                    </Tooltip>
                  ),
                },
                {
                  title: '错误 / 回执',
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
                            style={{ maxWidth: '100%', display: 'block', fontSize: 12, cursor: 'pointer' }}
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
                          <Text type="secondary" ellipsis style={{ maxWidth: '100%', display: 'block', fontSize: 12 }}>
                            {msg}
                          </Text>
                        </Tooltip>
                      );
                    }
                    return <Text type="secondary">-</Text>;
                  },
                },
                {
                  title: '触发时间',
                  dataIndex: 'triggerTime',
                  width: 140,
                  render: (v: string) => (
                    <span style={{ fontVariantNumeric: 'tabular-nums', whiteSpace: 'nowrap', fontSize: 12 }}>
                      {formatDateTime(v)}
                    </span>
                  ),
                },
                {
                  title: '操作',
                  key: 'action',
                  width: 60,
                  fixed: 'right',
                  render: (_, r) => (
                    <Button
                      size="small"
                      type="link"
                      icon={<FileTextOutlined />}
                      style={{ paddingInline: 0 }}
                      onClick={() => setActiveLog(r)}
                    >
                      日志
                    </Button>
                  ),
                },
              ]}
            />
          </Card>
        </Col>
      </Row>

      <LogStreamDrawer
        log={activeLog}
        open={Boolean(activeLog)}
        manifest={manifest}
        onClose={() => setActiveLog(null)}
        onRetried={(newLog) => {
          setActiveLog(newLog);
          void load();
        }}
        onChanged={() => void load()}
      />
    </Space>
  );
};
