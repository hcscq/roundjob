import React, { useCallback, useEffect, useState } from 'react';
import { Button, Input, Modal, Popover, Space, Table, Tag, Typography, message } from 'antd';
import { ApiOutlined, CopyOutlined, ReloadOutlined, ThunderboltOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { TAG_NO_MARGIN, formatDateTime } from '../utils';
import type { PluginManifestResponse, WSAgentNode } from '../types';

const { Text } = Typography;

export const AgentsPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const canRPC = Boolean(manifest.capabilities['wsagent:rpc']);
  const [nodes, setNodes] = useState<WSAgentNode[]>([]);
  const [appFilter, setAppFilter] = useState('');
  const [loading, setLoading] = useState(false);
  const [beatingId, setBeatingId] = useState<string>('');

  const [rpcNode, setRpcNode] = useState<WSAgentNode | null>(null);
  const [rpcMethod, setRpcMethod] = useState('agent.ping');
  const [rpcPayload, setRpcPayload] = useState('{}');
  const [rpcResp, setRpcResp] = useState('');
  const [rpcLoading, setRpcLoading] = useState(false);

  const load = useCallback(async (targetApp = appFilter) => {
    setLoading(true);
    try {
      const q = targetApp.trim() ? `?app=${encodeURIComponent(targetApp.trim())}` : '';
      const res = await requestJSON<{ items: WSAgentNode[] }>(`/api/plugins/wsagent/nodes${q}`);
      setNodes(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, [appFilter]);

  useEffect(() => {
    void load('');
  }, []);

  const handleBeat = async (nodeId: string) => {
    setBeatingId(nodeId);
    try {
      await requestJSON(`/api/plugins/wsagent/nodes/${encodeURIComponent(nodeId)}/beat`, {
        method: 'POST',
        body: {},
      });
      message.success(`节点 ${nodeId} 探活成功`);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBeatingId('');
    }
  };

  const handleSendRPC = async () => {
    if (!rpcNode) return;
    let payloadObj: unknown;
    try {
      payloadObj = rpcPayload.trim() ? JSON.parse(rpcPayload) : {};
    } catch {
      message.error('Payload JSON 格式不正确，请检查后再发送');
      return;
    }
    setRpcLoading(true);
    setRpcResp('');
    try {
      const res = await requestJSON<{ payload: unknown }>(
        `/api/plugins/wsagent/nodes/${encodeURIComponent(rpcNode.nodeId)}/rpc`,
        {
          method: 'POST',
          body: { method: rpcMethod, payload: payloadObj },
        },
      );
      setRpcResp(JSON.stringify(res, null, 2));
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setRpcLoading(false);
    }
  };

  const copyRpcResp = async () => {
    if (!rpcResp) return;
    try {
      await navigator.clipboard.writeText(rpcResp);
      message.success('已复制 RPC 响应');
    } catch {
      message.error('复制失败');
    }
  };

  const statusColor = (status: string) => {
    const s = (status || '').toLowerCase();
    return s === 'online' || s === 'connected' || s === 'ready' ? 'green' : 'default';
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space wrap>
        <Input
          allowClear
          style={{ width: 220 }}
          placeholder="按 AppName 过滤"
          value={appFilter}
          onChange={(e) => setAppFilter(e.target.value)}
          onPressEnter={() => void load(appFilter)}
        />
        <Button type="primary" onClick={() => void load(appFilter)}>
          过滤
        </Button>
        {appFilter ? (
          <Button
            onClick={() => {
              setAppFilter('');
              void load('');
            }}
          >
            重置
          </Button>
        ) : null}
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load(appFilter)}>
          刷新
        </Button>
      </Space>

      <Table<WSAgentNode>
        rowKey="nodeId"
        loading={loading}
        dataSource={nodes}
        scroll={{ x: 'max-content' }}
        pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 个节点` }}
        columns={[
          { title: 'NodeID', dataIndex: 'nodeId', render: (v: string) => <Text strong>{v}</Text> },
          { title: 'AppName', dataIndex: 'appName' },
          { title: '接入 Pod', dataIndex: 'podId' },
          {
            title: '环境',
            render: (_, r) => (
              <Text type="secondary">
                {r.os || '-'}/{r.arch || '-'} ({r.hostname || '-'})
              </Text>
            ),
          },
          {
            title: 'Handlers',
            dataIndex: 'handlers',
            width: 260,
            render: (hs?: string[]) => {
              const list = hs || [];
              if (list.length === 0) return '-';
              const preview = list.slice(0, 3);
              const extraCount = list.length - preview.length;
              return (
                <Space wrap size={[4, 4]}>
                  {preview.map((h) => (
                    <Tag key={h} style={TAG_NO_MARGIN}>
                      {h}
                    </Tag>
                  ))}
                  {extraCount > 0 ? (
                    <Popover
                      title={`全部 Handlers (${list.length})`}
                      content={
                        <div style={{ maxWidth: 420, maxHeight: 240, overflowY: 'auto' }}>
                          <Space wrap size={[4, 4]}>
                            {list.map((h) => (
                              <Tag key={h} style={TAG_NO_MARGIN}>
                                {h}
                              </Tag>
                            ))}
                          </Space>
                        </div>
                      }
                    >
                      <Tag color="blue" style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }}>
                        +{extraCount} 个
                      </Tag>
                    </Popover>
                  ) : null}
                </Space>
              );
            },
          },
          {
            title: 'Labels',
            dataIndex: 'labels',
            render: (lbls?: Record<string, string>) =>
              lbls && Object.keys(lbls).length > 0 ? (
                <Space wrap size={[4, 4]}>
                  {Object.entries(lbls).map(([k, v]) => (
                    <Tag key={k} color="cyan" style={TAG_NO_MARGIN}>
                      {k}={v}
                    </Tag>
                  ))}
                </Space>
              ) : (
                '-'
              ),
          },
          {
            title: '活跃任务',
            dataIndex: 'activeLogIds',
            width: 85,
            render: (ids?: number[]) => {
              const count = ids?.length || 0;
              return count > 0 ? (
                <Tag color="processing" style={TAG_NO_MARGIN}>
                  {count} 个
                </Tag>
              ) : (
                <Text type="secondary">0</Text>
              );
            },
          },
          {
            title: '最近心跳',
            dataIndex: 'lastSeenAt',
            width: 165,
            render: (v: string) => formatDateTime(v),
          },
          {
            title: '状态 / TTL',
            width: 125,
            render: (_, r) => (
              <Space size={6}>
                <Tag color={statusColor(r.status)} style={TAG_NO_MARGIN}>
                  {r.status}
                </Tag>
                {typeof r.ttlSeconds === 'number' && <Text type="secondary">{r.ttlSeconds}s</Text>}
              </Space>
            ),
          },
          {
            title: '操作',
            width: 145,
            fixed: 'right',
            render: (_, r) => (
              <Space size="small">
                <Button
                  size="small"
                  icon={<ThunderboltOutlined />}
                  loading={beatingId === r.nodeId}
                  onClick={() => void handleBeat(r.nodeId)}
                >
                  Beat
                </Button>
                {canRPC && (
                  <Button
                    size="small"
                    icon={<ApiOutlined />}
                    onClick={() => {
                      setRpcNode(r);
                      setRpcResp('');
                    }}
                  >
                    RPC
                  </Button>
                )}
              </Space>
            ),
          },
        ]}
      />

      {canRPC && (
        <Modal
          open={Boolean(rpcNode)}
          title={rpcNode ? `节点 RPC 调用: ${rpcNode.nodeId}` : 'RPC'}
          onCancel={() => setRpcNode(null)}
          okText="发送 RPC"
          okButtonProps={{ loading: rpcLoading }}
          onOk={() => void handleSendRPC()}
        >
          <Space direction="vertical" style={{ width: '100%' }}>
            <Input value={rpcMethod} onChange={(e) => setRpcMethod(e.target.value)} addonBefore="Method" />
            <Input.TextArea
              rows={4}
              value={rpcPayload}
              onChange={(e) => setRpcPayload(e.target.value)}
              style={{ fontFamily: 'monospace' }}
              placeholder="{}"
            />
            {rpcResp && (
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                  <Text type="secondary" style={{ fontSize: 12 }}>
                    RPC 响应
                  </Text>
                  <Button size="small" type="link" icon={<CopyOutlined />} onClick={() => void copyRpcResp()}>
                    复制响应
                  </Button>
                </div>
                <pre
                  style={{
                    background: '#0f172a',
                    color: '#e2e8f0',
                    padding: 12,
                    borderRadius: 6,
                    maxHeight: 220,
                    overflow: 'auto',
                    margin: 0,
                  }}
                >
                  {rpcResp}
                </pre>
              </div>
            )}
          </Space>
        </Modal>
      )}
    </Space>
  );
};
