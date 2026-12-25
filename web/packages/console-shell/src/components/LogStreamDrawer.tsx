import React, { useEffect, useRef, useState } from 'react';
import { Button, Drawer, Popconfirm, Segmented, Space, Switch, Tag, Typography, message } from 'antd';
import { CopyOutlined, RedoOutlined, ReloadOutlined, StopOutlined } from '@ant-design/icons';
import { ApiError, requestJSON, streamSSE } from '../api';
import { TAG_NO_MARGIN, formatDateTime, formatDuration } from '../utils';
import type { ExecutorInfo, JobLogRecord, LogChunk, PluginManifestResponse } from '../types';

const { Text } = Typography;

export interface LogStreamDrawerProps {
  log: JobLogRecord | null;
  open: boolean;
  manifest?: PluginManifestResponse;
  executors?: ExecutorInfo[];
  onClose: () => void;
  onRetried?: (newLog: JobLogRecord) => void;
  onChanged?: () => void;
}

function executorSupportsLogStream(
  executorType: string | undefined,
  executors?: ExecutorInfo[],
): boolean {
  const normalized = (executorType || 'xxl').trim() || 'xxl';
  if (executors && executors.length > 0) {
    const matched = executors.find((ex) => ex.type === normalized);
    if (matched) {
      return Boolean(matched.supportsLogStream);
    }
  }
  return normalized === 'wsagent';
}

