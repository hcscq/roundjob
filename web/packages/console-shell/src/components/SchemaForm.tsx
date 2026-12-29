import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Alert,
  AutoComplete,
  Button,
  Col,
  DatePicker,
  Input,
  InputNumber,
  Row,
  Segmented,
  Select,
  Space,
  Switch,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import { requestJSON } from '../api';
import {
  dayjs,
  type Dayjs,
  parseStrictDate,
  parseStrictDateRange,
  parseStrictDateTime,
  resolveDateFormat,
  toRFC3339Local,
} from '../dayjs';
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

const FIELD_TYPE_LABELS: Record<string, string> = {
  string: '文本',
  int: '整数',
  number: '数值',
  bool: '开关',
  enum: '单选',
  enum_list: '多选',
  string_list: '列表',
  date: '日期',
  month: '月份',
  datetime: '日期时间',
  date_list: '多选日期',
  date_range: '日期区间',
  json: 'JSON',
};

const TYPE_PILL_STYLE: React.CSSProperties = {
  display: 'inline-block',
  fontSize: 11,
  lineHeight: '18px',
  padding: '0 6px',
  borderRadius: 4,
  background: '#f1f5f9',
  color: '#64748b',
  fontWeight: 400,
};

function isFullWidthField(f: FieldSchema): boolean {
  if (
    f.type === 'string_list' ||
    f.type === 'enum_list' ||
    f.type === 'date_list' ||
    f.type === 'json' ||
    f.sensitive ||
    Boolean(f.optionsEndpoint)
  ) {
    return true;
  }
  return (f.description || '').length > 36;
}

function buildPairedDateHelp(
  startField: FieldSchema,
  endField: FieldSchema,
  wireFormat: string,
): string {
  const rawDesc = (startField.description || endField.description || '').trim();
  const keyHint = `${startField.key} / ${endField.key}`;
  if (
    !rawDesc ||
    rawDesc === `格式 ${wireFormat}` ||
    rawDesc === `格式 ${wireFormat}；需配合结束日期使用` ||
    rawDesc === `格式 ${wireFormat}；需配合开始日期使用`
  ) {
    return `字段 ${keyHint}，格式 ${wireFormat}`;
  }
  if (rawDesc.includes(wireFormat)) {
    return `${rawDesc}（字段 ${keyHint}）`;
  }
  return `${rawDesc}（字段 ${keyHint}，格式 ${wireFormat}）`;
}

function buildFieldHelp(
  f: FieldSchema,
  dateMeta: ReturnType<typeof resolveDateFormat> | null,
): string | null {
  const desc = (f.description || '').trim();
  if (!dateMeta) {
    return desc || null;
  }
  const formatSuffix =
    f.type === 'date_list' ? `格式 ${dateMeta.wireFormat} 数组` : `格式 ${dateMeta.wireFormat}`;
  if (!desc) {
    return formatSuffix;
  }
  if (
    desc.includes(dateMeta.wireFormat) ||
    (dateMeta.itemFormat && desc.includes(dateMeta.itemFormat))
  ) {
    return desc;
  }
  return `${desc}（${formatSuffix}）`;
}

type DateRangePreset = { label: string; value: () => [Dayjs, Dayjs] };

