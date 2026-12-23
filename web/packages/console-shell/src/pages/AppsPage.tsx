import React, { useEffect, useState } from 'react';
import { Button, Drawer, Form, Input, InputNumber, Modal, Popconfirm, Select, Space, Table, Tag, message } from 'antd';
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import type { AppRecord, PluginManifestResponse, TargetInstance } from '../types';

export const AppsPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const [apps, setApps] = useState<AppRecord[]>([]);
  const [loading, setLoading] = useState(false);
  const [editing, setEditing] = useState<AppRecord | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [instApp, setInstApp] = useState<string | null>(null);
  const [instances, setInstances] = useState<TargetInstance[]>([]);
  const [form] = Form.useForm();

  const canWrite = Boolean(manifest.capabilities['job:write']);
  const execOptions = (manifest.executors || []).map((e) => ({ label: e.type, value: e.type }));
  if (execOptions.length === 0) {
    execOptions.push({ label: 'xxl', value: 'xxl' });
  }

  const load = async () => {
    setLoading(true);
    try {
      const res = await requestJSON<{ items: AppRecord[] }>('/api/apps');
      setApps(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const openCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({ executorType: execOptions[0]?.value || 'xxl', addressType: 0, sortOrder: 0 });
    setModalOpen(true);
  };

  const openEdit = (rec: AppRecord) => {
    setEditing(rec);
    form.setFieldsValue(rec);
    setModalOpen(true);
  };

  const handleSave = async () => {
    try {
      const vals = await form.validateFields();
      if (editing) {
        await requestJSON(`/api/apps/${encodeURIComponent(editing.appName)}`, { method: 'PUT', body: vals });
        message.success('执行器已更新');
      } else {
        await requestJSON('/api/apps', { method: 'POST', body: vals });
        message.success('执行器已创建');
      }
      setModalOpen(false);
      await load();
    } catch (err) {
      if (err && typeof err === 'object' && 'errorFields' in err) return;
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const handleDelete = async (appName: string) => {
    try {
      await requestJSON(`/api/apps/${encodeURIComponent(appName)}`, { method: 'DELETE' });
      message.success('已删除');
      await load();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const viewInstances = async (appName: string) => {
    setInstApp(appName);
    try {
      const res = await requestJSON<{ items: TargetInstance[] }>(`/api/apps/${encodeURIComponent(appName)}/instances`);
      setInstances(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
      setInstances([]);
    }
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space>
        {canWrite && (
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新建执行器
          </Button>
        )}
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
          刷新
        </Button>
      </Space>

      <Table
        rowKey="appName"
        loading={loading}
        dataSource={apps}
        pagination={false}
        columns={[
          { title: 'AppName', dataIndex: 'appName' },
          { title: '名称', dataIndex: 'title' },
          {
            title: '执行器类型',
            dataIndex: 'executorType',
            render: (v: string) => <Tag color="blue">{v || 'xxl'}</Tag>,
          },
          {
            title: '注册方式',
            dataIndex: 'addressType',
            render: (v: number) => (v === 1 ? <Tag color="orange">手动录入</Tag> : <Tag color="green">自动注册</Tag>),
          },
          { title: '地址列表', dataIndex: 'addressList', ellipsis: true },
          { title: '排序', dataIndex: 'sortOrder', width: 70 },
          {
            title: '操作',
            render: (_, rec) => (
              <Space size="small">
                <Button size="small" onClick={() => void viewInstances(rec.appName)}>
                  在线实例
                </Button>
                {canWrite && (
                  <>
                    <Button size="small" onClick={() => openEdit(rec)}>
                      编辑
                    </Button>
                    <Popconfirm title="确认删除执行器？" onConfirm={() => void handleDelete(rec.appName)}>
                      <Button size="small" danger>
                        删除
                      </Button>
                    </Popconfirm>
                  </>
                )}
              </Space>
            ),
          },
        ]}
      />

      <Modal
        open={modalOpen}
        title={editing ? `编辑执行器: ${editing.appName}` : '新建执行器'}
        onCancel={() => setModalOpen(false)}
        onOk={() => void handleSave()}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Form.Item name="appName" label="AppName" rules={[{ required: true }]}>
            <Input disabled={Boolean(editing)} placeholder="billing-service" />
          </Form.Item>
          <Form.Item name="title" label="名称" rules={[{ required: true }]}>
            <Input placeholder="计费执行器" />
          </Form.Item>
          <Form.Item name="executorType" label="默认执行器类型" rules={[{ required: true }]}>
            <Select options={execOptions} />
          </Form.Item>
          <Form.Item name="addressType" label="注册方式" rules={[{ required: true }]}>
            <Select
              options={[
                { label: '0 - 自动注册 (Redis / WSAgent)', value: 0 },
                { label: '1 - 手动地址列表', value: 1 },
              ]}
            />
          </Form.Item>
          <Form.Item name="addressList" label="手动地址列表 (逗号分隔)">
            <Input.TextArea rows={2} placeholder="http://10.0.0.1:9999/,http://10.0.0.2:9999/" />
          </Form.Item>
          <Form.Item name="sortOrder" label="排序">
            <InputNumber style={{ width: '100%' }} />
          </Form.Item>
        </Form>
      </Modal>

      <Drawer
        title={instApp ? `在线实例: ${instApp}` : '在线实例'}
        width={560}
        open={Boolean(instApp)}
        onClose={() => setInstApp(null)}
      >
        <Table
          rowKey="address"
          size="small"
          pagination={false}
          dataSource={instances}
          columns={[
            { title: '目标地址 / NodeID', dataIndex: 'address' },
            {
              title: '模式',
              dataIndex: 'static',
              render: (s: boolean) => (s ? <Tag>静态</Tag> : <Tag color="green">动态</Tag>),
            },
            { title: 'TTL (s)', dataIndex: 'ttlSeconds', width: 90 },
            {
              title: 'Labels',
              dataIndex: 'labels',
              render: (lbls?: Record<string, string>) =>
                lbls
                  ? Object.entries(lbls).map(([k, v]) => (
                      <Tag key={k}>
                        {k}={v}
                      </Tag>
                    ))
                  : '-',
            },
          ]}
        />
      </Drawer>
    </Space>
  );
};
