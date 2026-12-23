import React, { useEffect, useState } from 'react';
import { Alert, Button, Card, Col, Descriptions, Row, Space, Statistic, Table, Tag, message } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import type { JobLogRecord, PluginManifestResponse, StatsResponse } from '../types';

export const DashboardPage: React.FC<{ manifest: PluginManifestResponse; onNavigate: (p: string) => void }> = ({
  manifest,
  onNavigate,
}) => {
  const [stats, setStats] = useState<StatsResponse | null>(null);
  const [logs, setLogs] = useState<JobLogRecord[]>([]);
  const [loading, setLoading] = useState(false);

  const load = async () => {
    setLoading(true);
    try {
      const [s, l] = await Promise.all([
        requestJSON<StatsResponse>('/api/stats'),
        requestJSON<{ items: JobLogRecord[] }>('/api/logs?page=1&pageSize=8'),
      ]);
      setStats(s);
      setLogs(l.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="large">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <Alert
          type="info"
          showIcon
          message="无状态多副本调度集群：所有实例共享 PostgreSQL 状态与 Redis 锁/游标；本地指标（lockConflicts）反映当前副本。"
          style={{ flex: 1, marginRight: 16 }}
        />
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
          刷新
        </Button>
      </div>

      <Row gutter={[16, 16]}>
        <Col xs={12} sm={8} md={4}>
          <Card size="small">
            <Statistic title="执行器组" value={stats?.apps ?? 0} />
          </Card>
        </Col>
        <Col xs={12} sm={8} md={4}>
          <Card size="small">
            <Statistic title="任务总数" value={stats?.jobs ?? 0} />
          </Card>
        </Col>
        <Col xs={12} sm={8} md={4}>
          <Card size="small">
            <Statistic title="启用任务" value={stats?.enabledJobs ?? 0} />
          </Card>
        </Col>
        <Col xs={12} sm={8} md={4}>
          <Card size="small">
            <Statistic title="在线注册实例" value={stats?.registryInstances ?? 0} />
          </Card>
        </Col>
        <Col xs={12} sm={8} md={4}>
          <Card size="small">
            <Statistic title="24h 触发次数" value={stats?.triggers24h ?? 0} />
          </Card>
        </Col>
        <Col xs={12} sm={8} md={4}>
          <Card size="small">
            <Statistic
              title="24h 失败次数"
              value={stats?.failures24h ?? 0}
              valueStyle={{ color: (stats?.failures24h ?? 0) > 0 ? '#cf1322' : undefined }}
            />
          </Card>
        </Col>
      </Row>

      <Row gutter={[16, 16]}>
        <Col xs={24} lg={10}>
          <Card title="已装配插件与执行引擎" size="small">
            <Descriptions column={1} size="small">
              <Descriptions.Item label="副本实例">{stats?.instanceId || '-'}</Descriptions.Item>
              <Descriptions.Item label="内核版本">{manifest.version || '-'}</Descriptions.Item>
              <Descriptions.Item label="认证提供者">
                <Tag color="blue">{manifest.auth?.id || manifest.principal?.provider || 'local'}</Tag>
              </Descriptions.Item>
              <Descriptions.Item label="已启用插件">
                <Space wrap>
                  {(manifest.plugins || []).map((p) => (
                    <Tag key={p.id} color="geekblue">
                      {p.id} ({p.version})
                    </Tag>
                  ))}
                </Space>
              </Descriptions.Item>
              <Descriptions.Item label="支持执行器类型">
                <Space wrap>
                  {(manifest.executors || []).map((e) => (
                    <Tag key={e.type} color="cyan">
                      {e.type}
                      {e.supportsLogStream ? ' · SSE' : ''}
                    </Tag>
                  ))}
                </Space>
              </Descriptions.Item>
            </Descriptions>
          </Card>
        </Col>
        <Col xs={24} lg={14}>
          <Card
            title="最近调度记录"
            size="small"
            extra={<a onClick={() => onNavigate('/logs')}>查看全部日志</a>}
          >
            <Table
              rowKey="id"
              size="small"
              pagination={false}
              dataSource={logs}
              columns={[
                { title: 'ID', dataIndex: 'id', width: 70 },
                { title: 'AppName', dataIndex: 'appName' },
                {
                  title: '执行器',
                  dataIndex: 'executorType',
                  render: (v: string) => <Tag>{v || 'xxl'}</Tag>,
                },
                { title: 'Handler', dataIndex: 'executorHandler' },
                {
                  title: '触发',
                  dataIndex: 'triggerCode',
                  render: (c: number) => <Tag color={c === 200 ? 'green' : c === 0 ? 'blue' : 'red'}>{c}</Tag>,
                },
                {
                  title: '执行',
                  dataIndex: 'handleCode',
                  render: (c: number) =>
                    c === 0 ? <Tag color="processing">运行中</Tag> : <Tag color={c === 200 ? 'green' : 'red'}>{c}</Tag>,
                },
              ]}
            />
          </Card>
        </Col>
      </Row>
    </Space>
  );
};
