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
  Tooltip,
  Typography,
  message,
} from 'antd';
import zhCN from 'antd/locale/zh_CN';
import './dayjs';
import type { MenuProps } from 'antd';
import {
  ApiOutlined,
  AppstoreOutlined,
  AuditOutlined,
  BellOutlined,
  CloudServerOutlined,
  ClusterOutlined,
  ControlOutlined,
  DashboardOutlined,
  DatabaseOutlined,
  DeploymentUnitOutlined,
  DesktopOutlined,
  FileTextOutlined,
  LockOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MonitorOutlined,
  SafetyCertificateOutlined,
  ScheduleOutlined,
  SettingOutlined,
  ShopOutlined,
  TeamOutlined,
  ToolOutlined,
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
import { TAG_NO_MARGIN } from './utils';
import './console.css';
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
  ShopOutlined: <ShopOutlined />,
  DesktopOutlined: <DesktopOutlined />,
  ControlOutlined: <ControlOutlined />,
  SettingOutlined: <SettingOutlined />,
  AppstoreOutlined: <AppstoreOutlined />,
  ToolOutlined: <ToolOutlined />,
  MonitorOutlined: <MonitorOutlined />,
  DatabaseOutlined: <DatabaseOutlined />,
  BellOutlined: <BellOutlined />,
};

const roleTagColors: Record<string, string> = {
  ADMIN: 'geekblue',
  OPERATOR: 'green',
  VIEWER: 'default',
  PENDING: 'orange',
};

const coreFallbackTitles: Record<string, { title: string; group?: string }> = {
  '/': { title: '概览' },
  '/index.html': { title: '概览' },
  '/apps': { title: '执行器', group: '执行器任务' },
  '/jobs': { title: '任务', group: '执行器任务' },
  '/logs': { title: '调度日志', group: '执行器任务' },
  '/plugins/wsagent/nodes': { title: 'Agent 节点', group: '执行器任务' },
  '/clusters': { title: '集群连接', group: '集群 CronJob' },
  '/cronjobs': { title: 'CronJob', group: '集群 CronJob' },
  '/grants': { title: '动态授权', group: '安全与审计' },
  '/users': { title: '用户管理', group: '安全与审计' },
  '/audit-logs': { title: '操作审计', group: '安全与审计' },
};

const BrandMark: React.FC = () => (
  <svg
    width="28"
    height="28"
    viewBox="0 0 28 28"
    fill="none"
    xmlns="http://www.w3.org/2000/svg"
    style={{ flexShrink: 0 }}
    aria-hidden="true"
  >
    <rect width="28" height="28" rx="7" fill="#0f766e" />
    <circle cx="14" cy="14" r="6" stroke="#ffffff" strokeWidth="2.2" />
    <circle cx="14" cy="14" r="2.2" fill="#ffffff" />
  </svg>
);

function parseRoute(raw: string): { pathname: string; search: string } {
  const str = (raw || '/').trim() || '/';
  const qIdx = str.indexOf('?');
  if (qIdx < 0) {
    return { pathname: str || '/', search: '' };
  }
  return {
    pathname: str.slice(0, qIdx) || '/',
    search: str.slice(qIdx),
  };
}

