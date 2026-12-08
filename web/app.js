"use strict";

const I18N = {
  zh: {
    brandSub: "调度控制台",
    menuExec: "执行器任务",
    menuK8s: "集群 CronJob",
    dashboard: "概览",
    apps: "执行器",
    jobs: "任务",
    logs: "调度日志",
    clusters: "集群连接",
    cronjobs: "CronJob",
    logout: "退出",
    lang: "English",
    loginTitle: "登录 RoundJob",
    loginHint: "执行器任务与集群 CronJob 是两套控制面，互不替代。",
    username: "用户名",
    password: "密码",
    signIn: "登录",
    enabledJobs: "启用任务",
    online: "在线实例",
    triggers: "24 小时触发",
    failures: "24 小时失败",
    localNote: "锁冲突与失败计数来自当前副本的 /metrics。集群视图请抓取每个副本。",
    recent: "最近调度",
    newApp: "新建执行器",
    newJob: "新建任务",
    newCluster: "新建连接",
    refresh: "刷新",
    save: "保存",
    cancel: "取消",
    edit: "编辑",
    del: "删除",
    enable: "启用",
    disable: "停用",
    trigger: "触发",
    kill: "终止",
    execLog: "执行日志",
    appName: "AppName",
    title: "名称",
    addressType: "注册方式",
    auto: "自动注册",
    manual: "手动录入",
    addressList: "地址列表",
    manualHelp: "手动地址会收到集群访问令牌，不能指向链路本地或云元数据。只有 ADMIN 能改手动地址。用 ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST 限制主机。",
    sort: "排序",
    onlineMachines: "在线机器",
    emptyApps: "还没有执行器。先新建一个 AppName，再让执行器向 /xxl-job-admin/api/registry 注册。",
    jobDesc: "任务描述",
    cron: "Cron（Quartz，含秒）",
    route: "路由策略",
    block: "阻塞策略",
    handler: "JobHandler",
    param: "任务参数",
    timeout: "超时（秒）",
    retry: "失败重试",
    author: "负责人",
    alarm: "报警邮箱",
    alarmHelp: "报警邮箱只作为路由元数据放进告警 JSON，RoundJob 不发邮件。配置 ROUNDJOB_ALERT_WEBHOOK_URL 后，触发失败、执行码 ≥ 500 或超时 502 会异步 POST 到该地址，可接到 Alertmanager 或其它 Webhook。未配置时不会发出告警。",
    triggerPath: "触发路径",
    triggerInherit: "继承全局 ROUNDJOB_EXECUTOR_TRIGGER_PATH",
    triggerParamHint: "留空则使用任务上保存的参数。填写后只覆盖这一次触发。",
    loadMore: "继续加载",
    users: "用户",
    changePassword: "修改密码",
    currentPassword: "当前密码",
    newPassword: "新密码",
    newUser: "新建用户",
    role: "角色",
    enabled: "启用",
    cronHelp: "示例：0 0/1 * * * ? 。星期从 1=周日。限制星期时日字段用 ?，不要用 *。",
    routeHelp: "APP_ROUND：同一 AppName 共用 Redis 游标 route:app:{app}:rr。JOB_ROUND：每个任务独立游标，第一次触发都会从排序后的第一台开始。FAILOVER：按地址排序做 /beat。BUSYOVER：按同一顺序对当前任务调用 /idleBeat，选用第一台空闲实例；全忙或探测失败则本次触发失败。idleBeat 只表示这个 jobId 是否空闲，不是跨任务负载均衡。",
    blockHelp: "阻塞策略原样传给执行器，由执行器处理。",
    nextFire: "接下来的触发",
    emptyJobs: "这个执行器下还没有任务。",
    time: "时间",
    address: "地址",
    triggerCode: "触发",
    handleCode: "执行",
    emptyLogs: "还没有调度日志。",
    clusterHelp: "连接只有 ADMIN 能改。响应不返回 kubeconfig 路径。路径必须在 ROUNDJOB_K8S_KUBECONFIG_DIR 内。apiServer 不能把文件里的地址改到别的服务器。白名单不能超过进程的 ROUNDJOB_K8S_NAMESPACE_ALLOWLIST。",
    allowlist: "命名空间白名单",
    allowHelp: "逗号分隔，且必须是进程白名单的子集。进程白名单不是 * 时，这里写 * 会保存成那个上限，而不是全集群。",
    kubeconfig: "kubeconfig 路径",
    kubeconfigSet: "已配置文件",
    kubeconfigKeep: "留空则保持当前文件",
    inCluster: "使用 in-cluster 服务账号",
    apiServer: "API Server（可选）",
    schedule: "Schedule（5 段）",
    scheduleHelp: "Kubernetes cron：分 时 日 月 周，或 @hourly、@every 1h。不要写 Quartz 秒字段，也不要在 schedule 里写 TZ= / CRON_TZ=。时区填 IANA 名称，例如 Asia/Shanghai；留空会清掉 spec.timeZone，预览按本进程本地时区计算。Local 无效。下面是按正在输入的 schedule 和 timeZone 算出的触发时间。",
    timeZone: "时区",
    k8sLocalZone: "本进程本地时区",
    suspend: "暂停",
    resume: "恢复",
    activeState: "运行中",
    concurrency: "并发策略",
    k8sNote: "这里只管理已经存在的 Kubernetes CronJob，不创建也不删除 CronJob 对象。触发会按模板创建一个 Job。真正的 cron 计算仍由 kube-controller 完成，不会并入执行器任务。",
    emptyCron: "选择集群后加载 CronJob。若列表为空，确认白名单和 kubeconfig 路径。",
    load: "加载",
    namespace: "命名空间",
    active: "活跃",
    last: "上次调度",
    filterApp: "按 AppName 过滤",
    prev: "上一页",
    next: "下一页",
    ttl: "剩余 TTL",
    staticAddr: "静态地址",
    running: "执行中",
    pending: "触发中",
    success: "成功",
    failed: "失败",
    confirmDel: "确认删除？",
    name: "名称",
  },
  en: {
    brandSub: "scheduler console",
    menuExec: "Executor jobs",
    menuK8s: "Cluster CronJob",
    dashboard: "Overview",
    apps: "Executors",
    jobs: "Jobs",
    logs: "Dispatch logs",
    clusters: "Connections",
    cronjobs: "CronJobs",
    logout: "Sign out",
    lang: "中文",
    loginTitle: "Sign in to RoundJob",
    loginHint: "Executor jobs and cluster CronJobs are separate control planes.",
    username: "Username",
    password: "Password",
    signIn: "Sign in",
    enabledJobs: "Enabled jobs",
    online: "Live instances",
    triggers: "Triggers, 24h",
    failures: "Failures, 24h",
    localNote: "Lock conflicts and failure counters come from this replica's /metrics. Scrape every replica for the cluster view.",
    recent: "Recent dispatches",
    newApp: "New executor",
    newJob: "New job",
    newCluster: "New connection",
    refresh: "Refresh",
    save: "Save",
    cancel: "Cancel",
    edit: "Edit",
    del: "Delete",
    enable: "Enable",
    disable: "Disable",
    trigger: "Trigger",
    kill: "Kill",
    execLog: "Executor log",
    appName: "AppName",
    title: "Title",
    addressType: "Registration",
    auto: "Auto registry",
    manual: "Manual addresses",
    addressList: "Address list",
    manualHelp: "Manual addresses receive the cluster access token and cannot target link-local or metadata hosts. Only ADMIN can change them. Set ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST to restrict hosts.",
    sort: "Sort",
    onlineMachines: "Online machines",
    emptyApps: "No executors yet. Create an AppName, then point an executor at /xxl-job-admin/api/registry.",
    jobDesc: "Description",
    cron: "Cron (Quartz, with seconds)",
    route: "Route strategy",
    block: "Block strategy",
    handler: "JobHandler",
    param: "Parameters",
    timeout: "Timeout (seconds)",
    retry: "Fail retries",
    author: "Author",
    alarm: "Alarm email",
    alarmHelp: "Alarm email is routing metadata in the alert JSON. RoundJob does not send mail. Set ROUNDJOB_ALERT_WEBHOOK_URL to POST failures (trigger failure, handle code ≥ 500, or timeout 502) to Alertmanager or another webhook. With no URL, nothing is sent.",
    triggerPath: "Trigger path",
    triggerInherit: "Inherit ROUNDJOB_EXECUTOR_TRIGGER_PATH",
    triggerParamHint: "Leave blank to use the saved parameter. A value overrides it for this trigger only.",
    loadMore: "Load more",
    users: "Users",
    changePassword: "Change password",
    currentPassword: "Current password",
    newPassword: "New password",
    newUser: "New user",
    role: "Role",
    enabled: "Enabled",
    cronHelp: "Example: 0 0/1 * * * ?. Weekday 1=Sunday. Use ? in the day-of-month field when restricting weekdays.",
    routeHelp: "APP_ROUND shares route:app:{app}:rr across every job in the app. JOB_ROUND keeps a private cursor, so each job's first fire starts at the first sorted address. FAILOVER heartbeats with /beat in address order. BUSYOVER calls /idleBeat for this job in that same order and uses the first idle instance. If every instance is busy or the idle check fails, the trigger fails. idleBeat is per job id, not cross-job load balancing.",
    blockHelp: "Block strategy is forwarded to the executor.",
    nextFire: "Upcoming fires",
    emptyJobs: "No jobs for this executor.",
    time: "Time",
    address: "Address",
    triggerCode: "Trigger",
    handleCode: "Handle",
    emptyLogs: "No dispatch logs yet.",
    clusterHelp: "Only ADMIN can change a connection. Responses omit the kubeconfig path. The file must sit in ROUNDJOB_K8S_KUBECONFIG_DIR. apiServer cannot retarget the host stored in that file. The allow-list cannot exceed ROUNDJOB_K8S_NAMESPACE_ALLOWLIST.",
    allowlist: "Namespace allow-list",
    allowHelp: "Comma-separated, and a subset of the process allow-list. If the process list is not *, a * here is saved as that cap rather than every namespace.",
    kubeconfig: "kubeconfig path",
    kubeconfigSet: "file configured",
    kubeconfigKeep: "Leave blank to keep the current file",
    inCluster: "Use the in-cluster service account",
    apiServer: "API server (optional)",
    schedule: "Schedule (5 fields)",
    scheduleHelp: "Kubernetes cron: minute hour day month weekday, or @hourly, @every 1h. Do not use a Quartz seconds field or TZ= / CRON_TZ= in the schedule. Time zone is an IANA name such as Asia/Shanghai. Leave it empty to clear spec.timeZone; the preview then uses this process's local zone. Local is rejected. The line below is the next fires for the schedule and time zone being typed.",
    timeZone: "Time zone",
    k8sLocalZone: "process local zone",
    suspend: "Suspend",
    resume: "Resume",
    activeState: "Running",
    concurrency: "Concurrency",
    k8sNote: "This page manages Kubernetes CronJobs that already exist. It does not create or delete CronJob objects. Trigger creates a Job from the template. kube-controller still owns the cron math.",
    emptyCron: "Choose a cluster to load CronJobs. An empty list usually means the allow-list or kubeconfig path.",
    load: "Load",
    namespace: "Namespace",
    active: "Active",
    last: "Last schedule",
    filterApp: "Filter by AppName",
    prev: "Previous",
    next: "Next",
    ttl: "TTL left",
    staticAddr: "static",
    running: "running",
    pending: "firing",
    success: "success",
    failed: "failed",
    confirmDel: "Delete this record?",
    name: "Name",
  },
};

