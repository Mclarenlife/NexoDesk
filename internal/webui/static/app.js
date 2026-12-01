'use strict';

(() => {
  const $ = (id) => document.getElementById(id);
  const state = { csrf: '', authenticated: false, generation: 0, devices: [], commands: [], logs: [], filter: 'all', search: '', refreshing: false, pending: null, actionBusy: false, enrollBusy: false };
  const actionLabels = { get_status: '查询状态', shutdown: '关机', restart: '重启', revoke: '解绑设备' };
  const statusLabels = { queued: '等待下发', dispatched: '已下发', simulated: '已模拟', accepted: '系统已接受', succeeded: '查询完成', failed: '执行失败', expired: '已过期', unknown: '结果未知', cancelled: '已取消' };
  const auditLabels = { login: '管理员登录', login_failed: '登录失败', logout: '退出登录', enrollment_created: '创建注册码', device_enrolled: '设备注册', device_revoked: '设备解绑', command_created: '提交指令', command_result: '指令结果', auth_failed: '认证失败' };
  let toastTimer;

  function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = String(text);
    return node;
  }

  function dateTime(value) {
    if (!value) return '尚未收到心跳';
    const date = new Date(Number(value) * 1000);
    return Number.isNaN(date.getTime()) ? '时间未知' : date.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
  }

  function toast(message, error = false) {
    clearTimeout(toastTimer);
    $('toast').textContent = message;
    $('toast').classList.toggle('is-error', error);
    $('toast').hidden = false;
    toastTimer = setTimeout(() => { $('toast').hidden = true; }, 4500);
  }

  function showLogin(message = '') {
    state.authenticated = false;
    state.csrf = '';
    state.generation += 1;
    state.devices = [];
    state.commands = [];
    state.logs = [];
    state.pending = null;
    document.querySelectorAll('dialog[open]').forEach((dialog) => dialog.close());
    $('enroll-token').value = '';
    $('app-view').hidden = true;
    $('boot').hidden = true;
    $('login-view').hidden = false;
    $('login-error').textContent = message;
    $('login-error').hidden = !message;
    $('password').value = '';
    $('login-submit').disabled = false;
    $('login-submit').textContent = '进入工作台 →';
    $('password').focus();
  }

  async function api(path, options = {}) {
    const generation = state.generation;
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 12000);
    const headers = { Accept: 'application/json' };
    if (options.body !== undefined) headers['Content-Type'] = 'application/json';
    if (state.csrf && options.method && options.method !== 'GET') headers['X-CSRF-Token'] = state.csrf;
    try {
      const response = await fetch(path, { method: options.method || 'GET', credentials: 'same-origin', cache: 'no-store', headers, body: options.body === undefined ? undefined : JSON.stringify(options.body), signal: controller.signal });
      let data;
      try { data = await response.json(); } catch (_) { data = {}; }
      if (!response.ok) {
        if (response.status === 401 && state.authenticated && generation === state.generation) showLogin('登录已过期，请重新输入密码。');
        const error = new Error(data.error || `请求未完成（${response.status}）`);
        error.status = response.status;
        throw error;
      }
      return data;
    } catch (error) {
      if (error.name === 'AbortError') throw new Error('连接超时，请检查网络后重试。');
      if (error instanceof TypeError) throw new Error('无法连接服务端，请检查网络后重试。');
      throw error;
    } finally { clearTimeout(timeout); }
  }

  async function enterApp(csrf) {
    if (typeof csrf !== 'string' || !csrf) throw new Error('服务端未返回有效会话，请重新登录。');
    state.csrf = csrf;
    state.authenticated = true;
    state.generation += 1;
    $('password').value = '';
    $('login-view').hidden = true;
    $('boot').hidden = true;
    $('app-view').hidden = false;
    $('guide-server').textContent = location.origin;
    await refresh();
  }

  function switchPage(page) {
    const labels = { devices: '我的设备', activity: '操作记录', guide: '接入指南' };
    if (!labels[page]) return;
    document.querySelectorAll('.page').forEach((node) => { node.hidden = node.id !== `page-${page}`; });
    document.querySelectorAll('[data-page]').forEach((button) => {
      const selected = button.dataset.page === page;
      button.classList.toggle('selected', selected);
      if (selected) button.setAttribute('aria-current', 'page'); else button.removeAttribute('aria-current');
    });
    $('breadcrumb-current').textContent = labels[page];
  }

  async function refresh() {
    if (!state.authenticated || state.refreshing) return;
    const generation = state.generation;
    state.refreshing = true;
    $('refresh').disabled = true;
    $('sync-label').textContent = '正在同步';
    try {
      const [devices, commands, logs] = await Promise.all([api('/api/v1/devices'), api('/api/v1/commands'), api('/api/v1/audit-logs')]);
      if (!state.authenticated || generation !== state.generation) return;
      if (!Array.isArray(devices.devices) || !Array.isArray(commands.commands) || !Array.isArray(logs.logs)) throw new Error('服务端返回的数据格式不完整。');
      state.devices = devices.devices;
      state.commands = commands.commands;
      state.logs = logs.logs;
      renderDevices();
      renderActivity();
      $('page-error').hidden = true;
      $('sync-dot').className = 'small-dot';
      $('sync-label').textContent = `已同步 ${new Date().toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })}`;
    } catch (error) {
      if (generation !== state.generation) return;
      $('page-error').textContent = `${error.message} 当前显示的是上次同步结果，设备状态可能已变化。`;
      $('page-error').hidden = false;
      $('sync-dot').className = 'small-dot error';
      $('sync-label').textContent = '同步失败';
    } finally {
      state.refreshing = false;
      $('refresh').disabled = false;
    }
  }

  function deviceName(id) {
    const device = state.devices.find((item) => item.id === id);
    return device ? (device.name || device.hostname || device.id) : (id || '系统');
  }

  function addMeta(list, label, value) {
    list.append(element('dt', '', label));
    const description = element('dd');
    if (value instanceof Node) description.append(value); else description.textContent = value || '未设置';
    list.append(description);
  }

  function button(label, className, callback, disabled = false) {
    const node = element('button', className, label);
    node.type = 'button';
    node.disabled = disabled;
    node.addEventListener('click', callback);
    return node;
  }

  function renderDevices() {
    const active = state.devices.filter((device) => !device.revoked);
    const online = active.filter((device) => device.online);
    $('stat-total').textContent = active.length;
    $('stat-online').textContent = online.length;
    $('stat-offline').textContent = active.length - online.length;
    $('stat-power').textContent = active.filter((device) => device.power_enabled).length;
    $('nav-device-count').textContent = active.length;
    const search = state.search.toLocaleLowerCase();
    const filtered = state.devices.filter((device) => {
      if (state.filter === 'revoked') { if (!device.revoked) return false; }
      else if (device.revoked) return false;
      if (state.filter === 'online' && !device.online) return false;
      if (state.filter === 'offline' && device.online) return false;
      return [device.name, device.hostname, device.rustdesk_id, device.id, device.os].some((value) => String(value || '').toLocaleLowerCase().includes(search));
    }).sort((a, b) => Number(Boolean(b.online)) - Number(Boolean(a.online)) || String(a.name || a.hostname).localeCompare(String(b.name || b.hostname), 'zh-CN'));
    const fragment = document.createDocumentFragment();
    filtered.forEach((device) => {
      const card = element('article', `device-card${device.revoked ? ' revoked-card' : ''}`);
      const header = element('div', 'device-header');
      const os = String(device.os || '').toLowerCase();
      const isMac = os === 'darwin' || os.includes('mac');
      header.append(element('span', `device-icon${isMac ? ' mac' : ''}`, isMac ? 'M' : os.includes('windows') ? 'W' : 'L'));
      const title = element('div', 'device-title');
      const name = device.name || device.hostname || device.id;
      const heading = element('h3', '', name);
      heading.title = name;
      title.append(heading, element('p', '', isMac ? 'macOS' : os.includes('windows') ? 'Windows' : device.os || '未知系统'));
      header.append(title);
      const status = element('span', `status${device.online && !device.revoked ? ' online' : ''}`);
      status.append(element('i', `small-dot${device.online && !device.revoked ? '' : ' neutral'}`), document.createTextNode(device.revoked ? '已解绑' : device.online ? '在线' : '离线'));
      header.append(status);
      card.append(header);
      const meta = element('dl', 'device-meta');
      const idRow = element('span', 'id-row');
      idRow.append(element('span', device.rustdesk_id ? 'rustdesk-id' : '', device.rustdesk_id || '未填写'));
      if (device.rustdesk_id) {
        const copy = button('复制', 'copy-small', () => copyText(String(device.rustdesk_id), 'RustDesk ID 已复制'));
        copy.setAttribute('aria-label', `复制 ${name} 的 RustDesk ID`);
        idRow.append(copy);
      }
      addMeta(meta, 'RustDesk ID', idRow);
      addMeta(meta, '主机名称', device.hostname);
      addMeta(meta, '最近心跳', dateTime(device.last_seen_at));
      card.append(meta);
      card.append(element('div', `mode-label${device.power_enabled ? ' live' : ''}`, device.revoked ? '管理凭证已撤销 · 不再接收指令' : device.power_enabled ? '已开启真实电源操作 · 操作前请保存工作' : '模拟模式 · 关机和重启不会实际执行'));
      const actions = element('div', 'device-actions');
      const disabled = !device.online || Boolean(device.revoked);
      actions.append(button('查询状态', 'button subtle', () => requestStatus(device), disabled), button('重启', 'button subtle', () => confirmAction(device, 'restart'), disabled), button('关机', 'button subtle text-danger', () => confirmAction(device, 'shutdown'), disabled));
      card.append(actions);
      const bottom = element('div', 'device-bottom');
      bottom.append(element('span', '', `AGENT ${device.agent_version || '未知版本'}`));
      if (!device.revoked) bottom.append(button('解绑设备', 'revoke-button', () => confirmAction(device, 'revoke')));
      card.append(bottom);
      fragment.append(card);
    });
    $('device-list').replaceChildren(fragment);
    $('devices-empty').hidden = filtered.length > 0;
    const firstDevice = !active.length && state.filter === 'all' && !state.search;
    $('empty-title').textContent = firstDevice ? '让第一台设备加入工作台' : '没有匹配的设备';
    $('empty-description').textContent = firstDevice ? '创建一次性注册码，在你的电脑上运行 Agent，即可查看在线状态和发送管理指令。' : '试试其他状态筛选，或更换设备名称、主机名与 ID 关键词。';
    $('empty-add-device').hidden = !firstDevice;
  }

  function renderActivity() {
    const commands = document.createDocumentFragment();
    state.commands.forEach((command) => {
      const row = element('tr');
      const target = element('td');
      target.append(element('strong', '', deviceName(command.device_id)), element('small', '', actionLabels[command.action] || command.action || '未知指令'));
      const status = element('td');
      const tone = ['succeeded', 'simulated'].includes(command.status) ? ' good' : ['failed', 'expired', 'cancelled'].includes(command.status) ? ' bad' : ['unknown', 'accepted'].includes(command.status) ? ' warning' : '';
      status.append(element('span', `command-status${tone}`, statusLabels[command.status] || command.status || '未知'));
      row.append(target, status, element('td', '', dateTime(command.created_at)), element('td', '', command.result || '等待设备返回结果'));
      commands.append(row);
    });
    $('commands-body').replaceChildren(commands);
    $('commands-empty').hidden = state.commands.length > 0;
    const logs = document.createDocumentFragment();
    state.logs.forEach((log) => {
      const row = element('div', 'audit-item');
      row.append(element('span', 'audit-dot'));
      const copy = element('div', 'audit-text');
      copy.append(element('strong', '', auditLabels[log.action] || log.action || '系统事件'));
      const detail = [log.device_id ? deviceName(log.device_id) : '', log.detail].filter(Boolean).join(' · ');
      if (detail) copy.append(element('p', '', detail));
      row.append(copy, element('time', '', dateTime(log.created_at)));
      logs.append(row);
    });
    $('audit-list').replaceChildren(logs);
    $('audit-empty').hidden = state.logs.length > 0;
  }

  async function copyText(text, message) {
    try {
      if (!navigator.clipboard || !navigator.clipboard.writeText) throw new Error('unavailable');
      await navigator.clipboard.writeText(text);
      toast(message);
    } catch (_) { toast('浏览器未允许自动复制，请选中文本手动复制。', true); }
  }

  function requestID() {
    if (typeof crypto.randomUUID === 'function') return crypto.randomUUID();
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
  }

  async function addDevice() {
    if (state.enrollBusy) return;
    const generation = state.generation;
    state.enrollBusy = true;
    $('add-device').disabled = true;
    $('empty-add-device').disabled = true;
    try {
      const data = await api('/api/v1/enrollment-tokens', { method: 'POST', body: {} });
      if (!state.authenticated || state.generation !== generation) return;
      if (typeof data.token !== 'string' || !data.token) throw new Error('服务端未返回注册码。');
      $('enroll-token').value = data.token;
      $('enroll-expiry').textContent = `有效期至 ${dateTime(data.expires_at)} · 仅限一台设备使用`;
      $('enroll-dialog').showModal();
      refresh();
    } catch (error) { if (generation === state.generation) toast(error.message, true); }
    finally { state.enrollBusy = false; $('add-device').disabled = false; $('empty-add-device').disabled = false; }
  }

  function confirmAction(device, action) {
    if (state.actionBusy || device.revoked || (action !== 'revoke' && !device.online)) return;
    // Freeze the exact authorization shown in this confirmation. A later
    // heartbeat or Agent restart must never promote a simulation to real power.
    state.pending = { device: { ...device }, action, requestID: requestID(), allowPower: ['shutdown', 'restart'].includes(action) && device.power_enabled === true };
    const label = actionLabels[action];
    $('confirm-title').textContent = action === 'revoke' ? '解绑这台设备？' : `确认${label}这台设备？`;
    $('confirm-description').textContent = action === 'revoke' ? '撤销 Agent 的管理凭证。若要重新加入，需要再次注册。' : '请核对目标设备与当前执行模式。';
    $('confirm-details').replaceChildren(document.createTextNode(device.name || device.hostname || device.id), element('small', '', `${device.os || '未知系统'} · ${device.hostname || device.id}`));
    $('confirm-warning').textContent = action === 'revoke' ? '解绑仅撤销 NexoDesk Agent 管理权限，不会卸载 Agent，也不会撤销 RustDesk 访问权限或改变它的密码。已送达的任务无法保证撤回。' : device.power_enabled ? `这是真实${label}操作：Agent 收到后会立即向系统发起请求，请先保存目标电脑上的工作。设备断开后，需要等待重启或通过已配置的方式开机。` : `当前为模拟模式：Agent 将记录${label}指令，但不会实际${label}设备。`;
    $('confirm-error').hidden = true;
    $('confirm-submit').textContent = action === 'revoke' ? '确认解绑' : device.power_enabled ? `确认${label}` : `发送模拟${label}`;
    $('confirm-submit').disabled = false;
    $('confirm-dialog').showModal();
  }

  async function performAction() {
    if (!state.pending || state.actionBusy) return;
    const pending = state.pending;
    const generation = state.generation;
    state.actionBusy = true;
    $('confirm-submit').disabled = true;
    $('confirm-error').hidden = true;
    try {
      const path = `/api/v1/devices/${encodeURIComponent(pending.device.id)}/${pending.action === 'revoke' ? 'revoke' : 'commands'}`;
      const body = pending.action === 'revoke' ? {} : { action: pending.action, request_id: pending.requestID, confirmed: true, allow_power: pending.allowPower };
      await api(path, { method: 'POST', body });
      if (!state.authenticated || generation !== state.generation) return;
      $('confirm-dialog').close();
      state.pending = null;
      toast(pending.action === 'revoke' ? '设备管理凭证已撤销' : '指令已提交，可在操作记录中查看结果');
      await refresh();
    } catch (error) {
      if (generation === state.generation) {
        $('confirm-error').textContent = `${error.message} 若重试，将沿用本次请求标识。`;
        $('confirm-error').hidden = false;
      }
    } finally { state.actionBusy = false; $('confirm-submit').disabled = false; }
  }

  async function requestStatus(device) {
    if (!device.online || device.revoked || state.actionBusy) return;
    state.actionBusy = true;
    const generation = state.generation;
    try {
      await api(`/api/v1/devices/${encodeURIComponent(device.id)}/commands`, { method: 'POST', body: { action: 'get_status', request_id: requestID(), confirmed: true, allow_power: false } });
      if (generation !== state.generation) return;
      toast('状态查询已提交，等待下一次 Agent 轮询');
      await refresh();
    } catch (error) { if (generation === state.generation) toast(error.message, true); }
    finally { state.actionBusy = false; }
  }

  $('login-form').addEventListener('submit', async (event) => {
    event.preventDefault();
    $('login-submit').disabled = true;
    $('login-submit').textContent = '正在验证…';
    $('login-error').hidden = true;
    try { const data = await api('/api/v1/auth/login', { method: 'POST', body: { password: $('password').value } }); await enterApp(data.csrf_token); }
    catch (error) { showLogin(error.message); }
    finally { $('login-submit').disabled = false; $('login-submit').textContent = '进入工作台 →'; }
  });
  $('logout').addEventListener('click', async () => {
    $('logout').disabled = true;
    try { await api('/api/v1/auth/logout', { method: 'POST', body: {} }); showLogin(); }
    catch (error) { toast(error.message, true); }
    finally { $('logout').disabled = false; }
  });
  $('refresh').addEventListener('click', refresh);
  $('add-device').addEventListener('click', addDevice);
  $('empty-add-device').addEventListener('click', addDevice);
  $('copy-token').addEventListener('click', () => copyText($('enroll-token').value, '一次性注册码已复制'));
  $('confirm-submit').addEventListener('click', performAction);
  $('device-search').addEventListener('input', (event) => { state.search = event.target.value.trim(); renderDevices(); });
  document.querySelectorAll('[data-page]').forEach((node) => node.addEventListener('click', () => switchPage(node.dataset.page)));
  document.querySelectorAll('[data-filter]').forEach((node) => node.addEventListener('click', () => {
    state.filter = node.dataset.filter;
    document.querySelectorAll('[data-filter]').forEach((filter) => { const selected = filter.dataset.filter === state.filter; filter.classList.toggle('selected', selected); filter.setAttribute('aria-pressed', String(selected)); });
    renderDevices();
  }));
  document.querySelectorAll('[data-close]').forEach((node) => node.addEventListener('click', () => {
    if (node.dataset.close === 'confirm-dialog' && state.actionBusy) return;
    $(node.dataset.close).close();
  }));
  $('enroll-dialog').addEventListener('close', () => { $('enroll-token').value = ''; $('enroll-expiry').textContent = ''; });
  $('confirm-dialog').addEventListener('cancel', (event) => { if (state.actionBusy) event.preventDefault(); });
  $('confirm-dialog').addEventListener('close', () => { if (!state.actionBusy) state.pending = null; });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
  setInterval(() => { if (!document.hidden) refresh(); }, 15000);
  api('/api/v1/auth/session').then((data) => enterApp(data.csrf_token)).catch((error) => showLogin(error.status === 401 ? '' : error.message));
})();