function buildDateRangePresets(maxDays?: number): DateRangePreset[] {
  const all: DateRangePreset[] = [
    {
      label: '今天',
      value: () => {
        const t = dayjs().startOf('day');
        return [t, t];
      },
    },
    {
      label: '昨天',
      value: () => {
        const y = dayjs().startOf('day').subtract(1, 'day');
        return [y, y];
      },
    },
    {
      label: '近3天',
      value: () => {
        const t = dayjs().startOf('day');
        return [t.subtract(2, 'day'), t];
      },
    },
    {
      label: '近7天',
      value: () => {
        const t = dayjs().startOf('day');
        return [t.subtract(6, 'day'), t];
      },
    },
    {
      label: '近30天',
      value: () => {
        const t = dayjs().startOf('day');
        return [t.subtract(29, 'day'), t];
      },
    },
    {
      label: '本月',
      value: () => {
        const t = dayjs().startOf('day');
        return [t.startOf('month'), t];
      },
    },
    {
      label: '上月',
      value: () => {
        const prev = dayjs().startOf('day').subtract(1, 'month');
        return [prev.startOf('month'), prev.endOf('month').startOf('day')];
      },
    },
  ];
  if (!maxDays || maxDays <= 0) return all;
  return all.filter((p) => {
    const [s, e] = p.value();
    return e.diff(s, 'day') + 1 <= maxDays;
  });
}

