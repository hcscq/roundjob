import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Alert,
  AutoComplete,
  Button,
  Col,
  Input,
  InputNumber,
  Row,
  Segmented,
  Select,
  Space,
  Switch,
  Tag,
  Typography,
} from 'antd';
import { requestJSON } from '../api';
import { TAG_NO_MARGIN, formatJSONText } from '../utils';
import type { FieldOption, FieldSchema, ParamBounds, ParamSchema } from '../types';

const { Text } = Typography;

export interface SchemaFormProps {
  schema?: ParamSchema;
  bounds?: ParamBounds;
  supportsParams?: boolean;
  supportsDryRun?: boolean;
  value?: string;
  onChange?: (nextJSON: string) => void;
  applyDefaultsOnMount?: boolean;
}

interface ParsedObjectState {
  kind: 'empty' | 'object' | 'invalid';
  obj: Record<string, unknown>;
}

interface RemoteOptionsState {
  loading: boolean;
  error?: string;
  items: FieldOption[];
}

function parseObjectState(raw?: string): ParsedObjectState {
  if (!raw || !raw.trim()) {
    return { kind: 'empty', obj: {} };
  }
  try {
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return { kind: 'object', obj: parsed as Record<string, unknown> };
    }
  } catch {
    // non-JSON or malformed JSON string
  }
  return { kind: 'invalid', obj: {} };
}

function isEmptyRaw(v: unknown): boolean {
  if (v === undefined || v === null) return true;
  if (typeof v === 'string') return v.trim() === '';
  if (Array.isArray(v)) return v.length === 0;
  return false;
}

function isSafeOptionsEndpoint(ep?: string): ep is string {
  if (!ep || typeof ep !== 'string') return false;
  if (ep.trim() !== ep || /[\s\u0000-\u001F\u007F\\]/.test(ep)) return false;
  if (!ep.startsWith('/api/') || ep.startsWith('//')) return false;
  if (ep.includes('://') || ep.includes('..')) return false;
  return true;
}

function readFieldValue(obj: Record<string, unknown>, f: FieldSchema): unknown {
  if (!isEmptyRaw(obj[f.key])) {
    return obj[f.key];
  }
  for (const al of f.aliases || []) {
    if (!isEmptyRaw(obj[al])) {
      return obj[al];
    }
  }
  if (Object.prototype.hasOwnProperty.call(obj, f.key)) {
    return obj[f.key];
  }
  return undefined;
}

function hasDefinedKeyOrAlias(obj: Record<string, unknown>, f: FieldSchema): boolean {
  if (Object.prototype.hasOwnProperty.call(obj, f.key) && obj[f.key] !== undefined) {
    return true;
  }
  for (const al of f.aliases || []) {
    if (Object.prototype.hasOwnProperty.call(obj, al) && obj[al] !== undefined) {
      return true;
    }
  }
  return false;
}

function normalizeListValue(val: unknown): string[] {
  if (Array.isArray(val)) {
    return val.map((item) => String(item ?? '').trim()).filter(Boolean);
  }
  if (typeof val === 'string') {
    return val
      .split(/[,，;\r\n]+/)
      .map((s) => s.trim())
      .filter(Boolean);
  }
  return [];
}

function serializeObject(obj: Record<string, unknown>): string {
  return Object.keys(obj).length === 0 ? '' : JSON.stringify(obj);
}

function isFullWidthField(f: FieldSchema): boolean {
  if (
    f.type === 'string_list' ||
    f.type === 'enum_list' ||
    f.type === 'json' ||
    f.sensitive ||
    Boolean(f.optionsEndpoint)
  ) {
    return true;
  }
  return (f.description || '').length > 36;
}

function filterSelectOption(input: string, option?: { label?: unknown; value?: unknown }): boolean {
  const q = input.trim().toLowerCase();
  if (!q) return true;
  const label = String(option?.label ?? '').toLowerCase();
  const val = String(option?.value ?? '').toLowerCase();
  return label.includes(q) || val.includes(q);
}

