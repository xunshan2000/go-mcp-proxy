'use strict';
const $ = (id) => document.getElementById(id);
const elements = $('servers');
const editor = $('editor');
const removal = $('remove-dialog');
let endpoint = '';
let lastInventory = '';
let selected = '';
let statusRequest;
const switching = new Set();
const tabs = [...document.querySelectorAll('.server-tabs [role=tab]')];
let currentTab = $('tab-all');
let inventory;
let online = false;
const trash = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 7h16M10 11v6m4-6v6M6 7l1 13h10l1-13M9 7V4h6v3"/></svg>';
function span(text, className = '') {
  const el = document.createElement('span');
  el.className = className;
  el.textContent = text;
  return el;
}
let feedbackTimeout;
function flash(text) {
  clearTimeout(feedbackTimeout);
  $('feedback').textContent = text;
  if (text) feedbackTimeout = setTimeout(() => { $('feedback').textContent = ''; }, 3500);
}
function selectTab(tab) {
  currentTab.tabIndex = -1;
  currentTab.setAttribute('aria-selected', 'false');
  currentTab = tab;
  tab.tabIndex = 0;
  tab.setAttribute('aria-selected', 'true');
  $('server-panel').setAttribute('aria-labelledby', tab.id);
  tab.focus({preventScroll:true});
  if (inventory) render();
}
tabs.forEach((tab, index) => {
  tab.addEventListener('click', () => selectTab(tab));
  tab.addEventListener('keydown', event => {
    const target = {ArrowLeft:index-1, ArrowRight:index+1, Home:0, End:tabs.length-1}[event.key];
    if (target === undefined) return;
    event.preventDefault();
    selectTab(tabs[(target + tabs.length) % tabs.length]);
  });
});
function render() {
  const editable = online && inventory.editable;
  const items = inventory.servers.filter(item => currentTab.id === 'tab-all' ||
    (currentTab.id === 'tab-disabled' ? item.disabled : !item.disabled));
  const serialized = JSON.stringify([currentTab.id, items, editable, [...switching]]);
  if (lastInventory === serialized) return;
  lastInventory = serialized;
  const active = elements.contains(document.activeElement) && document.activeElement.id;
  const fragment = document.createDocumentFragment();
  if (!items.length) {
    const li = document.createElement('li'); li.className = 'empty';
    li.textContent = {'tab-all':'还没有上游服务','tab-enabled':'暂无已启动的服务','tab-disabled':'暂无未启用的服务'}[currentTab.id];
    fragment.append(li);
  }
  for (const item of items) {
    const li = document.createElement('li'); li.className = 'server';
    const name = document.createElement('div');
    name.append(span(item.name, 'name'), span({http:'Streamable HTTP', stdio:'stdio', sse:'SSE'}[item.transport] ?? item.transport, 'transport'));
    const pending = switching.has(item.name);
    const state = span('', 'state'); state.dataset.state = item.disabled ? 'disabled' : item.ready ? 'online' : 'offline';
    state.append(span('', 'connection-dot'), span(pending ? '切换中' : item.disabled ? '已停用' : item.ready ? '已连接' : '未连接'));
    const toggle = document.createElement('button');
    toggle.type = 'button'; toggle.className = 'switch'; toggle.id = `toggle-${item.name}`;
    toggle.setAttribute('role','switch'); toggle.setAttribute('aria-checked',String(!item.disabled));
    toggle.setAttribute('aria-label', `${item.name} 启用状态`);
    toggle.title = `${item.disabled ? '启用' : '停用'} ${item.name}`;
    toggle.disabled = !editable || pending;
    toggle.addEventListener('click', async () => {
      switching.add(item.name);
      render();
      try {
        await mutate('PATCH', item.name, {disabled:!item.disabled});
        flash(`已${item.disabled ? '启用' : '停用'} ${item.name}`);
      } catch (error) { flash(error.message); }
      finally {
        switching.delete(item.name);
        await update();
        if (document.activeElement === document.body) ($(toggle.id) ?? currentTab).focus({preventScroll:true});
      }
    });
    const button = document.createElement('button');
    button.type = 'button'; button.className = 'icon'; button.innerHTML = trash;
    button.title = `移除 ${item.name}`; button.setAttribute('aria-label', button.title);
    button.id = `remove-${item.name}`; button.disabled = !editable || pending;
    button.addEventListener('click', () => { selected = item.name; $('remove-name').textContent = item.name; $('remove-form').reset(); $('remove-error').textContent = ''; removal.showModal(); });
    let count = span(item.disabled ? '—' : `${item.tools} 个工具`, 'count');
    if (item.tools && inventory.editable) {
      count = document.createElement('button');
      count.type = 'button'; count.className = 'count'; count.id = `tools-${item.name}`;
      count.textContent = `${item.tools} 个工具`;
      count.title = `查看 ${item.name} 的工具`;
      count.setAttribute('aria-label', `查看 ${item.name} 的 ${item.tools} 个工具`);
      count.setAttribute('aria-haspopup', 'dialog');
      count.disabled = !online || pending;
      count.addEventListener('click', () => showTools(item.name));
    }
    li.append(name, state, count, toggle, button); fragment.append(li);
  }
  elements.replaceChildren(fragment);
  if (active) ($(active) ?? $('add')).focus({preventScroll:true});
}
async function update() {
  statusRequest?.abort();
  const request = new AbortController();
  statusRequest = request;
  try {
    const response = await fetch('/api/status', {cache:'no-store', signal:request.signal});
    if (!response.ok) throw new Error('status unavailable');
    const data = await response.json();
    endpoint = data.endpoint;
    $('endpoint').textContent = endpoint;
    $('version').textContent = `v${data.version}`;
    $('copy').disabled = false; $('add').disabled = !data.editable;
    $('token-open').disabled = !data.editable;
    $('online').textContent = data.servers.filter((s) => s.ready).length;
    $('offline').textContent = data.servers.filter((s) => !s.ready && !s.disabled).length;
    const disabled = data.servers.filter(s => s.disabled).length;
    $('disabled').textContent = disabled;
    $('all-count').textContent = data.servers.length;
    $('enabled-count').textContent = data.servers.length - disabled;
    $('disabled-count').textContent = disabled;
    $('tools').textContent = data.servers.reduce((n,s) => n+s.tools,0);
    $('tools-open').disabled = !data.editable;
    const runtime = $('runtime'); runtime.dataset.state = 'online'; runtime.lastElementChild.textContent = '网关运行中';
    if (!online && $('feedback').textContent === '无法读取网关状态') flash('');
    online = true; inventory = data; render();
    if (toolsDialog.open && !toolRequest && !auth.open && catalogVersion !== toolVersion()) {
      loadTools('auto');
    }
  } catch {
    if (request.signal.aborted) return;
    online = false;
    $('runtime').dataset.state = 'offline'; $('runtime').lastElementChild.textContent = '网关未连接';
    $('add').disabled = true;
    $('token-open').disabled = true;
    $('tools-open').disabled = true;
    elements.querySelectorAll('button').forEach((button) => { button.disabled = true; });
    lastInventory = '';
    flash('无法读取网关状态');
  } finally { if (statusRequest === request) statusRequest = undefined; }
}
function fields() {
  const stdio = $('transport').value === 'stdio';
  $('remote-fields').hidden = stdio; $('local-fields').hidden = !stdio;
  $('url').required = !stdio; $('command').required = stdio;
}
const auth = $('auth-dialog');
$('auth-cancel').addEventListener('click', () => auth.close('cancel'));
async function adminRequest(url, method, data, signal, prompt = true) {
  const options = {method, signal, cache:'no-store', redirect:'error',
    headers:{'X-Gateway-Dashboard':'1','Content-Type':'application/json'}, body:JSON.stringify(data)};
  let res = await fetch(url, options);
  if (res.status === 401) {
    if (!prompt) throw new Error('工具已变更，请手动刷新');
    auth.returnValue = '';
    auth.showModal();
    await new Promise(resolve => auth.addEventListener('close',resolve,{once:true}));
    const token = $('admin').value;
    $('auth-form').reset();
    if (auth.returnValue !== 'confirm') throw new Error('已取消授权');
    options.headers.Authorization = `Bearer ${token}`;
    res = await fetch(url, options);
  }
  if (!res.ok) throw new Error((await res.text()).trim() || `HTTP ${res.status}`);
  return res;
}
function mutate(method, name, data) {
  return adminRequest(`/api/upstreams/${encodeURIComponent(name)}`,method,data);
}
const toolsDialog = $('tools-dialog');
const toolSearch = $('tool-search');
const toolServer = $('tool-server');
const toolList = $('tool-list');
let catalog = [];
let toolRequest;
let catalogVersion;
function toolVersion() {
  return JSON.stringify(inventory.servers.map(s => [s.name, s.ready, s.toolsChanged]));
}

