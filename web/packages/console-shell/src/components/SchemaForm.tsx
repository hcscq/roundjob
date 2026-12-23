import React, { useEffect, useState } from 'react';
import { Alert, Form, Input, InputNumber, Select, Space, Switch, Tag, Typography } from 'antd';
import type { FieldSchema, ParamBounds, ParamSchema } from '../types';

const { Text } = Typography;

export interface SchemaFormProps {
  schema?: ParamSchema;
  bounds?: ParamBounds;
  supportsParams?: boolean;
  supportsDryRun?: boolean;
  value: string;
  onChange: (nextJSON: string) => void;
}

function tryParseObj(raw: string): Record<string, unknown> {
  if (!raw || !raw.trim()) return {};
  try {
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
  } catch {
    // fallback
  }
  return {};
}

export const SchemaForm: React.FC<SchemaFormProps> = ({
  schema,
  bounds,
  supportsParams = true,
  supportsDryRun = true,
  value,
  onChange,
}) => {
  const fields = schema?.fields || [];
  const [rawMode, setRawMode] = useState(fields.length === 0);
  const [obj, setObj] = useState<Record<string, unknown>>(() => tryParseObj(value));

  useEffect(() => {
    setRawMode(fields.length === 0);
  }, [fields.length]);

  useEffect(() => {
    if (rawMode || fields.length === 0) {
      setObj(tryParseObj(value));
      return;
    }
    const next = tryParseObj(value);
    for (const f of fields) {
      if (next[f.key] === undefined && f.default !== undefined) {
        next[f.key] = f.default;
      }
    }
    if (bounds?.boolConstraints) {
      for (const [k, bVal] of Object.entries(bounds.boolConstraints)) {
        next[k] = bVal;
      }
    }
    setObj(next);
    const serialized = JSON.stringify(next);
    if (serialized !== value) {
      onChange(serialized);
    }
  }, [value, rawMode, schema, bounds]);

  if (!supportsParams && (!supportsDryRun || bounds?.boolConstraints?.dry_run === undefined)) {
    return (
      <Alert
        type="info"
        showIcon
        message="该任务不接受自定义参数，将按默认配置触发。"
      />
    );
  }

  const updateKey = (k: string, v: unknown) => {
    const next = { ...obj };
    if (v === undefined || v === null || v === '') {
      delete next[k];
    } else {
      next[k] = v;
    }
    setObj(next);
    onChange(JSON.stringify(next));
  };

  if (rawMode || fields.length === 0) {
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
      <Space direction="vertical" style={{ width: '100%' }}>
        {boundedSummary.length > 0 && (
          <Alert
            type="warning"
            showIcon
            message={`当前账号受授权边界限制：${boundedSummary.join('；')}`}
          />
        )}
        <Input.TextArea
          rows={5}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder='{"region":"ap","days":3}'
          style={{ fontFamily: 'monospace' }}
        />
        {fields.length > 0 && (
          <Text type="secondary">
            <a onClick={() => setRawMode(false)}>切换到 Schema 表单模式</a>
          </Text>
        )}
      </Space>
    );
  }

  const renderFieldControl = (f: FieldSchema) => {
    const allowedByGrant = bounds?.allowedValues?.[f.key];
    const numLimit = bounds?.numericLimits?.[f.key];
    const lockedBool = bounds?.boolConstraints?.[f.key];
    const lookbackCap =
      f.timeWindowRole === 'lookback_days' && bounds?.maxTimeWindowDays
        ? bounds.maxTimeWindowDays
        : undefined;

    if (allowedByGrant && allowedByGrant.length > 0) {
      const isMulti = f.type === 'string_list' || f.type === 'enum_list';
      const curVal = obj[f.key];
      const normalized = isMulti
        ? Array.isArray(curVal)
          ? curVal
          : typeof curVal === 'string' && curVal
            ? curVal.split(',').map((s) => s.trim()).filter(Boolean)
            : []
        : curVal !== undefined && curVal !== null
          ? String(curVal)
          : undefined;
      return (
        <Select
          mode={isMulti ? 'multiple' : undefined}
          allowClear={false}
          placeholder={`请选择授权范围 (${allowedByGrant.join(', ')})`}
          value={normalized}
          options={allowedByGrant.map((v) => ({ label: v, value: v }))}
          onChange={(v) => updateKey(f.key, v)}
        />
      );
    }

    switch (f.type) {
      case 'bool':
        return (
          <Switch
            checked={Boolean(lockedBool !== undefined ? lockedBool : obj[f.key])}
            disabled={lockedBool !== undefined}
            onChange={(checked) => updateKey(f.key, checked)}
          />
        );

      case 'int':
      case 'number': {
        const minVals = [f.min, numLimit?.min].filter((n): n is number => typeof n === 'number');
        const maxVals = [f.max, numLimit?.max, lookbackCap].filter((n): n is number => typeof n === 'number');
        const effMin = minVals.length > 0 ? Math.max(...minVals) : undefined;
        const effMax = maxVals.length > 0 ? Math.min(...maxVals) : undefined;
        return (
          <InputNumber
            style={{ width: '100%' }}
            precision={f.type === 'int' ? 0 : undefined}
            min={effMin}
            max={effMax}
            value={typeof obj[f.key] === 'number' ? (obj[f.key] as number) : undefined}
            onChange={(val) => updateKey(f.key, val)}
          />
        );
      }

      case 'enum':
      case 'enum_list':
        return (
          <Select
            mode={f.type === 'enum_list' ? 'multiple' : undefined}
            allowClear={!f.required}
            options={(f.enum || []).map((v) => ({ label: v, value: v }))}
            value={obj[f.key] as string | string[] | undefined}
            onChange={(v) => updateKey(f.key, v)}
          />
        );

      case 'string_list':
        return (
          <Select
            mode="tags"
            tokenSeparators={[',']}
            value={Array.isArray(obj[f.key]) ? (obj[f.key] as string[]) : undefined}
            onChange={(v) => updateKey(f.key, v)}
          />
        );

      case 'json':
        return (
          <Input.TextArea
            rows={3}
            style={{ fontFamily: 'monospace' }}
            value={
              typeof obj[f.key] === 'string'
                ? (obj[f.key] as string)
                : obj[f.key] !== undefined
                  ? JSON.stringify(obj[f.key], null, 2)
                  : ''
            }
            onChange={(e) => {
              const raw = e.target.value;
              try {
                updateKey(f.key, raw.trim() ? JSON.parse(raw) : undefined);
              } catch {
                updateKey(f.key, raw);
              }
            }}
          />
        );

      default:
        return f.sensitive ? (
          <Input.Password
            value={obj[f.key] !== undefined ? String(obj[f.key]) : ''}
            onChange={(e) => updateKey(f.key, e.target.value)}
          />
        ) : (
          <Input
            placeholder={f.type === 'date' ? 'YYYY-MM-DD' : f.type === 'datetime' ? 'RFC3339' : ''}
            value={obj[f.key] !== undefined ? String(obj[f.key]) : ''}
            onChange={(e) => updateKey(f.key, e.target.value)}
          />
        );
    }
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }}>
      {bounds && (
        <Alert
          type="warning"
          showIcon
          message="当前操作处于细粒度 ParamBounds 权限边界约束下，下拉选项与数值上限已同步收紧。"
        />
      )}
      <Form layout="vertical" component={false}>
        {fields.map((f) => {
          const isExplicitReq =
            f.required ||
            Boolean(bounds?.allowedValues?.[f.key]?.length) ||
            Boolean(bounds?.requireExplicitKeys?.includes(f.key));
          return (
            <Form.Item
              key={f.key}
              required={isExplicitReq}
              style={{ marginBottom: 12 }}
              label={
                <Space size={6}>
                  <span>{f.label || f.key}</span>
                  <Tag>{f.type}</Tag>
                  {f.sensitive && <Tag color="volcano">sensitive</Tag>}
                  {bounds?.allowedValues?.[f.key] && <Tag color="blue">bounded</Tag>}
                  {f.timeWindowRole === 'lookback_days' && bounds?.maxTimeWindowDays && (
                    <Tag color="blue">≤ {bounds.maxTimeWindowDays}d</Tag>
                  )}
                </Space>
              }
              extra={f.description}
            >
              {renderFieldControl(f)}
            </Form.Item>
          );
        })}
      </Form>
      <Text type="secondary">
        <a onClick={() => setRawMode(true)}>切换到 JSON 原文模式</a>
      </Text>
    </Space>
  );
};
