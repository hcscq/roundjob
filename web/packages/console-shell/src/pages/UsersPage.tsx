import React, { useEffect, useState } from 'react';
import { Button, Select, Space, Switch, Table, Tag, message } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import type { PluginManifestResponse, UserRecord } from '../types';

export const UsersPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const canWrite = Boolean(manifest.capabilities['user:write']);
  const [users, setUsers] = useState<UserRecord[]>([]);
  const [loading, setLoading] = useState(false);

  const load = async () => {
    setLoading(true);
    try {
      const res = await requestJSON<{ items: UserRecord[] }>('/api/users');
      setUsers(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const updateUser = async (u: UserRecord, role: string, isActive: boolean) => {
    try {
      await requestJSON(`/api/users/${u.id}`, {
        method: 'PUT',
        body: { role, isActive },
      });
      message.success(`已更新用户 ${u.username}`);
      await load();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    }
  };

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
        刷新
      </Button>
      <Table
        rowKey="id"
        loading={loading}
        dataSource={users}
        pagination={false}
        columns={[
          { title: 'ID', dataIndex: 'id', width: 65 },
          { title: '用户名', dataIndex: 'username' },
          { title: '显示名', dataIndex: 'displayName' },
          {
            title: 'Provider',
            dataIndex: 'provider',
            render: (p: string) => <Tag color="blue">{p || 'local'}</Tag>,
          },
          { title: '外部 Subject', dataIndex: 'externalSubject' },
          {
            title: '角色',
            dataIndex: 'role',
            width: 150,
            render: (role: string, rec) =>
              canWrite ? (
                <Select
                  size="small"
                  style={{ width: 125 }}
                  value={role}
                  options={['ADMIN', 'OPERATOR', 'VIEWER', 'PENDING'].map((r) => ({ label: r, value: r }))}
                  onChange={(nextRole) => void updateUser(rec, nextRole, rec.isActive)}
                />
              ) : (
                <Tag color={role === 'PENDING' ? 'orange' : 'geekblue'}>{role}</Tag>
              ),
          },
          {
            title: '启用状态',
            dataIndex: 'isActive',
            width: 100,
            render: (act: boolean, rec) =>
              canWrite ? (
                <Switch
                  checked={act}
                  size="small"
                  onChange={(checked) => void updateUser(rec, rec.role, checked)}
                />
              ) : (
                <Tag color={act ? 'green' : 'red'}>{act ? '启用' : '停用'}</Tag>
              ),
          },
        ]}
      />
    </Space>
  );
};
