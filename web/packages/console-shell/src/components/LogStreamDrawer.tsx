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
  Tooltip,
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

type StreamStatusColor = 'default' | 'processing' | 'green' | 'red';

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
  const [statusDetail, setStatusDetail] = useState<string>('');
  const [statusColor, setStatusColor] = useState<StreamStatusColor>('default');
  const [loading, setLoading] = useState(false);

  const setStreamStatus = (label: string, color: StreamStatusColor = 'default', detail = '') => {
    setStatusLabel(label);
    setStatusColor(color);
    setStatusDetail(detail);
  };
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
      setStreamStatus(
        chunk.isEnd ? '已完成 (Pull)' : '执行中 (Pull)',
        chunk.isEnd ? 'default' : 'processing',
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setStreamStatus('拉取失败', 'red', msg);
    } finally {
      setLoading(false);
    }
  };

  const startSSE = () => {
    if (!log) return;
    stopStream();
    setLines([]);
    fromLineRef.current = 1;
    setStreamStatus('正在建立 SSE 日志流...', 'processing');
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
          if (data.status === 'failed' || Boolean(data.error)) {
            setStreamStatus('流结束 (失败)', 'red', data.error || '');
          } else if (data.status === 'success') {
            setStreamStatus('流结束 (成功)', 'green');
          } else {
            setStreamStatus(`流结束 (${data.status || 'done'})`, 'default', data.error || '');
          }
          setLoading(false);
          onChanged?.();
        } else {
          setStreamStatus('实时流订阅中...', 'processing');
        }
      },
      onError: (err) => {
        if (err instanceof ApiError && err.status === 501) {
          setStreamStatus('已回退 Pull 模式', 'default', '当前执行器不支持 SSE，已回退到 Pull 拉取模式');
          setMode('pull');
          void pullLogs(true);
          return;
        }
        setStreamStatus('流连接中断', 'red', err.message);
        setLoading(false);
      },
    }).catch((err) => {
      if (ac.signal.aborted) return;
      if (err instanceof ApiError && err.status === 501) {
        setMode('pull');
        void pullLogs(true);
      } else {
        setStreamStatus('流连接失败', 'red', err instanceof Error ? err.message : String(err));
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

  const handleCopyParam = async () => {
    if (!log?.executorParam) return;
    try {
      await navigator.clipboard.writeText(log.executorParam);
      message.success('已复制任务参数');
    } catch {
      message.error('复制失败，请检查浏览器剪贴板权限');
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
      styles={{ body: { padding: '16px 20px' } }}
      title={
        log ? (
          <Space size={6} wrap={false}>
            <span style={{ whiteSpace: 'nowrap' }}>执行日志 #{log.id}</span>
            {outcome ? (
              <Tag color={outcome.color} style={TAG_NO_MARGIN}>
                {outcome.label}
              </Tag>
            ) : null}
            <Tag color="geekblue" style={TAG_NO_MARGIN}>
              {log.executorType || 'xxl'}
            </Tag>
          </Space>
        ) : (
          '执行日志'
        )
      }
      extra={
        <Space size={6} wrap={false}>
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
        <Space direction="vertical" style={{ width: '100%' }} size={12}>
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
                <div style={{ display: 'flex', alignItems: 'flex-start', gap: 6, minWidth: 0 }}>
                  <div
                    style={{
                      flex: 1,
                      minWidth: 0,
                      maxHeight: 72,
                      overflowY: 'auto',
                      background: '#f8fafc',
                      border: '1px solid #e2e8f0',
                      borderRadius: 4,
                      padding: '4px 8px',
                      fontFamily: 'monospace',
                      fontSize: 12,
                      lineHeight: 1.45,
                      whiteSpace: 'pre-wrap',
                      overflowWrap: 'anywhere',
                    }}
                  >
                    {log.executorParam}
                  </div>
                  <Tooltip title="复制任务参数">
                    <Button
                      size="small"
                      type="text"
                      icon={<CopyOutlined />}
                      style={{ flexShrink: 0 }}
                      onClick={() => void handleCopyParam()}
                    />
                  </Tooltip>
                </div>
              </Descriptions.Item>
            ) : null}
            {log.triggerMsg ? (
              <Descriptions.Item label="调度回执" span={2}>
                <div style={{ maxHeight: 88, overflowY: 'auto' }}>
                  <Text
                    type={log.triggerCode !== 0 && log.triggerCode !== 200 ? 'danger' : 'secondary'}
                    style={{ fontFamily: 'monospace', fontSize: 12, overflowWrap: 'anywhere' }}
                  >
                    {log.triggerMsg}
                  </Text>
                </div>
              </Descriptions.Item>
            ) : null}
            {log.handleMsg ? (
              <Descriptions.Item label="执行回执" span={2}>
                <div style={{ maxHeight: 88, overflowY: 'auto' }}>
                  <Text
                    type={log.handleCode !== 0 && log.handleCode !== 200 ? 'danger' : 'secondary'}
                    style={{ fontFamily: 'monospace', fontSize: 12, overflowWrap: 'anywhere' }}
                  >
                    {log.handleMsg}
                  </Text>
                </div>
              </Descriptions.Item>
            ) : null}
          </Descriptions>

          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              flexWrap: 'wrap',
              gap: 10,
            }}
          >
            <Input
              allowClear
              size="small"
              prefix={<SearchOutlined />}
              placeholder="按关键词过滤日志行..."
              style={{ width: 220, flexShrink: 0 }}
              value={keyword}
              onChange={(e) => setKeyword(e.target.value)}
            />
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 10,
                minWidth: 0,
                flexShrink: 1,
                justifyContent: 'flex-end',
              }}
            >
              <Text type="secondary" style={{ fontSize: 12, whiteSpace: 'nowrap', flexShrink: 0 }}>
                {keyword.trim() ? `匹配 ${visibleLines.length} / 共 ${lines.length} 行` : `共 ${lines.length} 行`}
              </Text>
              <span
                style={{
                  display: 'inline-flex',
                  alignItems: 'center',
                  gap: 4,
                  whiteSpace: 'nowrap',
                  flexShrink: 0,
                }}
              >
                <Text type="secondary" style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
                  自动滚动
                </Text>
                <Switch size="small" checked={autoScroll} onChange={setAutoScroll} />
              </span>
              <Tooltip title={statusDetail || statusLabel || '就绪'}>
                <Tag
                  color={loading ? 'processing' : statusColor}
                  style={{
                    ...TAG_NO_MARGIN,
                    maxWidth: 200,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                  }}
                >
                  {statusLabel || '就绪'}
                </Tag>
              </Tooltip>
            </div>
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