const state = {
  lang: localStorage.getItem("roundjob.lang") || "zh",
  token: localStorage.getItem("roundjob.token") || "",
  me: null,
  page: location.hash.replace("#/", "") || "dashboard",
  toast: "",
  modal: null,
  detail: null,
  jobPage: 1,
  logPage: 1,
  jobApp: "",
  logApp: "",
  cronCluster: "",
  cronNamespace: "",
  cache: {},
};

function t(key) {
  return (I18N[state.lang] && I18N[state.lang][key]) || I18N.zh[key] || key;
}

function esc(s) {
  return String(s ?? "").replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[c]));
}

function toast(msg) {
  state.toast = msg;
  let el = document.getElementById("toast");
  if (!el) {
    el = document.createElement("div");
    el.id = "toast";
    el.className = "toast";
    document.body.appendChild(el);
  }
  el.textContent = msg;
  clearTimeout(toast._t);
  toast._t = setTimeout(() => {
    state.toast = "";
    const node = document.getElementById("toast");
    if (node) node.remove();
  }, 3200);
}

async function api(path, opts = {}) {
  const headers = Object.assign({ "Content-Type": "application/json" }, opts.headers || {});
  if (state.token) headers.Authorization = "Bearer " + state.token;
  const res = await fetch(path, Object.assign({}, opts, { headers }));
  const text = await res.text();
  let data = null;
  if (text) {
    try { data = JSON.parse(text); } catch (e) { data = { error: text }; }
  }
  if (res.status === 401) {
    state.token = "";
    localStorage.removeItem("roundjob.token");
    state.me = null;
    render();
    throw new Error(t("loginTitle"));
  }
  if (!res.ok) throw new Error((data && data.error) || res.statusText);
  return data;
}

function go(page) {
  state.page = page;
  state.modal = null;
  state.detail = null;
  location.hash = "#/" + page;
  render();
}

function canWrite() {
  const role = state.me && state.me.role;
  return role === "ADMIN" || role === "OPERATOR";
}

function isAdmin() {
  return state.me && state.me.role === "ADMIN";
}

function pill(code, kind) {
  if (kind === "handle" && code === 0) return `<span class="pill warn">${esc(t("running"))}</span>`;
  if (kind === "trigger" && code === 0) return `<span class="pill warn">${esc(t("pending"))}</span>`;
  if (code === 200) return `<span class="pill good">${esc(t("success"))} ${code}</span>`;
  if (code >= 500) return `<span class="pill bad">${esc(t("failed"))} ${code}</span>`;
  return `<span class="pill">${esc(code)}</span>`;
}

