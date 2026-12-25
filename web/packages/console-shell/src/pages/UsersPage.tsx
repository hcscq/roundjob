import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Alert, Button, Input, Popconfirm, Select, Space, Switch, Table, Tag, Typography, message } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { requestJSON } from '../api';
import { TAG_NO_MARGIN, formatDateTime } from '../utils';
import type { PluginManifestResponse, UserRecord } from '../types';

const { Text } = Typography;

export const UsersPage: React.FC<{ manifest: PluginManifestResponse }> = ({ manifest }) => {
  const canWrite = Boolean(manifest.capabilities['user:write']);
  const [users, setUsers] = useState<UserRecord[]>([]);
  const [loading, setLoading] = useState(false);
  const [updatingId, setUpdatingId] = useState<number | null>(null);
  const [searchText, setSearchText] = useState('');
  const [roleFilter, setRoleFilter] = useState('');

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await requestJSON<{ items: UserRecord[] }>('/api/users');
      setUsers(res.items || []);
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const updateUser = async (u: UserRecord, role: string, isActive: boolean) => {
    setUpdatingId(u.id);
    try {
      await requestJSON(`/api/users/${u.id}`, {
        method: 'PUT',
        body: { role, isActive },
      });
      message.success(`已更新用户 ${u.username}`);
      await load();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setUpdatingId(null);
    }
  };

  const pendingCount = useMemo(
    () => users.filter((u) => String(u.role || '').toUpperCase() === 'PENDING').length,
    [users],
  );

  const filteredUsers = useMemo(() => {
    const q = searchText.trim().toLowerCase();
    return users.filter((u) => {
      if (roleFilter && String(u.role || '').toUpperCase() !== roleFilter) return false;
      if (q) {
        const hit =
          (u.username || '').toLowerCase().includes(q) ||
          (u.displayName || '').toLowerCase().includes(q) ||
          (u.externalSubject || '').toLowerCase().includes(q);
        if (!hit) return false;
      }
      return true;
    });
  }, [users, searchText, roleFilter]);

  const isCurrentUser = (rec: UserRecord) => {
    const p = manifest.principal;
    if (!p) return false;
    const sameProvider = (p.provider || 'local') === (rec.provider || 'local');
    return (
      sameProvider &&
      (p.username === rec.username ||
        (Boolean(rec.externalSubject) && p.subject === rec.externalSubject))
    );
  };

  const hasFilter = Boolean(searchText.trim() || roleFilter);

  return (
    <Space direction="vertical" style={{ width: '100%' }} size="middle">
      {pendingCount > 0 ? (
        <Alert
          type="warning"
          showIcon
          message={`当前有 ${pendingCount} 位用户等待管理员审批 (PENDING)，请在下方为其分配角色。`}
        />
      ) : null}

      <Space wrap>
        <Input
          allowClear
          style={{ width: 240 }}
          placeholder="搜索用户名 / 显示名 / Subject"
          value={searchText}
          onChange={(e) => setSearchText(e.target.value)}
        />
        <Select
          allowClear
          style={{ width: 150 }}
          placeholder="角色过滤"
          value={roleFilter || undefined}
          onChange={(v) => setRoleFilter(v || '')}
          options={['ADMIN', 'OPERATOR', 'VIEWER', 'PENDING'].map((r) => ({ label: r, value: r }))}
        />
        {hasFilter ? (
          <Button
            onClick={() => {
              setSearchText('');
              setRoleFilter('');
            }}
          >
            重置
          </Button>
        ) : null}
        <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
          刷新
        </Button>
      </Space>

      <Table<UserRecord>
        rowKey="id"
        loading={loading}
        dataSource={filteredUsers}
        scroll={{ x: 'max-content' }}
        pagination={{ pageSize: 20, showSizeChanger: true, showTotal: (t) => `共 ${t} 位用户` }}
        columns={[
          { title: 'ID', dataIndex: 'id', width: 65 },
          {
            title: '用户名',
            dataIndex: 'username',
            render: (v: string, rec) => (
              <Space size={6}>
                <Text strong>{v}</Text>
                {isCurrentUser(rec) ? (
                  <Tag color="cyan" style={TAG_NO_MARGIN}>
                    当前账号
                  </Tag>
                ) : null}
              </Space>
            ),
          },
          { title: '显示名', dataIndex: 'displayName', render: (v?: string) => v || '-' },
          {
            title: 'Provider',
            dataIndex: 'provider',
            width: 105,
            render: (p: string) => (
              <Tag color="blue" style={TAG_NO_MARGIN}>
                {p || 'local'}
              </Tag>
            ),
          },
          {
            title: '外部 Subject',
            dataIndex: 'externalSubject',
            ellipsis: true,
            render: (v?: string) => v || '-',
          },
          {
            title: '创建时间',
            dataIndex: 'createdAt',
            width: 165,
            render: (v: string) => formatDateTime(v),
          },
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
                  disabled={updatingId === rec.id}
                  options={['ADMIN', 'OPERATOR', 'VIEWER', 'PENDING'].map((r) => ({ label: r, value: r }))}
                  onChange={(nextRole) => void updateUser(rec, nextRole, rec.isActive)}
                />
              ) : (
                <Tag color={role === 'PENDING' ? 'orange' : 'geekblue'} style={TAG_NO_MARGIN}>
                  {role}
                </Tag>
              ),
          },
          {
            title: '启用状态',
            dataIndex: 'isActive',
            width: 105,
            render: (act: boolean, rec) => {
              if (!canWrite) {
                return (
                  <Tag color={act ? 'green' : 'red'} style={TAG_NO_MARGIN}>
                    {act ? '启用' : '停用'}
                  </Tag>
                );
              }
              if (act) {
                return (
                  <Popconfirm
                    title={`确认停用账号 ${rec.username}？`}
                    onConfirm={() => void updateUser(rec, rec.role, false)}
                  >
                    <Switch checked size="small" loading={updatingId === rec.id} />
                  </Popconfirm>
                );
              }
              return (
                <Switch
                  checked={false}
                  size="small"
                  loading={updatingId === rec.id}
                  onChange={() => void updateUser(rec, rec.role, true)}
                />
              );
            },
          },
        ]}
      />
    </Space>
  );
};
