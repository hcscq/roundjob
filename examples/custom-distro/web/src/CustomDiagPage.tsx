import React, { useEffect, useState } from 'react';
import { Button, Card, Descriptions, Space, Tag, message } from 'antd';
import { requestJSON } from '@roundjob/console-shell';

interface SummaryResp {
  plugin: string;
  wsagentConnected: boolean;
  liveAgentCount: number;
}

export const CustomDiagPage: React.FC = () => {
  const [summary, setSummary] = useState<SummaryResp | null>(null);
  const [loading, setLoading] = useState(false);

  const load = async () => {
    setLoading(true);
    try {
      const res = await requestJSON<SummaryResp>('/api/plugins/custom-diag/summary');
      setSummary(res);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Card
        title="Custom Diagnostics"
        extra={
          <Button size="small" loading={loading} onClick={() => void load()}>
            刷新
          </Button>
        }
      >
        <Descriptions column={1} bordered size="small">
          <Descriptions.Item label="Plugin ID">{summary?.plugin || 'custom-diag'}</Descriptions.Item>
          <Descriptions.Item label="WSAgent Service Bound">
            <Tag color={summary?.wsagentConnected ? 'green' : 'red'}>
              {summary?.wsagentConnected ? 'CONNECTED' : 'UNAVAILABLE'}
            </Tag>
          </Descriptions.Item>
          <Descriptions.Item label="Live WSAgent Nodes">{summary?.liveAgentCount ?? 0}</Descriptions.Item>
        </Descriptions>
      </Card>
    </Space>
  );
};