function layout(title, hint, body) {
  const pages = [
    ["dashboard", t("dashboard")],
    ["apps", t("apps")],
    ["jobs", t("jobs")],
    ["logs", t("logs")],
  ];
  const k8s = [
    ["clusters", t("clusters")],
    ["cronjobs", t("cronjobs")],
  ];
  const item = (id, label) => `<button class="nav-btn ${state.page === id ? "active" : ""}" data-action="nav" data-page="${id}">${esc(label)}</button>`;
  return `
    <div class="shell">
      <aside class="sidebar">
        <div class="brand"><strong>RoundJob</strong><span>${esc(t("brandSub"))}</span></div>
        <div class="nav-label">「${esc(t("menuExec"))}」</div>
        ${pages.map(([id, label]) => item(id, label)).join("")}
        ${isAdmin() ? item("users", t("users")) : ""}
        <div class="nav-label">「${esc(t("menuK8s"))}」</div>
        ${k8s.map(([id, label]) => item(id, label)).join("")}
        <div class="side-foot">
          <div>${esc(state.me ? state.me.sub + " · " + state.me.role : "")}</div>
          <div class="mono" id="instance-line"></div>
          <button data-action="change-password" type="button">${esc(t("changePassword"))}</button>
          <button data-action="lang" type="button">${esc(t("lang"))}</button>
          <button data-action="logout" type="button">${esc(t("logout"))}</button>
        </div>
      </aside>
      <main class="main">
        <div class="top"><div><h1>${esc(title)}</h1>${hint ? `<p>${esc(hint)}</p>` : ""}</div></div>
        ${body}
      </main>
    </div>
    ${state.modal ? modalHTML(state.modal) : ""}`;
}

function modalHTML(m) {
  return `<div class="modal-back"><div class="modal"><h2>${esc(m.title)}</h2>${m.body}</div></div>`;
}

function loginView() {
  return `<div class="login-wrap"><form class="login" data-form="login">
    <h1>${esc(t("loginTitle"))}</h1>
    <p>${esc(t("loginHint"))}</p>
    <label class="field">${esc(t("username"))}<input name="username" autocomplete="username" required></label>
    <label class="field" style="margin-top:10px">${esc(t("password"))}<input name="password" type="password" autocomplete="current-password" required></label>
    <div class="row" style="margin-top:16px">
      <button class="btn" type="submit">${esc(t("signIn"))}</button>
      <button class="btn ghost" type="button" data-action="lang">${esc(t("lang"))}</button>
    </div>
  </form></div>`;
}

async function render() {
  const app = document.getElementById("app");
  if (!state.token) {
    app.innerHTML = loginView();
    return;
  }
  if (!state.me) {
    try { state.me = await api("/api/me"); }
    catch (e) { app.innerHTML = loginView(); return; }
  }
  const pages = {
    dashboard: renderDashboard,
    apps: renderApps,
    jobs: renderJobs,
    logs: renderLogs,
    users: renderUsers,
    clusters: renderClusters,
    cronjobs: renderCronJobs,
  };
  const fn = pages[state.page] || renderDashboard;
  app.innerHTML = `<div class="main"><p>${esc(t("refresh"))}…</p></div>`;
  try {
    app.innerHTML = await fn();
    const sys = state.cache.system || await api("/api/system");
    state.cache.system = sys;
    const line = document.getElementById("instance-line");
    if (line) line.textContent = sys.instanceId + " · " + sys.version;
    if (document.getElementById("k8s-cron-next")) refreshK8sPreview();
  } catch (e) {
    app.innerHTML = layout(t("dashboard"), "", `<div class="banner warn">${esc(e.message)}</div>`);
  }
}

async function renderDashboard() {
  const [stats, logs] = await Promise.all([
    api("/api/stats"),
    api("/api/logs?page=1&pageSize=8"),
  ]);
  const cards = [
    [t("enabledJobs"), stats.enabledJobs],
    [t("online"), stats.registryInstances],
    [t("triggers"), stats.triggers24h],
    [t("failures"), stats.failures24h + " / lock " + stats.lockConflicts],
  ].map(([k, v]) => `<div class="card"><div class="k">${esc(k)}</div><div class="v">${esc(v)}</div></div>`).join("");
  return layout(t("dashboard"), t("localNote"), `
    <div class="cards">${cards}</div>
    <h2>${esc(t("recent"))}</h2>
    ${logTable(logs.items || [])}
  `);
}

async function renderApps() {
  const data = await api("/api/apps");
  const items = data.items || [];
  const write = canWrite();
  const machines = await Promise.all(items.map(async (a) => {
    try { return (await api("/api/apps/" + encodeURIComponent(a.appName) + "/instances")).items || []; }
    catch (e) { return []; }
  }));
  const blocks = items.map((a, i) => {
    const rows = machines[i].map((m) => `<tr><td class="mono">${esc(m.address)}</td><td>${m.static ? esc(t("staticAddr")) : esc(m.ttlSeconds + "s")}</td></tr>`).join("");
    const actions = write ? `<button class="btn ghost small" data-action="edit-app" data-name="${esc(a.appName)}">${esc(t("edit"))}</button>
          <button class="btn bad small" data-action="delete-app" data-name="${esc(a.appName)}">${esc(t("del"))}</button>` : "";
    return `<div class="panel" style="margin-bottom:12px">
      <table><thead><tr><th>${esc(t("appName"))}</th><th>${esc(t("title"))}</th><th>${esc(t("addressType"))}</th><th></th></tr></thead>
      <tbody><tr>
        <td class="mono">${esc(a.appName)}</td>
        <td>${esc(a.title)}</td>
        <td>${a.addressType === 1 ? esc(t("manual")) : esc(t("auto"))}</td>
        <td class="actions">${actions}</td>
      </tr></tbody></table>
      <div style="padding:8px 12px"><strong>${esc(t("onlineMachines"))}</strong>
        ${rows ? `<table><tbody>${rows}</tbody></table>` : `<div class="empty">—</div>`}
      </div>
    </div>`;
  });
  state.cache.apps = items;
  return layout(t("apps"), "", `
    <div class="toolbar">
      ${write ? `<button class="btn" data-action="new-app">${esc(t("newApp"))}</button>` : ""}
      <button class="btn ghost" data-action="refresh">${esc(t("refresh"))}</button>
    </div>
    ${blocks.join("") || `<div class="panel"><div class="empty">${esc(t("emptyApps"))}</div></div>`}
  `);
}