export const LogStreamDrawer: React.FC<LogStreamDrawerProps> = ({
  log,
  open,
  manifest,
  executors,
  onClose,
  onRetried,
  onChanged,
}) => {
  const executorList = executors ?? manifest?.executors;
  const defaultMode: 'sse' | 'pull' = executorSupportsLogStream(log?.executorType, executorList) ? 'sse' : 'pull';
  const [mode, setMode] = useState<'sse' | 'pull'>(defaultMode);
  const [lines, setLines] = useState<string[]>([]);
  const [statusLabel, setStatusLabel] = useState<string>('');
  const [loading, setLoading] = useState(false);
  const [acting, setActing] = useState(false);
  const [autoScroll, setAutoScroll] = useState(true);
  const abortRef = useRef<AbortController | null>(null);
  const fromLineRef = useRef<number>(1);
  const preRef = useRef<HTMLPreElement | null>(null);

  const canTrigger = manifest ? Boolean(manifest.capabilities?.['job:trigger']) : true;
  const isRunning = log?.handleCode === 0;

  useEffect(() => {
    if (log) {
      setMode(defaultMode);
    }
  }, [log?.id, defaultMode]);

  useEffect(() => {
    if (autoScroll && preRef.current) {
      preRef.current.scrollTop = preRef.current.scrollHeight;
    }
  }, [lines, autoScroll]);

  const stopStream = () => {
    abortRef.current?.abort();
    abortRef.current = null;
  };

  const pullLogs = async (reset = false) => {
    if (!log) return;
    setLoading(true);
    try {
      const fromLine = reset ? 1 : fromLineRef.current;
      const chunk = await requestJSON<LogChunk>(
        `/api/logs/${log.id}/executor-log?fromLineNum=${fromLine}`,
      );
      const nextContent = chunk.logContent
        ? chunk.logContent.replace(/\r?\n$/, '').split(/\r?\n/)
        : [];
      if (reset) {
        setLines(nextContent);
      } else if (nextContent.length > 0) {
        setLines((prev) => [...prev, ...nextContent]);
      }
      if (chunk.toLineNum >= fromLine) {
        fromLineRef.current = chunk.toLineNum + 1;
      }
      setStatusLabel(chunk.isEnd ? '已完成 (Pull)' : '执行中 (Pull)');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setStatusLabel(`拉取失败: ${msg}`);
    } finally {
      setLoading(false);
    }
  };

  const startSSE = () => {
    if (!log) return;
    stopStream();
    setLines([]);
    fromLineRef.current = 1;
    setStatusLabel('正在建立 SSE 日志流...');
    setLoading(true);

    const ac = new AbortController();
    abortRef.current = ac;

    streamSSE(`/api/logs/${log.id}/stream?fromLineNum=1`, {
      signal: ac.signal,
      onEvent: (evName, data) => {
        if (data.lines && data.lines.length > 0) {
          setLines((prev) => [...prev, ...data.lines!]);
        }
        if (evName === 'done' || data.done) {
          const desc = data.error ? `${data.status || 'done'}: ${data.error}` : data.status || 'done';
          setStatusLabel(`流结束 (${desc})`);
          setLoading(false);
          onChanged?.();
        } else {
          setStatusLabel('实时流订阅中...');
        }
      },
      onError: (err) => {
        if (err instanceof ApiError && err.status === 501) {
          setStatusLabel('当前执行器不支持 SSE，已回退到 Pull 拉取模式');
          setMode('pull');
          void pullLogs(true);
          return;
        }
        setStatusLabel(`流连接中断: ${err.message}`);
        setLoading(false);
      },
    }).catch((err) => {
      if (ac.signal.aborted) return;
      if (err instanceof ApiError && err.status === 501) {
        setMode('pull');
        void pullLogs(true);
      } else {
        setStatusLabel(`流连接失败: ${err instanceof Error ? err.message : String(err)}`);
        setLoading(false);
      }
    });
  };

  useEffect(() => {
    if (!open || !log) {
      stopStream();
      return;
    }
    if (mode === 'sse') {
      startSSE();
    } else {
      stopStream();
      setLines([]);
      fromLineRef.current = 1;
      void pullLogs(true);
    }
    return () => stopStream();
  }, [open, log?.id, mode]);

  const handleKill = async () => {
    if (!log) return;
    setActing(true);
    try {
      const res = await requestJSON<{ code: number; message: string }>(`/api/logs/${log.id}/kill`, {
        method: 'POST',
        body: {},
      });
      message.success(`终止指令已下发 (code=${res.code}): ${res.message || 'ok'}`);
      onChanged?.();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setActing(false);
    }
  };

  const handleRetry = async () => {
    if (!log) return;
    setActing(true);
    try {
      const newLog = await requestJSON<JobLogRecord>(`/api/logs/${log.id}/retry`, {
        method: 'POST',
        body: {},
      });
      message.success(`已触发重跑，新 LogID=${newLog.id}`);
      onRetried?.(newLog);
      onChanged?.();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setActing(false);
    }
  };

  const handleCopyLogs = async () => {
    if (lines.length === 0) return;
    try {
      await navigator.clipboard.writeText(lines.join('\n'));
      message.success(`已复制 ${lines.length} 行日志`);
    } catch {
      message.error('复制失败，请检查浏览器剪贴板权限');
    }
  };

  return (
    <Drawer
      width={780}
      open={open}
      onClose={onClose}
      title={
        log ? (
          <Space wrap size={6}>
            <span>执行日志 #{log.id}</span>
            <Tag color="geekblue" style={TAG_NO_MARGIN}>
              {log.executorType || 'xxl'}
            </Tag>
            <Tag style={TAG_NO_MARGIN}>{log.executorAddress || 'pending'}</Tag>
          </Space>
        ) : (
          '执行日志'
        )
      }
      extra={
        <Space wrap size={6}>
          <Segmented
            size="small"
            value={mode}
            options={[
              { label: 'SSE 实时流', value: 'sse' },
              { label: 'Pull 轮询', value: 'pull' },
            ]}
            onChange={(v) => setMode(v as 'sse' | 'pull')}
          />
          {mode === 'pull' && (
            <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void pullLogs(false)}>
              增量拉取
            </Button>
          )}
          <Button size="small" icon={<CopyOutlined />} disabled={lines.length === 0} onClick={() => void handleCopyLogs()}>
            复制
          </Button>
          {canTrigger ? (
            <>
              <Popconfirm
                title="确认向执行器下发终止指令？"
                disabled={!isRunning}
                onConfirm={() => void handleKill()}
              >
                <Button size="small" danger icon={<StopOutlined />} disabled={!isRunning} loading={acting}>
                  终止
                </Button>
              </Popconfirm>
              <Popconfirm title="确认按相同参数重跑该任务？" onConfirm={() => void handleRetry()}>
                <Button size="small" icon={<RedoOutlined />} loading={acting}>
                  重跑
                </Button>
              </Popconfirm>
            </>
          ) : null}
        </Space>
      }
    >
      {log && (
        <Space direction="vertical" style={{ width: '100%' }} size="middle">
          <div style={{ display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8, alignItems: 'center' }}>
            <Text type="secondary" style={{ fontSize: 12 }}>
              App: <strong>{log.appName}</strong> | Handler: <code>{log.executorHandler}</code> | 触发方:{' '}
              <strong>{log.triggeredBy || 'scheduler'}</strong> | 触发时间: {formatDateTime(log.triggerTime)} | 耗时:{' '}
              {formatDuration(log.triggerTime, log.handleTime)}
            </Text>
            <Space size={8} align="center">
              <Text type="secondary" style={{ fontSize: 12 }}>
                共 {lines.length} 行
              </Text>
              <Space size={4}>
                <Text type="secondary" style={{ fontSize: 12 }}>
                  自动滚动
                </Text>
                <Switch size="small" checked={autoScroll} onChange={setAutoScroll} />
              </Space>
              <Tag color={loading ? 'processing' : 'default'} style={TAG_NO_MARGIN}>
                {statusLabel || '就绪'}
              </Tag>
            </Space>
          </div>
          {log.executorParam ? (
            <Text type="secondary" style={{ fontFamily: 'monospace', fontSize: 12 }} ellipsis={{ tooltip: log.executorParam }}>
              参数: {log.executorParam}
            </Text>
          ) : null}
          {log.triggerMsg && (
            <Text type="secondary" style={{ fontFamily: 'monospace', fontSize: 12 }}>
              TriggerMsg: {log.triggerMsg}
            </Text>
          )}
          {log.handleMsg && (
            <Text type="secondary" style={{ fontFamily: 'monospace', fontSize: 12 }}>
              HandleMsg: {log.handleMsg}
            </Text>
          )}
          <pre
            ref={preRef}
            style={{
              background: '#0f172a',
              color: '#e2e8f0',
              padding: 16,
              borderRadius: 8,
              minHeight: 360,
              maxHeight: '60vh',
              overflow: 'auto',
              fontSize: 12,
              lineHeight: 1.55,
              margin: 0,
              whiteSpace: 'pre-wrap',
              wordBreak: 'break-all',
            }}
          >
            {lines.length > 0 ? lines.join('\n') : loading ? '等待日志输出...' : '(暂无日志输出)'}
          </pre>
        </Space>
      )}
    </Drawer>
  );
};