function renderTools() {
  const query = toolSearch.value.trim().toLowerCase();
  const results = catalog.filter(tool =>
    (!toolServer.value || tool.server === toolServer.value) &&
    [tool.server, tool.name, tool.title, tool.callName, tool.description].some(value => value?.toLowerCase().includes(query)));
  $('tool-total').textContent = `${results.length} 个工具`;
  $('tool-feedback').textContent = '';
  $('tool-feedback').dataset.error = 'false';
  const fragment = document.createDocumentFragment();
  if (!results.length) {
    const empty = document.createElement('li');
    empty.className = 'empty';
    empty.textContent = query ? '没有匹配的工具' : '暂无可用工具';
    fragment.append(empty);
  }
  for (const tool of results) {
    const row = document.createElement('li');
    const heading = document.createElement('div');
    heading.className = 'tool-heading';
    const name = document.createElement('strong');
    name.textContent = tool.name;
    heading.append(name, span(tool.server, 'tool-source'));
    const description = document.createElement('p');
    const full = tool.description.trim() || tool.title || '上游未提供用途说明';
    description.textContent = full;
    row.append(heading, description);
    const preview = full.match(/^(?:[^\n]{0,240})(?:\n[^\n]{0,120})?/u)[0].trimEnd();
    if (preview.length < full.length) {
      const expand = document.createElement('button');
      expand.type = 'button'; expand.className = 'tool-expand';
      const setExpanded = expanded => {
        description.textContent = expanded ? full : `${preview}…`;
        expand.textContent = expanded ? '收起' : '展开全文';
        expand.setAttribute('aria-expanded', String(expanded));
      };
      setExpanded(false);
      expand.addEventListener('click', () => setExpanded(expand.getAttribute('aria-expanded') !== 'true'));
      row.append(expand);
    }
    const call = document.createElement('div');
    call.className = 'tool-call';
    const code = document.createElement('code');
    code.textContent = tool.callName;
    const copy = document.createElement('button');
    copy.type = 'button'; copy.className = 'icon'; copy.title = '复制调用名';
    copy.setAttribute('aria-label', `复制调用名 ${tool.callName}`);
    copy.append($('copy').firstElementChild.cloneNode(true));
    copy.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(tool.callName);
        $('tool-feedback').textContent = '已复制调用名';
      } catch {
        window.getSelection().selectAllChildren(code);
        $('tool-feedback').textContent = '已选中调用名，请手动复制';
      }
    });
    call.append(code, copy);
    row.append(call);
    fragment.append(row);
  }
  toolList.replaceChildren(fragment);
  toolList.scrollTop = 0;
}