export const SchemaForm: React.FC<SchemaFormProps> = ({
  schema,
  bounds,
  supportsParams = true,
  supportsDryRun = true,
  value = '',
  onChange,
  applyDefaultsOnMount = true,
}) => {
  const fields = schema?.fields || [];
  const parsedState = useMemo(() => parseObjectState(value), [value]);
  const isInvalidJSON = parsedState.kind === 'invalid';

  const [rawMode, setRawMode] = useState(() => fields.length === 0 || isInvalidJSON);
  const [obj, setObj] = useState<Record<string, unknown>>(() => parsedState.obj);
  const [remoteOptions, setRemoteOptions] = useState<Record<string, RemoteOptionsState>>({});
  const prevFieldsLenRef = useRef(fields.length);

  useEffect(() => {
    if (isInvalidJSON || fields.length === 0) {
      setRawMode(true);
    } else if (prevFieldsLenRef.current === 0 && fields.length > 0) {
      setRawMode(false);
    }
    prevFieldsLenRef.current = fields.length;
  }, [fields.length, isInvalidJSON]);

  const endpoints = useMemo(() => {
    const uniq: string[] = [];
    for (const f of fields) {
      if (isSafeOptionsEndpoint(f.optionsEndpoint) && !uniq.includes(f.optionsEndpoint)) {
        uniq.push(f.optionsEndpoint);
      }
    }
    return uniq;
  }, [fields]);
  const endpointsKey = endpoints.join('|');

  useEffect(() => {
    if (endpoints.length === 0) {
      return;
    }
    const controller = new AbortController();
    setRemoteOptions((prev) => {
      const next = { ...prev };
      for (const ep of endpoints) {
        next[ep] = {
          loading: true,
          items: prev[ep]?.items || [],
        };
      }
      return next;
    });

    void Promise.all(
      endpoints.map(async (ep) => {
        try {
          const res = await requestJSON<{ items?: FieldOption[] } | FieldOption[]>(ep, {
            signal: controller.signal,
          });
          if (controller.signal.aborted) return;
          const rawItems = Array.isArray(res) ? res : Array.isArray(res?.items) ? res.items : [];
          const items: FieldOption[] = rawItems
            .filter((item) => item && typeof item.value === 'string' && item.value.trim() !== '')
            .map((item) => ({
              label: typeof item.label === 'string' && item.label.trim() ? item.label : item.value,
              value: item.value,
              disabled: Boolean(item.disabled),
              group: item.group,
              description: item.description,
            }));
          setRemoteOptions((prev) => ({
            ...prev,
            [ep]: { loading: false, items },
          }));
        } catch (err) {
          if (controller.signal.aborted) return;
          setRemoteOptions((prev) => ({
            ...prev,
            [ep]: {
              loading: false,
              error: err instanceof Error ? err.message : String(err),
              items: prev[ep]?.items || [],
            },
          }));
        }
      }),
    );

    return () => {
      controller.abort();
    };
  }, [endpointsKey]);

  const schemaDefaultsKey = useMemo(
    () => JSON.stringify(fields.map((f) => [f.key, f.default, f.aliases || []])),
    [fields],
  );
  const boolConstraintsKey = useMemo(
    () => JSON.stringify(bounds?.boolConstraints || {}),
    [bounds?.boolConstraints],
  );

  useEffect(() => {
    if (rawMode || fields.length === 0 || isInvalidJSON) {
      setObj(parsedState.obj);
      return;
    }
    const next = { ...parsedState.obj };
    let changed = false;
    if (applyDefaultsOnMount) {
      for (const f of fields) {
        if (!hasDefinedKeyOrAlias(next, f) && f.default !== undefined) {
          next[f.key] = f.default;
          changed = true;
        }
      }
    }
    if (bounds?.boolConstraints) {
      for (const [k, bVal] of Object.entries(bounds.boolConstraints)) {
        if (next[k] !== bVal) {
          next[k] = bVal;
          changed = true;
        }
      }
    }
    setObj(next);
    if (changed && onChange) {
      const serialized = serializeObject(next);
      if (serialized !== value) {
        onChange(serialized);
      }
    }
  }, [
    value,
    rawMode,
    fields.length,
    isInvalidJSON,
    parsedState,
    applyDefaultsOnMount,
    schemaDefaultsKey,
    boolConstraintsKey,
    onChange,
  ]);

  const extraKeys = useMemo(() => {
    if (fields.length === 0 || isInvalidJSON) return [];
    const known = new Set<string>();
    for (const f of fields) {
      known.add(f.key);
      for (const al of f.aliases || []) {
        known.add(al);
      }
    }
    if (supportsDryRun) {
      known.add('dry_run');
    }
    return Object.keys(obj).filter((k) => !known.has(k));
  }, [fields, isInvalidJSON, obj, supportsDryRun]);

  if (!supportsParams && (!supportsDryRun || bounds?.boolConstraints?.dry_run === undefined)) {
    const hasLegacyParam = Boolean(value && value.trim() && value.trim() !== '{}');
    if (!hasLegacyParam) {
      return (
        <Alert
          type="info"
          showIcon
          message="该任务不接受自定义参数，将按默认配置触发。"
        />
      );
    }
    return (
      <Space direction="vertical" style={{ width: '100%' }} size="small">
        <Alert
          type="warning"
          showIcon
          message="该任务声明不接受自定义参数，但当前保留了历史参数文本；建议清空后再保存。"
          action={
            <Button size="small" onClick={() => onChange?.('')}>
              清空参数
            </Button>
          }
        />
        <Input.TextArea
          rows={4}
          value={value}
          onChange={(e) => onChange?.(e.target.value)}
          style={{ fontFamily: 'monospace' }}
        />
      </Space>
    );
  }

  const updateField = (f: FieldSchema, v: unknown) => {
    const next = { ...obj };
    for (const al of f.aliases || []) {
      delete next[al];
    }
    if (v === undefined || v === null || v === '' || (Array.isArray(v) && v.length === 0)) {
      delete next[f.key];
    } else {
      next[f.key] = v;
    }
    setObj(next);
    onChange?.(serializeObject(next));
  };

  const clearExtraKeys = () => {
    if (extraKeys.length === 0) return;
    const next = { ...obj };
    for (const k of extraKeys) {
      delete next[k];
    }
    setObj(next);
    onChange?.(serializeObject(next));
  };

  const renderFieldControl = (f: FieldSchema) => {
    const curVal = readFieldValue(obj, f);
    const allowedByGrant = bounds?.allowedValues?.[f.key];
    const numLimit = bounds?.numericLimits?.[f.key];
    const lockedBool = bounds?.boolConstraints?.[f.key];
    const lookbackCap =
      f.timeWindowRole === 'lookback_days' && bounds?.maxTimeWindowDays
        ? bounds.maxTimeWindowDays
        : undefined;
    const remoteState = isSafeOptionsEndpoint(f.optionsEndpoint)
      ? remoteOptions[f.optionsEndpoint]
      : undefined;

    if (allowedByGrant && allowedByGrant.length > 0) {
      const isMulti = f.type === 'string_list' || f.type === 'enum_list';
      const normalized = isMulti
        ? normalizeListValue(curVal)
        : !isEmptyRaw(curVal)
          ? String(curVal)
          : undefined;
      const labelByValue = new Map((remoteState?.items || []).map((item) => [item.value, item.label]));
      return (
        <Select
          mode={isMulti ? 'multiple' : undefined}
          showSearch
          allowClear={false}
          loading={remoteState?.loading}
          filterOption={filterSelectOption}
          placeholder={`请选择授权范围 (${allowedByGrant.join(', ')})`}
          value={normalized}
          options={allowedByGrant.map((v) => ({ label: labelByValue.get(v) || v, value: v }))}
          onChange={(v) => updateField(f, v)}
        />
      );
    }

    if (remoteState !== undefined) {
      const baseOptions = remoteState.items.map((item) => ({
        label: item.label,
        value: item.value,
        disabled: item.disabled,
        title: item.description || item.label,
      }));
      const knownValues = new Set(baseOptions.map((item) => item.value));

      if (f.type === 'string_list' || f.type === 'enum_list') {
        const listVal = normalizeListValue(curVal);
        const mergedOptions = [...baseOptions];
        for (const item of listVal) {
          if (!knownValues.has(item)) {
            knownValues.add(item);
            mergedOptions.push({ label: item, value: item, disabled: false, title: item });
          }
        }
        const allowTags =
          f.type !== 'enum_list' && (Boolean(f.allowCustom) || Boolean(remoteState.error));
        return (
          <Space direction="vertical" style={{ width: '100%' }} size={4}>
            <Select
              mode={allowTags ? 'tags' : 'multiple'}
              tokenSeparators={allowTags ? [',', '，'] : undefined}
              showSearch
              allowClear={!f.required}
              loading={remoteState.loading}
              filterOption={filterSelectOption}
              placeholder={allowTags ? '搜索选择或输入后按回车添加，支持多项' : '请搜索选择多项'}
              value={listVal}
              options={mergedOptions}
              onChange={(v) => updateField(f, v)}
            />
            {remoteState.error ? (
              <Text type="warning" style={{ fontSize: 12 }}>
                动态选项加载失败（{remoteState.error}），当前已降级为手动输入
              </Text>
            ) : null}
          </Space>
        );
      }

      const strVal = !isEmptyRaw(curVal) ? String(curVal) : '';
      const mergedOptions = [...baseOptions];
      if (strVal && !knownValues.has(strVal)) {
        mergedOptions.push({ label: strVal, value: strVal, disabled: false, title: strVal });
      }
      if (f.type === 'string' && (Boolean(f.allowCustom) || Boolean(remoteState.error))) {
        return (
          <Space direction="vertical" style={{ width: '100%' }} size={4}>
            <AutoComplete
              allowClear
              style={{ width: '100%' }}
              options={mergedOptions}
              filterOption={filterSelectOption}
              placeholder="搜索选择或直接输入"
              value={strVal}
              onChange={(v) => updateField(f, v)}
            />
            {remoteState.error ? (
              <Text type="warning" style={{ fontSize: 12 }}>
                动态选项加载失败（{remoteState.error}），当前可直接手填
              </Text>
            ) : null}
          </Space>
        );
      }
      return (
        <Select
          showSearch
          allowClear={!f.required}
          loading={remoteState.loading}
          filterOption={filterSelectOption}
          placeholder="请搜索选择"
          value={strVal || undefined}
          options={mergedOptions}
          onChange={(v) => updateField(f, v)}
        />
      );
    }

    switch (f.type) {
      case 'bool': {
        const checked =
          lockedBool !== undefined
            ? Boolean(lockedBool)
            : curVal !== undefined
              ? Boolean(curVal)
              : Boolean(f.default);
        return (
          <Switch
            checked={checked}
            disabled={lockedBool !== undefined}
            onChange={(nextChecked) => updateField(f, nextChecked)}
          />
        );
      }

      case 'int':
      case 'number': {
        const minVals = [f.min, numLimit?.min].filter((n): n is number => typeof n === 'number');
        const maxVals = [f.max, numLimit?.max, lookbackCap].filter(
          (n): n is number => typeof n === 'number',
        );
        const effMin = minVals.length > 0 ? Math.max(...minVals) : undefined;
        const effMax = maxVals.length > 0 ? Math.min(...maxVals) : undefined;
        const numVal =
          typeof curVal === 'number'
            ? curVal
            : typeof curVal === 'string' && curVal.trim() !== '' && Number.isFinite(Number(curVal))
              ? Number(curVal)
              : undefined;
        return (
          <InputNumber
            style={{ width: '100%' }}
            precision={f.type === 'int' ? 0 : undefined}
            min={effMin}
            max={effMax}
            value={numVal}
            onChange={(val) => updateField(f, val)}
          />
        );
      }

      case 'enum':
      case 'enum_list': {
        const listVal = f.type === 'enum_list' ? normalizeListValue(curVal) : undefined;
        const singleVal =
          f.type === 'enum' && !isEmptyRaw(curVal) ? String(curVal) : undefined;
        return (
          <Select
            mode={f.type === 'enum_list' ? 'multiple' : undefined}
            allowClear={!f.required}
            options={(f.enum || []).map((v) => ({ label: v, value: v }))}
            value={f.type === 'enum_list' ? listVal : singleVal}
            onChange={(v) => updateField(f, v)}
          />
        );
      }

      case 'string_list':
        return (
          <Select
            mode="tags"
            tokenSeparators={[',', '，']}
            placeholder="输入后按回车或英文逗号添加，支持多项"
            value={normalizeListValue(curVal)}
            onChange={(v) => updateField(f, v)}
          />
        );

      case 'json':
        return (
          <Input.TextArea
            rows={3}
            style={{ fontFamily: 'monospace' }}
            value={
              typeof curVal === 'string'
                ? curVal
                : curVal !== undefined
                  ? JSON.stringify(curVal, null, 2)
                  : ''
            }
            onChange={(e) => {
              const raw = e.target.value;
              try {
                updateField(f, raw.trim() ? JSON.parse(raw) : undefined);
              } catch {
                updateField(f, raw);
              }
            }}
          />
        );

      default:
        return f.sensitive ? (
          <Input.Password
            value={curVal !== undefined && curVal !== null ? String(curVal) : ''}
            onChange={(e) => updateField(f, e.target.value)}
          />
        ) : (
          <Input
            placeholder={f.type === 'date' ? 'YYYY-MM-DD' : f.type === 'datetime' ? 'RFC3339' : ''}
            value={curVal !== undefined && curVal !== null ? String(curVal) : ''}
            onChange={(e) => updateField(f, e.target.value)}
          />
        );
    }
  };

  const boundedSummary: string[] = [];
  if (bounds?.allowedValues) {
    for (const [k, vals] of Object.entries(bounds.allowedValues)) {
      boundedSummary.push(`${k} ∈ [${vals.join(', ')}]`);
    }
  }
  if (bounds?.maxTimeWindowDays) {
    boundedSummary.push(`maxDays ≤ ${bounds.maxTimeWindowDays}`);
  }

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="small">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
        <Segmented
          size="small"
          value={rawMode ? 'raw' : 'form'}
          options={[
            { label: '表单模式', value: 'form', disabled: fields.length === 0 || isInvalidJSON },
            { label: 'JSON 原文', value: 'raw' },
          ]}
          onChange={(v) => setRawMode(v === 'raw')}
        />
        {rawMode ? (
          <Button
            size="small"
            onClick={() => {
              const { formatted, ok } = formatJSONText(value);
              if (ok) onChange?.(formatted === '{}' ? '' : formatted);
            }}
          >
            格式化 JSON
          </Button>
        ) : null}
      </div>

      {rawMode || fields.length === 0 ? (
        <Space direction="vertical" style={{ width: '100%' }}>
          {isInvalidJSON && fields.length > 0 ? (
            <Alert
              type="warning"
              showIcon
              message="当前参数不是合法 JSON 对象，已保留原文并锁定在 JSON 原文模式；请修正语法后再切回表单。"
            />
          ) : null}
          {boundedSummary.length > 0 && (
            <Alert
              type="warning"
              showIcon
              message={`当前账号受授权边界限制：${boundedSummary.join('；')}`}
            />
          )}
          <Input.TextArea
            rows={6}
            value={value}
            onChange={(e) => onChange?.(e.target.value)}
            placeholder='{"region":"ap","days":3}'
            style={{ fontFamily: 'monospace' }}
          />
        </Space>
      ) : (
        <Space direction="vertical" style={{ width: '100%' }}>
          {bounds && (
            <Alert
              type="warning"
              showIcon
              message="当前操作处于细粒度 ParamBounds 权限边界约束下，下拉选项与数值上限已同步收紧。"
            />
          )}
          {extraKeys.length > 0 && (
            <Alert
              type={schema?.additionalAllowed ? 'info' : 'warning'}
              showIcon
              message={
                schema?.additionalAllowed
                  ? `检测到当前 Schema 未声明的附加字段：${extraKeys.join(', ')}（保存时将原样透传保留）`
                  : `检测到当前 Schema 未声明的字段：${extraKeys.join(', ')}（若启用了严格 Schema 校验可能无法保存）`
              }
              action={
                <Space size={6}>
                  <Button size="small" onClick={() => setRawMode(true)}>
                    切到 JSON 原文
                  </Button>
                  <Button size="small" danger={!schema?.additionalAllowed} onClick={clearExtraKeys}>
                    清理多余字段
                  </Button>
                </Space>
              }
            />
          )}
          <Row gutter={12}>
            {fields.map((f) => {
              const isExplicitReq =
                f.required ||
                Boolean(bounds?.allowedValues?.[f.key]?.length) ||
                Boolean(bounds?.requireExplicitKeys?.includes(f.key));
              const fullWidth = isFullWidthField(f);
              return (
                <Col key={f.key} xs={24} sm={fullWidth ? 24 : 12}>
                  <div style={{ marginBottom: 12 }}>
                    <div
                      style={{
                        marginBottom: 6,
                        display: 'flex',
                        alignItems: 'center',
                        flexWrap: 'wrap',
                        gap: 6,
                        fontSize: 13,
                      }}
                    >
                      {isExplicitReq ? <span style={{ color: '#ff4d4f' }}>*</span> : null}
                      <span>{f.label || f.key}</span>
                      <Tag style={TAG_NO_MARGIN}>{f.type}</Tag>
                      {f.sensitive && (
                        <Tag color="volcano" style={TAG_NO_MARGIN}>
                          sensitive
                        </Tag>
                      )}
                      {bounds?.allowedValues?.[f.key] && (
                        <Tag color="blue" style={TAG_NO_MARGIN}>
                          bounded
                        </Tag>
                      )}
                      {f.timeWindowRole === 'lookback_days' && bounds?.maxTimeWindowDays && (
                        <Tag color="blue" style={TAG_NO_MARGIN}>
                          ≤ {bounds.maxTimeWindowDays}d
                        </Tag>
                      )}
                    </div>
                    <div>{renderFieldControl(f)}</div>
                    {f.description ? (
                      <div style={{ marginTop: 4, fontSize: 12, color: 'rgba(0, 0, 0, 0.45)' }}>
                        {f.description}
                      </div>
                    ) : null}
                  </div>
                </Col>
              );
            })}
          </Row>
        </Space>
      )}
    </Space>
  );
};