async function renderJobs() {
  const apps = (await api("/api/apps")).items || [];
  state.cache.apps = apps;
  const q = state.jobApp ? "&app=" + encodeURIComponent(state.jobApp) : "";
  const data = await api(`/api/jobs?page=${state.jobPage}&pageSize=20${q}`);
  const jobPages = pageCount(data.pageSize, data.total);
  if (state.jobPage > jobPages) {
    state.jobPage = jobPages;
    return renderJobs();
  }
  const rows = (data.items || []).map((j) => `<tr>
    <td>${j.id}</td>
    <td>${esc(j.jobDesc)}<div class="mono">${esc(j.executorHandler)}</div></td>
    <td class="mono">${esc(j.appName)}</td>
    <td class="mono">${esc(j.cron)}</td>
    <td>${esc(j.routeStrategy)}</td>
    <td>${j.enabled ? `<span class="pill good">${esc(t("enabled"))}</span>` : `<span class="pill">${esc(t("disable"))}</span>`}</td>
    <td class="actions">${canWrite() ? `
      <button class="btn small" data-action="trigger-job" data-id="${j.id}">${esc(t("trigger"))}</button>
      <button class="btn ghost small" data-action="${j.enabled ? "disable-job" : "enable-job"}" data-id="${j.id}">${esc(j.enabled ? t("disable") : t("enable"))}</button>
      <button class="btn ghost small" data-action="edit-job" data-id="${j.id}">${esc(t("edit"))}</button>
      <button class="btn bad small" data-action="delete-job" data-id="${j.id}">${esc(t("del"))}</button>` : ""}
    </td>
  </tr>`).join("");
  const options = [`<option value="">${esc(t("filterApp"))}</option>`].concat(apps.map((a) => `<option value="${esc(a.appName)}" ${a.appName === state.jobApp ? "selected" : ""}>${esc(a.appName)}</option>`)).join("");
  return layout(t("jobs"), t("routeHelp"), `
    <div class="toolbar">
      ${canWrite() ? `<button class="btn" data-action="new-job">${esc(t("newJob"))}</button>` : ""}
      <select data-action="filter-job-app">${options}</select>
      <button class="btn ghost" data-action="refresh">${esc(t("refresh"))}</button>
    </div>
    <div class="panel">
      <table><thead><tr><th>ID</th><th>${esc(t("jobDesc"))}</th><th>App</th><th>Cron</th><th>${esc(t("route"))}</th><th></th><th></th></tr></thead>
      <tbody>${rows || `<tr><td colspan="7" class="empty">${esc(t("emptyJobs"))}</td></tr>`}</tbody></table>
      ${pager(data.page, data.pageSize, data.total, "job")}
    </div>
  `);
}

function logTable(items) {
  const rows = (items || []).map((l) => `<tr>
    <td class="mono">${esc(l.triggerTime || "")}</td>
    <td>${l.jobId}<div>${esc(l.appName)}</div></td>
    <td class="mono">${esc(l.executorHandler)}<div>${esc(l.executorAddress || "")}</div></td>
    <td>${esc(l.routeStrategy)}</td>
    <td>${pill(l.triggerCode, "trigger")}</td>
    <td>${l.handleCode === 0 && l.triggerCode !== 200 ? `<span class="pill">—</span>` : pill(l.handleCode, "handle")}</td>
    <td><button class="btn ghost small" data-action="open-log" data-id="${l.id}">${esc(t("execLog"))}</button></td>
  </tr>`).join("");
  return `<div class="panel"><table><thead><tr>
    <th>${esc(t("time"))}</th><th>Job</th><th>${esc(t("handler"))}</th><th>${esc(t("route"))}</th><th>${esc(t("triggerCode"))}</th><th>${esc(t("handleCode"))}</th><th></th>
  </tr></thead><tbody>${rows || `<tr><td colspan="7" class="empty">${esc(t("emptyLogs"))}</td></tr>`}</tbody></table></div>`;
}

async function renderLogs() {
  const q = state.logApp ? "&app=" + encodeURIComponent(state.logApp) : "";
  const data = await api(`/api/logs?page=${state.logPage}&pageSize=20${q}`);
  const logPages = pageCount(data.pageSize, data.total);
  if (state.logPage > logPages) {
    state.logPage = logPages;
    return renderLogs();
  }
  let detail = "";
  if (state.detail) {
    detail = `<div class="panel" style="margin-top:12px;padding:12px">
      <div class="row"><strong>log ${state.detail.id}</strong>
        ${canWrite() ? `<button class="btn warn small" data-action="kill-log" data-id="${state.detail.id}">${esc(t("kill"))}</button>` : ""}
        ${state.detail.execEnd ? "" : `<button class="btn ghost small" data-action="more-log" data-id="${state.detail.id}">${esc(state.detail.execLog ? t("loadMore") : t("execLog"))}</button>`}
      </div>
      <p class="help">${esc(t("triggerCode"))}</p>
      <div class="pre">${esc(state.detail.triggerMsg || "")}</div>
      <p class="help">${esc(t("handleCode"))} ${esc(state.detail.handleMsg || "")}</p>
      ${state.detail.execLog ? `<div class="pre">${esc(state.detail.execLog)}</div>` : ""}
    </div>`;
  }
  return layout(t("logs"), "", `
    <div class="toolbar">
      <input name="logApp" placeholder="${esc(t("filterApp"))}" value="${esc(state.logApp)}">
      <button class="btn ghost" data-action="filter-logs">${esc(t("load"))}</button>
      <button class="btn ghost" data-action="refresh">${esc(t("refresh"))}</button>
    </div>
    ${logTable(data.items)}
    ${pager(data.page, data.pageSize, data.total, "log")}
    ${detail}
  `);
}

function clusterConn(c) {
  if (c.inCluster) return t("inCluster");
  if (c.kubeconfigConfigured) return t("kubeconfigSet");
  return "—";
}

async function renderClusters() {
  const data = await api("/k8s/clusters");
  const admin = state.me && state.me.role === "ADMIN";
  const rows = (data.items || []).map((c) => `<tr>
    <td class="mono">${esc(c.name)}</td>
    <td class="mono">${esc(clusterConn(c))}</td>
    <td>${esc(c.namespaceAllowlist || "")}</td>
    <td class="actions">
      ${admin ? `<button class="btn ghost small" data-action="edit-cluster" data-name="${esc(c.name)}">${esc(t("edit"))}</button>
      <button class="btn bad small" data-action="delete-cluster" data-name="${esc(c.name)}">${esc(t("del"))}</button>` : ""}
    </td>
  </tr>`).join("");
  state.cache.clusters = data.items || [];
  return layout(t("clusters"), "", `
    <div class="banner warn">${esc(t("clusterHelp"))}</div>
    <div class="toolbar">${admin ? `<button class="btn" data-action="new-cluster">${esc(t("newCluster"))}</button>` : ""}</div>
    <div class="panel"><table><thead><tr><th>${esc(t("title"))}</th><th>${esc(t("kubeconfig"))}</th><th>${esc(t("allowlist"))}</th><th></th></tr></thead>
    <tbody>${rows || `<tr><td colspan="4" class="empty">—</td></tr>`}</tbody></table></div>
  `);
}

