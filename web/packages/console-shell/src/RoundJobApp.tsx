import React, { useEffect, useMemo, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  ConfigProvider,
  Divider,
  Form,
  Input,
  Layout,
  Menu,
  Result,
  Space,
  Spin,
  Tag,
  Typography,
  message,
} from 'antd';
import type { MenuProps } from 'antd';
import {
  ApiOutlined,
  AuditOutlined,
  ClusterOutlined,
  CloudServerOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  FileTextOutlined,
  LockOutlined,
  LogoutOutlined,
  SafetyCertificateOutlined,
  ScheduleOutlined,
  TeamOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { ApiError, requestJSON, setStoredToken } from './api';
import { DashboardPage } from './pages/DashboardPage';
import { AppsPage } from './pages/AppsPage';
import { JobsPage } from './pages/JobsPage';
import { LogsPage } from './pages/LogsPage';
import { AgentsPage } from './pages/AgentsPage';
import { K8sPage } from './pages/K8sPage';
import { GrantsPage } from './pages/GrantsPage';
import { UsersPage } from './pages/UsersPage';
import { AuditLogsPage } from './pages/AuditLogsPage';
import type {
  AuthProviderMeta,
  ConsoleBranding,
  ConsolePluginExtension,
  JobLogRecord,
  PluginManifestResponse,
  UIMenuItem,
} from './types';

const { Header, Sider, Content } = Layout;
const { Title, Text } = Typography;

export interface RoundJobAppProps {
  extraPlugins?: ConsolePluginExtension[];
  branding?: ConsoleBranding;
}

const iconMap: Record<string, React.ReactNode> = {
  DashboardOutlined: <DashboardOutlined />,
  ClusterOutlined: <ClusterOutlined />,
  ScheduleOutlined: <ScheduleOutlined />,
  FileTextOutlined: <FileTextOutlined />,
  CloudServerOutlined: <CloudServerOutlined />,
  ApiOutlined: <ApiOutlined />,
  DeploymentUnitOutlined: <DeploymentUnitOutlined />,
  SafetyCertificateOutlined: <SafetyCertificateOutlined />,
  TeamOutlined: <TeamOutlined />,
  AuditOutlined: <AuditOutlined />,
};

export const RoundJobApp: React.FC<RoundJobAppProps> = ({ extraPlugins = [], branding }) => {
  const [providers, setProviders] = useState<AuthProviderMeta[]>([]);
  const [manifest, setManifest] = useState<PluginManifestResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [loggingIn, setLoggingIn] = useState(false);
  const [currentPath, setCurrentPath] = useState<string>(() =>
    typeof window !== 'undefined' ? window.location.pathname || '/' : '/',
  );
  const [pendingOpenLog, setPendingOpenLog] = useState<JobLogRecord | null>(null);

  useEffect(() => {
    const onPop = () => {
      setCurrentPath(window.location.pathname || '/');
    };
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, []);

  const navigate = (path: string) => {
    if (typeof window !== 'undefined' && window.location.pathname !== path) {
      window.history.pushState({}, '', path);
    }
    setCurrentPath(path);
  };

  const bootstrap = async () => {
    setLoading(true);
    try {
      const pRes = await requestJSON<{ providers: AuthProviderMeta[] }>('/api/auth/providers').catch(() => ({
        providers: [],
      }));
      setProviders(pRes.providers || []);
      try {
        const mf = await requestJSON<PluginManifestResponse>('/api/plugins/manifest');
        setManifest(mf);
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          setManifest(null);
        } else {
          message.error(err instanceof Error ? err.message : String(err));
        }
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void bootstrap();
  }, []);

  const handlePasswordLogin = async (values: { username: string; password: string }) => {
    setLoggingIn(true);
    try {
      const res = await requestJSON<{ token?: string }>('/api/login', {
        method: 'POST',
        body: { ...values, setCookie: true },
      });
      if (res.token) {
        setStoredToken(res.token);
      }
      await bootstrap();
    } catch (err) {
      message.error(err instanceof Error ? err.message : String(err));
    } finally {
      setLoggingIn(false);
    }
  };

  const handleLogout = async () => {
    try {
      await requestJSON('/api/logout', { method: 'POST', body: {} });
    } catch {
      // ignore
    }
    setStoredToken('');
    setManifest(null);
  };

  const { menuItems, pathToComponent } = useMemo(() => {
    const caps = manifest?.capabilities || {};
    const canSee = (perm?: string) => !perm || Boolean(caps[perm]);

    // Group menus preserving built-in open-source domain separation: 执行器任务 & 集群 CronJob
    const groups = new Map<string, UIMenuItem[]>();
    const addMenu = (item: UIMenuItem) => {
      if (!canSee(item.requiredPerm)) return;
      const gName = item.group || '扩展插件';
      const arr = groups.get(gName) || [];
      if (!arr.some((x) => x.path === item.path)) {
        arr.push(item);
        groups.set(gName, arr);
      }
    };

    const routeComponentMap = new Map<string, { pluginId: string; componentId: string }>();

    for (const p of manifest?.plugins || []) {
      for (const m of p.ui?.menus || []) {
        addMenu(m);
      }
      for (const r of p.ui?.routes || []) {
        routeComponentMap.set(r.path, { pluginId: p.id, componentId: r.componentId });
      }
    }

    for (const ext of extraPlugins) {
      for (const m of ext.fallbackMenus || []) {
        addMenu(m);
      }
      for (const r of ext.fallbackRoutes || []) {
        if (!routeComponentMap.has(r.path)) {
          routeComponentMap.set(r.path, { pluginId: ext.pluginId, componentId: r.componentId });
        }
      }
    }

    if (canSee('grant:read')) {
      addMenu({ key: 'grants', label: '动态授权', path: '/grants', group: '安全与审计', order: 10, icon: 'SafetyCertificateOutlined' });
    }
    if (canSee('user:read')) {
      addMenu({ key: 'users', label: '用户管理', path: '/users', group: '安全与审计', order: 20, icon: 'TeamOutlined' });
    }
    if (canSee('audit:read')) {
      addMenu({ key: 'audit', label: '操作审计', path: '/audit-logs', group: '安全与审计', order: 30, icon: 'AuditOutlined' });
    }

    const items: MenuProps['items'] = [
      { key: '/', icon: <DashboardOutlined />, label: '概览' },
    ];

    const groupOrder = ['执行器任务', '集群 CronJob', '安全与审计'];
    const sortedGroupNames = Array.from(groups.keys()).sort((a, b) => {
      const ia = groupOrder.indexOf(a);
      const ib = groupOrder.indexOf(b);
      if (ia >= 0 && ib >= 0) return ia - ib;
      if (ia >= 0) return -1;
      if (ib >= 0) return 1;
      return a.localeCompare(b);
    });

    for (const gName of sortedGroupNames) {
      const entries = (groups.get(gName) || []).slice().sort((a, b) => a.order - b.order);
      if (entries.length === 0) continue;
      items.push({
        type: 'group',
        label: gName,
        children: entries.map((m) => ({
          key: m.path,
          icon: (m.icon && iconMap[m.icon]) || <ScheduleOutlined />,
          label: m.label,
        })),
      });
    }

    return { menuItems: items, pathToComponent: routeComponentMap };
  }, [manifest, extraPlugins]);

  if (loading) {
    return (
      <div style={{ minHeight: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
        <Spin size="large" tip="正在加载 RoundJob 控制台..." />
      </div>
    );
  }

  if (!manifest) {
    const passwordProviders = providers.filter((p) => p.type === 'password');
    const externalProviders = providers.filter((p) => p.type !== 'password' && p.loginPath);

    return (
      <ConfigProvider theme={{ token: { colorPrimary: '#0f766e' } }}>
        <div
          style={{
            minHeight: '100vh',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            background: '#f1f5f9',
            padding: 24,
          }}
        >
          <Card style={{ width: 400, boxShadow: '0 8px 24px rgba(15, 23, 42, 0.08)' }}>
            <Space direction="vertical" style={{ width: '100%' }} size="middle">
              <div>
                <Title level={4} style={{ marginBottom: 4 }}>
                  {branding?.title || 'RoundJob'}
                </Title>
                <Text type="secondary">{branding?.subtitle || '开源分布式轮询调度控制台'}</Text>
              </div>

              {(passwordProviders.length > 0 || providers.length === 0) && (
                <Form layout="vertical" onFinish={(v) => void handlePasswordLogin(v)}>
                  <Form.Item name="username" label="用户名" rules={[{ required: true }]}>
                    <Input prefix={<UserOutlined />} placeholder="admin" />
                  </Form.Item>
                  <Form.Item name="password" label="密码" rules={[{ required: true }]}>
                    <Input.Password prefix={<LockOutlined />} placeholder="密码" />
                  </Form.Item>
                  <Button type="primary" htmlType="submit" block loading={loggingIn}>
                    登录
                  </Button>
                </Form>
              )}

              {externalProviders.length > 0 && (
                <>
                  {passwordProviders.length > 0 && <Divider plain>外部身份登录</Divider>}
                  <Space direction="vertical" style={{ width: '100%' }}>
                    {externalProviders.map((ep) => (
                      <Button
                        key={ep.id}
                        block
                        onClick={() => {
                          if (ep.loginPath) window.location.href = ep.loginPath;
                        }}
                      >
                        使用 {ep.displayName} 登录
                      </Button>
                    ))}
                  </Space>
                </>
              )}
            </Space>
          </Card>
        </div>
      </ConfigProvider>
    );
  }

  const principal = manifest.principal;
  const isPending = !principal?.role || principal.role === 'PENDING' || principal.isActive === false;

  const renderMainContent = () => {
    if (isPending) {
      return (
        <Result
          status="info"
          title="账号等待管理员审批 (PENDING)"
          subTitle={`当前主体 ${principal?.provider || 'local'}:${principal?.subject || principal?.username || ''} 尚未分配有效操作角色。`}
          extra={
            <Button type="primary" onClick={() => void handleLogout()}>
              退出登录
            </Button>
          }
        />
      );
    }

    const customMatch = pathToComponent.get(currentPath);
    if (customMatch && principal) {
      for (const ext of extraPlugins) {
        const Comp = ext.routes[customMatch.componentId] || ext.routes[currentPath];
        if (Comp) {
          return <Comp manifest={manifest} principal={principal} navigate={navigate} />;
        }
      }
    }
    for (const ext of extraPlugins) {
      const Comp = ext.routes[currentPath];
      if (Comp && principal) {
        return <Comp manifest={manifest} principal={principal} navigate={navigate} />;
      }
    }

    switch (currentPath) {
      case '/':
      case '/index.html':
        return <DashboardPage manifest={manifest} onNavigate={navigate} />;
      case '/apps':
        return <AppsPage manifest={manifest} />;
      case '/jobs':
        return (
          <JobsPage
            manifest={manifest}
            onTriggered={(log) => {
              setPendingOpenLog(log);
              navigate('/logs');
            }}
          />
        );
      case '/logs':
        return <LogsPage manifest={manifest} initialOpenLog={pendingOpenLog} />;
      case '/plugins/wsagent/nodes':
        return <AgentsPage manifest={manifest} />;
      case '/clusters':
        return <K8sPage mode="clusters" manifest={manifest} />;
      case '/cronjobs':
        return <K8sPage mode="cronjobs" manifest={manifest} />;
      case '/grants':
        return <GrantsPage manifest={manifest} />;
      case '/users':
        return <UsersPage manifest={manifest} />;
      case '/audit-logs':
        return <AuditLogsPage />;
      default:
        return (
          <Alert
            type="warning"
            showIcon
            message={`未找到页面路径: ${currentPath}`}
            action={
              <Button size="small" onClick={() => navigate('/')}>
                返回概览
              </Button>
            }
          />
        );
    }
  };

  return (
    <ConfigProvider theme={{ token: { colorPrimary: '#0f766e' } }}>
      <Layout style={{ minHeight: '100vh' }}>
        <Sider width={228} theme="light" style={{ borderRight: '1px solid #e2e8f0' }}>
          <div style={{ padding: '16px 20px', borderBottom: '1px solid #f1f5f9' }}>
            <Title level={5} style={{ margin: 0 }}>
              {branding?.title || 'RoundJob'}
            </Title>
            <Text type="secondary" style={{ fontSize: 12 }}>
              {branding?.subtitle || '分布式调度控制台'}
            </Text>
          </div>
          <Menu
            mode="inline"
            selectedKeys={[currentPath]}
            items={menuItems}
            onClick={({ key }) => navigate(String(key))}
            style={{ borderRight: 0 }}
          />
        </Sider>
        <Layout>
          <Header
            style={{
              background: '#fff',
              padding: '0 24px',
              borderBottom: '1px solid #e2e8f0',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
            }}
          >
            <Text strong>{currentPath === '/' ? '概览' : currentPath}</Text>
            <Space>
              <Tag color="blue">
                {principal?.provider || 'local'}:{principal?.username || principal?.subject}
              </Tag>
              <Tag color={isPending ? 'orange' : 'green'}>{principal?.role}</Tag>
              <Button size="small" icon={<LogoutOutlined />} onClick={() => void handleLogout()}>
                退出
              </Button>
            </Space>
          </Header>
          <Content style={{ margin: 20, background: '#fff', padding: 20, borderRadius: 8 }}>
            {renderMainContent()}
          </Content>
          {branding?.footer && (
            <div style={{ textAlign: 'center', padding: '0 0 16px', color: '#64748b', fontSize: 12 }}>
              {branding.footer}
            </div>
          )}
        </Layout>
      </Layout>
    </ConfigProvider>
  );
};
