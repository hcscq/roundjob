import React, { useEffect, useState } from 'react';
import { Alert, Button, Form, Input, Modal, Popconfirm, Select, Space, Switch, Table, Tag, message } from 'antd';
import { PauseCircleOutlined, PlayCircleOutlined, PlusOutlined, ReloadOutlined, ThunderboltOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import type { K8sCluster, K8sCronJob, PluginManifestResponse } from '../types';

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
  const [clusterForm] = Form.useForm();

  const [cjModal, setCjModal] = useState(false);
  const [editingCJ, setEditingCJ] = useState<K8sCronJob | null>(null);
  const [cjForm] = Form.useForm();

  const loadClusters = async () => {
    setLoading(true);
    try {
      const res = await requestJSON<{ items: K8sCluster[] }>('/k8s/clusters');
      const list = res.items || [];
      setClusters(list);
      if (!selectedCluster && list.length > 0) {
        setSelectedCluster(list[0].name);
      }
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  const loadCronJobs = async (clusterName = selectedCluster) => {
    if (!clusterName) return;
    setLoading(true);
    try {
      const q = new URLSearchParams({ cluster: clusterName });
      if (nsFilter.trim()) q.set('namespace', nsFilter.trim());
      const res = await requestJSON<{ items: K8sCronJob[] }>(`/k8s/cronjobs?${q.toString()}`);
      setCronjobs(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadClusters();
  }, []);

  useEffect(() => {
    if (mode === 'cronjobs' && selectedCluster) {
      void loadCronJobs(selectedCluster);
    }
  }, [mode, selectedCluster]);

  if (mode === 'clusters') {
    const saveCluster = async () => {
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
        <Space>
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
        <Table
          rowKey="name"
          loading={loading}
          dataSource={clusters}
          pagination={false}
          columns={[
            { title: '名称', dataIndex: 'name' },
            { title: 'Kubeconfig 路径', dataIndex: 'kubeconfigPath' },
            {
              title: '模式',
              dataIndex: 'inCluster',
              render: (v: boolean) => (v ? <Tag color="blue">InCluster</Tag> : <Tag>Kubeconfig</Tag>),
            },
            { title: '命名空间白名单', dataIndex: 'namespaceAllowlist' },
            {
              title: '操作',
              render: (_, r) =>
                canWrite && (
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
                    <Popconfirm title="确认删除集群连接？" onConfirm={() => void deleteCluster(r.name)}>
                      <Button size="small" danger>
                        删除
                      </Button>
                    </Popconfirm>
                  </Space>
                ),
            },
          ]}
        />
        <Modal
          open={clusterModal}
          title={editingCluster ? `编辑连接: ${editingCluster.name}` : '新建集群连接'}
          onCancel={() => setClusterModal(false)}
          onOk={() => void saveCluster()}
          destroyOnClose
        >
          <Form form={clusterForm} layout="vertical">
            <Form.Item name="name" label="名称 (DNS label)" rules={[{ required: true }]}>
              <Input disabled={Boolean(editingCluster)} placeholder="prod-cluster" />
            </Form.Item>
            <Form.Item name="inCluster" label="使用 In-Cluster 服务账号" valuePropName="checked">
              <Switch />
            </Form.Item>
            <Form.Item name="kubeconfigPath" label="Kubeconfig 文件路径">
              <Input placeholder="/var/run/roundjob/kubeconfig" />
            </Form.Item>
            <Form.Item name="namespaceAllowlist" label="命名空间白名单 (逗号分隔，* 表示全部)">
              <Input placeholder="default,jobs" />
            </Form.Item>
          </Form>
        </Modal>
      </Space>
    );
  }

  const suspendOrResume = async (cj: K8sCronJob, suspend: boolean) => {
    try {
      await requestJSON(
        `/k8s/cronjobs/${encodeURIComponent(selectedCluster)}/${encodeURIComponent(cj.namespace)}/${encodeURIComponent(cj.name)}/${suspend ? 'suspend' : 'resume'}`,
        { method: 'POST', body: {} },
      );
      message.success(suspend ? '已暂停' : '已恢复');
      await loadCronJobs();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const triggerOnce = async (cj: K8sCronJob) => {
    try {
      const res = await requestJSON<{ jobName: string }>(
        `/k8s/cronjobs/${encodeURIComponent(selectedCluster)}/${encodeURIComponent(cj.namespace)}/${encodeURIComponent(cj.name)}/trigger`,
        { method: 'POST', body: {} },
      );
      message.success(`已创建 K8s Job: ${res.jobName}`);
      await loadCronJobs();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const saveCJ = async () => {
    if (!editingCJ) return;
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
    }
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space wrap>
        <Select
          style={{ width: 200 }}
          placeholder="选择集群"
          value={selectedCluster || undefined}
          options={clusters.map((c) => ({ label: c.name, value: c.name }))}
          onChange={(v) => setSelectedCluster(v)}
        />
        <Input
          style={{ width: 180 }}
          placeholder="Namespace (可选)"
          value={nsFilter}
          onChange={(e) => setNsFilter(e.target.value)}
        />
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void loadCronJobs()}>
          加载 CronJob
        </Button>
      </Space>

      <Table
        rowKey={(r) => `${r.namespace}/${r.name}`}
        loading={loading}
        dataSource={cronjobs}
        pagination={false}
        columns={[
          { title: 'Namespace', dataIndex: 'namespace' },
          { title: 'Name', dataIndex: 'name' },
          { title: 'Schedule', dataIndex: 'schedule', render: (s: string) => <code>{s}</code> },
          { title: '并发策略', dataIndex: 'concurrencyPolicy' },
          { title: '活跃 Pod', dataIndex: 'activeCount', width: 85 },
          {
            title: '状态',
            dataIndex: 'suspend',
            render: (sus: boolean) => (sus ? <Tag color="orange">已暂停</Tag> : <Tag color="green">调度中</Tag>),
          },
          {
            title: '操作',
            render: (_, r) =>
              canWrite && (
                <Space size="small">
                  <Button size="small" icon={<ThunderboltOutlined />} onClick={() => void triggerOnce(r)}>
                    触发
                  </Button>
                  {r.suspend ? (
                    <Button size="small" icon={<PlayCircleOutlined />} onClick={() => void suspendOrResume(r, false)}>
                      恢复
                    </Button>
                  ) : (
                    <Button size="small" icon={<PauseCircleOutlined />} onClick={() => void suspendOrResume(r, true)}>
                      暂停
                    </Button>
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
              ),
          },
        ]}
      />

      <Modal
        open={cjModal}
        title={editingCJ ? `修改 CronJob: ${editingCJ.namespace}/${editingCJ.name}` : '修改 CronJob'}
        onCancel={() => setCjModal(false)}
        onOk={() => void saveCJ()}
        destroyOnClose
      >
        <Form form={cjForm} layout="vertical">
          <Form.Item name="schedule" label="Schedule (5 段 Cron)" rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Form.Item name="concurrencyPolicy" label="ConcurrencyPolicy">
            <Select
              options={[
                { label: 'Allow', value: 'Allow' },
                { label: 'Forbid', value: 'Forbid' },
                { label: 'Replace', value: 'Replace' },
              ]}
            />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  );
};