async function renderCronJobs() {
  const clusters = (await api("/k8s/clusters")).items || [];
  state.cache.clusters = clusters;
  if (!state.cronCluster && clusters[0]) state.cronCluster = clusters[0].name;
  let items = [];
  let err = "";
  if (state.cronCluster) {
    try {
      const q = new URLSearchParams({ cluster: state.cronCluster });
      if (state.cronNamespace) q.set("namespace", state.cronNamespace);
      items = (await api("/k8s/cronjobs?" + q.toString())).items || [];
    } catch (e) { err = e.message; }
  }
  const options = clusters.map((c) => `<option value="${esc(c.name)}" ${c.name === state.cronCluster ? "selected" : ""}>${esc(c.name)}</option>`).join("");
  const rows = items.map((c) => `<tr>
    <td>${esc(c.namespace)}</td>
    <td class="mono">${esc(c.name)}</td>
    <td class="mono">${esc(c.schedule)}</td>
    <td>${c.suspend ? `<span class="pill warn">${esc(t("suspend"))}</span>` : `<span class="pill good">${esc(t("activeState"))}</span>`}</td>
    <td>${esc(c.active)}</td>
    <td class="mono">${esc(c.lastScheduleTime || "")}</td>
    <td class="actions">${canWrite() ? `
      <button class="btn small" data-action="trigger-cj" data-ns="${esc(c.namespace)}" data-name="${esc(c.name)}">${esc(t("trigger"))}</button>
      <button class="btn ghost small" data-action="${c.suspend ? "resume-cj" : "suspend-cj"}" data-ns="${esc(c.namespace)}" data-name="${esc(c.name)}">${esc(c.suspend ? t("resume") : t("suspend"))}</button>
      <button class="btn ghost small" data-action="edit-cj" data-ns="${esc(c.namespace)}" data-name="${esc(c.name)}" data-schedule="${esc(c.schedule)}" data-policy="${esc(c.concurrencyPolicy || "Allow")}" data-tz="${esc(c.timeZone || "")}">${esc(t("edit"))}</button>` : ""}
    </td>
  </tr>`).join("");
  return layout(t("cronjobs"), "", `
    <div class="banner">${esc(t("k8sNote"))}</div>
    ${err ? `<div class="banner warn">${esc(err)}</div>` : ""}
    <div class="toolbar">
      <select data-action="pick-cluster">${options || `<option value="">—</option>`}</select>
      <input id="cron-ns" placeholder="${esc(t("namespace"))}" value="${esc(state.cronNamespace)}">
      <button class="btn ghost" data-action="load-cron">${esc(t("load"))}</button>
    </div>
    <div class="panel"><table><thead><tr>
      <th>${esc(t("namespace"))}</th><th>${esc(t("name"))}</th><th>${esc(t("schedule"))}</th><th></th><th>${esc(t("active"))}</th><th>${esc(t("last"))}</th><th></th>
    </tr></thead><tbody>${rows || `<tr><td colspan="7" class="empty">${esc(t("emptyCron"))}</td></tr>`}</tbody></table></div>
  `);
}

function triggerPathOptions(current) {
  const opts = [
    ["", t("triggerInherit")],
    ["/run", "/run (2.x)"],
    ["/trigger", "/trigger (3.5.0)"],
  ];
  if (current && current !== "/run" && current !== "/trigger") opts.push([current, current]);
  return opts.map(([v, label]) => `<option value="${esc(v)}" ${current === v ? "selected" : ""}>${esc(label)}</option>`).join("");
}

function triggerForm(id) {
  return `<form data-form="trigger" class="grid-form">
    <input type="hidden" name="id" value="${esc(id)}">
    <label class="field span-2">${esc(t("param"))}<input name="executorParam" placeholder="${esc(t("triggerParamHint"))}"></label>
    <div class="span-2 help">${esc(t("triggerParamHint"))}</div>
    <div class="span-2 modal-actions"><button class="btn" type="submit">${esc(t("trigger"))}</button><button class="btn ghost" type="button" data-action="modal-close">${esc(t("cancel"))}</button></div>
  </form>`;
}

function passwordForm() {
  return `<form data-form="password" class="grid-form">
    <label class="field span-2">${esc(t("currentPassword"))}<input name="currentPassword" type="password" required></label>
    <label class="field span-2">${esc(t("newPassword"))}<input name="newPassword" type="password" required minlength="8"></label>
    <div class="span-2 modal-actions"><button class="btn" type="submit">${esc(t("save"))}</button><button class="btn ghost" type="button" data-action="modal-close">${esc(t("cancel"))}</button></div>
  </form>`;
}

function userForm() {
  return `<form data-form="user" class="grid-form">
    <label class="field">${esc(t("username"))}<input name="username" required></label>
    <label class="field">${esc(t("password"))}<input name="password" type="password" required minlength="8"></label>
    <label class="field">${esc(t("role"))}<select name="role"><option>OPERATOR</option><option>VIEWER</option><option>ADMIN</option></select></label>
    <div class="span-2 modal-actions"><button class="btn" type="submit">${esc(t("save"))}</button><button class="btn ghost" type="button" data-action="modal-close">${esc(t("cancel"))}</button></div>
  </form>`;
}

async function renderUsers() {
  if (!isAdmin()) return layout(t("users"), "", `<div class="empty">—</div>`);
  const data = await api("/api/users");
  const rows = (data.items || []).map((u) => `<tr>
    <td>${u.id}</td><td class="mono">${esc(u.username)}</td><td>${esc(u.role)}</td>
    <td class="actions"><button class="btn bad small" data-action="delete-user" data-id="${u.id}">${esc(t("del"))}</button></td>
  </tr>`).join("");
  return layout(t("users"), "", `
    <div class="toolbar"><button class="btn" data-action="new-user">${esc(t("newUser"))}</button></div>
    <div class="panel"><table><thead><tr><th>ID</th><th>${esc(t("username"))}</th><th>${esc(t("role"))}</th><th></th></tr></thead>
    <tbody>${rows || `<tr><td colspan="4" class="empty">—</td></tr>`}</tbody></table></div>
  `);
}

function pageCount(size, total) {
  return Math.max(1, Math.ceil((total || 0) / (size || 20)));
}

function pager(page, size, total, kind) {
  const pages = pageCount(size, total);
  const prevDis = page <= 1 ? "disabled" : "";
  const nextDis = page >= pages ? "disabled" : "";
  return `<div class="pager"><button class="btn ghost small" data-action="page" data-kind="${kind}" data-dir="-1" data-pages="${pages}" ${prevDis}>${esc(t("prev"))}</button>
    <span>${page} / ${pages}</span>
    <button class="btn ghost small" data-action="page" data-kind="${kind}" data-dir="1" data-pages="${pages}" ${nextDis}>${esc(t("next"))}</button></div>`;
}

