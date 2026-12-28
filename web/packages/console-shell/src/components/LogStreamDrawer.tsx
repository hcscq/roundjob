import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Button,
  Descriptions,
  Drawer,
  Input,
  Popconfirm,
  Segmented,
  Space,
  Switch,
  Tag,
  Typography,
  message,
} from 'antd';
import {
  CopyOutlined,
  DownloadOutlined,
  RedoOutlined,
  ReloadOutlined,
  SearchOutlined,
  StopOutlined,
} from '@ant-design/icons';
import { ApiError, requestJSON, streamSSE } from '../api';
import {
  TAG_NO_MARGIN,
  formatDateTime,
  formatDuration,
  handleStatusMeta,
  logOutcomeMeta,
  stripAnsi,
  triggerStatusMeta,
} from '../utils';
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
  const [keyword, setKeyword] = useState('');
  const [statusLabel, setStatusLabel] = useState<string>('');
  const [loading, setLoading] = useState(false);
  const [acting, setActing] = useState(false);
  const [autoScroll, setAutoScroll] = useState(true);
  const abortRef = useRef<AbortController | null>(null);
  const fromLineRef = useRef<number>(1);
  const preRef = useRef<HTMLPreElement | null>(null);

  const canTrigger = manifest ? Boolean(manifest.capabilities?.['job:trigger']) : true;
  const outcome = log ? logOutcomeMeta(log) : null;
  const isRunning = Boolean(outcome?.isRunning);

  const visibleLines = useMemo(() => {
    const q = keyword.trim().toLowerCase();
    if (!q) return lines;
    return lines.filter((line) => line.toLowerCase().includes(q));
  }, [lines, keyword]);

  useEffect(() => {
    if (log) {
      setMode(defaultMode);
      setKeyword('');
    }
  }, [log?.id, defaultMode]);

  useEffect(() => {
    if (autoScroll && preRef.current) {
      preRef.current.scrollTop = preRef.current.scrollHeight;
    }
  }, [visibleLines, autoScroll]);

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
        ? chunk.logContent
            .replace(/\r?\n$/, '')
            .split(/\r?\n/)
            .map(stripAnsi)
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
          const cleaned = data.lines.map(stripAnsi);
          setLines((prev) => [...prev, ...cleaned]);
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
    if (visibleLines.length === 0) return;
    try {
      await navigator.clipboard.writeText(visibleLines.join('\n'));
      message.success(`已复制 ${visibleLines.length} 行日志`);
    } catch {
      message.error('复制失败，请检查浏览器剪贴板权限');
    }
  };

  const handleDownloadLogs = () => {
    if (!log || visibleLines.length === 0) return;
    const blob = new Blob([visibleLines.join('\n') + '\n'], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `roundjob-log-${log.id}.log`;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  };

  return (
    <Drawer
      width={860}
      open={open}
      onClose={onClose}
      title={
        log ? (
          <Space wrap size={6}>
            <span>执行日志 #{log.id}</span>
            {outcome ? (
              <Tag color={outcome.color} style={TAG_NO_MARGIN}>
                {outcome.label}
              </Tag>
            ) : null}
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
          <Button size="small" icon={<CopyOutlined />} disabled={visibleLines.length === 0} onClick={() => void handleCopyLogs()}>
            复制
          </Button>
          <Button size="small" icon={<DownloadOutlined />} disabled={visibleLines.length === 0} onClick={handleDownloadLogs}>
            下载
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
          <Descriptions
            bordered
            size="small"
            column={2}
            labelStyle={{ width: 96, whiteSpace: 'nowrap' }}
            contentStyle={{ minWidth: 0, wordBreak: 'break-word' }}
          >
            <Descriptions.Item label="AppName">{log.appName}</Descriptions.Item>
            <Descriptions.Item label="Handler">
              <code>{log.executorHandler}</code>
            </Descriptions.Item>
            <Descriptions.Item label="触发方">{log.triggeredBy || 'scheduler'}</Descriptions.Item>
            <Descriptions.Item label="执行节点">{log.executorAddress || '-'}</Descriptions.Item>
            <Descriptions.Item label="触发时间">{formatDateTime(log.triggerTime)}</Descriptions.Item>
            <Descriptions.Item label="耗时">{formatDuration(log.triggerTime, log.handleTime)}</Descriptions.Item>
            <Descriptions.Item label="状态" span={2}>
              <Space wrap size={8}>
                <span>
                  <Text type="secondary" style={{ fontSize: 12, marginRight: 4 }}>
                    触发:
                  </Text>
                  <Tag color={triggerStatusMeta(log.triggerCode).color} style={TAG_NO_MARGIN}>
                    {triggerStatusMeta(log.triggerCode).label}
                  </Tag>
                </span>
                <span>
                  <Text type="secondary" style={{ fontSize: 12, marginRight: 4 }}>
                    执行:
                  </Text>
                  <Tag
                    color={handleStatusMeta(log.handleCode, log.triggerCode).color}
                    style={TAG_NO_MARGIN}
                  >
                    {handleStatusMeta(log.handleCode, log.triggerCode).label}
                  </Tag>
                </span>
              </Space>
            </Descriptions.Item>
            {log.executorParam ? (
              <Descriptions.Item label="任务参数" span={2}>
                <Text code copyable style={{ fontSize: 12, wordBreak: 'break-all' }}>
                  {log.executorParam}
                </Text>
              </Descriptions.Item>
            ) : null}
            {log.triggerMsg ? (
              <Descriptions.Item label="调度回执" span={2}>
                <Text
                  type={log.triggerCode !== 0 && log.triggerCode !== 200 ? 'danger' : 'secondary'}
                  style={{ fontFamily: 'monospace', fontSize: 12, wordBreak: 'break-word' }}
                >
                  {log.triggerMsg}
                </Text>
              </Descriptions.Item>
            ) : null}
            {log.handleMsg ? (
              <Descriptions.Item label="执行回执" span={2}>
                <Text
                  type={log.handleCode !== 0 && log.handleCode !== 200 ? 'danger' : 'secondary'}
                  style={{ fontFamily: 'monospace', fontSize: 12, wordBreak: 'break-word' }}
                >
                  {log.handleMsg}
                </Text>
              </Descriptions.Item>
            ) : null}
          </Descriptions>

          <div style={{ display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8, alignItems: 'center' }}>
            <Input
              allowClear
              size="small"
              prefix={<SearchOutlined />}
              placeholder="按关键词过滤日志行..."
              style={{ width: 240 }}
              value={keyword}
              onChange={(e) => setKeyword(e.target.value)}
            />
            <Space size={8} align="center">
              <Text type="secondary" style={{ fontSize: 12 }}>
                {keyword.trim() ? `匹配 ${visibleLines.length} / 共 ${lines.length} 行` : `共 ${lines.length} 行`}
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

          <pre
            ref={preRef}
            style={{
              background: '#0f172a',
              color: '#e2e8f0',
              padding: 16,
              borderRadius: 8,
              minHeight: 360,
              maxHeight: '58vh',
              overflow: 'auto',
              fontSize: 12,
              lineHeight: 1.55,
              margin: 0,
              whiteSpace: 'pre-wrap',
              wordBreak: 'break-all',
            }}
          >
            {visibleLines.length > 0
              ? visibleLines.join('\n')
              : loading
                ? '等待日志输出...'
                : keyword.trim()
                  ? '(没有匹配该关键词的日志行)'
                  : '(暂无日志输出)'}
          </pre>
        </Space>
      )}
    </Drawer>
  );
};