function showTools(server = '') {
  toolSearch.value = '';
  toolServer.replaceChildren(new Option('全部服务', ''));
  if (server) toolServer.add(new Option(server, server, true, true));
  $('tool-total').textContent = '正在读取工具…';
  $('tool-feedback').textContent = '';
  toolsDialog.showModal();
  loadTools('open');
}

async function loadTools(mode) {
  const request = new AbortController();
  toolRequest = request;
  const manual = mode === 'manual';
  const server = toolServer.value;
  catalogVersion = toolVersion();
  const refresh = $('tools-refresh');
  const feedback = $('tool-feedback');
  refresh.disabled = true;
  refresh.setAttribute('aria-busy','true');
  toolServer.disabled = true;
  feedback.dataset.error = 'false';
  if (manual) feedback.textContent = '正在刷新…';
  try {
    const res = manual
      ? await adminRequest('/api/tools/refresh', 'POST', {server}, request.signal)
      : await adminRequest('/api/tools', 'GET', undefined, request.signal, mode !== 'auto');
    const data = await res.json();
    if (request !== toolRequest || !toolsDialog.open) return;
    const tools = manual ? data.tools : data;
    const changed = mode === 'open' || JSON.stringify(catalog) !== JSON.stringify(tools);
    catalog = tools;
    const servers = new Set(inventory.servers.filter(s => s.ready).map(s => s.name));
    for (const tool of tools) servers.add(tool.server);
    if (server) servers.add(server);
    toolServer.replaceChildren(new Option('全部服务', ''));
    for (const name of servers) toolServer.add(new Option(name, name));
    toolServer.value = server;
    if (changed) {
      const scroll = toolList.scrollTop;
      renderTools();
      if (mode !== 'open') toolList.scrollTop = scroll;
    }
    if (manual) {
      feedback.dataset.error = String(!data.count || data.failed.length > 0);
      feedback.textContent = !data.count ? '暂无已连接的服务' :
        data.failed.length ? `刷新失败：${data.failed.join('、')}` : '已刷新';
      update();
    }
  } catch (error) {
    if (request.signal.aborted) return;
    if (mode === 'open') $('tool-total').textContent = '';
    feedback.dataset.error = 'true';
    feedback.textContent = error.message;
  } finally {
    if (request === toolRequest) {
      toolRequest = undefined;
      toolServer.disabled = false;
      refresh.disabled = false;
      refresh.setAttribute('aria-busy','false');
    }
  }
}
$('tools-open').addEventListener('click', () => showTools());
$('tools-refresh').addEventListener('click', () => loadTools('manual'));
$('tools-close').addEventListener('click', () => toolsDialog.close());
toolsDialog.addEventListener('close', () => {
  toolRequest?.abort();
  toolRequest = undefined;
  catalog = [];
  toolList.replaceChildren();
});
toolSearch.addEventListener('input', renderTools);
toolServer.addEventListener('change', renderTools);

