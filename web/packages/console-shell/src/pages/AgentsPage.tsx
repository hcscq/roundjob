import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Alert, Button, Input, Modal, Popover, Select, Space, Table, Tag, Typography, message } from 'antd';
import { ApiOutlined, CopyOutlined, ReloadOutlined, ThunderboltOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { TAG_NO_MARGIN, formatDateTime, formatJSONText } from '../utils';
import type { AppRecord, PluginManifestResponse, WSAgentNode } from '../types';

const { Text } = Typography;

interface AppSelectOption {
  value: string;
  label: string;
  desc?: string;
}

export const AgentsPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const canRPC = Boolean(manifest.capabilities['wsagent:rpc']);
  const [nodes, setNodes] = useState<WSAgentNode[]>([]);
  const [apps, setApps] = useState<AppRecord[]>([]);
  const [appsLoading, setAppsLoading] = useState(false);
  const [knownNodeApps, setKnownNodeApps] = useState<string[]>([]);
  const [appFilter, setAppFilter] = useState('');
  const [appSearchText, setAppSearchText] = useState('');
  const [loading, setLoading] = useState(false);
  const [beatingId, setBeatingId] = useState<string>('');

  const [rpcNode, setRpcNode] = useState<WSAgentNode | null>(null);
  const [rpcMethod, setRpcMethod] = useState('agent.ping');
  const [rpcPayload, setRpcPayload] = useState('{}');
  const [rpcResp, setRpcResp] = useState('');
  const [rpcError, setRpcError] = useState('');
  const [rpcElapsedMs, setRpcElapsedMs] = useState<number | null>(null);
  const [rpcLoading, setRpcLoading] = useState(false);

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
        // Ignore dropdown lookup failures so node list stays usable.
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

  const load = useCallback(async (targetApp = appFilter) => {
    setLoading(true);
    try {
      const q = targetApp.trim() ? `?app=${encodeURIComponent(targetApp.trim())}` : '';
      const res = await requestJSON<{ items: WSAgentNode[] }>(`/api/plugins/wsagent/nodes${q}`);
      const list = res.items || [];
      setNodes(list);
      const discovered = list.map((n) => (n.appName || '').trim()).filter(Boolean);
      if (discovered.length > 0) {
        setKnownNodeApps((prev) => {
          const merged = new Set(prev);
          let changed = false;
          for (const name of discovered) {
            if (!merged.has(name)) {
              merged.add(name);
              changed = true;
            }
          }
          return changed ? Array.from(merged) : prev;
        });
      }
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, [appFilter]);

  useEffect(() => {
    void load('');
  }, []);

  const appOptions = useMemo<AppSelectOption[]>(() => {
    const opts: AppSelectOption[] = apps.map((a) => ({
      value: a.appName,
      label: a.appName,
      desc: a.title && a.title !== a.appName ? a.title : '',
    }));
    const seen = new Set(opts.map((o) => o.value));
    for (const name of knownNodeApps) {
      if (!seen.has(name)) {
        seen.add(name);
        opts.push({ value: name, label: name, desc: '在线节点上报' });
      }
    }
    if (appFilter && !seen.has(appFilter)) {
      opts.unshift({ value: appFilter, label: appFilter, desc: '自定义过滤' });
    }
    const trimmedSearch = appSearchText.trim();
    if (trimmedSearch && !opts.some((o) => o.value === trimmedSearch)) {
      opts.push({ value: trimmedSearch, label: trimmedSearch, desc: '按此名称过滤' });
    }
    return opts;
  }, [apps, knownNodeApps, appFilter, appSearchText]);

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
    if (!rpcMethod.trim()) {
      setRpcError('请输入 RPC Method');
      return;
    }
    let payloadObj: unknown;
    try {
      payloadObj = rpcPayload.trim() ? JSON.parse(rpcPayload) : {};
    } catch {
      setRpcError('Payload JSON 格式不正确，请检查语法后再发送');
      return;
    }
    setRpcLoading(true);
    setRpcResp('');
    setRpcError('');
    setRpcElapsedMs(null);
    const startMs = performance.now();
    try {
      const res = await requestJSON<{ payload: unknown }>(
        `/api/plugins/wsagent/nodes/${encodeURIComponent(rpcNode.nodeId)}/rpc`,
        {
          method: 'POST',
          body: { method: rpcMethod.trim(), payload: payloadObj },
        },
      );
      setRpcElapsedMs(Math.round(performance.now() - startMs));
      setRpcResp(JSON.stringify(res, null, 2));
    } catch (err) {
      setRpcElapsedMs(Math.round(performance.now() - startMs));
      const msg = err instanceof Error ? err.message : String(err);
      setRpcError(msg);
    } finally {
      setRpcLoading(false);
    }
  };

  const formatRpcPayload = () => {
    const { formatted, ok } = formatJSONText(rpcPayload);
    if (!ok) {
      setRpcError('Payload JSON 语法有误，无法格式化');
      return;
    }
    setRpcError('');
    setRpcPayload(formatted);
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
        <Select<string, AppSelectOption>
          allowClear
          showSearch
          loading={appsLoading}
          style={{ width: 200 }}
          popupMatchSelectWidth={false}
          dropdownStyle={{ minWidth: 220, maxWidth: 360 }}
          placeholder="按 AppName 过滤"
          value={appFilter || undefined}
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
            setAppFilter(nextVal);
            void load(nextVal);
          }}
        />
        {appFilter ? (
          <Button
            onClick={() => {
              setAppSearchText('');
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
                      setRpcError('');
                      setRpcElapsedMs(null);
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
          width={680}
          open={Boolean(rpcNode)}
          maskClosable={false}
          title={rpcNode ? `节点 RPC 调用: ${rpcNode.nodeId}` : 'RPC'}
          onCancel={() => setRpcNode(null)}
          okText="发送 RPC"
          okButtonProps={{ loading: rpcLoading }}
          onOk={() => void handleSendRPC()}
        >
          <Space direction="vertical" style={{ width: '100%' }} size="middle">
            <Input
              value={rpcMethod}
              onChange={(e) => setRpcMethod(e.target.value)}
              addonBefore="Method"
              placeholder="agent.ping"
            />
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
              <Space size={6} wrap>
                <Text type="secondary" style={{ fontSize: 12 }}>
                  常用预设:
                </Text>
                <Tag
                  style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }}
                  onClick={() => {
                    setRpcMethod('agent.ping');
                    setRpcPayload('{}');
                    setRpcError('');
                  }}
                >
                  agent.ping
                </Tag>
              </Space>
              <Button size="small" onClick={formatRpcPayload}>
                格式化 JSON
              </Button>
            </div>
            <Input.TextArea
              rows={4}
              value={rpcPayload}
              onChange={(e) => setRpcPayload(e.target.value)}
              style={{ fontFamily: 'monospace' }}
              placeholder="{}"
            />
            {rpcError && <Alert type="error" showIcon message="RPC 调用失败" description={rpcError} />}
            {rpcResp && (
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 4 }}>
                  <Space size={6}>
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      RPC 响应
                    </Text>
                    {rpcElapsedMs !== null && (
                      <Tag color="green" style={TAG_NO_MARGIN}>
                        耗时 {rpcElapsedMs} ms
                      </Tag>
                    )}
                  </Space>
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
                    maxHeight: 320,
                    overflow: 'auto',
                    margin: 0,
                    fontSize: 12,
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
