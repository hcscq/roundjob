import React, { useEffect, useState } from 'react';
import {
  Button,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
  message,
} from 'antd';
import { PlayCircleOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { SchemaForm } from '../components/SchemaForm';
import type { AppRecord, JobLogRecord, JobRecord, PluginManifestResponse, TriggerSpecResponse } from '../types';

const { Text } = Typography;

export const JobsPage: React.FC<{
  manifest: PluginManifestResponse;
  onTriggered?: (log: JobLogRecord) => void;
}> = ({ manifest, onTriggered }) => {
  const [jobs, setJobs] = useState<JobRecord[]>([]);
  const [apps, setApps] = useState<AppRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [appFilter, setAppFilter] = useState('');
  const [loading, setLoading] = useState(false);

  const [editOpen, setEditOpen] = useState(false);
  const [editing, setEditing] = useState<JobRecord | null>(null);
  const [form] = Form.useForm();
  const [nextTimes, setNextTimes] = useState<string[]>([]);

  const [triggerOpen, setTriggerOpen] = useState(false);
  const [triggerSpec, setTriggerSpec] = useState<TriggerSpecResponse | null>(null);
  const [triggerParam, setTriggerParam] = useState('');
  const [triggering, setTriggering] = useState(false);

  const canWrite = Boolean(manifest.capabilities['job:write']);
  const canTrigger = Boolean(manifest.capabilities['job:trigger']);
  const execOptions = (manifest.executors || []).map((e) => ({ label: e.type, value: e.type }));

  const load = async (targetPage = page, targetApp = appFilter) => {
    setLoading(true);
    try {
      const q = new URLSearchParams({ page: String(targetPage), pageSize: '20' });
      if (targetApp) q.set('app', targetApp);
      const [jr, ar] = await Promise.all([
        requestJSON<{ items: JobRecord[]; total: number }>(`/api/jobs?${q.toString()}`),
        requestJSON<{ items: AppRecord[] }>('/api/apps'),
      ]);
      setJobs(jr.items || []);
      setTotal(jr.total || 0);
      setApps(ar.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load(page, appFilter);
  }, [page, appFilter]);

  const openCreate = () => {
    setEditing(null);
    setNextTimes([]);
    form.resetFields();
    form.setFieldsValue({
      appName: apps[0]?.appName || '',
      executorType: apps[0]?.executorType || execOptions[0]?.value || 'xxl',
      cron: '0 0/5 * * * ?',
      routeStrategy: 'APP_ROUND',
      blockStrategy: 'SERIAL_EXECUTION',
      glueType: 'BEAN',
      misfireStrategy: 'DO_NOTHING',
      executorTimeout: 60,
      failRetryCount: 0,
      enabled: false,
      paramsSchemaText: '{}',
      policyJsonText: '{}',
    });
    setEditOpen(true);
  };

  const openEdit = (j: JobRecord) => {
    setEditing(j);
    setNextTimes([]);
    form.setFieldsValue({
      ...j,
      paramsSchemaText: j.paramsSchema ? JSON.stringify(j.paramsSchema, null, 2) : '{}',
      policyJsonText: j.policyJson ? JSON.stringify(j.policyJson, null, 2) : '{}',
    });
    setEditOpen(true);
  };

  const previewCron = async () => {
    const expr = form.getFieldValue('cron') as string;
    if (!expr) return;
    try {
      const res = await requestJSON<{ next: string[] }>(`/api/cron/next?expr=${encodeURIComponent(expr)}&n=5`);
      setNextTimes(res.next || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const handleSave = async () => {
    try {
      const vals = await form.validateFields();
      const paramsSchema = vals.paramsSchemaText?.trim() ? JSON.parse(vals.paramsSchemaText) : {};
      const policyJson = vals.policyJsonText?.trim() ? JSON.parse(vals.policyJsonText) : {};
      const payload = { ...vals, paramsSchema, policyJson };
      delete payload.paramsSchemaText;
      delete payload.policyJsonText;

      if (editing) {
        await requestJSON(`/api/jobs/${editing.id}`, { method: 'PUT', body: payload });
        message.success('任务已更新');
      } else {
        await requestJSON('/api/jobs', { method: 'POST', body: payload });
        message.success('任务已创建');
      }
      setEditOpen(false);
      await load();
    } catch (err) {
      if (err && typeof err === 'object' && 'errorFields' in err) return;
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const toggleEnable = async (j: JobRecord, nextEnabled: boolean) => {
    try {
      await requestJSON(`/api/jobs/${j.id}/${nextEnabled ? 'enable' : 'disable'}`, { method: 'POST', body: {} });
      await load();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const handleDelete = async (id: number) => {
    try {
      await requestJSON(`/api/jobs/${id}`, { method: 'DELETE' });
      message.success('任务已删除');
      await load();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const openTriggerModal = async (j: JobRecord) => {
    try {
      const spec = await requestJSON<TriggerSpecResponse>(`/api/jobs/${j.id}/trigger-spec`);
      setTriggerSpec(spec);
      setTriggerParam(spec.defaultParam || (spec.paramsSchema?.fields?.length ? '{}' : ''));
      setTriggerOpen(true);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const executeTrigger = async () => {
    if (!triggerSpec) return;
    setTriggering(true);
    try {
      const log = await requestJSON<JobLogRecord>(`/api/jobs/${triggerSpec.jobId}/trigger`, {
        method: 'POST',
        body: { executorParam: triggerParam },
      });
      message.success(`任务已触发，LogID=${log.id}`);
      setTriggerOpen(false);
      onTriggered?.(log);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setTriggering(false);
    }
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Space wrap>
        {canWrite && (
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            新建任务
          </Button>
        )}
        <Select
          allowClear
          style={{ width: 200 }}
          placeholder="按 AppName 过滤"
          value={appFilter || undefined}
          options={apps.map((a) => ({ label: a.appName, value: a.appName }))}
          onChange={(v) => {
            setPage(1);
            setAppFilter(v || '');
          }}
        />
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
          刷新
        </Button>
      </Space>

      <Table
        rowKey="id"
        loading={loading}
        dataSource={jobs}
        pagination={{
          current: page,
          pageSize: 20,
          total,
          onChange: (p) => setPage(p),
        }}
        columns={[
          { title: 'ID', dataIndex: 'id', width: 65 },
          { title: 'AppName', dataIndex: 'appName' },
          {
            title: '类型',
            dataIndex: 'executorType',
            width: 90,
            render: (v: string) => <Tag color="blue">{v || 'xxl'}</Tag>,
          },
          { title: '任务描述', dataIndex: 'jobDesc' },
          { title: 'Cron', dataIndex: 'cron', render: (c: string) => <code>{c}</code> },
          { title: 'Handler', dataIndex: 'executorHandler', render: (h: string) => <code>{h}</code> },
          { title: '路由策略', dataIndex: 'routeStrategy', width: 115 },
          {
            title: '状态',
            dataIndex: 'enabled',
            width: 85,
            render: (en: boolean, rec) =>
              canWrite ? (
                <Switch checked={en} size="small" onChange={(v) => void toggleEnable(rec, v)} />
              ) : (
                <Tag color={en ? 'green' : 'default'}>{en ? '启用' : '停用'}</Tag>
              ),
          },
          {
            title: '操作',
            width: 220,
            render: (_, rec) => (
              <Space size="small">
                {canTrigger && (
                  <Button
                    size="small"
                    type="primary"
                    ghost
                    icon={<PlayCircleOutlined />}
                    onClick={() => void openTriggerModal(rec)}
                  >
                    触发
                  </Button>
                )}
                {canWrite && (
                  <>
                    <Button size="small" onClick={() => openEdit(rec)}>
                      编辑
                    </Button>
                    <Popconfirm title="确认删除该任务？" onConfirm={() => void handleDelete(rec.id)}>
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
        width={680}
        open={editOpen}
        title={editing ? `编辑任务 #${editing.id}` : '新建调度任务'}
        onCancel={() => setEditOpen(false)}
        onOk={() => void handleSave()}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Space style={{ display: 'flex' }} size="middle">
            <Form.Item name="appName" label="AppName" rules={[{ required: true }]} style={{ flex: 1 }}>
              <Select
                options={apps.map((a) => ({ label: `${a.appName} (${a.executorType || 'xxl'})`, value: a.appName }))}
                onChange={(val) => {
                  const found = apps.find((a) => a.appName === val);
                  if (found && !editing) {
                    form.setFieldValue('executorType', found.executorType || 'xxl');
                  }
                }}
              />
            </Form.Item>
            <Form.Item name="executorType" label="执行器类型" style={{ width: 160 }}>
              <Select options={execOptions} />
            </Form.Item>
          </Space>
          <Form.Item name="jobDesc" label="任务描述" rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Space style={{ display: 'flex', alignItems: 'flex-end' }} size="middle">
            <Form.Item name="cron" label="Cron (Quartz 含秒)" rules={[{ required: true }]} style={{ flex: 1 }}>
              <Input />
            </Form.Item>
            <Form.Item label=" ">
              <Button onClick={() => void previewCron()}>预览触发</Button>
            </Form.Item>
          </Space>
          {nextTimes.length > 0 && (
            <div style={{ marginBottom: 12 }}>
              <Text type="secondary">接下来触发: {nextTimes.join(' | ')}</Text>
            </div>
          )}
          <Space style={{ display: 'flex' }} size="middle">
            <Form.Item name="executorHandler" label="Handler" rules={[{ required: true }]} style={{ flex: 1 }}>
              <Input placeholder="echo / sleep / demoJobHandler" />
            </Form.Item>
            <Form.Item name="routeStrategy" label="路由策略" style={{ width: 160 }}>
              <Select
                options={[
                  { label: 'APP_ROUND', value: 'APP_ROUND' },
                  { label: 'JOB_ROUND', value: 'JOB_ROUND' },
                  { label: 'RANDOM', value: 'RANDOM' },
                  { label: 'FAILOVER', value: 'FAILOVER' },
                ]}
              />
            </Form.Item>
            <Form.Item name="executorTimeout" label="超时(秒)" style={{ width: 110 }}>
              <InputNumber min={0} style={{ width: '100%' }} />
            </Form.Item>
          </Space>
          <Form.Item name="executorParam" label="默认任务参数">
            <Input.TextArea rows={2} style={{ fontFamily: 'monospace' }} />
          </Form.Item>
          <Space style={{ display: 'flex' }} size="middle">
            <Form.Item name="policyJsonText" label="Policy JSON" style={{ flex: 1 }}>
              <Input.TextArea rows={2} placeholder='{"maxConcurrency":1}' style={{ fontFamily: 'monospace' }} />
            </Form.Item>
            <Form.Item name="paramsSchemaText" label="Params Schema JSON" style={{ flex: 1 }}>
              <Input.TextArea rows={2} placeholder="{}" style={{ fontFamily: 'monospace' }} />
            </Form.Item>
          </Space>
          <Form.Item name="enabled" label="启用调度" valuePropName="checked">
            <Switch />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        width={620}
        open={triggerOpen}
        title={triggerSpec ? `触发任务 #${triggerSpec.jobId} (${triggerSpec.executorHandler})` : '触发任务'}
        onCancel={() => setTriggerOpen(false)}
        okText="立即触发"
        okButtonProps={{ loading: triggering, disabled: Boolean(triggerSpec && !triggerSpec.canTrigger) }}
        onOk={() => void executeTrigger()}
        destroyOnClose
      >
        {triggerSpec && (
          <SchemaForm
            schema={triggerSpec.paramsSchema}
            bounds={triggerSpec.paramBounds}
            supportsParams={triggerSpec.capabilities?.supportsParams ?? true}
            supportsDryRun={triggerSpec.capabilities?.supportsDryRun ?? true}
            value={triggerParam}
            onChange={setTriggerParam}
          />
        )}
      </Modal>
    </Space>
  );
};