function appForm(a) {
  a = a || { addressType: 0, sortOrder: 0 };
  return `<form data-form="app" class="grid-form">
    <input type="hidden" name="original" value="${esc(a.appName || "")}">
    <label class="field">${esc(t("appName"))}<input name="appName" required value="${esc(a.appName || "")}" ${a.appName ? "readonly" : ""}></label>
    <label class="field">${esc(t("title"))}<input name="title" required value="${esc(a.title || "")}"></label>
    <label class="field">${esc(t("addressType"))}<select name="addressType">
      <option value="0" ${a.addressType === 0 ? "selected" : ""}>${esc(t("auto"))}</option>
      <option value="1" ${a.addressType === 1 ? "selected" : ""}>${esc(t("manual"))}</option>
    </select></label>
    <label class="field">${esc(t("sort"))}<input name="sortOrder" type="number" value="${esc(a.sortOrder || 0)}"></label>
    <label class="field span-2">${esc(t("addressList"))}<input name="addressList" value="${esc(a.addressList || "")}" placeholder="http://10.0.0.1:9999"></label>
    <label class="field span-2">${esc(t("triggerPath"))}<select name="triggerPath">${triggerPathOptions(a.triggerPath || "")}</select></label>
    <div class="span-2 help">${esc(t("manualHelp"))}</div>
    <div class="span-2 modal-actions"><button class="btn" type="submit">${esc(t("save"))}</button><button class="btn ghost" type="button" data-action="modal-close">${esc(t("cancel"))}</button></div>
  </form>`;
}

function jobForm(j) {
  j = Object.assign({
    cron: "0 0/1 * * * ?", routeStrategy: "APP_ROUND", blockStrategy: "SERIAL_EXECUTION",
    glueType: "BEAN", misfireStrategy: "DO_NOTHING", executorTimeout: 0, failRetryCount: 0, enabled: true,
  }, j || {});
  const apps = state.cache.apps || [];
  const opts = apps.map((a) => `<option value="${esc(a.appName)}" ${a.appName === j.appName ? "selected" : ""}>${esc(a.appName)}</option>`).join("");
  const strat = ["APP_ROUND", "JOB_ROUND", "RANDOM", "FAILOVER", "BUSYOVER"].map((s) => `<option ${j.routeStrategy === s ? "selected" : ""}>${s}</option>`).join("");
  const block = ["SERIAL_EXECUTION", "DISCARD_LATER", "COVER_EARLY"].map((s) => `<option ${j.blockStrategy === s ? "selected" : ""}>${s}</option>`).join("");
  return `<form data-form="job" class="grid-form">
    <input type="hidden" name="id" value="${esc(j.id || "")}">
    <label class="field">${esc(t("appName"))}<select name="appName" required>${opts}</select></label>
    <label class="field">${esc(t("jobDesc"))}<input name="jobDesc" required value="${esc(j.jobDesc || "")}"></label>
    <label class="field span-2">${esc(t("cron"))}<input name="cron" required value="${esc(j.cron || "")}"></label>
    <div class="span-2 help" id="cron-next">${esc(t("cronHelp"))}</div>
    <label class="field">${esc(t("route"))}<select name="routeStrategy">${strat}</select></label>
    <label class="field">${esc(t("block"))}<select name="blockStrategy">${block}</select></label>
    <label class="field">${esc(t("handler"))}<input name="executorHandler" required value="${esc(j.executorHandler || "demoJobHandler")}"></label>
    <label class="field">${esc(t("author"))}<input name="author" value="${esc(j.author || "")}"></label>
    <label class="field span-2">${esc(t("param"))}<input name="executorParam" value="${esc(j.executorParam || "")}"></label>
    <label class="field">${esc(t("timeout"))}<input name="executorTimeout" type="number" min="0" value="${esc(j.executorTimeout || 0)}"></label>
    <label class="field">${esc(t("retry"))}<input name="failRetryCount" type="number" min="0" max="10" value="${esc(j.failRetryCount || 0)}"></label>
    <label class="field">${esc(t("alarm"))}<input name="alarmEmail" value="${esc(j.alarmEmail || "")}"></label>
    <div class="span-2 help">${esc(t("alarmHelp"))}</div>
    <label class="field check span-2"><input name="enabled" type="checkbox" ${j.enabled ? "checked" : ""}> ${esc(t("enabled"))}</label>
    <div class="span-2 help">${esc(t("blockHelp"))}</div>
    <div class="span-2 modal-actions"><button class="btn" type="submit">${esc(t("save"))}</button><button class="btn ghost" type="button" data-action="modal-close">${esc(t("cancel"))}</button></div>
  </form>`;
}

function clusterForm(c) {
  c = c || { namespaceAllowlist: "default" };
  return `<form data-form="cluster" class="grid-form">
    <input type="hidden" name="original" value="${esc(c.name || "")}">
    <label class="field">${esc(t("title"))}<input name="name" required value="${esc(c.name || "")}" ${c.name ? "readonly" : ""} placeholder="dev"></label>
    <label class="field">${esc(t("apiServer"))}<input name="apiServer" value="${esc(c.apiServer || "")}"></label>
    <label class="field span-2">${esc(t("kubeconfig"))}<input name="kubeconfigPath" value="" placeholder="${esc(c.kubeconfigConfigured ? t("kubeconfigKeep") : "/var/run/roundjob/kubeconfig")}"></label>
    <label class="field span-2">${esc(t("allowlist"))}<input name="namespaceAllowlist" value="${esc(c.namespaceAllowlist || "")}" placeholder="default,jobs"></label>
    <label class="field span-2"><span><input name="inCluster" type="checkbox" ${c.inCluster ? "checked" : ""}> ${esc(t("inCluster"))}</span></label>
    <div class="span-2 help">${esc(t("allowHelp"))}</div>
    <div class="span-2 modal-actions"><button class="btn" type="submit">${esc(t("save"))}</button><button class="btn ghost" type="button" data-action="modal-close">${esc(t("cancel"))}</button></div>
  </form>`;
}

function cronForm(c) {
  c = c || {};
  const policy = c.concurrencyPolicy || "Allow";
  const policies = ["Allow", "Forbid", "Replace"].map((p) => `<option ${p === policy ? "selected" : ""}>${p}</option>`).join("");
  const limit = (v) => (v === undefined || v === null ? "" : String(v));
  return `<form data-form="cronjob" class="grid-form">
    <input type="hidden" name="namespace" value="${esc(c.namespace)}">
    <input type="hidden" name="name" value="${esc(c.name)}">
    <label class="field span-2">${esc(t("schedule"))}<input name="schedule" required value="${esc(c.schedule || "")}"></label>
    <label class="field">${esc(t("timeZone"))}<input name="timeZone" value="${esc(c.timeZone || "")}" placeholder="UTC"></label>
    <label class="field">${esc(t("concurrency"))}<select name="concurrencyPolicy">${policies}</select></label>
    <div class="span-2 help">${esc(t("scheduleHelp"))}</div>
    <div class="span-2 help" id="k8s-cron-next"></div>
    <label class="field">successfulJobsHistoryLimit<input name="successfulJobsHistoryLimit" type="number" min="0" max="100" step="1" value="${esc(limit(c.successfulJobsHistoryLimit))}"></label>
    <label class="field">failedJobsHistoryLimit<input name="failedJobsHistoryLimit" type="number" min="0" max="100" step="1" value="${esc(limit(c.failedJobsHistoryLimit))}"></label>
    <div class="span-2 modal-actions"><button class="btn" type="submit">${esc(t("save"))}</button><button class="btn ghost" type="button" data-action="modal-close">${esc(t("cancel"))}</button></div>
  </form>`;
}

