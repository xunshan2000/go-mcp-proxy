'use strict';
const $ = (id) => document.getElementById(id);
const elements = $('servers');
const editor = $('editor');
const removal = $('remove-dialog');
let endpoint = '';
let lastInventory = '';
let selected = '';
let updatePending = false;
let online = false;
const trash = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 7h16M10 11v6m4-6v6M6 7l1 13h10l1-13M9 7V4h6v3"/></svg>';
function span(text, className = '') {
  const el = document.createElement('span');
  el.className = className;
  el.textContent = text;
  return el;
}
function flash(text) { $('feedback').textContent = text; }
function render(items, editable) {
  const serialized = JSON.stringify([items, editable]);
  if (lastInventory === serialized) return;
  lastInventory = serialized;
  const active = document.activeElement?.dataset.remove;
  const fragment = document.createDocumentFragment();
  if (!items.length) {
    const li = document.createElement('li'); li.className = 'empty'; li.textContent = '还没有上游服务'; fragment.append(li);
  }
  for (const item of items) {
    const li = document.createElement('li'); li.className = 'server';
    const name = document.createElement('div');
    name.append(span(item.name, 'name'), span({http:'Streamable HTTP', stdio:'stdio', sse:'SSE'}[item.transport] ?? item.transport, 'transport'));
    const state = span('', 'state'); state.dataset.state = item.ready ? 'online' : 'offline';
    state.append(span('', 'connection-dot'), span(item.ready ? '已连接' : '未连接'));
    const button = document.createElement('button');
    button.type = 'button'; button.className = 'icon'; button.innerHTML = trash;
    button.title = `移除 ${item.name}`; button.setAttribute('aria-label', button.title);
    button.dataset.remove = item.name; button.disabled = !editable;
    button.addEventListener('click', () => { selected = item.name; $('remove-name').textContent = item.name; $('remove-form').reset(); $('remove-error').textContent = ''; removal.showModal(); });
    li.append(name, state, span(`${item.tools} 个工具`, 'count'), button); fragment.append(li);
  }
  elements.replaceChildren(fragment);
  if (active) (elements.querySelector(`[data-remove="${CSS.escape(active)}"]`) ?? $('add')).focus({preventScroll:true});
}
async function update() {
  if (updatePending) return;
  updatePending = true;
  try {
    const response = await fetch('/api/status', {cache:'no-store'});
    if (!response.ok) throw new Error('status unavailable');
    const data = await response.json();
    endpoint = data.endpoint;
    $('endpoint').textContent = endpoint;
    $('version').textContent = `v${data.version}`;
    $('copy').disabled = false; $('add').disabled = !data.editable;
    $('token-open').disabled = !data.editable;
    $('online').textContent = data.servers.filter((s) => s.ready).length;
    $('offline').textContent = data.servers.filter((s) => !s.ready).length;
    $('tools').textContent = data.servers.reduce((n,s) => n+s.tools,0);
    const runtime = $('runtime'); runtime.dataset.state = 'online'; runtime.lastElementChild.textContent = '网关运行中';
    if (!online && $('feedback').textContent === '无法读取网关状态') flash('');
    online = true; render(data.servers, data.editable);
  } catch {
    online = false;
    $('runtime').dataset.state = 'offline'; $('runtime').lastElementChild.textContent = '网关未连接';
    $('add').disabled = true;
    $('token-open').disabled = true;
    elements.querySelectorAll('button').forEach((button) => { button.disabled = true; });
    lastInventory = '';
    flash('无法读取网关状态');
  } finally { updatePending = false; }
}
function fields() {
  const stdio = $('transport').value === 'stdio';
  $('remote-fields').hidden = stdio; $('local-fields').hidden = !stdio;
  $('url').required = !stdio; $('command').required = stdio;
}
async function mutate(method, name, token, body) {
  const res = await fetch(`/api/upstreams/${encodeURIComponent(name)}`, {method, headers:{Authorization:`Bearer ${token}`, 'Content-Type':'application/json'}, body});
  if (!res.ok) throw new Error((await res.text()).trim() || `HTTP ${res.status}`);
}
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
    await mutate('POST',name,$('admin').value,JSON.stringify(payload));
    editor.close(); flash(`已添加 ${name}`); await update();
  } catch (error) { $('form-error').textContent = error.message; }
  finally { $('save').disabled = false; }
});
$('remove-form').addEventListener('submit', async (event) => {
  event.preventDefault(); $('remove-error').textContent = ''; $('remove-submit').disabled = true;
  try {await mutate('DELETE',selected,$('remove-token').value);removal.close();flash(`已移除 ${selected}`);await update();}
  catch (error) {$('remove-error').textContent = error.message;}
  finally {$('remove-submit').disabled = false;}
});
const tokenDialog = $('token-dialog');
const tokenValue = $('token-value');
let tokenRequest;
function clearTokenDialog() {
  tokenRequest?.abort();
  tokenRequest = undefined;
  $('token-form').reset();
  tokenValue.value = '';
  $('token-result').hidden = true;
  $('token-view').disabled = false;
  $('token-rotate').disabled = true;
  $('token-error').textContent = '';
  $('token-result-status').textContent = '';
}
async function requestToken(method) {
  const request = new AbortController();
  tokenRequest = request;
  $('token-view').disabled = true;
  $('token-rotate').disabled = true;
  $('token-error').textContent = '';
  $('token-result-status').textContent = '';
  try {
    const response = await fetch('/api/token', {method, headers:{Authorization:`Bearer ${$('token-admin').value}`}, cache:'no-store', signal:request.signal});
    if (!response.ok) throw new Error((await response.text()).trim() || `HTTP ${response.status}`);
    const data = await response.json();
    if (tokenRequest !== request || !tokenDialog.open) return;
    tokenValue.value = data.token;
    $('token-result').hidden = false;
    if (method === 'POST') $('token-result-status').textContent = '令牌已轮换，旧令牌已失效';
    $('token-copy').focus();
  } catch (error) {
    if (tokenRequest !== request || !tokenDialog.open) return;
    tokenValue.value = '';
    $('token-result').hidden = true;
    $('token-error').textContent = error.message;
    $('token-admin').focus();
  } finally {
    if (tokenRequest === request) {
      tokenRequest = undefined;
      $('token-view').disabled = false;
      $('token-rotate').disabled = $('token-result').hidden;
    }
  }
}
$('token-open').addEventListener('click', () => {clearTokenDialog(); tokenDialog.showModal();});
$('token-close').addEventListener('click', () => tokenDialog.close());
tokenDialog.addEventListener('close', clearTokenDialog);
$('token-admin').addEventListener('input', () => {
  tokenRequest?.abort(); tokenRequest = undefined;
  tokenValue.value = ''; $('token-result').hidden = true; $('token-view').disabled = false; $('token-rotate').disabled = true;
  $('token-error').textContent = ''; $('token-result-status').textContent = '';
});
$('token-form').addEventListener('submit', (event) => {event.preventDefault(); if (!tokenRequest) requestToken('GET');});
$('token-rotate').addEventListener('click', () => {
  if (window.confirm('轮换后，旧令牌立即失效，已连接的客户端可能需要重新连接。确定轮换？')) requestToken('POST');
});
$('token-copy').addEventListener('click', async () => {
  try {await navigator.clipboard.writeText(tokenValue.value); $('token-result-status').textContent = '已复制令牌';}
  catch {tokenValue.select(); $('token-result-status').textContent = '未能访问剪贴板';}
});

update();
setInterval(() => {if (!document.hidden) update();}, 1800);
document.addEventListener('visibilitychange', () => {if (!document.hidden) update();});
