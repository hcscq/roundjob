import React, { useEffect, useState } from 'react';
import { Button, Input, Modal, Space, Table, Tag, Typography, message } from 'antd';
import { ApiOutlined, ReloadOutlined, ThunderboltOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import type { PluginManifestResponse, WSAgentNode } from '../types';

const { Text } = Typography;

export const AgentsPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const canRPC = Boolean(manifest.capabilities['wsagent:rpc']);
  const [nodes, setNodes] = useState<WSAgentNode[]>([]);
  const [appFilter, setAppFilter] = useState('');
  const [loading, setLoading] = useState(false);

  const [rpcNode, setRpcNode] = useState<WSAgentNode | null>(null);
  const [rpcMethod, setRpcMethod] = useState('agent.ping');
  const [rpcPayload, setRpcPayload] = useState('{}');
  const [rpcResp, setRpcResp] = useState('');
  const [rpcLoading, setRpcLoading] = useState(false);

  const load = async (targetApp = appFilter) => {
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
  };

  useEffect(() => {
    void load();
  }, []);

  const handleBeat = async (nodeId: string) => {
    try {
      await requestJSON(`/api/plugins/wsagent/nodes/${encodeURIComponent(nodeId)}/beat`, {
        method: 'POST',
        body: {},
      });
      message.success(`节点 ${nodeId} 探活成功`);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const handleSendRPC = async () => {
    if (!rpcNode) return;
    setRpcLoading(true);
    setRpcResp('');
    try {
      const payloadObj = rpcPayload.trim() ? JSON.parse(rpcPayload) : {};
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

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space>
        <Input
          style={{ width: 200 }}
          placeholder="按 AppName 过滤"
          value={appFilter}
          onChange={(e) => setAppFilter(e.target.value)}
        />
        <Button onClick={() => void load(appFilter)}>过滤</Button>
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load(appFilter)}>
          刷新
        </Button>
      </Space>

      <Table
        rowKey="nodeId"
        loading={loading}
        dataSource={nodes}
        pagination={false}
        columns={[
          { title: 'NodeID', dataIndex: 'nodeId' },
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
            render: (hs?: string[]) => (hs || []).map((h) => <Tag key={h}>{h}</Tag>),
          },
          {
            title: 'Labels',
            dataIndex: 'labels',
            render: (lbls?: Record<string, string>) =>
              lbls
                ? Object.entries(lbls).map(([k, v]) => (
                    <Tag key={k} color="cyan">
                      {k}={v}
                    </Tag>
                  ))
                : '-',
          },
          {
            title: '状态 / TTL',
            render: (_, r) => (
              <Space>
                <Tag color="green">{r.status}</Tag>
                {typeof r.ttlSeconds === 'number' && <Text type="secondary">{r.ttlSeconds}s</Text>}
              </Space>
            ),
          },
          {
            title: '操作',
            render: (_, r) => (
              <Space size="small">
                <Button size="small" icon={<ThunderboltOutlined />} onClick={() => void handleBeat(r.nodeId)}>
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
            )}
          </Space>
        </Modal>
      )}
    </Space>
  );
};