function optionalLimit(fd, name) {
  const raw = fd.get(name);
  if (raw == null || String(raw).trim() === "") return undefined;
  const n = Number(raw);
  if (!Number.isFinite(n)) return undefined;
  return n;
}

document.getElementById("app").addEventListener("click", async (ev) => {
  const btn = ev.target.closest("[data-action]");
  if (!btn) return;
  const action = btn.dataset.action;
  try {
    if (action === "nav") return go(btn.dataset.page);
    if (action === "lang") {
      state.lang = state.lang === "zh" ? "en" : "zh";
      localStorage.setItem("roundjob.lang", state.lang);
      document.documentElement.lang = state.lang === "zh" ? "zh-CN" : "en";
      return render();
    }
    if (action === "logout") {
      state.token = ""; state.me = null;
      localStorage.removeItem("roundjob.token");
      return render();
    }
    if (action === "refresh" || action === "modal-close") {
      state.modal = null;
      return render();
    }
    if (action === "new-app") { state.modal = { title: t("newApp"), body: appForm(null) }; return render(); }
    if (action === "edit-app") {
      const a = (state.cache.apps || []).find((x) => x.appName === btn.dataset.name);
      state.modal = { title: t("edit"), body: appForm(a) };
      return render();
    }
    if (action === "delete-app") {
      if (!confirm(t("confirmDel"))) return;
      await api("/api/apps/" + encodeURIComponent(btn.dataset.name), { method: "DELETE" });
      return render();
    }
    if (action === "new-job") {
      if (!state.cache.apps) state.cache.apps = (await api("/api/apps")).items || [];
      state.modal = { title: t("newJob"), body: jobForm({ appName: state.jobApp }) };
      return render();
    }
    if (action === "edit-job") {
      const j = await api("/api/jobs/" + btn.dataset.id);
      state.modal = { title: t("edit"), body: jobForm(j) };
      return render();
    }
    if (action === "delete-job") {
      if (!confirm(t("confirmDel"))) return;
      await api("/api/jobs/" + btn.dataset.id, { method: "DELETE" });
      return render();
    }
    if (action === "enable-job" || action === "disable-job") {
      await api(`/api/jobs/${btn.dataset.id}/${action === "enable-job" ? "enable" : "disable"}`, { method: "POST", body: "{}" });
      return render();
    }
    if (action === "trigger-job") {
      state.modal = { title: t("trigger"), body: triggerForm(btn.dataset.id) };
      return render();
    }
    if (action === "change-password") {
      state.modal = { title: t("changePassword"), body: passwordForm() };
      return render();
    }
    if (action === "new-user") {
      state.modal = { title: t("newUser"), body: userForm() };
      return render();
    }
    if (action === "delete-user") {
      if (!confirm(t("confirmDel"))) return;
      await api("/api/users/" + btn.dataset.id, { method: "DELETE" });
      return render();
    }
    if (action === "filter-job-app") return;
    if (action === "filter-logs") {
      const input = document.querySelector('input[name="logApp"]');
      state.logApp = input ? input.value.trim() : "";
      state.logPage = 1;
      return render();
    }
    if (action === "open-log" || action === "more-log") {
      const prev = state.detail && String(state.detail.id) === String(btn.dataset.id) ? state.detail : null;
      const log = await api("/api/logs/" + btn.dataset.id);
      if (action === "more-log" && prev) {
        log.execLog = prev.execLog || "";
        log.execNext = prev.execNext || 1;
        log.execEnd = !!prev.execEnd;
      }
      if (!log.execEnd) {
        const from = action === "more-log" && log.execNext ? log.execNext : 1;
        try {
          const body = await api("/api/logs/" + btn.dataset.id + "/executor-log?fromLineNum=" + from);
          log.execLog = (log.execLog || "") + (body.logContent || "");
          const to = Number(body.toLineNum || 0);
          log.execNext = (to > 0 ? to : from) + 1;
          log.execEnd = !!body.isEnd;
        } catch (e) { log.execLog = (log.execLog || "") + e.message; log.execEnd = true; }
      }
      state.page = "logs";
      state.detail = log;
      location.hash = "#/logs";
      return render();
    }
    if (action === "kill-log") {
      const res = await api("/api/logs/" + btn.dataset.id + "/kill", { method: "POST", body: "{}" });
      toast("kill " + res.code + " " + (res.message || ""));
      return;
    }
    if (action === "page") {
      if (btn.disabled) return;
      const dir = Number(btn.dataset.dir);
      const pages = Number(btn.dataset.pages) || 1;
      if (btn.dataset.kind === "job") state.jobPage = Math.min(pages, Math.max(1, state.jobPage + dir));
      else state.logPage = Math.min(pages, Math.max(1, state.logPage + dir));
      return render();
    }
    if (action === "new-cluster") { state.modal = { title: t("newCluster"), body: clusterForm(null) }; return render(); }
    if (action === "edit-cluster") {
      const c = (state.cache.clusters || []).find((x) => x.name === btn.dataset.name);
      state.modal = { title: t("edit"), body: clusterForm(c) };
      return render();
    }
    if (action === "delete-cluster") {
      if (!confirm(t("confirmDel"))) return;
      await api("/k8s/clusters/" + encodeURIComponent(btn.dataset.name), { method: "DELETE" });
      return render();
    }
    if (action === "pick-cluster") return;
    if (action === "load-cron") {
      const sel = document.querySelector("[data-action=pick-cluster]");
      const ns = document.getElementById("cron-ns");
      if (sel) state.cronCluster = sel.value;
      if (ns) state.cronNamespace = ns.value.trim();
      return render();
    }
    if (action === "suspend-cj" || action === "resume-cj" || action === "trigger-cj") {
      const path = `/k8s/cronjobs/${encodeURIComponent(state.cronCluster)}/${encodeURIComponent(btn.dataset.ns)}/${encodeURIComponent(btn.dataset.name)}`;
      if (action === "trigger-cj") {
        const res = await api(path + "/trigger", { method: "POST", body: "{}" });
        toast(res.jobName || "ok");
      } else {
        await api(path + (action === "suspend-cj" ? "/suspend" : "/resume"), { method: "POST", body: "{}" });
      }
      return render();
    }
    if (action === "edit-cj") {
      const cj = await api(`/k8s/cronjobs/${encodeURIComponent(state.cronCluster)}/${encodeURIComponent(btn.dataset.ns)}/${encodeURIComponent(btn.dataset.name)}`);
      state.modal = { title: t("edit"), body: cronForm(cj) };
      return render();
    }
  } catch (e) {
    toast(e.message);
  }
});

document.getElementById("app").addEventListener("change", (ev) => {
  if (ev.target.matches("[data-action=filter-job-app]")) {
    state.jobApp = ev.target.value;
    state.jobPage = 1;
    render();
  }
  if (ev.target.matches("[data-action=pick-cluster]")) {
    state.cronCluster = ev.target.value;
    render();
  }
});