function makeMaxWindowDisabledDate(maxDays?: number) {
  if (!maxDays || maxDays <= 0) return undefined;
  return (current: Dayjs, info: { from?: Dayjs }) => {
    if (!info?.from) return false;
    return Math.abs(current.startOf('day').diff(info.from.startOf('day'), 'day')) >= maxDays;
  };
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

  const pairedDateWindow = useMemo(() => {
    const startField = fields.find(
      (f) =>
        f.timeWindowRole === 'start' &&
        f.type === 'date' &&
        !f.optionsEndpoint &&
        !f.sensitive &&
        !(bounds?.allowedValues?.[f.key]?.length),
    );
    const endField = fields.find(
      (f) =>
        f.timeWindowRole === 'end' &&
        f.type === 'date' &&
        !f.optionsEndpoint &&
        !f.sensitive &&
        !(bounds?.allowedValues?.[f.key]?.length),
    );
    if (!startField || !endField || startField.key === endField.key) {
      return null;
    }
    const fmtStart = resolveDateFormat(startField).wireFormat;
    const fmtEnd = resolveDateFormat(endField).wireFormat;
    if (fmtStart !== fmtEnd) {
      return null;
    }
    return { startField, endField, wireFormat: fmtStart };
  }, [fields, bounds?.allowedValues]);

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

  const updateFields = (patches: Record<string, unknown>, removeKeys: string[] = []) => {
    const next = { ...obj };
    for (const rk of removeKeys) {
      delete next[rk];
    }
    for (const [k, v] of Object.entries(patches)) {
      if (v === undefined || v === null || v === '' || (Array.isArray(v) && v.length === 0)) {
        delete next[k];
      } else {
        next[k] = v;
      }
    }
    setObj(next);
    onChange?.(serializeObject(next));
  };

  const updateField = (f: FieldSchema, v: unknown) => {
    updateFields({ [f.key]: v }, f.aliases || []);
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
          style={{ width: '100%' }}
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
              style={{ width: '100%' }}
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
          style={{ width: '100%' }}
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
            style={{ width: '100%' }}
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
            style={{ width: '100%' }}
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

      case 'date': {
        const { wireFormat } = resolveDateFormat(f);
        const parsed = parseStrictDate(curVal, wireFormat);
        const hasInvalidRaw = !isEmptyRaw(curVal) && !parsed;
        return (
          <Space direction="vertical" style={{ width: '100%' }} size={4}>
            <DatePicker
              style={{ width: '100%' }}
              format={wireFormat}
              placeholder={wireFormat}
              allowClear={!f.required}
              value={parsed}
              presets={[
                { label: '今天', value: () => dayjs().startOf('day') },
                { label: '昨天', value: () => dayjs().startOf('day').subtract(1, 'day') },
                { label: '7天前', value: () => dayjs().startOf('day').subtract(7, 'day') },
              ]}
              onChange={(d) => updateField(f, d ? d.format(wireFormat) : undefined)}
            />
            {hasInvalidRaw ? (
              <Text type="warning" style={{ fontSize: 12 }}>
                当前值 {JSON.stringify(curVal)} 不符合 {wireFormat} 格式，重新选择将自动修正
              </Text>
            ) : null}
          </Space>
        );
      }

      case 'month': {
        const { wireFormat } = resolveDateFormat(f);
        const parsed = parseStrictDate(curVal, wireFormat);
        const hasInvalidRaw = !isEmptyRaw(curVal) && !parsed;
        return (
          <Space direction="vertical" style={{ width: '100%' }} size={4}>
            <DatePicker
              picker="month"
              style={{ width: '100%' }}
              format={wireFormat}
              placeholder={wireFormat}
              allowClear={!f.required}
              value={parsed}
              presets={[
                { label: '本月', value: () => dayjs().startOf('month') },
                { label: '上月', value: () => dayjs().startOf('month').subtract(1, 'month') },
                { label: '两月前', value: () => dayjs().startOf('month').subtract(2, 'month') },
              ]}
              onChange={(d) => updateField(f, d ? d.format(wireFormat) : undefined)}
            />
            {hasInvalidRaw ? (
              <Text type="warning" style={{ fontSize: 12 }}>
                当前值 {JSON.stringify(curVal)} 不符合 {wireFormat} 格式，重新选择将自动修正
              </Text>
            ) : null}
          </Space>
        );
      }

      case 'datetime': {
        const { wireFormat, displayFormat } = resolveDateFormat(f);
        const parsed = parseStrictDateTime(curVal, wireFormat);
        const hasInvalidRaw = !isEmptyRaw(curVal) && !parsed;
        return (
          <Space direction="vertical" style={{ width: '100%' }} size={4}>
            <DatePicker
              showTime
              style={{ width: '100%' }}
              format={displayFormat}
              placeholder={displayFormat}
              allowClear={!f.required}
              value={parsed}
              onChange={(d) => {
                if (!d) {
                  updateField(f, undefined);
                  return;
                }
                updateField(f, wireFormat === 'RFC3339' ? toRFC3339Local(d) : d.format(wireFormat));
              }}
            />
            {hasInvalidRaw ? (
              <Text type="warning" style={{ fontSize: 12 }}>
                当前值 {JSON.stringify(curVal)} 不符合 {wireFormat} 格式，重新选择将自动修正
              </Text>
            ) : null}
          </Space>
        );
      }

      case 'date_list': {
        const { wireFormat } = resolveDateFormat(f);
        const rawList = normalizeListValue(curVal);
        const parsedDates: Dayjs[] = [];
        const invalidItems: string[] = [];
        for (const item of rawList) {
          const d = parseStrictDate(item, wireFormat);
          if (d) parsedDates.push(d);
          else invalidItems.push(item);
        }
        const maxDays = bounds?.maxTimeWindowDays;
        const exceedsMaxDays = Boolean(maxDays && parsedDates.length > maxDays);
        return (
          <Space direction="vertical" style={{ width: '100%' }} size={4}>
            <DatePicker
              multiple
              style={{ width: '100%' }}
              format={wireFormat}
              maxTagCount="responsive"
              placeholder={`点击选择多个日期（传递格式: ${wireFormat} 数组）`}
              allowClear={!f.required}
              value={parsedDates}
              onChange={(dates) => {
                const formatted = Array.isArray(dates)
                  ? Array.from(new Set(dates.filter(Boolean).map((d) => d.format(wireFormat))))
                  : [];
                updateField(f, formatted.length > 0 ? formatted : undefined);
              }}
            />
            {exceedsMaxDays ? (
              <Text type="danger" style={{ fontSize: 12 }}>
                当前已选 {parsedDates.length} 个日期，超过授权上限（最多 {maxDays} 天），提交将被拒绝
              </Text>
            ) : null}
            {invalidItems.length > 0 ? (
              <Text type="warning" style={{ fontSize: 12 }}>
                发现非 {wireFormat} 格式项：{invalidItems.join(', ')}（可切到 JSON 原文或重新选择）
              </Text>
            ) : null}
          </Space>
        );
      }

      case 'date_range': {
        const { wireFormat, itemFormat, sep } = resolveDateFormat(f);
        const parsedPair = parseStrictDateRange(curVal, itemFormat, sep);
        const hasInvalidRaw = !isEmptyRaw(curVal) && !parsedPair;
        const maxDays = bounds?.maxTimeWindowDays;
        return (
          <Space direction="vertical" style={{ width: '100%' }} size={4}>
            <DatePicker.RangePicker
              style={{ width: '100%' }}
              format={itemFormat}
              placeholder={['开始日期', '结束日期']}
              allowClear={!f.required}
              value={parsedPair}
              presets={buildDateRangePresets(maxDays)}
              disabledDate={makeMaxWindowDisabledDate(maxDays)}
              onChange={(dates) => {
                if (dates && dates[0] && dates[1]) {
                  updateField(f, `${dates[0].format(itemFormat)}${sep}${dates[1].format(itemFormat)}`);
                } else {
                  updateField(f, undefined);
                }
              }}
            />
            {hasInvalidRaw ? (
              <Text type="warning" style={{ fontSize: 12 }}>
                当前值 {JSON.stringify(curVal)} 不符合 {wireFormat} 格式，重新选择将自动修正
              </Text>
            ) : null}
          </Space>
        );
      }

      default:
        return f.sensitive ? (
          <Input.Password
            value={curVal !== undefined && curVal !== null ? String(curVal) : ''}
            onChange={(e) => updateField(f, e.target.value)}
          />
        ) : (
          <Input
            placeholder=""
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
    <div
      style={{
        background: '#fafafa',
        border: '1px solid #eceef2',
        borderRadius: 8,
        padding: '10px 14px 4px',
      }}
    >
      <div
        style={{
          display: 'flex',
          justifyContent: 'space-between',
          alignItems: 'center',
          gap: 8,
          paddingBottom: 10,
          marginBottom: 12,
          borderBottom: '1px solid #eef0f4',
        }}
      >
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
        ) : (
          <Text type="secondary" style={{ fontSize: 12 }}>
            留空项按任务默认配置执行
          </Text>
        )}
      </div>

      {rawMode || fields.length === 0 ? (
        <Space direction="vertical" style={{ width: '100%', marginBottom: 8 }}>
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
          <Row gutter={[14, 2]}>
            {fields.map((f) => {
              if (pairedDateWindow && f.key === pairedDateWindow.endField.key) {
                return null;
              }
              if (pairedDateWindow && f.key === pairedDateWindow.startField.key) {
                const { startField, endField, wireFormat } = pairedDateWindow;
                const rawStart = readFieldValue(obj, startField);
                const rawEnd = readFieldValue(obj, endField);
                const parsedStart = parseStrictDate(rawStart, wireFormat);
                const parsedEnd = parseStrictDate(rawEnd, wireFormat);
                const pairVal: [Dayjs, Dayjs] | null =
                  parsedStart && parsedEnd && !parsedStart.isAfter(parsedEnd, 'day')
                    ? [parsedStart, parsedEnd]
                    : null;
                const hasHalfOrInvalid =
                  (!isEmptyRaw(rawStart) || !isEmptyRaw(rawEnd)) && !pairVal;
                const maxDays = bounds?.maxTimeWindowDays;
                const isExplicitReq =
                  startField.required ||
                  endField.required ||
                  Boolean(bounds?.requireExplicitKeys?.includes(startField.key)) ||
                  Boolean(bounds?.requireExplicitKeys?.includes(endField.key));
                const aliasRemoval = [
                  ...(startField.aliases || []),
                  ...(endField.aliases || []),
                ];
                return (
                  <Col key={`${startField.key}__${endField.key}`} xs={24} sm={12}>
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
                        <span style={{ fontWeight: 500, color: 'rgba(0, 0, 0, 0.85)' }}>
                          {startField.label || startField.key} ~ {endField.label || endField.key}
                        </span>
                        <Tooltip title={`字段 ${startField.key} / ${endField.key} · 格式 ${wireFormat}`}>
                          <span style={TYPE_PILL_STYLE}>日期区间</span>
                        </Tooltip>
                        {maxDays ? (
                          <Tag color="blue" style={TAG_NO_MARGIN}>
                            ≤ {maxDays}d
                          </Tag>
                        ) : null}
                      </div>
                      <DatePicker.RangePicker
                        style={{ width: '100%' }}
                        format={wireFormat}
                        placeholder={[startField.label || '开始日期', endField.label || '结束日期']}
                        allowClear={!isExplicitReq}
                        value={pairVal}
                        presets={buildDateRangePresets(maxDays)}
                        disabledDate={makeMaxWindowDisabledDate(maxDays)}
                        onChange={(dates) => {
                          if (dates && dates[0] && dates[1]) {
                            updateFields(
                              {
                                [startField.key]: dates[0].format(wireFormat),
                                [endField.key]: dates[1].format(wireFormat),
                              },
                              aliasRemoval,
                            );
                          } else {
                            updateFields(
                              {
                                [startField.key]: undefined,
                                [endField.key]: undefined,
                              },
                              aliasRemoval,
                            );
                          }
                        }}
                      />
                      {hasHalfOrInvalid ? (
                        <div style={{ marginTop: 4, fontSize: 12, color: '#d97706' }}>
                          当前日期区间未成对或格式不合法（{startField.key}={JSON.stringify(rawStart ?? '')},{' '}
                          {endField.key}={JSON.stringify(rawEnd ?? '')}），请成对选择 {wireFormat} 日期
                        </div>
                      ) : null}
                      <div style={{ marginTop: 4, fontSize: 12, color: 'rgba(0, 0, 0, 0.45)' }}>
                        {buildPairedDateHelp(startField, endField, wireFormat)}
                      </div>
                    </div>
                  </Col>
                );
              }

              const isExplicitReq =
                f.required ||
                Boolean(bounds?.allowedValues?.[f.key]?.length) ||
                Boolean(bounds?.requireExplicitKeys?.includes(f.key));
              const fullWidth = isFullWidthField(f);
              const dateMeta =
                f.type === 'date' ||
                f.type === 'month' ||
                f.type === 'datetime' ||
                f.type === 'date_list' ||
                f.type === 'date_range'
                  ? resolveDateFormat(f)
                  : null;
              const helpText = buildFieldHelp(f, dateMeta);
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
                      <span style={{ fontWeight: 500, color: 'rgba(0, 0, 0, 0.85)' }}>
                        {f.label || f.key}
                      </span>
                      <Tooltip
                        title={
                          dateMeta
                            ? `字段 ${f.key} (${f.type}) · 格式 ${dateMeta.wireFormat}`
                            : `字段 ${f.key} (${f.type})`
                        }
                      >
                        <span style={TYPE_PILL_STYLE}>{FIELD_TYPE_LABELS[f.type] || f.type}</span>
                      </Tooltip>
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
                      {(f.timeWindowRole === 'lookback_days' ||
                        f.type === 'date_list' ||
                        f.type === 'date_range' ||
                        f.type === 'month') &&
                        bounds?.maxTimeWindowDays && (
                          <Tag color="blue" style={TAG_NO_MARGIN}>
                            ≤ {bounds.maxTimeWindowDays}d
                          </Tag>
                        )}
                    </div>
                    <div>{renderFieldControl(f)}</div>
                    {helpText ? (
                      <div style={{ marginTop: 4, fontSize: 12, color: 'rgba(0, 0, 0, 0.45)' }}>
                        {helpText}
                      </div>
                    ) : null}
                  </div>
                </Col>
              );
            })}
          </Row>
        </Space>
      )}
    </div>
  );
};
