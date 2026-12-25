import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Button,
  Col,
  Drawer,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Table,
  Tag,
  Typography,
  message,
} from 'antd';
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { TAG_NO_MARGIN, formatUnixTime } from '../utils';
import type { AppRecord, PluginManifestResponse, TargetInstance } from '../types';

const { Text } = Typography;

export const AppsPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const [apps, setApps] = useState<AppRecord[]>([]);
  const [loading, setLoading] = useState(false);
  const [searchText, setSearchText] = useState('');
  const [executorFilter, setExecutorFilter] = useState('');

  const [editing, setEditing] = useState<AppRecord | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [saving, setSaving] = useState(false);

  const [instApp, setInstApp] = useState<string | null>(null);
  const [instances, setInstances] = useState<TargetInstance[]>([]);
  const [instLoading, setInstLoading] = useState(false);
  const [form] = Form.useForm();
  const watchAddressType = Form.useWatch('addressType', form);

  const canWrite = Boolean(manifest.capabilities['job:write']);
  const execOptions = (manifest.executors || []).map((e) => ({ label: e.type, value: e.type }));
  if (execOptions.length === 0) {
    execOptions.push({ label: 'xxl', value: 'xxl' });
  }

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await requestJSON<{ items: AppRecord[] }>('/api/apps');
      setApps(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const filteredApps = useMemo(() => {
    const q = searchText.trim().toLowerCase();
    return apps.filter((a) => {
      if (executorFilter && (a.executorType || 'xxl') !== executorFilter) return false;
      if (q) {
        const matchApp = (a.appName || '').toLowerCase().includes(q);
        const matchTitle = (a.title || '').toLowerCase().includes(q);
        if (!matchApp && !matchTitle) return false;
      }
      return true;
    });
  }, [apps, searchText, executorFilter]);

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
    setSaving(true);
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
    } finally {
      setSaving(false);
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
    setInstLoading(true);
    try {
      const res = await requestJSON<{ items: TargetInstance[] }>(`/api/apps/${encodeURIComponent(appName)}/instances`);
      setInstances(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
      setInstances([]);
    } finally {
      setInstLoading(false);
    }
  };

  const hasFilter = Boolean(searchText.trim() || executorFilter);

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space wrap>
        {canWrite && (
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新建执行器
          </Button>
        )}
        <Input
          allowClear
          style={{ width: 220 }}
          placeholder="搜索 AppName / 名称"
          value={searchText}
          onChange={(e) => setSearchText(e.target.value)}
        />
        <Select
          allowClear
          style={{ width: 160 }}
          placeholder="执行器类型"
          value={executorFilter || undefined}
          options={execOptions}
          onChange={(v) => setExecutorFilter(v || '')}
        />
        {hasFilter ? (
          <Button
            onClick={() => {
              setSearchText('');
              setExecutorFilter('');
            }}
          >
            重置
          </Button>
        ) : null}
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
          刷新
        </Button>
      </Space>

      <Table<AppRecord>
        rowKey="appName"
        loading={loading}
        dataSource={filteredApps}
        scroll={{ x: 'max-content' }}
        pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 条` }}
        columns={[
          { title: 'AppName', dataIndex: 'appName', render: (v: string) => <Text strong>{v}</Text> },
          { title: '名称', dataIndex: 'title' },
          {
            title: '执行器类型',
            dataIndex: 'executorType',
            width: 120,
            render: (v: string) => (
              <Tag color="blue" style={TAG_NO_MARGIN}>
                {v || 'xxl'}
              </Tag>
            ),
          },
          {
            title: '注册方式',
            dataIndex: 'addressType',
            width: 110,
            render: (v: number) =>
              v === 1 ? (
                <Tag color="orange" style={TAG_NO_MARGIN}>
                  手动录入
                </Tag>
              ) : (
                <Tag color="green" style={TAG_NO_MARGIN}>
                  自动注册
                </Tag>
              ),
          },
          {
            title: '地址列表',
            dataIndex: 'addressList',
            ellipsis: true,
            render: (v: string) => (v ? <code>{v}</code> : <Text type="secondary">-</Text>),
          },
          { title: '排序', dataIndex: 'sortOrder', width: 70 },
          {
            title: '操作',
            width: 210,
            fixed: 'right',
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
                    <Popconfirm title={`确认删除执行器 ${rec.appName}？`} onConfirm={() => void handleDelete(rec.appName)}>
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
        width={580}
        open={modalOpen}
        maskClosable={false}
        title={editing ? `编辑执行器: ${editing.appName}` : '新建执行器'}
        confirmLoading={saving}
        onCancel={() => setModalOpen(false)}
        onOk={() => void handleSave()}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Row gutter={12}>
            <Col xs={24} sm={12}>
              <Form.Item name="appName" label="AppName" rules={[{ required: true, message: '请输入 AppName' }]}>
                <Input disabled={Boolean(editing)} placeholder="billing-service" />
              </Form.Item>
            </Col>
            <Col xs={24} sm={12}>
              <Form.Item name="title" label="名称" rules={[{ required: true, message: '请输入执行器名称' }]}>
                <Input placeholder="计费执行器" />
              </Form.Item>
            </Col>
          </Row>
          <Row gutter={12}>
            <Col xs={24} sm={10}>
              <Form.Item name="executorType" label="默认执行器类型" rules={[{ required: true }]}>
                <Select options={execOptions} />
              </Form.Item>
            </Col>
            <Col xs={16} sm={9}>
              <Form.Item name="addressType" label="注册方式" rules={[{ required: true }]}>
                <Select
                  options={[
                    { label: '0 - 自动注册 (Redis / WSAgent)', value: 0 },
                    { label: '1 - 手动地址列表', value: 1 },
                  ]}
                />
              </Form.Item>
            </Col>
            <Col xs={8} sm={5}>
              <Form.Item name="sortOrder" label="排序">
                <InputNumber style={{ width: '100%' }} />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item
            name="addressList"
            label="手动地址列表 (逗号分隔)"
            extra={watchAddressType === 1 ? '手动模式下必填，多个地址以英文逗号分隔' : '自动注册模式下由节点心跳自动上报，无需手填'}
            rules={
              watchAddressType === 1
                ? [{ required: true, message: '手动注册模式请填写至少一个执行器地址' }]
                : []
            }
          >
            <Input.TextArea
              rows={2}
              disabled={watchAddressType !== 1}
              placeholder="http://10.0.0.1:9999/,http://10.0.0.2:9999/"
            />
          </Form.Item>
        </Form>
      </Modal>

      <Drawer
        title={instApp ? `在线实例: ${instApp}` : '在线实例'}
        width={640}
        open={Boolean(instApp)}
        onClose={() => setInstApp(null)}
        extra={
          instApp ? (
            <Button size="small" icon={<ReloadOutlined />} loading={instLoading} onClick={() => void viewInstances(instApp)}>
              刷新
            </Button>
          ) : null
        }
      >
        <Table<TargetInstance>
          rowKey="address"
          size="small"
          loading={instLoading}
          pagination={false}
          scroll={{ x: 'max-content' }}
          dataSource={instances}
          columns={[
            { title: '目标地址 / NodeID', dataIndex: 'address', render: (v: string) => <code>{v}</code> },
            {
              title: '模式',
              dataIndex: 'static',
              width: 80,
              render: (s: boolean) =>
                s ? (
                  <Tag style={TAG_NO_MARGIN}>静态</Tag>
                ) : (
                  <Tag color="green" style={TAG_NO_MARGIN}>
                    动态
                  </Tag>
                ),
            },
            { title: 'TTL (s)', dataIndex: 'ttlSeconds', width: 85 },
            {
              title: '最近心跳',
              dataIndex: 'lastUnix',
              width: 160,
              render: (u: number) => formatUnixTime(u),
            },
            {
              title: 'Labels',
              dataIndex: 'labels',
              render: (lbls?: Record<string, string>) =>
                lbls && Object.keys(lbls).length > 0 ? (
                  <Space wrap size={[4, 4]}>
                    {Object.entries(lbls).map(([k, v]) => (
                      <Tag key={k} style={TAG_NO_MARGIN}>
                        {k}={v}
                      </Tag>
                    ))}
                  </Space>
                ) : (
                  '-'
                ),
            },
          ]}
        />
      </Drawer>
    </Space>
  );
};