export const RoundJobApp: React.FC<RoundJobAppProps> = ({ extraPlugins = [], branding }) => {
  const [providers, setProviders] = useState<AuthProviderMeta[]>([]);
  const [manifest, setManifest] = useState<PluginManifestResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [loggingIn, setLoggingIn] = useState(false);
  const [collapsed, setCollapsed] = useState(false);
  const [currentPath, setCurrentPath] = useState<string>(() =>
    typeof window !== 'undefined' ? window.location.pathname || '/' : '/',
  );
  const [currentSearch, setCurrentSearch] = useState<string>(() =>
    typeof window !== 'undefined' ? window.location.search || '' : '',
  );
  const [navSeq, setNavSeq] = useState(0);
  const [pendingOpenLog, setPendingOpenLog] = useState<JobLogRecord | null>(null);

  const brandTitle = branding?.title || 'RoundJob';
  const siderSubtitle = branding?.subtitle !== undefined ? branding.subtitle : '分布式调度控制台';
  const loginSubtitle = branding?.subtitle !== undefined ? branding.subtitle : '开源分布式轮询调度控制台';

  useEffect(() => {
    const onPop = () => {
      setCurrentPath(window.location.pathname || '/');
      setCurrentSearch(window.location.search || '');
      setNavSeq((s) => s + 1);
    };
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, []);

  const navigate = (path: string) => {
    const { pathname, search } = parseRoute(path);
    const nextUrl = `${pathname}${search}`;
    if (typeof window !== 'undefined') {
      const curUrl = `${window.location.pathname || '/'}${window.location.search || ''}`;
      if (curUrl !== nextUrl) {
        window.history.pushState({}, '', nextUrl);
      }
    }
    setCurrentPath(pathname);
    setCurrentSearch(search);
    setNavSeq((s) => s + 1);
  };

  const syncSearch = (nextSearch: string) => {
    const normalized = nextSearch && !nextSearch.startsWith('?') ? `?${nextSearch}` : nextSearch;
    if (typeof window !== 'undefined') {
      const curUrl = `${window.location.pathname || '/'}${window.location.search || ''}`;
      const nextUrl = `${currentPath}${normalized}`;
      if (curUrl !== nextUrl) {
        window.history.replaceState({}, '', nextUrl);
      }
    }
    setCurrentSearch(normalized);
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

  const { menuItems, pathToComponent, pathToMeta } = useMemo(() => {
    const caps = manifest?.capabilities || {};
    const canSee = (perm?: string) => !perm || Boolean(caps[perm]);

    const groups = new Map<string, UIMenuItem[]>();
    const metaMap = new Map<string, { title: string; group?: string }>([
      ['/', { title: '概览' }],
      ['/index.html', { title: '概览' }],
    ]);

    const addMenu = (item: UIMenuItem) => {
      if (!canSee(item.requiredPerm)) return;
      const gName = item.group || '扩展插件';
      const arr = groups.get(gName) || [];
      if (!arr.some((x) => x.path === item.path)) {
        arr.push(item);
        groups.set(gName, arr);
      }
      metaMap.set(item.path, { title: item.label, group: gName });
    };

    const routeComponentMap = new Map<string, { pluginId: string; componentId: string }>();

    for (const p of manifest?.plugins || []) {
      for (const m of p.ui?.menus || []) {
        addMenu(m);
      }
      for (const r of p.ui?.routes || []) {
        routeComponentMap.set(r.path, { pluginId: p.id, componentId: r.componentId });
        if (!metaMap.has(r.path) && r.title) {
          metaMap.set(r.path, { title: r.title });
        }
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
        if (!metaMap.has(r.path) && r.title) {
          metaMap.set(r.path, { title: r.title });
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

    for (const [p, fallback] of Object.entries(coreFallbackTitles)) {
      if (!metaMap.has(p)) {
        metaMap.set(p, fallback);
      }
    }

    const items: MenuProps['items'] = [
      { key: '/', icon: <DashboardOutlined />, label: '概览' },
    ];

    const headOrder = ['执行器任务', '集群 CronJob'];
    const tailGroup = '安全与审计';

    const minOrderOf = (gName: string): number => {
      const arr = groups.get(gName) || [];
      if (arr.length === 0) return Number.MAX_SAFE_INTEGER;
      return Math.min(...arr.map((m) => m.order));
    };

    const sortedGroupNames = Array.from(groups.keys()).sort((a, b) => {
      if (a === tailGroup && b !== tailGroup) return 1;
      if (b === tailGroup && a !== tailGroup) return -1;
      const ia = headOrder.indexOf(a);
      const ib = headOrder.indexOf(b);
      if (ia >= 0 && ib >= 0) return ia - ib;
      if (ia >= 0) return -1;
      if (ib >= 0) return 1;
      const diff = minOrderOf(a) - minOrderOf(b);
      return diff !== 0 ? diff : a.localeCompare(b);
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

    return { menuItems: items, pathToComponent: routeComponentMap, pathToMeta: metaMap };
  }, [manifest, extraPlugins]);

  const currentMeta = pathToMeta.get(currentPath);

  useEffect(() => {
    if (typeof document === 'undefined') return;
    if (!manifest) {
      document.title = brandTitle;
      return;
    }
    const pageTitle = currentMeta?.title;
    document.title = currentPath !== '/' && currentPath !== '/index.html' && pageTitle
      ? `${pageTitle} · ${brandTitle}`
      : brandTitle;
  }, [manifest, brandTitle, currentPath, currentMeta?.title]);

  const themeConfig = {
    token: {
      colorPrimary: '#0f766e',
      borderRadius: 6,
    },
  };

  if (loading) {
    return (
      <ConfigProvider locale={zhCN} theme={themeConfig}>
        <div style={{ minHeight: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center', background: '#f5f7fa' }}>
          <Space direction="vertical" align="center" size="middle">
            <Spin size="large" />
            <Text type="secondary">正在加载{brandTitle}...</Text>
          </Space>
        </div>
      </ConfigProvider>
    );
  }

  if (!manifest) {
    const passwordProviders = providers.filter((p) => p.type === 'password');
    const externalProviders = providers.filter((p) => p.type !== 'password' && p.loginPath);

    return (
      <ConfigProvider locale={zhCN} theme={themeConfig}>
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
              <div style={{ display: 'flex', alignItems: 'center', gap: 12 }}>
                <BrandMark />
                <div>
                  <Title level={4} style={{ margin: 0 }}>
                    {brandTitle}
                  </Title>
                  {loginSubtitle ? <Text type="secondary">{loginSubtitle}</Text> : null}
                </div>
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
                        type={passwordProviders.length === 0 ? 'primary' : 'default'}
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
  const roleKey = String(principal?.role || '').toUpperCase();
  const roleColor = isPending ? 'orange' : roleTagColors[roleKey] || 'green';
  const displayUser = principal?.displayName || principal?.username || principal?.subject || '-';
  const canonicalUser = `${principal?.provider || 'local'}:${principal?.subject || principal?.username || ''}`;
  const selectedMenuKey = currentPath === '/index.html' ? '/' : currentPath;

  const renderMainContent = () => {
    if (isPending) {
      return (
        <Result
          status="info"
          title="账号等待管理员审批 (PENDING)"
          subTitle={`当前主体 ${canonicalUser} 尚未分配有效操作角色。`}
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
            onNavigate={navigate}
            onTriggered={(log) => {
              setPendingOpenLog(log);
              navigate('/logs');
            }}
          />
        );
      case '/logs':
        return (
          <LogsPage
            manifest={manifest}
            initialOpenLog={pendingOpenLog}
            search={currentSearch}
            navSeq={navSeq}
            onSyncSearch={syncSearch}
          />
        );
      case '/plugins/wsagent/nodes':
        return <AgentsPage manifest={manifest} />;
      case '/clusters':
        return <K8sPage key="clusters" mode="clusters" manifest={manifest} />;
      case '/cronjobs':
        return <K8sPage key="cronjobs" mode="cronjobs" manifest={manifest} />;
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
    <ConfigProvider locale={zhCN} theme={themeConfig}>
      <Layout style={{ minHeight: '100vh' }}>
        <Sider
          width={232}
          collapsedWidth={64}
          collapsible
          collapsed={collapsed}
          onCollapse={setCollapsed}
          breakpoint="lg"
          trigger={null}
          theme="light"
          style={{
            borderRight: '1px solid #e2e8f0',
            position: 'sticky',
            top: 0,
            height: '100vh',
            overflowY: 'auto',
          }}
        >
          <div
            onClick={() => navigate('/')}
            style={{
              height: 64,
              padding: collapsed ? '0 16px' : '0 20px',
              borderBottom: '1px solid #e2e8f0',
              display: 'flex',
              alignItems: 'center',
              justifyContent: collapsed ? 'center' : 'flex-start',
              gap: 10,
              cursor: 'pointer',
              overflow: 'hidden',
            }}
          >
            <BrandMark />
            {!collapsed ? (
              <div style={{ minWidth: 0, lineHeight: 1.25 }}>
                <Title
                  level={5}
                  ellipsis={{ tooltip: brandTitle }}
                  style={{ margin: 0, fontSize: 15, whiteSpace: 'nowrap' }}
                >
                  {brandTitle}
                </Title>
                {siderSubtitle ? (
                  <Text
                    type="secondary"
                    ellipsis
                    style={{ fontSize: 11, display: 'block', marginTop: 2 }}
                  >
                    {siderSubtitle}
                  </Text>
                ) : null}
              </div>
            ) : null}
          </div>
          <Menu
            mode="inline"
            selectedKeys={[selectedMenuKey]}
            items={menuItems}
            onClick={({ key }) => navigate(String(key))}
            style={{ borderRight: 0, paddingTop: 4 }}
          />
        </Sider>
        <Layout style={{ minWidth: 0, background: '#f5f7fa' }}>
          <Header
            style={{
              height: 64,
              lineHeight: '64px',
              position: 'sticky',
              top: 0,
              zIndex: 10,
              background: '#fff',
              padding: '0 20px',
              borderBottom: '1px solid #e2e8f0',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 12,
            }}
          >
            <Space size={12} align="center" style={{ minWidth: 0 }}>
              <Button
                type="text"
                icon={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
                onClick={() => setCollapsed((c) => !c)}
                aria-label={collapsed ? '展开侧边栏' : '收起侧边栏'}
              />
              {currentMeta?.group ? (
                <Space size={6} align="center">
                  <Text type="secondary">{currentMeta.group}</Text>
                  <Text type="secondary">/</Text>
                  <Text strong style={{ fontSize: 15 }}>
                    {currentMeta.title}
                  </Text>
                </Space>
              ) : (
                <Text strong style={{ fontSize: 15 }}>
                  {currentMeta?.title || currentPath}
                </Text>
              )}
            </Space>
            <Space size={8} align="center">
              <Tooltip title={canonicalUser}>
                <Tag
                  icon={<UserOutlined />}
                  style={{
                    ...TAG_NO_MARGIN,
                    padding: '2px 8px',
                    background: '#f8fafc',
                    borderColor: '#e2e8f0',
                    color: '#1e293b',
                  }}
                >
                  {displayUser}
                </Tag>
              </Tooltip>
              <Tag color={roleColor} style={TAG_NO_MARGIN}>
                {principal?.role}
              </Tag>
              <Button size="small" icon={<LogoutOutlined />} onClick={() => void handleLogout()}>
                退出
              </Button>
            </Space>
          </Header>
          <Content
            style={{
              margin: 20,
              background: '#fff',
              padding: 20,
              borderRadius: 8,
              minWidth: 0,
              boxShadow: '0 1px 2px rgba(15, 23, 42, 0.04)',
            }}
          >
            {renderMainContent()}
          </Content>
          {branding?.footer ? (
            <div style={{ textAlign: 'center', padding: '0 0 16px', color: '#64748b', fontSize: 12 }}>
              {branding.footer}
            </div>
          ) : null}
        </Layout>
      </Layout>
    </ConfigProvider>
  );
};
