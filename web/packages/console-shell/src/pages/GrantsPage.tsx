import React, { useEffect, useState } from 'react';
import { Button, Form, Input, Modal, Popconfirm, Select, Space, Switch, Table, Tag, message } from 'antd';
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import type { PluginManifestResponse, UserGrantRecord } from '../types';

export const GrantsPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const canWrite = Boolean(manifest.capabilities['grant:write']);
  const [grants, setGrants] = useState<UserGrantRecord[]>([]);
  const [loading, setLoading] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<UserGrantRecord | null>(null);
  const [form] = Form.useForm();

  const load = async () => {
    setLoading(true);
    try {
      const res = await requestJSON<{ items: UserGrantRecord[] }>('/api/grants');
      setGrants(res.items || []);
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
    form.setFieldsValue({
      provider: 'local',
      pluginId: '*',
      appPattern: '*',
      jobPattern: '*',
      actions: ['job:read', 'job:trigger'],
      paramBoundsText: '{}',
      enabled: true,
    });
    setModalOpen(true);
  };

  const openEdit = (g: UserGrantRecord) => {
    setEditing(g);
    form.setFieldsValue({
      provider: g.provider,
      subject: g.subject,
      pluginId: g.pluginId,
      appPattern: g.appPattern,
      jobPattern: g.jobPattern,
      actions: g.actions || [],
      paramBoundsText: g.paramBoundsJson ? JSON.stringify(g.paramBoundsJson, null, 2) : '{}',
      enabled: g.enabled,
      expiresAtText: g.expiresAt || '',
      note: g.note || '',
    });
    setModalOpen(true);
  };

  const save = async () => {
    try {
      const vals = await form.validateFields();
      const bounds = vals.paramBoundsText?.trim() ? JSON.parse(vals.paramBoundsText) : {};
      const payload = {
        provider: vals.provider || 'local',
        subject: vals.subject,
        pluginId: vals.pluginId || '*',
        appPattern: vals.appPattern || '*',
        jobPattern: vals.jobPattern || '*',
        actions: vals.actions || [],
        paramBoundsJson: bounds,
        enabled: Boolean(vals.enabled),
        expiresAt: vals.expiresAtText?.trim() ? vals.expiresAtText.trim() : null,
        note: vals.note || '',
      };
      if (editing) {
        await requestJSON(`/api/grants/${editing.id}`, { method: 'PUT', body: payload });
        message.success('授权已更新');
      } else {
        await requestJSON('/api/grants', { method: 'POST', body: payload });
        message.success('授权已创建');
      }
      setModalOpen(false);
      await load();
    } catch (err) {
      if (err && typeof err === 'object' && 'errorFields' in err) return;
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const remove = async (id: number) => {
    try {
      await requestJSON(`/api/grants/${id}`, { method: 'DELETE' });
      message.success('授权已删除');
      await load();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space>
        {canWrite && (
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新增动态授权
          </Button>
        )}
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
          刷新
        </Button>
      </Space>

      <Table
        rowKey="id"
        loading={loading}
        dataSource={grants}
        pagination={false}
        columns={[
          { title: 'ID', dataIndex: 'id', width: 65 },
          {
            title: '主体',
            render: (_, r) => (
              <Tag color="blue">
                {r.provider || 'local'}:{r.subject}
              </Tag>
            ),
          },
          { title: 'Plugin', dataIndex: 'pluginId' },
          { title: 'App Pattern', dataIndex: 'appPattern' },
          { title: 'Job Pattern', dataIndex: 'jobPattern' },
          {
            title: '动作',
            dataIndex: 'actions',
            render: (acts?: string[]) => (acts || []).map((a) => <Tag key={a}>{a}</Tag>),
          },
          {
            title: 'ParamBounds',
            dataIndex: 'paramBoundsJson',
            ellipsis: true,
            render: (pb: unknown) => <code>{JSON.stringify(pb || {})}</code>,
          },
          {
            title: '启用',
            dataIndex: 'enabled',
            width: 75,
            render: (v: boolean) => <Tag color={v ? 'green' : 'red'}>{v ? '是' : '否'}</Tag>,
          },
          {
            title: '操作',
            width: 140,
            render: (_, r) =>
              canWrite && (
                <Space size="small">
                  <Button size="small" onClick={() => openEdit(r)}>
                    编辑
                  </Button>
                  <Popconfirm title="确认删除授权？" onConfirm={() => void remove(r.id)}>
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
        width={640}
        open={modalOpen}
        title={editing ? `编辑授权 #${editing.id}` : '新增动态授权'}
        onCancel={() => setModalOpen(false)}
        onOk={() => void save()}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Space style={{ display: 'flex' }} size="middle">
            <Form.Item name="provider" label="Provider" rules={[{ required: true }]} style={{ width: 140 }}>
              <Input placeholder="local / oidc" />
            </Form.Item>
            <Form.Item name="subject" label="Subject / 用户名" rules={[{ required: true }]} style={{ flex: 1 }}>
              <Input placeholder="alice" />
            </Form.Item>
          </Space>
          <Space style={{ display: 'flex' }} size="middle">
            <Form.Item name="pluginId" label="PluginID" style={{ flex: 1 }}>
              <Input placeholder="*" />
            </Form.Item>
            <Form.Item name="appPattern" label="App Pattern" style={{ flex: 1 }}>
              <Input placeholder="*" />
            </Form.Item>
            <Form.Item name="jobPattern" label="Job Pattern" style={{ flex: 1 }}>
              <Input placeholder="*" />
            </Form.Item>
          </Space>
          <Form.Item name="actions" label="Actions" rules={[{ required: true }]}>
            <Select
              mode="tags"
              options={[
                { label: 'job:read', value: 'job:read' },
                { label: 'job:write', value: 'job:write' },
                { label: 'job:trigger', value: 'job:trigger' },
                { label: 'wsagent:rpc', value: 'wsagent:rpc' },
                { label: 'k8s:read', value: 'k8s:read' },
                { label: 'k8s:write', value: 'k8s:write' },
              ]}
            />
          </Form.Item>
          <Form.Item name="paramBoundsText" label="ParamBounds JSON">
            <Input.TextArea
              rows={4}
              style={{ fontFamily: 'monospace' }}
              placeholder='{"allowedValues":{"region":["ap","us"]},"maxTimeWindowDays":7}'
            />
          </Form.Item>
          <Space style={{ display: 'flex' }} size="middle">
            <Form.Item name="expiresAtText" label="过期时间 (RFC3339 可选)" style={{ flex: 1 }}>
              <Input placeholder="2027-01-01T00:00:00Z" />
            </Form.Item>
            <Form.Item name="enabled" label="启用" valuePropName="checked">
              <Switch />
            </Form.Item>
          </Space>
          <Form.Item name="note" label="备注">
            <Input />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  );
};
