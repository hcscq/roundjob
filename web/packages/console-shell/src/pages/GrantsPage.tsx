import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AutoComplete,
  Button,
  Col,
  DatePicker,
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
  Tooltip,
  Typography,
  message,
} from 'antd';
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { dayjs, type Dayjs } from '../dayjs';
import { TAG_NO_MARGIN, formatDateTime, formatJSONText, validateJSONObjectText } from '../utils';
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
      expiresAt: g.expiresAt && dayjs(g.expiresAt).isValid() ? dayjs(g.expiresAt) : null,
      note: g.note || '',
    });
    setModalOpen(true);
  };

  const save = async () => {
    setSaving(true);
    try {
      const vals = await form.validateFields();
      const bounds = vals.paramBoundsText?.trim() ? JSON.parse(vals.paramBoundsText) : {};
      const expVal = vals.expiresAt as Dayjs | null | undefined;
      const payload = {
        provider: vals.provider || defaultProvider,
        subject: vals.subject,
        pluginId: vals.pluginId || '*',
        appPattern: vals.appPattern || '*',
        jobPattern: vals.jobPattern || '*',
        actions: vals.actions || [],
        paramBoundsJson: bounds,
        enabled: Boolean(vals.enabled),
        expiresAt: expVal && dayjs.isDayjs(expVal) && expVal.isValid() ? expVal.toISOString() : null,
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
        width={700}
        open={modalOpen}
        maskClosable={false}
        title={editing ? `编辑授权 #${editing.id}` : '新增动态授权'}
        confirmLoading={saving}
        onCancel={() => setModalOpen(false)}
        onOk={() => void save()}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Row gutter={12}>
            <Col xs={24} sm={8}>
              <Form.Item name="provider" label="Provider" rules={[{ required: true }]}>
                <Input placeholder={defaultProvider} />
              </Form.Item>
            </Col>
            <Col xs={24} sm={16}>
              <Form.Item name="subject" label="Subject / 用户名" rules={[{ required: true }]}>
                <Input placeholder="alice" />
              </Form.Item>
            </Col>
          </Row>
          <Row gutter={12}>
            <Col xs={24} sm={8}>
              <Form.Item name="pluginId" label="PluginID">
                <AutoComplete options={pluginOptions} placeholder="*" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="appPattern" label="App Pattern">
                <Input placeholder="*" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="jobPattern" label="Job Pattern">
                <Input placeholder="*" />
              </Form.Item>
            </Col>
          </Row>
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
            label={
              <Space size={8}>
                <span>ParamBounds JSON</span>
                <Button
                  size="small"
                  type="link"
                  style={{ padding: 0, height: 'auto' }}
                  onClick={() => {
                    const { formatted, ok } = formatJSONText(String(form.getFieldValue('paramBoundsText') || ''));
                    if (ok) form.setFieldValue('paramBoundsText', formatted);
                    else message.warning('当前 ParamBounds 不是合法 JSON');
                  }}
                >
                  格式化
                </Button>
                <Button
                  size="small"
                  type="link"
                  style={{ padding: 0, height: 'auto' }}
                  onClick={() =>
                    form.setFieldValue(
                      'paramBoundsText',
                      JSON.stringify({ allowedValues: { region: ['ap', 'us'] }, maxTimeWindowDays: 7 }, null, 2),
                    )
                  }
                >
                  填入示例模板
                </Button>
              </Space>
            }
            rules={[{ validator: validateJSONObjectText }]}
          >
            <Input.TextArea
              rows={4}
              style={{ fontFamily: 'monospace' }}
              placeholder='{"allowedValues":{"region":["ap","us"]},"maxTimeWindowDays":7}'
            />
          </Form.Item>
          <Row gutter={12}>
            <Col xs={24} sm={16}>
              <Form.Item name="expiresAt" label="过期时间（可选，RFC3339 传参）">
                <DatePicker
                  showTime
                  allowClear
                  format="YYYY-MM-DD HH:mm:ss"
                  style={{ width: '100%' }}
                  placeholder="留空表示永久有效"
                  presets={[
                    { label: '24小时后', value: () => dayjs().add(24, 'hour') },
                    { label: '7天后', value: () => dayjs().add(7, 'day').endOf('day') },
                    { label: '30天后', value: () => dayjs().add(30, 'day').endOf('day') },
                    { label: '90天后', value: () => dayjs().add(90, 'day').endOf('day') },
                  ]}
                />
              </Form.Item>
            </Col>
            <Col xs={24} sm={8}>
              <Form.Item name="enabled" label="启用" valuePropName="checked">
                <Switch checkedChildren="启用" unCheckedChildren="停用" />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item name="note" label="备注" style={{ marginBottom: 0 }}>
            <Input />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  );
};