document.getElementById("app").addEventListener("input", (ev) => {
  if (!ev.target.matches('input[name="cron"]')) return;
  clearTimeout(inputPreview._t);
  const expr = ev.target.value;
  inputPreview._t = setTimeout(async () => {
    const box = document.getElementById("cron-next");
    if (!box) return;
    try {
      const data = await api("/api/cron/next?n=5&expr=" + encodeURIComponent(expr));
      box.textContent = t("nextFire") + ": " + (data.next || []).join("  ");
    } catch (e) {
      box.textContent = e.message;
    }
  }, 250);
});
function inputPreview() {}

let k8sPreviewSeq = 0;
let k8sPreviewTimer = 0;
function scheduleK8sPreview() {
  clearTimeout(k8sPreviewTimer);
  k8sPreviewTimer = setTimeout(refreshK8sPreview, 250);
}
async function refreshK8sPreview() {
  const seq = ++k8sPreviewSeq;
  const form = document.querySelector('form[data-form="cronjob"]');
  const box = document.getElementById("k8s-cron-next");
  if (!form || !box) return;
  const schedule = (form.querySelector('input[name="schedule"]') || {}).value || "";
  const timeZone = ((form.querySelector('input[name="timeZone"]') || {}).value || "").trim();
  const q = new URLSearchParams({ n: "5", schedule });
  if (timeZone) q.set("timeZone", timeZone);
  try {
    const data = await api("/k8s/cron/next?" + q.toString());
    if (seq !== k8sPreviewSeq) return;
    const zone = data.timeZone ? data.timeZone : t("k8sLocalZone");
    box.textContent = t("nextFire") + " (" + zone + "): " + (data.next || []).join("  ");
  } catch (e) {
    if (seq !== k8sPreviewSeq) return;
    box.textContent = e.message;
  }
}

document.getElementById("app").addEventListener("input", (ev) => {
  if (!ev.target.closest('form[data-form="cronjob"]')) return;
  if (!ev.target.matches('input[name="schedule"], input[name="timeZone"]')) return;
  scheduleK8sPreview();
});

document.getElementById("app").addEventListener("submit", async (ev) => {
  const form = ev.target.closest("form");
  if (!form) return;
  ev.preventDefault();
  const fd = new FormData(form);
  try {
    if (form.dataset.form === "login") {
      const data = await api("/api/login", { method: "POST", body: JSON.stringify({ username: fd.get("username"), password: fd.get("password") }) });
      state.token = data.token;
      localStorage.setItem("roundjob.token", data.token);
      state.me = { sub: data.username, role: data.role };
      state.page = "dashboard";
      location.hash = "#/dashboard";
      return render();
    }
    if (form.dataset.form === "app") {
      const body = {
        appName: String(fd.get("appName") || "").trim(),
        title: String(fd.get("title") || "").trim(),
        addressType: Number(fd.get("addressType")),
        addressList: String(fd.get("addressList") || ""),
        sortOrder: Number(fd.get("sortOrder") || 0),
        triggerPath: String(fd.get("triggerPath") || ""),
      };
      const original = fd.get("original");
      if (original) await api("/api/apps/" + encodeURIComponent(original), { method: "PUT", body: JSON.stringify(body) });
      else await api("/api/apps", { method: "POST", body: JSON.stringify(body) });
      state.modal = null;
      return render();
    }
    if (form.dataset.form === "job") {
      const body = {
        appName: fd.get("appName"),
        jobDesc: fd.get("jobDesc"),
        cron: fd.get("cron"),
        routeStrategy: fd.get("routeStrategy"),
        blockStrategy: fd.get("blockStrategy"),
        executorHandler: fd.get("executorHandler"),
        executorParam: fd.get("executorParam") || "",
        executorTimeout: Number(fd.get("executorTimeout") || 0),
        failRetryCount: Number(fd.get("failRetryCount") || 0),
        author: fd.get("author") || "",
        alarmEmail: fd.get("alarmEmail") || "",
        glueType: "BEAN",
        misfireStrategy: "DO_NOTHING",
        enabled: fd.get("enabled") === "on",
      };
      const id = fd.get("id");
      if (id) await api("/api/jobs/" + id, { method: "PUT", body: JSON.stringify(body) });
      else await api("/api/jobs", { method: "POST", body: JSON.stringify(body) });
      state.modal = null;
      return render();
    }
    if (form.dataset.form === "trigger") {
      const param = String(fd.get("executorParam") || "");
      const body = {};
      if (param !== "") body.executorParam = param;
      const log = await api("/api/jobs/" + fd.get("id") + "/trigger", { method: "POST", body: JSON.stringify(body) });
      state.modal = null;
      toast("log " + log.id + " → " + (log.executorAddress || log.triggerCode));
      return render();
    }
    if (form.dataset.form === "password") {
      await api("/api/me/password", { method: "POST", body: JSON.stringify({
        currentPassword: fd.get("currentPassword"),
        newPassword: fd.get("newPassword"),
      }) });
      state.modal = null;
      toast(t("save"));
      return render();
    }
    if (form.dataset.form === "user") {
      await api("/api/users", { method: "POST", body: JSON.stringify({
        username: fd.get("username"),
        password: fd.get("password"),
        role: fd.get("role"),
      }) });
      state.modal = null;
      return render();
    }
    if (form.dataset.form === "cluster") {
      const body = {
        name: String(fd.get("name") || "").trim(),
        apiServer: String(fd.get("apiServer") || "").trim(),
        kubeconfigPath: String(fd.get("kubeconfigPath") || "").trim(),
        namespaceAllowlist: String(fd.get("namespaceAllowlist") || "").trim(),
        inCluster: fd.get("inCluster") === "on",
      };
      const original = fd.get("original");
      if (original) await api("/k8s/clusters/" + encodeURIComponent(original), { method: "PUT", body: JSON.stringify(body) });
      else await api("/k8s/clusters", { method: "POST", body: JSON.stringify(body) });
      state.modal = null;
      return render();
    }
    if (form.dataset.form === "cronjob") {
      const ns = fd.get("namespace");
      const name = fd.get("name");
      const body = {
        schedule: fd.get("schedule"),
        timeZone: String(fd.get("timeZone") || "").trim(),
        concurrencyPolicy: fd.get("concurrencyPolicy"),
      };
      const successLimit = optionalLimit(fd, "successfulJobsHistoryLimit");
      const failedLimit = optionalLimit(fd, "failedJobsHistoryLimit");
      if (successLimit !== undefined) body.successfulJobsHistoryLimit = successLimit;
      if (failedLimit !== undefined) body.failedJobsHistoryLimit = failedLimit;
      await api(`/k8s/cronjobs/${encodeURIComponent(state.cronCluster)}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`, {
        method: "PUT", body: JSON.stringify(body),
      });
      state.modal = null;
      return render();
    }
  } catch (e) {
    toast(e.message);
  }
});

window.addEventListener("hashchange", () => {
  const page = location.hash.replace("#/", "");
  if (page && page !== state.page) {
    state.page = page;
    state.modal = null;
    state.detail = null;
    render();
  }
});

document.documentElement.lang = state.lang === "zh" ? "zh-CN" : "en";
render();
