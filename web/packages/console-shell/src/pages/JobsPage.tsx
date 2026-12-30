import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AutoComplete,
  Button,
  Col,
  Collapse,
  Form,
  Input,
  InputNumber,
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
import { PlayCircleOutlined, PlusOutlined, ReloadOutlined, LineChartOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { JobTrendDrawer } from '../components/JobTrendDrawer';
import { SchemaForm } from '../components/SchemaForm';
import { TAG_NO_MARGIN, formatDateTime, formatJSONText, validateJSONObjectText } from '../utils';
import type {
  AppRecord,
  JobLogRecord,
  JobRecord,
  ParamSchema,
  PluginManifestResponse,
  TaskDescriptor,
  TriggerSpecResponse,
} from '../types';

const { Text } = Typography;

const CRON_PRESETS = [
  { label: '每5分钟', expr: '0 0/5 * * * ?' },
  { label: '每小时', expr: '0 0 * * * ?' },
  { label: '每天0点', expr: '0 0 0 * * ?' },
];

function isNonEmptyObject(obj?: object | null): boolean {
  return Boolean(obj && typeof obj === 'object' && Object.keys(obj).length > 0);
}

export const JobsPage: React.FC<{
  manifest: PluginManifestResponse;
  onTriggered?: (log: JobLogRecord) => void;
  onNavigate?: (path: string) => void;
}> = ({ manifest, onTriggered, onNavigate }) => {
  const [jobs, setJobs] = useState<JobRecord[]>([]);
  const [apps, setApps] = useState<AppRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [appFilter, setAppFilter] = useState('');
  const [loading, setLoading] = useState(false);
  const [togglingId, setTogglingId] = useState<number | null>(null);

  const [editOpen, setEditOpen] = useState(false);
  const [editing, setEditing] = useState<JobRecord | null>(null);
  const [saving, setSaving] = useState(false);
  const [advancedKeys, setAdvancedKeys] = useState<string[]>([]);
  const [form] = Form.useForm();
  const [nextTimes, setNextTimes] = useState<string[]>([]);
  const watchExecType = Form.useWatch('executorType', form);
  const watchHandler = Form.useWatch('executorHandler', form);
  const watchParamsSchemaText = Form.useWatch('paramsSchemaText', form);

  const [triggerOpen, setTriggerOpen] = useState(false);
  const [triggerSpec, setTriggerSpec] = useState<TriggerSpecResponse | null>(null);
  const [triggerParam, setTriggerParam] = useState('');
  const [triggering, setTriggering] = useState(false);
  const [trendJob, setTrendJob] = useState<JobRecord | null>(null);

  const canWrite = Boolean(manifest.capabilities['job:write']);
  const canTrigger = Boolean(manifest.capabilities['job:trigger']);
  const execOptions = (manifest.executors || []).map((e) => ({ label: e.type, value: e.type }));

  const load = useCallback(
    async (targetPage = page, targetPageSize = pageSize, targetApp = appFilter) => {
      setLoading(true);
      try {
        const q = new URLSearchParams({ page: String(targetPage), pageSize: String(targetPageSize) });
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
    },
    [page, pageSize, appFilter],
  );

  useEffect(() => {
    void load(page, pageSize, appFilter);
  }, [load, page, pageSize, appFilter]);

  const matchingCatalog = useMemo(() => {
    const all = manifest.catalog || [];
    if (!watchExecType) return all;
    const matched = all.filter((c) => c.executorType === watchExecType);
    return matched.length > 0 ? matched : all;
  }, [manifest.catalog, watchExecType]);

  const handlerOptions = useMemo(
    () =>
      matchingCatalog.map((c: TaskDescriptor) => ({
        value: c.handler,
        label: (
          <div style={{ display: 'flex', flexDirection: 'column' }}>
            <Space size={6}>
              <code>{c.handler}</code>
              {c.displayName ? <Text type="secondary">{c.displayName}</Text> : null}
            </Space>
            {c.description ? (
              <Text type="secondary" ellipsis style={{ fontSize: 12 }}>
                {c.description}
              </Text>
            ) : null}
          </div>
        ),
      })),
    [matchingCatalog],
  );

  const handleSelectCatalogHandler = (handlerName: string) => {
    const found = (manifest.catalog || []).find(
      (c) => c.handler === handlerName && (!watchExecType || c.executorType === watchExecType),
    );
    if (!found) return;
    const curDesc = String(form.getFieldValue('jobDesc') || '').trim();
    if (!curDesc && found.displayName) {
      form.setFieldValue('jobDesc', found.displayName);
    }
    const curTimeout = form.getFieldValue('executorTimeout');
    if ((curTimeout === undefined || curTimeout === 60) && found.capabilities?.defaultTimeoutSec) {
      form.setFieldValue('executorTimeout', found.capabilities.defaultTimeoutSec);
    }
  };

  const matchedCatalogDescriptor = useMemo(() => {
    const handlerName = String(watchHandler || '').trim();
    if (!handlerName) return undefined;
    return (manifest.catalog || []).find(
      (c) => c.handler === handlerName && (!watchExecType || c.executorType === watchExecType),
    );
  }, [manifest.catalog, watchExecType, watchHandler]);

  const { effectiveFormSchema, hasCustomSchema } = useMemo(() => {
    const raw = String(watchParamsSchemaText || '').trim();
    if (raw && raw !== '{}') {
      try {
        const parsed = JSON.parse(raw);
        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed) && Object.keys(parsed).length > 0) {
          return {
            effectiveFormSchema: parsed as ParamSchema,
            hasCustomSchema: true,
          };
        }
      } catch {
        return {
          effectiveFormSchema: matchedCatalogDescriptor?.paramsSchema,
          hasCustomSchema: true,
        };
      }
    }
    return {
      effectiveFormSchema: matchedCatalogDescriptor?.paramsSchema,
      hasCustomSchema: false,
    };
  }, [watchParamsSchemaText, matchedCatalogDescriptor]);

  const openCreate = () => {
    setEditing(null);
    setNextTimes([]);
    setAdvancedKeys([]);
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
    setAdvancedKeys(isNonEmptyObject(j.policyJson) || isNonEmptyObject(j.paramsSchema) ? ['advanced'] : []);
    form.setFieldsValue({
      ...j,
      paramsSchemaText: j.paramsSchema ? JSON.stringify(j.paramsSchema, null, 2) : '{}',
      policyJsonText: j.policyJson ? JSON.stringify(j.policyJson, null, 2) : '{}',
    });
    setEditOpen(true);
  };

  const formatFieldJSON = (fieldName: 'policyJsonText' | 'paramsSchemaText') => {
    const raw = String(form.getFieldValue(fieldName) || '');
    const { formatted, ok } = formatJSONText(raw);
    if (!ok) {
      message.warning('当前内容不是合法 JSON，请检查语法后再格式化');
      return;
    }
    form.setFieldValue(fieldName, formatted);
  };

  const applyPolicyPreset = (patch: Record<string, unknown>) => {
    const raw = String(form.getFieldValue('policyJsonText') || '').trim();
    let base: Record<string, unknown> = {};
    if (raw) {
      try {
        const parsed = JSON.parse(raw);
        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
          base = parsed as Record<string, unknown>;
        }
      } catch {
        base = {};
      }
    }
    form.setFieldValue('policyJsonText', JSON.stringify({ ...base, ...patch }, null, 2));
  };

  const previewCron = async (overrideExpr?: string) => {
    const expr = overrideExpr ?? (form.getFieldValue('cron') as string);
    if (!expr) return;
    try {
      const res = await requestJSON<{ next: string[] }>(`/api/cron/next?expr=${encodeURIComponent(expr)}&n=5`);
      setNextTimes(res.next || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  const handleSave = async () => {
    setSaving(true);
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
    } finally {
      setSaving(false);
    }
  };

  const toggleEnable = async (j: JobRecord, nextEnabled: boolean) => {
    setTogglingId(j.id);
    try {
      await requestJSON(`/api/jobs/${j.id}/${nextEnabled ? 'enable' : 'disable'}`, { method: 'POST', body: {} });
      message.success(`任务 #${j.id} ${nextEnabled ? '已启用' : '已停用'}`);
      await load();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setTogglingId(null);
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
          showSearch
          style={{ width: 200 }}
          popupMatchSelectWidth={false}
          dropdownStyle={{ minWidth: 220, maxWidth: 360 }}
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

      <Table<JobRecord>
        rowKey="id"
        size="middle"
        className="rj-single-line-table"
        loading={loading}
        dataSource={jobs}
        scroll={{ x: 1100 }}
        pagination={{
          current: page,
          pageSize,
          total,
          showSizeChanger: true,
          showTotal: (t) => `共 ${t} 条`,
          onChange: (p, ps) => {
            setPage(p);
            setPageSize(ps);
          },
        }}
        columns={[
          { title: 'ID', dataIndex: 'id', width: 56 },
          {
            title: '状态',
            dataIndex: 'enabled',
            width: 66,
            render: (en: boolean, rec) =>
              canWrite ? (
                <Switch
                  checked={en}
                  size="small"
                  loading={togglingId === rec.id}
                  onChange={(v) => void toggleEnable(rec, v)}
                />
              ) : (
                <Tag color={en ? 'green' : 'default'} style={TAG_NO_MARGIN}>
                  {en ? '启用' : '停用'}
                </Tag>
              ),
          },
          {
            title: 'AppName',
            dataIndex: 'appName',
            width: 138,
            ellipsis: { showTitle: false },
            render: (v: string) => (
              <Tooltip title={v}>
                <Text ellipsis style={{ maxWidth: '100%', display: 'block' }}>
                  {v}
                </Text>
              </Tooltip>
            ),
          },
          {
            title: '类型',
            dataIndex: 'executorType',
            width: 74,
            render: (v: string) => (
              <Tag color="blue" style={TAG_NO_MARGIN}>
                {v || 'xxl'}
              </Tag>
            ),
          },
          {
            title: '任务描述',
            dataIndex: 'jobDesc',
            ellipsis: { showTitle: false },
            render: (v: string) => (
              <Tooltip title={v}>
                <Text ellipsis style={{ maxWidth: '100%', display: 'block' }}>
                  {v || '-'}
                </Text>
              </Tooltip>
            ),
          },
          {
            title: 'Cron',
            dataIndex: 'cron',
            width: 128,
            ellipsis: { showTitle: false },
            render: (c: string) => (
              <Tooltip title={c}>
                <code style={{ fontSize: 12, whiteSpace: 'nowrap' }}>{c}</code>
              </Tooltip>
            ),
          },
          {
            title: 'Handler',
            dataIndex: 'executorHandler',
            ellipsis: { showTitle: false },
            render: (h: string) => (
              <Tooltip title={h}>
                <Text code ellipsis style={{ maxWidth: '100%', display: 'block', fontSize: 12 }}>
                  {h}
                </Text>
              </Tooltip>
            ),
          },
          {
            title: '路由策略',
            dataIndex: 'routeStrategy',
            width: 96,
            ellipsis: { showTitle: false },
            render: (v: string) => (
              <Tooltip title={v}>
                <Text ellipsis style={{ maxWidth: '100%', display: 'block', fontSize: 12 }}>
                  {v}
                </Text>
              </Tooltip>
            ),
          },
          {
            title: '操作',
            width: 264,
            fixed: 'right',
            render: (_, rec) => (
              <Space size={4} wrap={false}>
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
                <Button
                  size="small"
                  icon={<LineChartOutlined />}
                  onClick={() => setTrendJob(rec)}
                >
                  趋势
                </Button>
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
        width={760}
        open={editOpen}
        maskClosable={false}
        title={editing ? `编辑任务 #${editing.id}` : '新建调度任务'}
        confirmLoading={saving}
        onCancel={() => setEditOpen(false)}
        onOk={() => void handleSave()}
        destroyOnClose
      >
        <Form form={form} layout="vertical">
          <Row gutter={12}>
            <Col xs={24} sm={15}>
              <Form.Item name="appName" label="AppName" rules={[{ required: true }]}>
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
            </Col>
            <Col xs={24} sm={9}>
              <Form.Item name="executorType" label="执行器类型">
                <Select options={execOptions} />
              </Form.Item>
            </Col>
          </Row>

          <Form.Item name="jobDesc" label="任务描述" rules={[{ required: true }]}>
            <Input placeholder="例如：每日数据汇总任务" />
          </Form.Item>

          <Row gutter={12} align="bottom">
            <Col xs={17} sm={19}>
              <Form.Item name="cron" label="Cron (Quartz 含秒)" rules={[{ required: true }]} style={{ marginBottom: 8 }}>
                <Input />
              </Form.Item>
            </Col>
            <Col xs={7} sm={5}>
              <Form.Item label=" " style={{ marginBottom: 8 }}>
                <Button block onClick={() => void previewCron()}>
                  预览触发
                </Button>
              </Form.Item>
            </Col>
          </Row>

          <Space size={6} wrap style={{ marginBottom: 12 }}>
            <Text type="secondary" style={{ fontSize: 12 }}>
              常用预设:
            </Text>
            {CRON_PRESETS.map((p) => (
              <Tag
                key={p.expr}
                style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }}
                onClick={() => {
                  form.setFieldValue('cron', p.expr);
                  void previewCron(p.expr);
                }}
              >
                {p.label}
              </Tag>
            ))}
          </Space>
          {nextTimes.length > 0 && (
            <div
              style={{
                marginBottom: 12,
                padding: '6px 10px',
                background: '#f8fafc',
                border: '1px solid #e2e8f0',
                borderRadius: 6,
              }}
            >
              <Text type="secondary" style={{ fontSize: 12 }}>
                接下来触发: {nextTimes.map((t) => formatDateTime(t)).join(' | ')}
              </Text>
            </div>
          )}

          <Row gutter={12}>
            <Col xs={24} sm={12}>
              <Form.Item name="executorHandler" label="Handler" rules={[{ required: true }]}>
                <AutoComplete
                  options={handlerOptions}
                  filterOption={(inputValue, option) =>
                    String(option?.value || '')
                      .toLowerCase()
                      .includes(inputValue.toLowerCase())
                  }
                  onSelect={handleSelectCatalogHandler}
                  placeholder="输入或从任务契约目录选择 Handler"
                />
              </Form.Item>
            </Col>
            <Col xs={12} sm={6}>
              <Form.Item name="routeStrategy" label="路由策略">
                <Select
                  options={[
                    { label: 'APP_ROUND', value: 'APP_ROUND' },
                    { label: 'JOB_ROUND', value: 'JOB_ROUND' },
                    { label: 'RANDOM', value: 'RANDOM' },
                    { label: 'FAILOVER', value: 'FAILOVER' },
                  ]}
                />
              </Form.Item>
            </Col>
            <Col xs={12} sm={6}>
              <Form.Item name="executorTimeout" label="超时(秒)">
                <InputNumber min={0} style={{ width: '100%' }} />
              </Form.Item>
            </Col>
          </Row>

          <Form.Item
            name="executorParam"
            label={
              <Space size={8} wrap>
                <span>默认任务参数</span>
                {matchedCatalogDescriptor ? (
                  <Tag color={hasCustomSchema ? 'gold' : 'blue'} style={TAG_NO_MARGIN}>
                    {hasCustomSchema ? '自定义 Schema 快照' : '已继承目录契约'}
                  </Tag>
                ) : null}
              </Space>
            }
            rules={[
              {
                validator: async (_rule, raw?: string) => {
                  if (effectiveFormSchema?.fields?.length && raw && raw.trim()) {
                    await validateJSONObjectText(_rule, raw);
                  }
                },
              },
            ]}
          >
            <SchemaForm
              schema={effectiveFormSchema}
              supportsParams={matchedCatalogDescriptor?.capabilities?.supportsParams ?? true}
              supportsDryRun={matchedCatalogDescriptor?.capabilities?.supportsDryRun ?? true}
              applyDefaultsOnMount={false}
            />
          </Form.Item>

          <Collapse
            size="small"
            style={{ marginBottom: 16 }}
            activeKey={advancedKeys}
            onChange={(keys) => setAdvancedKeys(Array.isArray(keys) ? keys.map(String) : [String(keys)])}
            items={[
              {
                key: 'advanced',
                label: '高级配置：调度策略与参数契约 (Policy / Params Schema)',
                children: (
                  <>
                    <Form.Item
                      name="policyJsonText"
                      label={
                        <Space size={8}>
                          <span>Policy JSON</span>
                          <Button size="small" type="link" style={{ padding: 0, height: 'auto' }} onClick={() => formatFieldJSON('policyJsonText')}>
                            格式化
                          </Button>
                        </Space>
                      }
                      extra={
                        <Space size={6} wrap style={{ marginTop: 4 }}>
                          <Text type="secondary" style={{ fontSize: 12 }}>
                            支持字段: maxConcurrency / pinnedNodeId / requiredNodeTags / pluginPolicy · 预设:
                          </Text>
                          <Tag style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }} onClick={() => applyPolicyPreset({ maxConcurrency: 1 })}>
                            单并发
                          </Tag>
                          <Tag style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }} onClick={() => applyPolicyPreset({ pinnedNodeId: 'node-id' })}>
                            固定节点
                          </Tag>
                          <Tag style={{ ...TAG_NO_MARGIN, cursor: 'pointer' }} onClick={() => applyPolicyPreset({ requiredNodeTags: ['tag'] })}>
                            按标签路由
                          </Tag>
                        </Space>
                      }
                      rules={[{ validator: validateJSONObjectText }]}
                    >
                      <Input.TextArea rows={3} placeholder='{"maxConcurrency":1,"pinnedNodeId":"node-id"}' style={{ fontFamily: 'monospace' }} />
                    </Form.Item>
                    <Form.Item
                      name="paramsSchemaText"
                      style={{ marginBottom: 0 }}
                      label={
                        <Space size={8} wrap>
                          <span>Params Schema JSON</span>
                          <Button size="small" type="link" style={{ padding: 0, height: 'auto' }} onClick={() => formatFieldJSON('paramsSchemaText')}>
                            格式化
                          </Button>
                          {matchedCatalogDescriptor && hasCustomSchema ? (
                            <Button
                              size="small"
                              type="link"
                              style={{ padding: 0, height: 'auto' }}
                              onClick={() => form.setFieldValue('paramsSchemaText', '{}')}
                            >
                              重置为目录默认 {'{}'}
                            </Button>
                          ) : null}
                        </Space>
                      }
                      extra={
                        matchedCatalogDescriptor ? (
                          <Text type="secondary" style={{ fontSize: 12 }}>
                            {hasCustomSchema
                              ? '当前任务配置了自定义 Schema 快照，会覆盖插件目录默认定义；清空为 {} 可自动继承目录更新。'
                              : '当前为 {}，自动继承插件目录契约（插件升级后自动同步最新表单与下拉选项）。'}
                          </Text>
                        ) : undefined
                      }
                      rules={[{ validator: validateJSONObjectText }]}
                    >
                      <Input.TextArea rows={5} placeholder="{}" style={{ fontFamily: 'monospace' }} />
                    </Form.Item>
                  </>
                ),
              },
            ]}
          />

          <Form.Item name="enabled" label="启用调度" valuePropName="checked" style={{ marginBottom: 0 }}>
            <Switch checkedChildren="启用（自动调度）" unCheckedChildren="停用（仅手动触发）" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        width={680}
        open={triggerOpen}
        maskClosable={false}
        title={triggerSpec ? `触发任务 #${triggerSpec.jobId} (${triggerSpec.executorHandler})` : '触发任务'}
        onCancel={() => setTriggerOpen(false)}
        okText="立即触发"
        okButtonProps={{ loading: triggering, disabled: Boolean(triggerSpec && !triggerSpec.canTrigger) }}
        onOk={() => void executeTrigger()}
        destroyOnClose
      >
        {triggerSpec && (
          <Space direction="vertical" style={{ width: '100%' }} size="middle">
            <div
              style={{
                padding: '8px 12px',
                background: '#f8fafc',
                border: '1px solid #e2e8f0',
                borderRadius: 6,
                display: 'flex',
                flexWrap: 'wrap',
                gap: 8,
                alignItems: 'center',
              }}
            >
              <Text type="secondary" style={{ fontSize: 12 }}>
                AppName: <strong>{triggerSpec.appName}</strong>
              </Text>
              <Tag color="blue" style={TAG_NO_MARGIN}>
                {triggerSpec.executorType || 'xxl'}
              </Tag>
              <Text type="secondary" style={{ fontSize: 12 }}>
                Handler: <code>{triggerSpec.executorHandler}</code>
              </Text>
            </div>
            <SchemaForm
              schema={triggerSpec.paramsSchema}
              bounds={triggerSpec.paramBounds}
              supportsParams={triggerSpec.capabilities?.supportsParams ?? true}
              supportsDryRun={triggerSpec.capabilities?.supportsDryRun ?? true}
              value={triggerParam}
              onChange={setTriggerParam}
            />
          </Space>
        )}
      </Modal>

      <JobTrendDrawer
        job={trendJob}
        open={Boolean(trendJob)}
        onClose={() => setTrendJob(null)}
        onOpenLogs={(jobId, startTime, endTime) => {
          setTrendJob(null);
          const q = new URLSearchParams({ jobId: String(jobId) });
          if (startTime) q.set('startTime', startTime);
          if (endTime) q.set('endTime', endTime);
          onNavigate?.(`/logs?${q.toString()}`);
        }}
      />
    </Space>
  );
};
