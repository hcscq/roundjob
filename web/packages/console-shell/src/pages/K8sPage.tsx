import React, { useCallback, useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Col,
  Form,
  Input,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
  message,
} from 'antd';
import {
  PauseCircleOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { requestJSON } from '../api';
import { TAG_NO_MARGIN, formatDateTime } from '../utils';
import type { K8sCluster, K8sCronJob, PluginManifestResponse } from '../types';

const { Text } = Typography;

export const K8sPage: React.FC<{ mode: 'clusters' | 'cronjobs'; manifest: PluginManifestResponse }> = ({
  mode,
  manifest,
}) => {
  const canWrite = Boolean(manifest.capabilities['k8s:write']);
  const [clusters, setClusters] = useState<K8sCluster[]>([]);
  const [selectedCluster, setSelectedCluster] = useState('');
  const [nsFilter, setNsFilter] = useState('');
  const [cronjobs, setCronjobs] = useState<K8sCronJob[]>([]);
  const [loading, setLoading] = useState(false);

  const [clusterModal, setClusterModal] = useState(false);
  const [editingCluster, setEditingCluster] = useState<K8sCluster | null>(null);
  const [savingCluster, setSavingCluster] = useState(false);
  const [clusterForm] = Form.useForm();
  const watchInCluster = Form.useWatch('inCluster', clusterForm);

  const [cjModal, setCjModal] = useState(false);
  const [editingCJ, setEditingCJ] = useState<K8sCronJob | null>(null);
  const [savingCJ, setSavingCJ] = useState(false);
  const [actingKey, setActingKey] = useState('');
  const [cjForm] = Form.useForm();

  const loadClusters = useCallback(async () => {
    setLoading(true);
    try {
      const res = await requestJSON<{ items: K8sCluster[] }>('/k8s/clusters');
      const list = res.items || [];
      setClusters(list);
      setSelectedCluster((prev) => (prev || (list.length > 0 ? list[0].name : '')));
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  const loadCronJobs = useCallback(
    async (clusterName = selectedCluster, ns = nsFilter) => {
      if (!clusterName) return;
      setLoading(true);
      try {
        const q = new URLSearchParams({ cluster: clusterName });
        if (ns.trim()) q.set('namespace', ns.trim());
        const res = await requestJSON<{ items: K8sCronJob[] }>(`/k8s/cronjobs?${q.toString()}`);
        setCronjobs(res.items || []);
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      } finally {
        setLoading(false);
      }
    },
    [selectedCluster, nsFilter],
  );

  useEffect(() => {
    void loadClusters();
  }, [loadClusters]);

  useEffect(() => {
    if (mode === 'cronjobs' && selectedCluster) {
      void loadCronJobs(selectedCluster, nsFilter);
    }
  }, [mode, selectedCluster]);

  if (mode === 'clusters') {
    const saveCluster = async () => {
      setSavingCluster(true);
      try {
        const vals = await clusterForm.validateFields();
        if (editingCluster) {
          await requestJSON(`/k8s/clusters/${encodeURIComponent(editingCluster.name)}`, { method: 'PUT', body: vals });
          message.success('集群连接已更新');
        } else {
          await requestJSON('/k8s/clusters', { method: 'POST', body: vals });
          message.success('集群连接已创建');
        }
        setClusterModal(false);
        await loadClusters();
      } catch (err) {
        if (err && typeof err === 'object' && 'errorFields' in err) return;
        message.error(err instanceof Error ? err.message : String(err));
      } finally {
        setSavingCluster(false);
      }
    };

    const deleteCluster = async (name: string) => {
      try {
        await requestJSON(`/k8s/clusters/${encodeURIComponent(name)}`, { method: 'DELETE' });
        message.success('已删除');
        await loadClusters();
      } catch (err) {
        message.error(err instanceof Error ? err.message : String(err));
      }
    };

    return (
      <Space direction="vertical" style={{ width: '100%' }} size="middle">
        <Alert
          type="info"
          showIcon
          message="仅存储集群引用与 kubeconfig 文件路径或 in-cluster 标记；严禁在请求体提交明文 Token 或证书。"
        />
        <Space wrap>
          {canWrite && (
            <Button
              type="primary"
              icon={<PlusOutlined />}
              onClick={() => {
                setEditingCluster(null);
                clusterForm.resetFields();
                clusterForm.setFieldsValue({ inCluster: true, namespaceAllowlist: '*' });
                setClusterModal(true);
              }}
            >
              新建集群连接
            </Button>
          )}
          <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void loadClusters()}>
            刷新
          </Button>
        </Space>
        <Table<K8sCluster>
          rowKey="name"
          loading={loading}
          dataSource={clusters}
          pagination={false}
          scroll={{ x: 'max-content' }}
          columns={[
            { title: '名称', dataIndex: 'name', render: (v: string) => <Text strong>{v}</Text> },
            {
              title: 'Kubeconfig 路径',
              dataIndex: 'kubeconfigPath',
              render: (v: string, r) => (r.inCluster ? <Text type="secondary">-</Text> : <code>{v || '-'}</code>),
            },
            {
              title: '模式',
              dataIndex: 'inCluster',
              width: 115,
              render: (v: boolean) =>
                v ? (
                  <Tag color="blue" style={TAG_NO_MARGIN}>
                    InCluster
                  </Tag>
                ) : (
                  <Tag style={TAG_NO_MARGIN}>Kubeconfig</Tag>
                ),
            },
            { title: '命名空间白名单', dataIndex: 'namespaceAllowlist' },
            {
              title: '更新时间',
              dataIndex: 'updatedAt',
              width: 165,
              render: (v: string) => formatDateTime(v),
            },
            {
              title: '操作',
              width: 150,
              fixed: 'right',
              render: (_, r) =>
                canWrite ? (
                  <Space size="small">
                    <Button
                      size="small"
                      onClick={() => {
                        setEditingCluster(r);
                        clusterForm.setFieldsValue(r);
                        setClusterModal(true);
                      }}
                    >
                      编辑
                    </Button>
                    <Popconfirm title={`确认删除集群连接 ${r.name}？`} onConfirm={() => void deleteCluster(r.name)}>
                      <Button size="small" danger>
                        删除
                      </Button>
                    </Popconfirm>
                  </Space>
                ) : (
                  '-'
                ),
            },
          ]}
        />
        <Modal
          width={560}
          open={clusterModal}
          maskClosable={false}
          title={editingCluster ? `编辑连接: ${editingCluster.name}` : '新建集群连接'}
          confirmLoading={savingCluster}
          onCancel={() => setClusterModal(false)}
          onOk={() => void saveCluster()}
          destroyOnClose
        >
          <Form form={clusterForm} layout="vertical">
            <Row gutter={12}>
              <Col xs={24} sm={14}>
                <Form.Item name="name" label="名称 (DNS label)" rules={[{ required: true }]}>
                  <Input disabled={Boolean(editingCluster)} placeholder="prod-cluster" />
                </Form.Item>
              </Col>
              <Col xs={24} sm={10}>
                <Form.Item name="inCluster" label="使用 In-Cluster 服务账号" valuePropName="checked">
                  <Switch checkedChildren="InCluster" unCheckedChildren="Kubeconfig" />
                </Form.Item>
              </Col>
            </Row>
            <Form.Item
              name="kubeconfigPath"
              label="Kubeconfig 文件路径"
              extra={watchInCluster ? '当前使用 In-Cluster 服务账号，无需指定文件路径' : '输入运行容器可读取的 kubeconfig 文件路径'}
            >
              <Input disabled={Boolean(watchInCluster)} placeholder="/var/run/roundjob/kubeconfig" />
            </Form.Item>
            <Form.Item name="namespaceAllowlist" label="命名空间白名单 (逗号分隔，* 表示全部)" style={{ marginBottom: 0 }}>
              <Input placeholder="default,jobs" />
            </Form.Item>
          </Form>
        </Modal>
      </Space>
    );
  }

  const suspendOrResume = async (cj: K8sCronJob, suspend: boolean) => {
    const key = `${cj.namespace}/${cj.name}`;
    setActingKey(key);
    try {
      await requestJSON(
        `/k8s/cronjobs/${encodeURIComponent(selectedCluster)}/${encodeURIComponent(cj.namespace)}/${encodeURIComponent(cj.name)}/${suspend ? 'suspend' : 'resume'}`,
        { method: 'POST', body: {} },
      );
      message.success(suspend ? '已暂停' : '已恢复');
      await loadCronJobs();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setActingKey('');
    }
  };

  const triggerOnce = async (cj: K8sCronJob) => {
    const key = `${cj.namespace}/${cj.name}`;
    setActingKey(key);
    try {
      const res = await requestJSON<{ jobName: string }>(
        `/k8s/cronjobs/${encodeURIComponent(selectedCluster)}/${encodeURIComponent(cj.namespace)}/${encodeURIComponent(cj.name)}/trigger`,
        { method: 'POST', body: {} },
      );
      message.success(`已创建 K8s Job: ${res.jobName}`);
      await loadCronJobs();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setActingKey('');
    }
  };

  const saveCJ = async () => {
    if (!editingCJ) return;
    setSavingCJ(true);
    try {
      const vals = await cjForm.validateFields();
      await requestJSON(
        `/k8s/cronjobs/${encodeURIComponent(selectedCluster)}/${encodeURIComponent(editingCJ.namespace)}/${encodeURIComponent(editingCJ.name)}`,
        { method: 'PUT', body: vals },
      );
      message.success('CronJob 已更新');
      setCjModal(false);
      await loadCronJobs();
    } catch (err) {
      if (err && typeof err === 'object' && 'errorFields' in err) return;
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setSavingCJ(false);
    }
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      {!loading && clusters.length === 0 ? (
        <Alert
          type="info"
          showIcon
          message="尚未配置 Kubernetes 集群连接，请先在“集群连接”页面添加集群。"
        />
      ) : null}

      <Space wrap>
        <Select
          style={{ width: 200 }}
          placeholder="选择集群"
          value={selectedCluster || undefined}
          options={clusters.map((c) => ({ label: c.name, value: c.name }))}
          onChange={(v) => setSelectedCluster(v)}
        />
        <Input
          allowClear
          style={{ width: 200 }}
          placeholder="Namespace (可选)"
          value={nsFilter}
          onChange={(e) => setNsFilter(e.target.value)}
          onPressEnter={() => void loadCronJobs(selectedCluster, nsFilter)}
        />
        <Button
          icon={<ReloadOutlined />}
          loading={loading}
          disabled={!selectedCluster}
          onClick={() => void loadCronJobs(selectedCluster, nsFilter)}
        >
          加载 CronJob
        </Button>
      </Space>

      <Table<K8sCronJob>
        rowKey={(r) => `${r.namespace}/${r.name}`}
        loading={loading}
        dataSource={cronjobs}
        scroll={{ x: 'max-content' }}
        pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条` }}
        columns={[
          { title: 'Namespace', dataIndex: 'namespace' },
          { title: 'Name', dataIndex: 'name', render: (v: string) => <Text strong>{v}</Text> },
          { title: 'Schedule', dataIndex: 'schedule', render: (s: string) => <code>{s}</code> },
          { title: '并发策略', dataIndex: 'concurrencyPolicy', width: 100 },
          { title: '活跃 Pod', dataIndex: 'activeCount', width: 85 },
          {
            title: '上次调度',
            dataIndex: 'lastScheduleTime',
            width: 165,
            render: (v?: string) => formatDateTime(v),
          },
          {
            title: '状态',
            dataIndex: 'suspend',
            width: 95,
            render: (sus: boolean) =>
              sus ? (
                <Tag color="orange" style={TAG_NO_MARGIN}>
                  已暂停
                </Tag>
              ) : (
                <Tag color="green" style={TAG_NO_MARGIN}>
                  调度中
                </Tag>
              ),
          },
          {
            title: '操作',
            width: 215,
            fixed: 'right',
            render: (_, r) => {
              if (!canWrite) return '-';
              const rowKey = `${r.namespace}/${r.name}`;
              const rowBusy = actingKey === rowKey;
              return (
                <Space size="small">
                  <Popconfirm title={`确认立即触发 ${r.namespace}/${r.name}？`} onConfirm={() => void triggerOnce(r)}>
                    <Button size="small" icon={<ThunderboltOutlined />} loading={rowBusy}>
                      触发
                    </Button>
                  </Popconfirm>
                  {r.suspend ? (
                    <Button
                      size="small"
                      icon={<PlayCircleOutlined />}
                      loading={rowBusy}
                      onClick={() => void suspendOrResume(r, false)}
                    >
                      恢复
                    </Button>
                  ) : (
                    <Popconfirm
                      title={`确认暂停 CronJob ${r.namespace}/${r.name}？`}
                      onConfirm={() => void suspendOrResume(r, true)}
                    >
                      <Button size="small" icon={<PauseCircleOutlined />} loading={rowBusy}>
                        暂停
                      </Button>
                    </Popconfirm>
                  )}
                  <Button
                    size="small"
                    onClick={() => {
                      setEditingCJ(r);
                      cjForm.setFieldsValue(r);
                      setCjModal(true);
                    }}
                  >
                    修改
                  </Button>
                </Space>
              );
            },
          },
        ]}
      />

      <Modal
        width={560}
        open={cjModal}
        maskClosable={false}
        title={editingCJ ? `修改 CronJob: ${editingCJ.namespace}/${editingCJ.name}` : '修改 CronJob'}
        confirmLoading={savingCJ}
        onCancel={() => setCjModal(false)}
        onOk={() => void saveCJ()}
        destroyOnClose
      >
        <Form form={cjForm} layout="vertical">
          <Row gutter={12}>
            <Col xs={24} sm={12}>
              <Form.Item name="schedule" label="Schedule (5 段 Cron)" rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                <Input placeholder="0 19 * * *" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item name="concurrencyPolicy" label="ConcurrencyPolicy" style={{ marginBottom: 0 }}>
                <Select
                  options={[
                    { label: 'Allow (允许并发)', value: 'Allow' },
                    { label: 'Forbid (禁止并发，跳过新触发)', value: 'Forbid' },
                    { label: 'Replace (替换旧 Job)', value: 'Replace' },
                  ]}
                />
              </Form.Item>
            </Col>
          </Row>
        </Form>
      </Modal>
    </Space>
  );
};