function parseField(id, kind) {
  const text = $(id).value.trim(); if (!text) return undefined;
  try {
    const value = JSON.parse(text);
    if (kind === 'array' ? Array.isArray(value) && value.every((v) => typeof v === 'string') : value && !Array.isArray(value) && typeof value === 'object' && Object.values(value).every((v) => typeof v === 'string')) return value;
  } catch { /* Surface the field-specific message below. */ }
  $(id).focus();
  throw new Error(`${$(id).labels[0].textContent}的值必须是字符串`);
}
$('copy').addEventListener('click', async () => {try {await navigator.clipboard.writeText(endpoint);flash('已复制网关地址');} catch {flash('复制失败，请选择地址后手动复制');}});
$('add').addEventListener('click', () => {$('service-form').reset(); $('form-error').textContent = ''; fields();editor.showModal();});
$('cancel').addEventListener('click', () => editor.close());
$('remove-cancel').addEventListener('click', () => removal.close());
$('transport').addEventListener('change', fields);
editor.addEventListener('close', () => {$('service-form').reset(); fields();});
removal.addEventListener('close', () => $('remove-form').reset());
$('service-form').addEventListener('submit', async (event) => {
  event.preventDefault(); $('form-error').textContent = '';
  $('save').disabled = true;
  try {
    const type = $('transport').value;
    const payload = type === 'stdio' ? {type, command:$('command').value.trim(), args:parseField('args','array'), env:parseField('env','object'), cwd:$('cwd').value.trim()} : {type, url:$('url').value.trim(), headers:parseField('headers','object')};
    const name = $('name').value.trim();
    payload.disabled = !$('enable-on-add').checked;
    await mutate('POST',name,payload);
    editor.close(); flash(`已添加 ${name}`); await update();
  } catch (error) { $('form-error').textContent = error.message; }
  finally { $('save').disabled = false; }
});
$('remove-form').addEventListener('submit', async (event) => {
  event.preventDefault(); $('remove-error').textContent = ''; $('remove-submit').disabled = true;
  try {await mutate('DELETE',selected);removal.close();flash(`已移除 ${selected}`);await update();}
  catch (error) {$('remove-error').textContent = error.message;}
  finally {$('remove-submit').disabled = false;}
});
const tokenDialog = $('token-dialog');
const tokenValue = $('token-value');
const newToken = $('new-token');
let tokenRequest;
function clearTokenDialog() {
  tokenRequest?.abort();
  tokenRequest = undefined;
  tokenValue.value = newToken.value = '';
  $('token-result').hidden = true;
  $('token-preview').hidden = true;
  $('token-generate').disabled = true;
  $('token-update').disabled = true;
  $('token-error').textContent = '';
  $('token-result-status').textContent = '';
}
async function requestToken(method) {
  const request = new AbortController();
  tokenRequest = request;
  $('token-generate').disabled = true;
  $('token-update').disabled = true;
  $('token-close').disabled = method === 'PUT';
  $('token-error').textContent = '';
  $('token-result-status').textContent = method === 'PUT' ? '正在更新…' : '正在读取…';
  try {
    const change = method === 'PUT' ? {current:tokenValue.value,token:newToken.value} : undefined;
    const response = await adminRequest('/api/token', method, change, request.signal);
    const data = await response.json();
    if (tokenRequest !== request || !tokenDialog.open) return;
    tokenValue.value = data.token;
    $('token-result').hidden = false;
    newToken.value = '';
    $('token-preview').hidden = true;
    $('token-result-status').textContent = method === 'PUT' ? '已更新，旧令牌已失效' : '';
    $('token-copy').focus();
  } catch (error) {
    if (tokenRequest !== request || !tokenDialog.open) return;
    $('token-result-status').textContent = '';
    $('token-error').textContent = error.message;
  } finally {
    if (tokenRequest === request) {
      tokenRequest = undefined;
      $('token-close').disabled = false;
      $('token-generate').disabled = !tokenValue.value;
      $('token-update').disabled = !newToken.value;
    }
  }
}
$('token-open').addEventListener('click', () => {clearTokenDialog(); tokenDialog.showModal(); requestToken('GET');});
$('token-close').addEventListener('click', () => tokenDialog.close());
tokenDialog.addEventListener('cancel', (event) => {if ($('token-close').disabled) event.preventDefault();});
tokenDialog.addEventListener('close', clearTokenDialog);
$('token-generate').addEventListener('click', () => {
  const bytes = crypto.getRandomValues(new Uint8Array(32));
  newToken.value = Array.from(bytes, b => b.toString(16).padStart(2,'0')).join('');
  $('token-preview').hidden = false;
  $('token-update').disabled = false;
  $('token-error').textContent = ''; $('token-result-status').textContent = '';
});
$('token-update').addEventListener('click', () => {
  if (window.confirm('更新后，旧令牌和含旧令牌的链接会立即失效。确定更新？')) requestToken('PUT');
});
for (const [id, field] of [['token-copy',tokenValue],['new-copy',newToken]]) {
  $(id).append($('copy').firstElementChild.cloneNode(true));
  $(id).addEventListener('click', async () => {
    try {await navigator.clipboard.writeText(field.value); $('token-result-status').textContent = `已${$(id).title}`;}
    catch {field.select(); $('token-result-status').textContent = '未能访问剪贴板';}
  });
}

update();
setInterval(() => {if (!document.hidden && !statusRequest) update();}, 1800);
document.addEventListener('visibilitychange', () => {if (!document.hidden) update();});
