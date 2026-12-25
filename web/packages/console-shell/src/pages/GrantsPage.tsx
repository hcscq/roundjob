import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AutoComplete,
  Button,
  Form,
  Input,
  Modal,
  Popconfirm,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { TAG_NO_MARGIN, formatDateTime, validateJSONObjectText } from '../utils';
import type { PluginManifestResponse, UserGrantRecord } from '../types';

const { Text } = Typography;

export const GrantsPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const canWrite = Boolean(manifest.capabilities['grant:write']);
  const [grants, setGrants] = useState<UserGrantRecord[]>([]);
  const [loading, setLoading] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<UserGrantRecord | null>(null);
  const [saving, setSaving] = useState(false);
  const [form] = Form.useForm();

  const defaultProvider = manifest.auth?.id || 'local';

  const pluginOptions = useMemo(() => {
    const opts = [{ label: '* (全部插件)', value: '*' }];
    for (const p of manifest.plugins || []) {
      opts.push({ label: `${p.id} (${p.name})`, value: p.id });
    }
    return opts;
  }, [manifest.plugins]);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await requestJSON<{ items: UserGrantRecord[] }>('/api/grants');
      setGrants(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const openCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({
      provider: defaultProvider,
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
      provider: g.provider || defaultProvider,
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
    setSaving(true);
    try {
      const vals = await form.validateFields();
      const bounds = vals.paramBoundsText?.trim() ? JSON.parse(vals.paramBoundsText) : {};
      const payload = {
        provider: vals.provider || defaultProvider,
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
    } finally {
      setSaving(false);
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
      <Space wrap>
        {canWrite && (
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新增动态授权
          </Button>
        )}
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
          刷新
        </Button>
      </Space>

      <Table<UserGrantRecord>
        rowKey="id"
        loading={loading}
        dataSource={grants}
        scroll={{ x: 'max-content' }}
        pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条` }}
        columns={[
          { title: 'ID', dataIndex: 'id', width: 65 },
          {
            title: '主体',
            render: (_, r) => (
              <Tag color="blue" style={TAG_NO_MARGIN}>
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
            width: 240,
            render: (acts?: string[]) => (
              <Space wrap size={[4, 4]}>
                {(acts || []).map((a) => (
                  <Tag key={a} style={TAG_NO_MARGIN}>
                    {a}
                  </Tag>
                ))}
              </Space>
            ),
          },
          {
            title: 'ParamBounds',
            dataIndex: 'paramBoundsJson',
            width: 220,
            render: (pb: unknown) => {
              const text = JSON.stringify(pb || {});
              return (
                <Tooltip title={text}>
                  <Text code ellipsis style={{ maxWidth: 200, display: 'inline-block' }}>
                    {text}
                  </Text>
                </Tooltip>
              );
            },
          },
          {
            title: '过期时间',
            dataIndex: 'expiresAt',
            width: 175,
            render: (v?: string) => {
              if (!v) return <Text type="secondary">永久</Text>;
              const expired = Number.isFinite(Date.parse(v)) && Date.parse(v) < Date.now();
              return (
                <Space size={4}>
                  <span>{formatDateTime(v)}</span>
                  {expired ? (
                    <Tag color="red" style={TAG_NO_MARGIN}>
                      已过期
                    </Tag>
                  ) : null}
                </Space>
              );
            },
          },
          {
            title: '备注',
            dataIndex: 'note',
            ellipsis: true,
            width: 160,
            render: (v?: string) => v || <Text type="secondary">-</Text>,
          },
          {
            title: '启用',
            dataIndex: 'enabled',
            width: 75,
            render: (v: boolean) => (
              <Tag color={v ? 'green' : 'red'} style={TAG_NO_MARGIN}>
                {v ? '是' : '否'}
              </Tag>
            ),
          },
          {
            title: '操作',
            width: 140,
            fixed: 'right',
            render: (_, r) =>
              canWrite ? (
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
              ) : (
                '-'
              ),
          },
        ]}
      />

      <Modal
        width={640}
        open={modalOpen}
        title={editing ? `编辑授权 #${editing.id}` : '新增动态授权'}
        confirmLoading={saving}
        onCancel={() => setModalOpen(false)}
        onOk={() => void save()}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Space style={{ display: 'flex' }} size="middle">
            <Form.Item name="provider" label="Provider" rules={[{ required: true }]} style={{ width: 140 }}>
              <Input placeholder={defaultProvider} />
            </Form.Item>
            <Form.Item name="subject" label="Subject / 用户名" rules={[{ required: true }]} style={{ flex: 1 }}>
              <Input placeholder="alice" />
            </Form.Item>
          </Space>
          <Space style={{ display: 'flex' }} size="middle">
            <Form.Item name="pluginId" label="PluginID" style={{ flex: 1 }}>
              <AutoComplete options={pluginOptions} placeholder="*" />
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
          <Form.Item
            name="paramBoundsText"
            label="ParamBounds JSON"
            rules={[{ validator: validateJSONObjectText }]}
          >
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
