'use strict';

const $ = (id) => document.getElementById(id);
const API = '';
let tasks = [];
let currentTaskId = null;
let pollingTimer = null;
let editingTaskId = null;

function api(path, options = {}) {
  return fetch(API + path, {
    headers: { 'Content-Type': 'application/json' },
    ...options,
  }).then(async (r) => {
    const text = await r.text();
    let data;
    try { data = text ? JSON.parse(text) : {}; } catch { data = { raw: text }; }
    if (!r.ok) throw new Error(data.error || `HTTP ${r.status}`);
    return data;
  });
}

function toast(msg, type = '') {
  const el = $('toast');
  el.textContent = msg;
  el.className = 'toast show ' + type;
  clearTimeout(el._t);
  el._t = setTimeout(() => { el.className = 'toast'; }, 3000);
}

function fmtTime(ts) {
  if (!ts) return '-';
  const d = new Date(ts);
  return d.toLocaleString('zh-CN', { hour12: false, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

function statusBadge(s) {
  return `<span class="badge ${s}">${s}</span>`;
}

function progressCell(t) {
  const p = t.progress || {};
  const total = p.total || t.config?.count || 1;
  const isCont = t.config?.duration_sec === 0;
  if (isCont && (t.status === 'running' || t.status === 'pending')) {
    return `<span style="color:var(--blue)">持续 ${p.running_sec || 0}s</span>`;
  }
  const done = p.stage === 'done' ? total : (p.published || 0);
  const pct = Math.min(100, Math.round((done / total) * 100));
  if (t.status === 'completed') return `<div class="mini-progress"><div style="width:100%;background:var(--green)"></div></div> 100%`;
  if (t.status === 'failed' || t.status === 'stopped') return `<div class="mini-progress"><div style="width:${pct}%;background:var(--red)"></div></div> ${pct}%`;
  return `<div class="mini-progress"><div style="width:${pct}%"></div></div> ${pct}%`;
}

function shortUrl(url) {
  if (!url) return '-';
  return url.length > 42 ? url.slice(0, 39) + '...' : url;
}

function taskRow(t, detailed = false) {
  const actions = `<a data-act="detail" data-id="${t.id}">详情</a>` +
    (t.status === 'running' || t.status === 'pending'
      ? ` · <a data-act="stop" data-id="${t.id}">停止</a>`
      : ` · <a data-act="edit" data-id="${t.id}">编辑</a> · <a data-act="restart" data-id="${t.id}">重跑</a>`) +
    ` · <a data-act="delete" data-id="${t.id}">删除</a>`;
  const cells = `
    <td class="mono">${t.id.slice(0, 18)}</td>
    <td class="mono" title="${t.config?.url_template || ''}">${shortUrl(t.config?.url_template)}</td>
    <td>${t.config?.count || 0}</td>
    ${detailed ? `<td>${t.config?.duration_sec || 0}s</td>` : ''}
    <td>${statusBadge(t.status)}</td>
    <td>${progressCell(t)}</td>
    <td>${fmtTime(t.created_at)}</td>
    <td>${actions}</td>`;
  return `<tr>${cells}</tr>`;
}

function toggleAdv(id) {
  const el = $(id);
  const icon = $(id + 'Icon');
  el.classList.toggle('hidden');
  icon.textContent = el.classList.contains('hidden') ? '▸' : '▾';
}

function bindRowActions(container) {
  container.querySelectorAll('a[data-act]').forEach((a) => {
    a.onclick = () => {
      const id = a.dataset.id;
      const act = a.dataset.act;
      if (act === 'detail') showDetail(id);
      else if (act === 'stop') stopTask(id);
      else if (act === 'edit') editTask(id);
      else if (act === 'restart') restartTask(id);
      else if (act === 'delete') deleteTask(id);
    };
  });
}

async function loadTasks() {
  try {
    tasks = await api('/api/tasks');
    renderDashboard();
    renderTaskList();
    if (currentTaskId) renderDetail(await api('/api/tasks/' + currentTaskId));
  } catch (e) {
    toast('加载任务失败: ' + e.message, 'error');
  }
}

function renderDashboard() {
  $('statTotal').textContent = tasks.length;
  $('statRunning').textContent = tasks.filter((t) => t.status === 'running' || t.status === 'pending').length;
  $('statDone').textContent = tasks.filter((t) => t.status === 'completed').length;
  $('statFailed').textContent = tasks.filter((t) => t.status === 'failed' || t.status === 'stopped').length;
  const recent = tasks.slice(0, 6);
  const body = $('recentTasks');
  body.innerHTML = recent.length ? recent.map((t) => taskRow(t)).join('') : '<tr><td colspan="7" class="empty">暂无任务，点击右上角「新建压测」开始</td></tr>';
  bindRowActions(body);
}

function renderTaskList() {
  $('taskCount').textContent = tasks.length;
  const body = $('allTasks');
  body.innerHTML = tasks.length ? tasks.map((t) => taskRow(t, true)).join('') : '<tr><td colspan="8" class="empty">暂无任务</td></tr>';
  bindRowActions(body);
}

async function loadConfig() {
  try {
    const cfg = await api('/api/config');
    const d = cfg.defaults || {};
    $('fUrl').value = d.url_template || '';
    $('fCount').value = d.count || 10;
    $('fDuration').value = d.duration_sec || 30;
    $('fTransport').value = d.transport || 'tcp';
    $('fShotDelay').value = d.shot_delay_sec || 5;
    $('fShotTimeout').value = d.shot_timeout_sec || 20;
    $('fSource').value = cfg.source?.path || 'assets/test.ts';
    $('fBandwidth').value = d.bandwidth_kbps || 0;
    $('fLatency').value = d.latency_ms || 0;
    $('fJitter').value = d.jitter_ms || 0;
    $('fLoss').value = d.loss_percent || 0;
    $('fChurn').checked = !!d.churn_enabled;
    $('fChurnMinInt').value = d.churn_min_interval_sec || 30;
    $('fChurnMaxInt').value = d.churn_max_interval_sec || 60;
    $('fChurnMinDown').value = d.churn_min_down_sec || 2;
    $('fChurnMaxDown').value = d.churn_max_down_sec || 5;
    $('fSpeed').value = String(d.speed || 1);
    $('fStreamName').value = d.stream_name || 'sequential';
    $('fShotInterval').value = d.shot_interval_sec || 0;
    $('fPlayEnabled').checked = !!d.play_enabled;
    $('fPlayCount').value = d.play_count || 0;
    $('fPlayPerStream').value = d.play_per_stream || 0;
    $('sourceInfo').textContent = cfg.source?.available
      ? `素材已就绪：${cfg.source.path}（${(cfg.source.size / 1024 / 1024).toFixed(1)} MB）`
      : `⚠ 素材文件不存在：${cfg.source?.path}`;
  } catch (e) {
    toast('加载配置失败: ' + e.message, 'error');
  }
}

async function checkHealth() {
  try {
    await api('/api/health');
    $('healthDot').className = 'status-dot ok';
    $('healthText').textContent = '服务正常';
  } catch {
    $('healthDot').className = 'status-dot bad';
    $('healthText').textContent = '服务不可用';
  }
}

function switchView(view) {
  document.querySelectorAll('.view').forEach((v) => v.classList.add('hidden'));
  $('view-' + view).classList.remove('hidden');
  document.querySelectorAll('.nav-item').forEach((n) => n.classList.toggle('active', n.dataset.view === view));
  const titles = { dashboard: ['概览', 'RTSP 推流压力测试管理'], tasks: ['压测任务', '所有历史与运行中的任务'], new: ['新建压测', '配置并发推流参数并启动'], detail: ['任务详情', currentTaskId || ''] };
  $('viewTitle').textContent = titles[view][0];
  $('viewSubtitle').textContent = titles[view][1];
  if (view !== 'detail') currentTaskId = null;
}

async function showDetail(id) {
  currentTaskId = id;
  switchView('detail');
  try {
    const t = await api('/api/tasks/' + id);
    renderDetail(t);
  } catch (e) {
    toast('加载任务详情失败: ' + e.message, 'error');
  }
  startPolling();
}

function renderDetail(t) {
  $('detailId').textContent = t.id;
  const dur = t.config?.duration_sec === 0 ? '持续运行' : `${t.config?.duration_sec || 0}s`;
  const extras = [];
  if (t.config?.churn_enabled) extras.push('断线模拟');
  if (t.config?.bandwidth_kbps > 0) extras.push(`限速${t.config.bandwidth_kbps}k`);
  if (t.config?.loss_percent > 0) extras.push(`丢包${t.config.loss_percent}%`);
  if (t.config?.speed && t.config.speed !== 1) extras.push(`${t.config.speed}x速度`);
  $('detailMeta').textContent = `${t.config?.url_template || ''} · ${t.config?.count || 0} 路 · ${dur} · ${t.config?.transport || ''}${extras.length ? ' · ' + extras.join(' · ') : ''}`;
  $('stageBadge').textContent = t.progress?.stage || t.status;
  const p = t.progress || {};
  const total = p.total || t.config?.count || 1;
  const pct = t.status === 'completed' ? 100 : Math.min(100, Math.round(((p.published || 0) / total) * 100));
  $('progressBar').style.width = pct + '%';
  $('progressMsg').textContent = p.message || t.error || '-';

  const s = t.report?.summary;
  const running = t.status === 'running' || t.status === 'pending';
  const isCont = t.config?.duration_sec === 0;
  if (running && isCont) {
    $('detailStats').innerHTML = `
      <div class="detail-stat"><div class="v">${p.running_sec || 0}s</div><div class="l">已运行</div></div>
      <div class="detail-stat"><div class="v">${p.frames || 0}</div><div class="l">累计帧数</div></div>
      <div class="detail-stat"><div class="v">${((p.bytes || 0) / 1024 / 1024).toFixed(1)}M</div><div class="l">累计字节</div></div>
      <div class="detail-stat"><div class="v">${p.reconnects || 0}</div><div class="l">重连次数</div></div>
      <div class="detail-stat"><div class="v">${p.dropped || 0}</div><div class="l">丢弃包数</div></div>` +
      (p.players ? `<div class="detail-stat"><div class="v">${p.players}</div><div class="l">拉流端</div></div>
      <div class="detail-stat"><div class="v">${p.play_packets || 0}</div><div class="l">收到包数</div></div>
      <div class="detail-stat"><div class="v">${p.play_lost || 0}</div><div class="l">真实丢包</div></div>` : '');
  } else if (s) {
    $('detailStats').innerHTML = `
      <div class="detail-stat"><div class="v">${s.push_succeeded}/${s.total_streams}</div><div class="l">推流成功</div></div>
      <div class="detail-stat"><div class="v">${s.shot_succeeded}/${s.total_streams}</div><div class="l">截图成功</div></div>
      <div class="detail-stat"><div class="v">${s.total_frames}</div><div class="l">总帧数</div></div>
      <div class="detail-stat"><div class="v">${s.avg_bitrate_kbps?.toFixed(1)}</div><div class="l">平均码率 kbps</div></div>
      <div class="detail-stat"><div class="v">${s.total_reconnects || 0}</div><div class="l">重连次数</div></div>
      <div class="detail-stat"><div class="v">${s.total_dropped || 0}</div><div class="l">丢弃包数</div></div>
      <div class="detail-stat"><div class="v">${s.duration_sec?.toFixed(1)}s</div><div class="l">执行时长</div></div>`;
  } else {
    $('detailStats').innerHTML = '';
  }

  const players = t.report?.players || [];
  const playPanel = $('playPanel');
  if (players.length) {
    playPanel.style.display = '';
    const sum = s || {};
    $('playStats').innerHTML = `
      <div class="detail-stat"><div class="v">${sum.play_succeeded || 0}/${sum.total_players || 0}</div><div class="l">拉流成功</div></div>
      <div class="detail-stat"><div class="v">${sum.play_packets || 0}</div><div class="l">收到包数</div></div>
      <div class="detail-stat"><div class="v">${(sum.loss_rate_pct || 0).toFixed(3)}%</div><div class="l">真实丢包率</div></div>
      <div class="detail-stat"><div class="v">${(sum.avg_jitter_ms || 0).toFixed(2)}ms</div><div class="l">平均抖动</div></div>
      <div class="detail-stat"><div class="v">${sum.connect_ms?.p50}/${sum.connect_ms?.p95}/${sum.connect_ms?.p99}</div><div class="l">建连 P50/P95/P99</div></div>
      <div class="detail-stat"><div class="v">${sum.first_packet_ms?.p50}/${sum.first_packet_ms?.p95}/${sum.first_packet_ms?.p99}</div><div class="l">首包 P50/P95/P99</div></div>`;
    $('playRows').innerHTML = players.map((x) => `
      <tr>
        <td>${x.index}</td>
        <td class="mono">${shortUrl(x.url)}</td>
        <td>${x.connect_ms}</td>
        <td>${x.first_packet_ms}</td>
        <td>${x.packets}</td>
        <td>${x.lost_packets}</td>
        <td>${(x.jitter_ms || 0).toFixed(2)}</td>
        <td>${x.error ? `<span class="bad-text" title="${x.error}">失败</span>` : '<span class="ok-text">OK</span>'}</td>
      </tr>`).join('');
  } else {
    playPanel.style.display = 'none';
  }

  const streams = t.report?.streams || [];
  const rows = $('streamRows');
  rows.innerHTML = streams.length ? streams.map((x) => `
    <tr>
      <td>${x.index}</td>
      <td class="mono">${shortUrl(x.url)}</td>
      <td>${x.frames}</td>
      <td>${x.bytes}</td>
      <td>${x.reconnects || 0}</td>
      <td>${x.dropped_packets || 0}</td>
      <td>${x.push_error ? `<span class="bad-text" title="${x.push_error}">失败</span>` : '<span class="ok-text">OK</span>'}</td>
      <td>${x.shot ? (x.shot.ok ? `<span class="ok-text">OK</span>` : `<span class="bad-text" title="${x.shot.error || ''}">失败</span>`) : '-'}</td>
    </tr>`).join('') : '<tr><td colspan="8" class="empty">任务完成后显示逐路结果</td></tr>';

  const shots = streams.filter((x) => x.shot?.ok && x.shot.output);
  const grid = $('shotsGrid');
  grid.innerHTML = shots.length ? shots.map((x) => `
    <div class="shot">
      <img src="/api/tasks/${t.id}/shots/${x.shot.output.split('/').pop()}" alt="stream ${x.index}" loading="lazy">
      <div class="cap">#${x.index} ${shortUrl(x.url)}</div>
    </div>`).join('') : '<div class="empty">暂无截图</div>';

  $('stopBtn').style.display = running ? '' : 'none';
  $('editBtn').style.display = running ? 'none' : '';
}

async function createTask(cfg) {
  try {
    const t = await api('/api/tasks', { method: 'POST', body: JSON.stringify(cfg) });
    toast(`任务 ${t.id} 已创建`, 'success');
    switchView('tasks');
    await loadTasks();
    showDetail(t.id);
  } catch (e) {
    toast('创建任务失败: ' + e.message, 'error');
  }
}

function formToConfig() {
  return {
    url_template: $('fUrl').value.trim(),
    count: parseInt($('fCount').value, 10),
    duration_sec: parseInt($('fDuration').value, 10) || 0,
    transport: $('fTransport').value,
    ramp_sec: parseInt($('fRamp').value, 10) || 0,
    username: $('fUser').value.trim(),
    password: $('fPass').value,
    screenshot: $('fShot').checked,
    shot_delay_sec: parseInt($('fShotDelay').value, 10),
    shot_timeout_sec: parseInt($('fShotTimeout').value, 10),
    source_path: $('fSource').value.trim(),
    bandwidth_kbps: parseInt($('fBandwidth').value, 10) || 0,
    latency_ms: parseInt($('fLatency').value, 10) || 0,
    jitter_ms: parseInt($('fJitter').value, 10) || 0,
    loss_percent: parseFloat($('fLoss').value) || 0,
    churn_enabled: $('fChurn').checked,
    churn_min_interval_sec: parseInt($('fChurnMinInt').value, 10) || 30,
    churn_max_interval_sec: parseInt($('fChurnMaxInt').value, 10) || 60,
    churn_min_down_sec: parseInt($('fChurnMinDown').value, 10) || 0,
    churn_max_down_sec: parseInt($('fChurnMaxDown').value, 10) || 0,
    speed: parseFloat($('fSpeed').value) || 1,
    stream_name: $('fStreamName').value,
    shot_interval_sec: parseInt($('fShotInterval').value, 10) || 0,
    play_enabled: $('fPlayEnabled').checked,
    play_count: parseInt($('fPlayCount').value, 10) || 0,
    play_per_stream: parseInt($('fPlayPerStream').value, 10) || 0,
  };
}

function fillForm(cfg) {
  $('fUrl').value = cfg.url_template || '';
  $('fCount').value = cfg.count || 10;
  $('fDuration').value = cfg.duration_sec ?? 30;
  $('fTransport').value = cfg.transport || 'tcp';
  $('fRamp').value = cfg.ramp_sec || 0;
  $('fUser').value = cfg.username || '';
  $('fPass').value = cfg.password || '';
  $('fShot').checked = !!cfg.screenshot;
  $('fShotDelay').value = cfg.shot_delay_sec || 5;
  $('fShotTimeout').value = cfg.shot_timeout_sec || 20;
  $('fSource').value = cfg.source_path || 'assets/test.ts';
  $('fBandwidth').value = cfg.bandwidth_kbps || 0;
  $('fLatency').value = cfg.latency_ms || 0;
  $('fJitter').value = cfg.jitter_ms || 0;
  $('fLoss').value = cfg.loss_percent || 0;
  $('fChurn').checked = !!cfg.churn_enabled;
  $('fChurnMinInt').value = cfg.churn_min_interval_sec || 30;
  $('fChurnMaxInt').value = cfg.churn_max_interval_sec || 60;
  $('fChurnMinDown').value = cfg.churn_min_down_sec || 0;
  $('fChurnMaxDown').value = cfg.churn_max_down_sec || 0;
  $('fSpeed').value = String(cfg.speed || 1);
  $('fStreamName').value = cfg.stream_name || 'sequential';
  $('fShotInterval').value = cfg.shot_interval_sec || 0;
  $('fPlayEnabled').checked = !!cfg.play_enabled;
  $('fPlayCount').value = cfg.play_count || 0;
  $('fPlayPerStream').value = cfg.play_per_stream || 0;
}

async function editTask(id) {
  stopPolling();
  try {
    const t = await api('/api/tasks/' + id);
    if (t.status === 'running' || t.status === 'pending') {
      toast('请先停止任务再编辑', 'error');
      return;
    }
    editingTaskId = id;
    fillForm(t.config);
    switchView('new');
    $('viewTitle').textContent = '编辑压测任务';
    $('viewSubtitle').textContent = `任务 ${id} · 修改配置后保存并重新运行`;
    $('submitBtn').textContent = '✓ 保存并重新运行';
    toast('已载入任务配置，修改后提交');
  } catch (e) { toast('加载任务失败: ' + e.message, 'error'); }
}

async function restartTask(id) {
  try {
    const t = await api(`/api/tasks/${id}/restart`, { method: 'POST' });
    toast('已基于原配置创建新任务', 'success');
    await loadTasks();
    showDetail(t.id);
  } catch (e) { toast('重新运行失败: ' + e.message, 'error'); }
}

async function saveAndRerun(cfg) {
  try {
    await api('/api/tasks/' + editingTaskId, { method: 'PUT', body: JSON.stringify(cfg) });
    const t = await api(`/api/tasks/${editingTaskId}/restart`, { method: 'POST' });
    toast('配置已保存并重新启动', 'success');
    editingTaskId = null;
    resetSubmitBtn();
    await loadTasks();
    showDetail(t.id);
  } catch (e) { toast('保存/重跑失败: ' + e.message, 'error'); }
}

function resetSubmitBtn() {
  $('submitBtn').textContent = '▶ 启动压测';
  $('viewTitle').textContent = '新建压测';
  $('viewSubtitle').textContent = '配置并发推流参数并启动';
}

async function stopTask(id) {
  try {
    await api(`/api/tasks/${id}/stop`, { method: 'POST' });
    toast('已发送停止指令', 'success');
    loadTasks();
    if (currentTaskId === id) showDetail(id);
  } catch (e) { toast('停止失败: ' + e.message, 'error'); }
}

async function deleteTask(id) {
  if (!confirm('确定删除该任务及其所有截图和报告？')) return;
  try {
    await api(`/api/tasks/${id}`, { method: 'DELETE' });
    toast('任务已删除', 'success');
    if (currentTaskId === id) { currentTaskId = null; switchView('tasks'); }
    loadTasks();
  } catch (e) { toast('删除失败: ' + e.message, 'error'); }
}

function startPolling() {
  stopPolling();
  pollingTimer = setInterval(async () => {
    if (currentTaskId) {
      try {
        const t = await api('/api/tasks/' + currentTaskId);
        renderDetail(t);
        if (t.status !== 'running' && t.status !== 'pending') stopPolling();
      } catch { /* ignore */ }
    }
    await loadTasks();
  }, 2000);
}

function stopPolling() {
  if (pollingTimer) { clearInterval(pollingTimer); pollingTimer = null; }
}

// Event wiring
document.querySelectorAll('.nav-item').forEach((n) => {
  n.onclick = () => {
    stopPolling();
    if (n.dataset.view === 'new') { editingTaskId = null; resetSubmitBtn(); loadConfig(); }
    switchView(n.dataset.view);
    if (n.dataset.view === 'dashboard' || n.dataset.view === 'tasks') loadTasks();
  };
});

$('refreshBtn').onclick = () => { loadTasks(); if (currentTaskId) showDetail(currentTaskId); };
$('newTaskBtn').onclick = () => { stopPolling(); editingTaskId = null; resetSubmitBtn(); switchView('new'); loadConfig(); };
$('viewAllTasks').onclick = () => switchView('tasks');
$('backBtn').onclick = () => { stopPolling(); switchView('tasks'); loadTasks(); };
$('resetBtn').onclick = () => loadConfig();
$('stopBtn').onclick = () => stopTask(currentTaskId);
$('deleteBtn').onclick = () => deleteTask(currentTaskId);

$('quickStartBtn').onclick = () => createTask({
  url_template: 'rtsp://127.0.0.1:8554/live/stream_%03d',
  count: 10, duration_sec: 30, transport: 'tcp', screenshot: true,
  shot_delay_sec: 5, shot_timeout_sec: 20, ramp_sec: 0,
  source_path: 'assets/test.ts',
});

$('taskForm').onsubmit = (e) => {
  e.preventDefault();
  const cfg = formToConfig();
  if (editingTaskId) saveAndRerun(cfg);
  else createTask(cfg);
};

$('editBtn').onclick = () => editTask(currentTaskId);
$('restartBtn').onclick = () => restartTask(currentTaskId);

// Boot
checkHealth();
loadConfig();
loadTasks();
setInterval(checkHealth, 15000);
