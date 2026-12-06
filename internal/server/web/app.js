let state = { status: null, outbounds: [], rules: [], groups: [], finalOutbound: '', ports: {}, xrayNodes: {}, testResults: {}, connByIP: {}, localConnCount: 0 };
let editingReplace = false;
let editingGroupOldTag = '';

document.querySelectorAll('#tabs .tab').forEach(btn => {
  btn.addEventListener('click', () => {
    document.querySelectorAll('#tabs .tab').forEach(b => b.classList.remove('active'));
    document.querySelectorAll('.panel').forEach(p => p.classList.add('hidden'));
    btn.classList.add('active');
    document.getElementById('tab-' + btn.dataset.tab).classList.remove('hidden');
    if (btn.dataset.tab === 'groups') { loadGroups(); }
    if (btn.dataset.tab === 'sync') { loadSyncTab(); }
    if (btn.dataset.tab === 'live') { loadClashConnections(); loadLogs(); }
  });
});

function toast(msg, isErr = false) {
  const el = document.getElementById('toast');
  el.textContent = msg;
  el.className = 'toast' + (isErr ? ' err' : '');
  clearTimeout(window._toastTimer);
  window._toastTimer = setTimeout(() => el.classList.add('hidden'), 3500);
}

async function withLoading(msg, fn) {
  const overlay = document.getElementById('loadingOverlay');
  const textEl = document.getElementById('loadingText');
  if (textEl) textEl.textContent = msg || '正在处理...';
  if (overlay) overlay.classList.remove('hidden');
  try {
    return await fn();
  } finally {
    if (overlay) overlay.classList.add('hidden');
  }
}

async function api(url, opts) {
  const res = await fetch(url, opts);
  const data = await res.json().catch(() => ({ ok: false, error: '无效 JSON 响应' }));
  if (!res.ok || data.ok === false) {
    throw new Error(data.error || ('HTTP ' + res.status));
  }
  return data;
}

function escapeHtml(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

async function copyText(text, label) {
  if (!text) return;
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
    } else {
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.top = '-9999px';
      document.body.appendChild(ta);
      ta.select();
      const ok = document.execCommand('copy');
      document.body.removeChild(ta);
      if (!ok) throw new Error('execCommand copy failed');
    }
    toast(`已复制${label ? ' ' + label : ''}: ${text}`);
  } catch (e) {
    toast('复制失败，请手动选中复制: ' + text, true);
  }
}

function syncElementTitle(el) {
  if (!el) return;
  if (el.tagName === 'SELECT') {
    const opt = el.options && el.options[el.selectedIndex];
    el.title = opt ? opt.text : (el.value || '');
  } else if (el.tagName === 'INPUT' && el.type !== 'checkbox') {
    const v = el.value || '';
    if (el.dataset && el.dataset.ruleCidr !== undefined && v.indexOf(',') !== -1) {
      el.title = v.split(',').map(s => s.trim()).filter(Boolean).join('\n');
    } else {
      el.title = v || el.placeholder || '';
    }
  }
}

function syncAllInputTitles() {
  document.querySelectorAll('input:not([type="checkbox"]), select').forEach(syncElementTitle);
}

document.addEventListener('input', e => syncElementTitle(e.target));
document.addEventListener('change', e => syncElementTitle(e.target));

function outboundOptions(selected) {
  return state.outbounds.map(o => {
    const label = o.type === 'selector' ? '代理组' : o.type;
    return `<option value="${escapeHtml(o.tag)}" ${o.tag === selected ? 'selected' : ''}>${escapeHtml(o.tag)} (${escapeHtml(label)})</option>`;
  }).join('');
}

async function refreshAll() {
  try {
    const [st, cfg, clash, grpRes] = await Promise.all([
      api('/api/status'),
      api('/api/config'),
      fetch('/api/clash/connections').then(r => r.ok ? r.json() : null).catch(() => null),
      fetch('/api/groups').then(r => r.ok ? r.json() : null).catch(() => null)
    ]);
    state.status = st;
    state.outbounds = cfg.outbounds || [];
    state.rules = cfg.rules || [];
    state.groups = (grpRes && grpRes.groups) ? grpRes.groups : [];
    state.finalOutbound = cfg.final_outbound || '';
    state.ports = cfg.ports || {};
    state.xrayNodes = cfg.xray_nodes || {};
    state.testResults = cfg.test_results || {};
    const counts = {};
    let localCount = 0;
    const conns = (clash && clash.connections) ? clash.connections : [];
    for (const c of conns) {
      const m = (c && c.metadata) ? c.metadata : {};
      if (m.inboundName === 's8-local-tproxy') {
        localCount++;
        continue;
      }
      if (m.sourceIP) counts[m.sourceIP] = (counts[m.sourceIP] || 0) + 1;
    }
    state.connByIP = counts;
    state.localConnCount = localCount;
    renderStatus();
    renderDevices();
    renderNodes();
    renderGroups();
    renderRules();
    syncAllInputTitles();
  } catch (e) {
    document.getElementById('healthDot').className = 'dot err';
    document.getElementById('subStatus').textContent = '连接失败: ' + e.message;
    toast(e.message, true);
  }
}

function renderStatus() {
  const s = state.status;
  const dot = document.getElementById('healthDot');
  dot.className = 'dot ' + (s.sing_box_running ? 'ok' : 'err');
  const portInfo = s.port_count > 0 ? ` · 多端口 ${s.port_count} 个` : '';
  const grpInfo = s.group_count > 0 ? ` · 代理组 ${s.group_count} 个` : '';
  const xrayInfo = s.xray_count > 0 ? ` · Xray ${s.xray_running ? '运行中' : '未运行'}(${s.xray_count})` : '';
  const wlanIPOnly = s.wlan_ip_only || (s.wlan_ip ? String(s.wlan_ip).split('/')[0] : '');
  const wlanInfo = wlanIPOnly ? ` · S8 Wi-Fi IP: ${wlanIPOnly}` : '';
  document.getElementById('subStatus').textContent = `节点 ${s.node_count} 个${grpInfo} · 规则 ${s.rule_count} 条${portInfo}${xrayInfo}${wlanInfo} · PID ${s.sing_box_pid || '-'}`;
  document.getElementById('stSingBox').innerHTML = (s.sing_box_running ? `<span class="badge ok">sing-box (PID ${s.sing_box_pid})</span>` : `<span class="badge err">sing-box 未运行</span>`) +
    (s.xray_count > 0 ? ` <span class="badge ${s.xray_running ? 'ok' : 'err'}">xray ${s.xray_running ? 'PID ' + s.xray_pid : '未运行'}</span>` : '');
  document.getElementById('stRndis').textContent = s.rndis_ip || '-';
  const wlanEl = document.getElementById('stWlan');
  if (wlanIPOnly) {
    const safeIP = escapeHtml(wlanIPOnly);
    wlanEl.innerHTML = `<div class="ip-row"><span class="ip-highlight">${safeIP}</span><button type="button" class="btn secondary sm" onclick="copyText('${safeIP}', 'S8 Wi-Fi IP')">复制 IP</button></div>` +
      `<span class="sub-meta" title="wlan0:9080 已转发到宿主机 192.168.42.252:9080，可将此 IP 填入客户机 sync-settings.json 的 companyGitLabIp">客户机 GitLab 转发: ${safeIP}:9080</span>`;
  } else {
    wlanEl.innerHTML = `<span class="badge warn">未连接 Wi-Fi</span>`;
  }
  document.getElementById('stFinal').textContent = s.final_outbound || '-';
  const verBadge = document.getElementById('panelVerBadge');
  if (verBadge && s.panel_version) {
    verBadge.textContent = s.panel_version;
  }
  const bEl = document.getElementById('stBattery');
  if (bEl) {
    const b = s.battery;
    if (!b || !b.available) {
      bEl.textContent = '-';
    } else {
      const ma = (b.current_ma > 0 ? '+' : '') + b.current_ma + 'mA';
      const capCls = (b.capacity <= 20 || b.temp_c >= 42) ? 'err' : (b.current_ma < 0 ? 'warn' : 'ok');
      const protBadge = b.store_mode ? '<span class="badge ok">60-70%保护</span>' : '<span class="badge warn">未开保护</span>';
      const healthStr = b.health_pct ? (' · 健康' + b.health_pct + '%') : '';
      const batStatus = formatBatteryStatus(b.status);
      bEl.innerHTML = `<span class="badge ${capCls}">${b.capacity}% · ${b.temp_c.toFixed(1)}℃</span> ${protBadge}<span class="sub-meta">${escapeHtml(batStatus)} · ${ma} · ${b.voltage_mv}mV${healthStr}</span>`;
    }
  }
}

function formatBatteryStatus(st) {
  const map = {
    'Charging': '充电中',
    'Discharging': '放电中',
    'Full': '已充满',
    'Not charging': '暂停充电',
    'Unknown': '未知'
  };
  return map[st] || (st ? st : '未知');
}

function formatDevState(st) {
  if (st === 'REACHABLE' || st === 'DELAY' || st === 'PROBE') return '<span class="badge ok">在线</span>';
  if (st === 'STALE' || st === 'ARP' || st === 'DHCP') return '<span class="badge warn">已接入 (空闲)</span>';
  if (st === 'CONFIGURED') return '<span class="badge">已配置 (未上线)</span>';
  if (st === 'PERMANENT' || st === 'NOARP') return '<span class="badge ok">静态永久</span>';
  if (st === 'FAILED' || st === 'INCOMPLETE') return '<span class="badge err">未响应</span>';
  return `<span class="badge" title="${escapeHtml(st || '')}">离线</span>`;
}

function renderDevices() {
  const tb = document.getElementById('devicesBody');
  const st = state.status || {};
  const devs = st.devices || [];
  const localOb = st.local_outbound || 'direct';
  const localDirect = localOb === 'direct';
  const localBadge = localDirect ? `<span class="badge warn">直连 (direct)</span>` : `<span class="badge ok">● ${escapeHtml(localOb)}</span>`;
  const localConnMeta = state.localConnCount > 0 ? `<span class="sub-meta">${state.localConnCount} 个活跃连接</span>` : `<span class="sub-meta">当前无活跃连接</span>`;
  const localRow = `
    <tr>
      <td><code>S8 本机</code><span class="sub-meta">桌面应用 (uid ≥ 10000)</span></td>
      <td><span>S8 手机自身网络</span><span class="sub-meta">已跳过 YOYO / PCAPdroid</span></td>
      <td>
        ${st.sing_box_running ? '<span class="badge ok">守护中</span>' : '<span class="badge err">未运行</span>'}
        <span class="sub-meta">${escapeHtml(st.wlan_ip || '移动网络 / WLAN')}</span>
      </td>
      <td>
        ${localBadge}
        ${localConnMeta}
      </td>
      <td>
        <select id="local-ob-sel" onchange="onLocalSelectChange('${escapeHtml(localOb)}')">${outboundOptions(localOb)}</select>
      </td>
      <td>
        <button id="local-ob-btn" class="btn secondary sm" onclick="assignLocal()">保存生效</button>
      </td>
    </tr>
  `;
  if (!devs.length) {
    tb.innerHTML = localRow + '<tr><td colspan="6" class="hint">暂无检测到的 RNDIS 接入设备</td></tr>';
    return;
  }
  tb.innerHTML = localRow + devs.map((d, idx) => {
    const cnt = state.connByIP[d.ip] || 0;
    const isDirect = d.outbound === 'direct';
    const obBadge = isDirect ? `<span class="badge warn">直连 (direct)</span>` : `<span class="badge ok">● ${escapeHtml(d.outbound)}</span>`;
    const connMeta = cnt > 0 ? `<span class="sub-meta">${cnt} 个活跃连接</span>` : `<span class="sub-meta">当前无活跃连接</span>`;
    return `
    <tr>
      <td><code>${escapeHtml(d.ip)}</code></td>
      <td>
        <input id="alias-${idx}" value="${escapeHtml(d.alias || d.hostname || '')}" placeholder="输入备注" style="width:140px" />
        <button class="btn secondary sm" onclick="saveAlias('${escapeHtml(d.ip)}', ${idx})">存备注</button>
      </td>
      <td>
        ${formatDevState(d.state)}
        <span class="sub-meta">${escapeHtml(d.mac || '-')}</span>
      </td>
      <td>
        ${obBadge}
        ${connMeta}
      </td>
      <td>
        <select id="dev-ob-${idx}" onchange="onDevSelectChange('${escapeHtml(d.outbound)}', ${idx})">${outboundOptions(d.outbound)}</select>
      </td>
      <td>
        <button id="dev-btn-${idx}" class="btn secondary sm" onclick="assignDevice('${escapeHtml(d.ip)}', ${idx})">保存生效</button>
      </td>
    </tr>
  `;
  }).join('');
}

function onLocalSelectChange(currentOb) {
  const sel = document.getElementById('local-ob-sel');
  const btn = document.getElementById('local-ob-btn');
  if (!sel || !btn) return;
  if (sel.value !== currentOb) {
    btn.className = 'btn sm';
    btn.textContent = '保存生效 *';
  } else {
    btn.className = 'btn secondary sm';
    btn.textContent = '保存生效';
  }
}

async function assignLocal() {
  try {
    const outbound = document.getElementById('local-ob-sel').value;
    await withLoading(`正在切换 S8 本机出口至 ${outbound}...`, async () => {
      await api('/api/local/assign', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ outbound }) });
      await refreshAll();
    });
    toast(`已将 S8 本机桌面网络分配至 ${outbound}`);
  } catch (e) { toast(e.message, true); }
}

function onDevSelectChange(currentOb, idx) {
  const sel = document.getElementById('dev-ob-' + idx);
  const btn = document.getElementById('dev-btn-' + idx);
  if (!sel || !btn) return;
  if (sel.value !== currentOb) {
    btn.className = 'btn sm';
    btn.textContent = '保存生效 *';
  } else {
    btn.className = 'btn secondary sm';
    btn.textContent = '保存生效';
  }
}

async function saveAlias(ip, idx) {
  try {
    const alias = document.getElementById('alias-' + idx).value;
    await api('/api/devices/alias', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip, alias }) });
    toast('已保存设备备注');
    refreshAll();
  } catch (e) { toast(e.message, true); }
}

async function assignDevice(ip, idx) {
  try {
    const outbound = document.getElementById('dev-ob-' + idx).value;
    await withLoading(`正在应用 ${ip} → ${outbound}...`, async () => {
      await api('/api/devices/assign', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip, outbound }) });
      await refreshAll();
    });
    toast(`已将 ${ip} 分配至 ${outbound}`);
  } catch (e) { toast(e.message, true); }
}

function copyAddr(text) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).then(() => toast('已复制 ' + text)).catch(() => fallbackCopy(text));
    return;
  }
  fallbackCopy(text);
}

function fallbackCopy(text) {
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.style.position = 'fixed';
  ta.style.left = '-9999px';
  document.body.appendChild(ta);
  ta.select();
  try { document.execCommand('copy'); toast('已复制 ' + text); } catch (e) { toast('复制失败: ' + text, true); }
  document.body.removeChild(ta);
}

function renderProbeHtml(res) {
  if (!res || (!res.ok && !res.error && !res.tested_at)) {
    return '<span class="hint">未测试</span>';
  }
  const tsLine = res.tested_at ? `\n测试时间: ${res.tested_at}` : '';
  const tsMeta = res.tested_at ? `<span class="sub-meta">${escapeHtml(res.tested_at)}</span>` : '';
  if (res.ok) {
    const txt = `${res.latency_ms} ms · ${res.exit_ip}`;
    return `<span class="badge ok ellipsis ellipsis-probe" title="${escapeHtml(txt + tsLine)}">${escapeHtml(txt)}</span>${tsMeta}`;
  }
  const errTxt = `失败: ${res.error || '探测失败'}`;
  return `<span class="badge err ellipsis ellipsis-probe" title="${escapeHtml(errTxt + tsLine)}">${escapeHtml(errTxt)}</span>${tsMeta}`;
}

function renderNodes() {
  const tb = document.getElementById('nodesBody');
  const hostIP = '192.168.42.129';
  tb.innerHTML = state.outbounds.map((o, idx) => {
    const xinfo = state.xrayNodes[o.tag];
    const grpIdx = o.type === 'selector' ? (state.groups || []).findIndex(g => g.tag === o.tag) : -1;
    const grp = grpIdx >= 0 ? state.groups[grpIdx] : null;
    const proto = xinfo && xinfo.protocol ? xinfo.protocol : (o.type === 'selector' ? '代理组' : o.type);
    let addr = xinfo && xinfo.server ? `${xinfo.server}:${xinfo.port || ''}` : (o.server ? `${o.server}:${o.server_port || ''}` : '-');
    if (o.type === 'selector') {
      const cur = grp ? (grp.effective_current || grp.current || '-') : (o.default || '-');
      const cnt = grp ? (grp.members || []).length : (Array.isArray(o.outbounds) ? o.outbounds.length : 0);
      addr = `当前: ${cur} (${cnt}成员)`;
    }
    const locked = o.type === 'direct' || o.type === 'block' || o.type === 'selector' || o.type === 'urltest';
    const allowPort = o.type !== 'block' && o.type !== 'urltest';
    const port = state.ports[o.tag] || 0;
    const portHtml = !allowPort ? '<span class="hint">-</span>' : `
      <div style="display:flex;align-items:center;gap:4px;flex-wrap:nowrap;white-space:nowrap">
        <input id="node-port-${idx}" type="number" min="0" max="65535" value="${port > 0 ? port : ''}" placeholder="未分配" style="width:76px" />
        <button class="btn secondary sm" onclick="saveNodePort('${escapeHtml(o.tag)}', ${idx})">设端口</button>
        ${port > 0 ? `<button class="btn secondary sm" onclick="copyAddr('${hostIP}:${port}')">复制 ${port}</button>` : ''}
      </div>
      ${port > 0 ? `<span class="sub-meta">Socks5/HTTP: ${hostIP}:${port}</span>` : ''}
    `;
    const probeHtml = allowPort ? renderProbeHtml(state.testResults[o.tag]) : '<span class="hint">-</span>';
    const editBtn = grpIdx >= 0
      ? `<button class="btn secondary sm" onclick="openGroupModal(${grpIdx})">编辑</button>`
      : `<button class="btn secondary sm" onclick="openNodeEditor(${idx})">编辑</button>`;
    return `
      <tr>
        <td><b class="ellipsis ellipsis-tag" title="${escapeHtml(o.tag)}">${escapeHtml(o.tag)}</b></td>
        <td><span class="badge ${xinfo || grpIdx >= 0 ? 'ok' : ''}">${escapeHtml(proto)}</span></td>
        <td><code class="ellipsis ellipsis-addr" title="${escapeHtml(addr)}">${escapeHtml(addr)}</code></td>
        <td>${portHtml}</td>
        <td id="probe-${idx}">${probeHtml}</td>
        <td class="actions-nowrap">
          ${allowPort ? `<button class="btn sm" onclick="testNode('${escapeHtml(o.tag)}', ${idx})">测速</button>` : ''}
          ${editBtn}
          ${locked ? '' : `<button class="btn danger sm" onclick="deleteNode('${escapeHtml(o.tag)}')">删除</button>`}
        </td>
      </tr>
    `;
  }).join('');
}

async function saveNodePort(tag, idx) {
  try {
    const raw = (document.getElementById('node-port-' + idx).value || '').trim();
    const prevPort = state.ports[tag] || 0;
    if (raw === '' && prevPort === 0) {
      const res = await withLoading(`正在为 ${tag} 分配可用端口并重载网关...`, async () => {
        const r = await api('/api/nodes/port', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag, auto: true }) });
        await refreshAll();
        return r;
      });
      toast(`已为 ${tag} 绑定端口 ${res.port || ''}`);
      return;
    }
    const port = raw === '' ? 0 : parseInt(raw, 10);
    if (isNaN(port) || port < 0 || port > 65535) {
      throw new Error('端口必须是 0 或 1024-65535');
    }
    await withLoading('正在同步节点端口并重载网关...', async () => {
      await api('/api/nodes/port', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag, port }) });
      await refreshAll();
    });
    toast(port > 0 ? `已将 ${tag} 绑定端口 ${port}` : `已关闭 ${tag} 独立端口`);
  } catch (e) { toast(e.message, true); }
}

async function autoAssignPorts() {
  try {
    await withLoading('正在自动分配端口并重载网关...', async () => {
      await api('/api/nodes/auto-ports', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ base_port: 20001, reassign_all: false }) });
      await refreshAll();
    });
    toast('已自动为未分配节点绑定独立端口');
  } catch (e) { toast(e.message, true); }
}

async function testAllNodes() {
  for (let idx = 0; idx < state.outbounds.length; idx++) {
    const o = state.outbounds[idx];
    if (o.type === 'direct' || o.type === 'block' || o.type === 'urltest') continue;
    await testNode(o.tag, idx);
  }
}

async function testNode(tag, idx) {
  const cell = document.getElementById('probe-' + idx);
  cell.innerHTML = '<span class="hint">测试中...</span>';
  try {
    const res = await fetch('/api/nodes/test', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag }) }).then(r => r.json());
    state.testResults[tag] = res;
    cell.innerHTML = renderProbeHtml(res);
  } catch (e) {
    cell.innerHTML = `<span class="badge err ellipsis ellipsis-probe" title="${escapeHtml(e.message)}">${escapeHtml(e.message)}</span>`;
  }
}

async function deleteNode(tag) {
  if (!confirm(`确定删除节点「${tag}」？引用该节点的规则会自动切回备用出口。`)) return;
  try {
    await withLoading(`正在删除节点「${tag}」并刷新配置...`, async () => {
      await api('/api/nodes/delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag }) });
      await refreshAll();
    });
    toast(`已删除节点 ${tag}`);
  } catch (e) { toast(e.message, true); }
}

function renderRules() {
  const finalSel = document.getElementById('finalSelect');
  finalSel.innerHTML = outboundOptions(state.finalOutbound);
  const topBtn = document.getElementById('saveRulesBtn');
  if (topBtn) {
    topBtn.textContent = '保存并应用规则';
  }
  const tb = document.getElementById('rulesBody');
  tb.innerHTML = state.rules.map((r, idx) => {
    const enabled = r.enabled !== false;
    const isDom = Array.isArray(r.domain_suffix) && r.domain_suffix.length > 0 && (!r.source_ip_cidr || !r.source_ip_cidr.length);
    const isDst = !isDom && Array.isArray(r.ip_cidr) && r.ip_cidr.length > 0 && (!r.source_ip_cidr || !r.source_ip_cidr.length);
    const isRS  = !isDom && !isDst && Array.isArray(r.rule_set) && r.rule_set.length > 0 && (!r.source_ip_cidr || !r.source_ip_cidr.length);
    const rType = isDom ? 'domain' : (isDst ? 'dst' : (isRS ? 'ruleset' : 'src'));
    const vals = isDom ? r.domain_suffix : (isDst ? r.ip_cidr : (isRS ? r.rule_set : (r.source_ip_cidr || [])));
    const ph = isDom ? '例如 example.com 或 *.example.com' : (isDst ? '例如 198.51.100.15/32' : (isRS ? '例如 geoip-cn' : '例如 192.168.42.252/32'));
    const isDirty = !!r._dirty;
    return `
    <tr class="${enabled ? '' : 'rule-disabled'}">
      <td>#${idx + 1}</td>
      <td>
        <label class="switch" title="${enabled ? '点击停用此规则' : '点击启用此规则'}">
          <input type="checkbox" data-rule-enabled="${idx}" ${enabled ? 'checked' : ''} onchange="onRuleToggle(${idx})" />
          <span class="slider"></span>
        </label>
      </td>
      <td><input data-rule-note="${idx}" value="${escapeHtml(r.note || '')}" placeholder="输入备注" oninput="markRulesDirty(${idx})" style="width:140px" /></td>
      <td>
        <select data-rule-type="${idx}" onchange="markRulesDirty(${idx})">
          <option value="domain" ${rType === 'domain' ? 'selected' : ''}>域名后缀 (domain_suffix)</option>
          <option value="dst" ${rType === 'dst' ? 'selected' : ''}>目标 IP (ip_cidr)</option>
          <option value="ruleset" ${rType === 'ruleset' ? 'selected' : ''}>规则集 (rule_set)</option>
          <option value="src" ${rType === 'src' ? 'selected' : ''}>源 IP (source_ip_cidr)</option>
        </select>
      </td>
      <td><input data-rule-cidr="${idx}" value="${escapeHtml(vals.join(', '))}" placeholder="${ph}" oninput="markRulesDirty(${idx})" style="width:100%" /></td>
      <td><select data-rule-ob="${idx}" onchange="markRulesDirty(${idx})">${outboundOptions(r.outbound)}</select></td>
      <td class="actions">
        <button id="rule-save-${idx}" class="btn ${isDirty ? '' : 'secondary '}sm" onclick="saveRules()">${isDirty ? '保存 *' : '保存'}</button>
        <button class="btn secondary sm" onclick="moveRule(${idx}, -1)">上移</button>
        <button class="btn secondary sm" onclick="moveRule(${idx}, 1)">下移</button>
        <button class="btn danger sm" onclick="removeRule(${idx})">删除</button>
      </td>
    </tr>
  `;
  }).join('');
}

function markRulesDirty(idx) {
  if (idx >= 0 && state.rules[idx]) {
    state.rules[idx]._dirty = true;
  }
  const rowBtn = document.getElementById('rule-save-' + idx);
  if (rowBtn) {
    rowBtn.className = 'btn sm';
    rowBtn.textContent = '保存 *';
  }
  const topBtn = document.getElementById('saveRulesBtn');
  if (topBtn) {
    topBtn.textContent = '保存并应用规则 *';
  }
}

function syncRulesFromDOM() {
  state.rules = state.rules.map((r, idx) => {
    const enEl = document.querySelector(`[data-rule-enabled="${idx}"]`);
    const noteEl = document.querySelector(`[data-rule-note="${idx}"]`);
    const typeEl = document.querySelector(`[data-rule-type="${idx}"]`);
    const cidrEl = document.querySelector(`[data-rule-cidr="${idx}"]`);
    const obEl = document.querySelector(`[data-rule-ob="${idx}"]`);
    const items = (cidrEl ? cidrEl.value : '').split(',').map(s => s.trim()).filter(Boolean);
    const ob = obEl ? obEl.value : r.outbound;
    const enabled = enEl ? !!enEl.checked : (r.enabled !== false);
    const note = noteEl ? noteEl.value.trim() : (r.note || '');
    const t = typeEl ? typeEl.value : 'src';
    if (t === 'domain') {
      return { domain_suffix: items, outbound: ob, enabled: enabled, note: note, _dirty: !!r._dirty };
    }
    if (t === 'dst') {
      return { ip_cidr: items, outbound: ob, enabled: enabled, note: note, _dirty: !!r._dirty };
    }
    if (t === 'ruleset') {
      return { rule_set: items, outbound: ob, enabled: enabled, note: note, _dirty: !!r._dirty };
    }
    return { source_ip_cidr: items, outbound: ob, enabled: enabled, note: note, _dirty: !!r._dirty };
  });
  state.finalOutbound = document.getElementById('finalSelect').value;
}

async function onRuleToggle(idx) {
  syncRulesFromDOM();
  const hasBlank = state.rules.some(r => {
    const list = r.domain_suffix || r.ip_cidr || r.rule_set || r.source_ip_cidr || [];
    return !list.length;
  });
  if (hasBlank) {
    renderRules();
    toast('已切换开关，请填完空白规则后点击「保存」');
    return;
  }
  await saveRules();
}

function addRuleRow(kind) {
  syncRulesFromDOM();
  if (kind === 'domain') {
    state.rules.unshift({ domain_suffix: [''], outbound: 'direct', enabled: true, note: '', _dirty: true });
  } else if (kind === 'dst') {
    state.rules.unshift({ ip_cidr: [''], outbound: 'direct', enabled: true, note: '', _dirty: true });
  } else if (kind === 'ruleset') {
    const newRow = { rule_set: ['geoip-cn'], outbound: 'direct', enabled: true, note: '中国大陆IP直连(geoip-cn)', _dirty: true };
    const srcIdx = state.rules.findIndex(r => Array.isArray(r.source_ip_cidr) && r.source_ip_cidr.length > 0);
    if (srcIdx >= 0) {
      state.rules.splice(srcIdx, 0, newRow);
    } else {
      state.rules.unshift(newRow);
    }
  } else {
    state.rules.push({ source_ip_cidr: ['192.168.42.100/32'], outbound: state.finalOutbound || 'direct', enabled: true, note: '', _dirty: true });
  }
  renderRules();
  syncAllInputTitles();
  const topBtn = document.getElementById('saveRulesBtn');
  if (topBtn) {
    topBtn.textContent = '保存并应用规则 *';
  }
}

function moveRule(idx, delta) {
  syncRulesFromDOM();
  const ni = idx + delta;
  if (ni < 0 || ni >= state.rules.length) return;
  [state.rules[idx], state.rules[ni]] = [state.rules[ni], state.rules[idx]];
  state.rules[idx]._dirty = true;
  state.rules[ni]._dirty = true;
  renderRules();
  syncAllInputTitles();
  markRulesDirty(-1);
}

function removeRule(idx) {
  syncRulesFromDOM();
  state.rules.splice(idx, 1);
  renderRules();
  syncAllInputTitles();
  markRulesDirty(-1);
}

async function saveRules() {
  try {
    syncRulesFromDOM();
    const payloadRules = state.rules.map(r => {
      const copy = { outbound: r.outbound, enabled: r.enabled !== false, note: (r.note || '').trim() };
      if (r.domain_suffix) copy.domain_suffix = r.domain_suffix;
      if (r.ip_cidr) copy.ip_cidr = r.ip_cidr;
      if (r.rule_set) copy.rule_set = r.rule_set;
      if (r.source_ip_cidr) copy.source_ip_cidr = r.source_ip_cidr;
      return copy;
    });
    await withLoading('正在校验并应用分流规则...', async () => {
      await api('/api/rules/save', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ rules: payloadRules, final_outbound: state.finalOutbound })
      });
      await refreshAll();
    });
    toast('分流规则校验通过并已生效');
  } catch (e) { toast(e.message, true); }
}

function openImportModal() {
  document.getElementById('importText').value = '';
  document.getElementById('importModal').classList.remove('hidden');
}

async function submitImport() {
  try {
    const links = document.getElementById('importText').value;
    const replace = document.getElementById('importReplace').checked;
    const autoPortEl = document.getElementById('importAutoPort');
    const auto_port = autoPortEl ? autoPortEl.checked : false;
    const res = await withLoading('正在导入节点并重载网关...', async () => {
      const r = await api('/api/nodes/import', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ links, apply: true, replace, auto_port })
      });
      closeModals();
      await refreshAll();
      return r;
    });
    toast(`成功导入 ${res.imported.length} 个节点`);
  } catch (e) { toast(e.message, true); }
}

function openNodeEditor(idx) {
  editingReplace = idx !== null;
  document.getElementById('nodeModalTitle').textContent = editingReplace ? '编辑节点 JSON' : '新建节点 JSON';
  const obj = editingReplace ? state.outbounds[idx] : {
    type: 'vless', tag: 'New-Node', server: '1.2.3.4', server_port: 443, uuid: ''
  };
  document.getElementById('nodeJsonText').value = JSON.stringify(obj, null, 2);
  document.getElementById('nodeModal').classList.remove('hidden');
}

async function submitNodeJson() {
  try {
    const outbound = JSON.parse(document.getElementById('nodeJsonText').value);
    await withLoading('正在校验并保存节点...', async () => {
      await api('/api/nodes/save', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ outbound, replace: editingReplace })
      });
      closeModals();
      await refreshAll();
    });
    toast('节点已校验并应用');
  } catch (e) { toast(e.message, true); }
}

function openAddDeviceModal() {
  document.getElementById('devIpInput').value = '';
  document.getElementById('devAliasInput').value = '';
  document.getElementById('devOutboundSelect').innerHTML = outboundOptions(state.finalOutbound);
  document.getElementById('devModal').classList.remove('hidden');
}

async function submitDeviceModal() {
  try {
    const ip = document.getElementById('devIpInput').value.trim();
    const alias = document.getElementById('devAliasInput').value.trim();
    const outbound = document.getElementById('devOutboundSelect').value;
    if (alias) {
      await api('/api/devices/alias', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip, alias }) });
    }
    await api('/api/devices/assign', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip, outbound }) });
    closeModals();
    toast(`已分配 ${ip} → ${outbound}`);
    refreshAll();
  } catch (e) { toast(e.message, true); }
}

function closeModals() {
  document.querySelectorAll('.modal').forEach(m => m.classList.add('hidden'));
}

function fmtBytes(n) {
  if (!n) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB'];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return n.toFixed(1) + ' ' + u[i];
}

async function loadClashConnections() {
  try {
    const data = await fetch('/api/clash/connections').then(r => r.json());
    document.getElementById('clashTraffic').textContent = `总上行 ${fmtBytes(data.uploadTotal)} / 总下行 ${fmtBytes(data.downloadTotal)}`;
    const conns = data.connections || [];
    const tb = document.getElementById('connBody');
    if (!conns.length) {
      tb.innerHTML = '<tr><td colspan="5" class="hint">当前无活跃代理连接</td></tr>';
      return;
    }
    tb.innerHTML = conns.slice(0, 60).map(c => {
      const m = c.metadata || {};
      const dst = m.host ? `${m.host}:${m.destinationPort}` : `${m.destinationIP}:${m.destinationPort}`;
      return `<tr>
        <td><code>${escapeHtml(m.sourceIP)}:${escapeHtml(m.sourcePort)}</code></td>
        <td><code class="ellipsis" title="${escapeHtml(dst)}">${escapeHtml(dst)}</code></td>
        <td><span class="badge ok ellipsis" title="${escapeHtml((c.chains || []).join(' → '))}">${escapeHtml((c.chains || []).join(' → '))}</span></td>
        <td><small class="ellipsis" title="${escapeHtml(c.rule || '')}">${escapeHtml(c.rule || '')}</small></td>
        <td><small>${fmtBytes(c.upload)} / ${fmtBytes(c.download)}</small></td>
      </tr>`;
    }).join('');
  } catch (e) {
    document.getElementById('connBody').innerHTML = `<tr><td colspan="5" class="hint">Clash API 暂不可用: ${escapeHtml(e.message)}</td></tr>`;
  }
}

async function closeAllConnections() {
  await fetch('/api/clash/connections', { method: 'DELETE' });
  toast('已断开全部活跃连接');
  loadClashConnections();
}

async function loadLogs() {
  try {
    const res = await api('/api/logs');
    const el = document.getElementById('logView');
    el.textContent = res.log || '(暂无日志)';
    el.scrollTop = el.scrollHeight;
  } catch (e) { toast(e.message, true); }
}

function fmtRelTime(isoStr) {
  if (!isoStr) return '-';
  const d = new Date(isoStr);
  if (isNaN(d.getTime())) return isoStr;
  return d.toLocaleTimeString('zh-CN', { hour12: false });
}

async function loadGroups() {
  try {
    const res = await api('/api/groups');
    state.groups = res.groups || [];
    renderGroups();
    syncAllInputTitles();
  } catch (e) { toast(e.message, true); }
}

function renderGroups() {
  const wrap = document.getElementById('groupsList');
  if (!wrap) return;
  if (!state.groups || !state.groups.length) {
    wrap.innerHTML = '<p class="hint">尚未创建代理组。点击右上角「+ 新建代理组」，把多个备用节点放入同一个组并绑定到设备即可实现自动健康评估与无感热切换。</p>';
    return;
  }
  wrap.innerHTML = state.groups.map((g, gi) => {
    const stLabel = g.strategy === 'latency' ? '低延迟优先' : '粘性稳态优先';
    const enBadge = g.enabled !== false ? '<span class="badge ok">自动评估中</span>' : '<span class="badge warn">已暂停自动评估</span>';
    const cur = g.effective_current || g.current || '-';
    const evalMeta = g.last_eval_at ? `上次探测 ${fmtRelTime(g.last_eval_at)}` : '等待首次探测';
    const swMeta = g.last_switch_reason ? ` · 最近切换 (${fmtRelTime(g.last_switch_at)}): ${escapeHtml(g.last_switch_reason)}` : '';
    const rows = (g.members_metrics || []).map(m => {
      const isCur = m.tag === cur;
      let statusHtml = '<span class="badge">待探测</span>';
      if (m.sample_count > 0) {
        if (m.score <= 0 || m.consec_fails >= (g.fail_threshold || 2)) {
          statusHtml = `<span class="badge err" title="${escapeHtml(m.last_error || '')}">异常 (${m.consec_fails}连败)</span>`;
        } else if (!m.last_ok) {
          statusHtml = `<span class="badge warn" title="${escapeHtml(m.last_error || '')}">抖动</span>`;
        } else {
          statusHtml = '<span class="badge ok">健康</span>';
        }
      }
      const succPct = m.sample_count > 0 ? Math.round((m.success_rate || 0) * 100) + '%' : '-';
      const latStr = m.sample_count > 0 && m.avg_latency_ms > 0 ? `${m.avg_latency_ms} ms (±${m.jitter_ms || 0})` : '-';
      const lastStr = m.sample_count > 0 ? (m.last_ok ? `${m.last_latency_ms} ms` : '超时/失败') : '-';
      const scoreCls = m.score >= 80 ? 'ok' : (m.score > 0 ? 'warn' : 'err');
      return `
        <tr>
          <td><b>${escapeHtml(m.tag)}</b> ${isCur ? '<span class="badge ok">当前主用</span>' : ''}</td>
          <td>${m.sample_count > 0 ? `<span class="badge ${scoreCls}">${m.score.toFixed(1)}</span>` : '-'}</td>
          <td>${succPct} <small class="hint">(${m.sample_count}次)</small></td>
          <td><code>${latStr}</code></td>
          <td>${lastStr}</td>
          <td>${statusHtml}</td>
          <td>
            ${isCur ? '<span class="hint">使用中</span>' : `<button class="btn secondary sm" onclick="selectGroupMember('${escapeHtml(g.tag)}', '${escapeHtml(m.tag)}')">设为当前</button>`}
          </td>
        </tr>
      `;
    }).join('');
    const histHtml = (g.switch_history && g.switch_history.length)
      ? `<div class="hint" style="margin-top:8px">最近切换记录：` + g.switch_history.slice(0, 4).map(h =>
          `${fmtRelTime(h.at)} <code>${escapeHtml(h.from || '-')}</code> → <code>${escapeHtml(h.to)}</code> (${escapeHtml(h.reason)})`
        ).join('；') + `</div>`
      : '';
    return `
      <div class="group-card">
        <div class="group-head">
          <div>
            <b style="font-size:15px">${escapeHtml(g.tag)}</b>
            <span class="badge">${stLabel}</span>
            ${enBadge}
            <span class="badge ok">当前: ${escapeHtml(cur)}</span>
            <span class="sub-meta">周期 ${g.interval_sec || 60}s · 熔断 ${g.fail_threshold || 2}次 · 冷却 ${g.cooldown_sec || 300}s · 阈值 +${g.switch_margin_pct || 25}% · ${evalMeta}${swMeta}</span>
          </div>
          <div class="actions">
            <button class="btn sm" onclick="evaluateGroup('${escapeHtml(g.tag)}')">立即评估</button>
            <button class="btn secondary sm" onclick="openGroupModal(${gi})">编辑</button>
            <button class="btn danger sm" onclick="deleteGroup('${escapeHtml(g.tag)}')">删除</button>
          </div>
        </div>
        <table>
          <thead>
            <tr>
              <th>成员节点</th>
              <th>综合评分</th>
              <th>成功率</th>
              <th>均值延迟 / 抖动</th>
              <th>最近一次</th>
              <th>健康状态</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>${rows}</tbody>
        </table>
        ${histHtml}
      </div>
    `;
  }).join('');
}

function openGroupModal(idx) {
  const g = (idx !== null && state.groups[idx]) ? state.groups[idx] : null;
  editingGroupOldTag = g ? g.tag : '';
  document.getElementById('groupModalTitle').textContent = g ? `编辑代理组「${g.tag}」` : '新建代理组';
  document.getElementById('grpTagInput').value = g ? g.tag : '代理组A';
  document.getElementById('grpStrategySelect').value = g ? (g.strategy || 'stable') : 'stable';
  document.getElementById('grpIntervalInput').value = g ? (g.interval_sec || 60) : 60;
  document.getElementById('grpFailInput').value = g ? (g.fail_threshold || 2) : 2;
  document.getElementById('grpCooldownInput').value = g ? (g.cooldown_sec !== undefined ? g.cooldown_sec : 300) : 300;
  document.getElementById('grpMarginInput').value = g ? (g.switch_margin_pct || 25) : 25;
  document.getElementById('grpEnabledChk').checked = g ? (g.enabled !== false) : true;

  const selected = {};
  if (g && g.members) {
    g.members.forEach(m => { selected[m] = true; });
  }
  const box = document.getElementById('grpMembersBox');
  const candidates = state.outbounds.filter(o => o.type !== 'selector' && o.type !== 'urltest' && o.type !== 'block');
  box.innerHTML = candidates.map(o => `
    <label class="member-chk">
      <input type="checkbox" class="grp-mem-chk" value="${escapeHtml(o.tag)}" ${selected[o.tag] ? 'checked' : ''} />
      <span>${escapeHtml(o.tag)} <small class="hint">(${escapeHtml(o.type)})</small></span>
    </label>
  `).join('');
  document.getElementById('groupModal').classList.remove('hidden');
  syncAllInputTitles();
}

async function submitGroupModal() {
  try {
    const tag = document.getElementById('grpTagInput').value.trim();
    const strategy = document.getElementById('grpStrategySelect').value;
    const interval_sec = parseInt(document.getElementById('grpIntervalInput').value, 10) || 60;
    const fail_threshold = parseInt(document.getElementById('grpFailInput').value, 10) || 2;
    const cooldown_sec = parseInt(document.getElementById('grpCooldownInput').value, 10);
    const switch_margin_pct = parseInt(document.getElementById('grpMarginInput').value, 10) || 25;
    const enabled = !!document.getElementById('grpEnabledChk').checked;
    const members = [];
    document.querySelectorAll('.grp-mem-chk:checked').forEach(el => members.push(el.value));
    if (!tag) throw new Error('请输入代理组名称');
    if (!members.length) throw new Error('请至少勾选 1 个成员节点');

    await withLoading(`正在保存代理组「${tag}」...`, async () => {
      await api('/api/groups/save', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          old_tag: editingGroupOldTag,
          tag,
          members,
          strategy,
          interval_sec,
          fail_threshold,
          cooldown_sec: isNaN(cooldown_sec) ? 300 : cooldown_sec,
          switch_margin_pct,
          enabled
        })
      });
      closeModals();
      await refreshAll();
    });
    toast(`代理组「${tag}」已保存并生效`);
  } catch (e) { toast(e.message, true); }
}

async function deleteGroup(tag) {
  if (!confirm(`确定删除代理组「${tag}」？引用该组的设备或规则将回退到备用出口。`)) return;
  try {
    await withLoading(`正在删除代理组「${tag}」...`, async () => {
      await api('/api/groups/delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag }) });
      await refreshAll();
    });
    toast(`已删除代理组 ${tag}`);
  } catch (e) { toast(e.message, true); }
}

async function selectGroupMember(tag, member) {
  try {
    await api('/api/groups/select', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag, member }) });
    toast(`代理组「${tag}」已无感切换至 ${member}`);
    loadGroups();
  } catch (e) { toast(e.message, true); }
}

async function evaluateGroup(tag) {
  try {
    toast(`正在探测并评估「${tag}」...`);
    const res = await api('/api/groups/evaluate', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag }) });
    state.groups = res.groups || [];
    renderGroups();
    toast(`「${tag}」评估完成`);
  } catch (e) { toast(e.message, true); }
}

async function evaluateAllGroups() {
  try {
    toast('正在探测并评估全部代理组...');
    const res = await api('/api/groups/evaluate', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({}) });
    state.groups = res.groups || [];
    renderGroups();
    toast('全部代理组评估完成');
  } catch (e) { toast(e.message, true); }
}

// ===== 云端备份与恢复 =====
let syncState = { settings: null, profiles: [], snapshots: [], browseProfile: '' };

async function loadSyncTab() {
  await loadSyncSettings();
  if (syncState.settings && syncState.settings.logged_in) {
    await loadCloudOverview();
  }
}

async function loadSyncSettings() {
  try {
    const res = await api('/api/sync/settings');
    syncState.settings = res.settings || {};
    renderSyncSettings();
  } catch (e) {
    toast('读取云端同步设置失败: ' + e.message, true);
  }
}

function renderSyncSettings() {
  const s = syncState.settings || {};
  const epEl = document.getElementById('syncEndpoint');
  const pfEl = document.getElementById('syncProfile');
  const userEl = document.getElementById('syncUsername');
  const pwdEl = document.getElementById('syncPassword');
  const autoEl = document.getElementById('syncAutoChk');
  const debEl = document.getElementById('syncDebounce');
  const loginBox = document.getElementById('syncLoginBox');
  const chgBtn = document.getElementById('syncChangePwdBtn');
  const logoutBtn = document.getElementById('syncLogoutBtn');
  const adminBox = document.getElementById('syncAdminBox');

  if (epEl) epEl.value = s.endpoint || '';
  if (pfEl) pfEl.value = s.profile || 's8-main';
  if (userEl && s.username) userEl.value = s.username;
  if (pwdEl) pwdEl.value = '';
  if (autoEl) autoEl.checked = s.auto_sync !== false;
  if (debEl) debEl.value = s.debounce_sec || 30;

  if (loginBox) loginBox.classList.toggle('hidden', !!s.logged_in);
  if (chgBtn) chgBtn.classList.toggle('hidden', !s.logged_in);
  if (logoutBtn) logoutBtn.classList.toggle('hidden', !s.logged_in);
  if (adminBox) adminBox.classList.toggle('hidden', !(s.logged_in && s.is_admin));

  const bar = document.getElementById('syncStatusBar');
  if (bar) {
    if (s.logged_in) {
      const roleBadge = s.is_admin ? ' <span class="badge warn">管理员</span>' : '';
      const lastSync = s.last_synced_at
        ? `最近同步：<strong>${escapeHtml(s.last_synced_at)}</strong> (${escapeHtml(s.last_reason || '同步')}${s.last_snap_id ? ' · ' + escapeHtml(s.last_snap_id) : ''})`
        : '尚未执行过云端备份';
      const errHtml = s.last_error ? ` <span class="badge err" title="${escapeHtml(s.last_error)}">上次异常: ${escapeHtml(s.last_error)}</span>` : '';
      bar.innerHTML = `<span class="badge ok">已登录</span>${roleBadge} <span>账号：<code>${escapeHtml(s.username)}</code></span> · <span>本机设备：<code>${escapeHtml(s.profile || 's8-main')}</code></span> · <span>${lastSync}</span>${errHtml}`;
    } else {
      bar.innerHTML = `<span class="badge warn">未登录</span> <span>请输入账号和密码登录，或点击右上角「注册新账号」开启云端同步</span>`;
    }
  }

  const sel = document.getElementById('syncBrowseProfile');
  if (sel && sel.options.length === 0) {
    const own = s.profile || 's8-main';
    sel.innerHTML = `<option value="${escapeHtml(own)}">${escapeHtml(own)} (本机)</option>`;
    syncState.browseProfile = own;
  }
  syncAllInputTitles();
}

async function saveSyncSettings() {
  try {
    const endpoint = document.getElementById('syncEndpoint').value.trim();
    const profile = document.getElementById('syncProfile').value.trim();
    const auto_sync = document.getElementById('syncAutoChk').checked;
    const debounce_sec = parseInt(document.getElementById('syncDebounce').value, 10) || 30;
    const res = await api('/api/sync/settings', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ endpoint, profile, auto_sync, debounce_sec })
    });
    syncState.settings = res.settings;
    syncState.browseProfile = res.settings.profile || 's8-main';
    renderSyncSettings();
    toast('云端地址与本机设备设置已保存');
    if (res.settings && res.settings.logged_in) {
      await loadCloudOverview();
    }
  } catch (e) { toast(e.message, true); }
}

async function loginCloudAccount() {
  try {
    const endpoint = document.getElementById('syncEndpoint').value.trim();
    const profile = document.getElementById('syncProfile').value.trim();
    const username = document.getElementById('syncUsername').value.trim();
    const password = document.getElementById('syncPassword').value;
    if (!username || !password) throw new Error('请输入账号和密码');
    const res = await withLoading('正在登录并校验云端账号...', () => api('/api/sync/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ endpoint, username, password, profile })
    }));
    syncState.settings = res.settings;
    renderSyncSettings();
    const cnt = (res.profiles || []).length;
    toast(`登录成功！欢迎 ${res.settings.username}，云端已有 ${cnt} 台设备备份`);
    await loadCloudOverview();
  } catch (e) { toast(e.message, true); }
}

function openRegisterModal() {
  document.getElementById('regUsername').value = '';
  document.getElementById('regPassword').value = '';
  document.getElementById('regPassword2').value = '';
  document.getElementById('regInviteCode').value = '';
  document.getElementById('registerModal').classList.remove('hidden');
}

async function submitRegisterAccount() {
  try {
    const endpoint = document.getElementById('syncEndpoint').value.trim();
    const profile = document.getElementById('syncProfile').value.trim();
    const username = document.getElementById('regUsername').value.trim();
    const password = document.getElementById('regPassword').value;
    const password2 = document.getElementById('regPassword2').value;
    const invite_code = document.getElementById('regInviteCode').value.trim();
    if (!username) throw new Error('请输入账号名');
    if (password.length < 6) throw new Error('密码长度至少 6 位');
    if (password !== password2) throw new Error('两次输入的密码不一致');
    if (!invite_code) throw new Error('请输入注册邀请码');

    const res = await withLoading('正在注册并登录新账号...', () => api('/api/sync/register', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ endpoint, username, password, invite_code, profile })
    }));
    syncState.settings = res.settings;
    closeModals();
    renderSyncSettings();
    toast(`注册并登录成功！账号 ${res.settings.username} 已就绪，现在可以点击「立即加密上传」备份配置`);
    await loadCloudOverview();
  } catch (e) { toast(e.message, true); }
}

async function logoutCloudAccount() {
  if (!confirm('确定退出当前云端账号？退出后本地网关配置不变，但会暂停云端自动同步。')) return;
  try {
    const res = await api('/api/sync/logout', { method: 'POST' });
    syncState.settings = res.settings;
    syncState.profiles = [];
    syncState.snapshots = [];
    renderSyncSettings();
    const tb = document.getElementById('syncSnapshotsBody');
    if (tb) tb.innerHTML = '<tr><td colspan="6" class="hint">已退出登录，请登录账号后查看历史备份</td></tr>';
    toast('已退出云端账号');
  } catch (e) { toast(e.message, true); }
}

function openChangePwdModal() {
  document.getElementById('chgOldPwd').value = '';
  document.getElementById('chgNewPwd').value = '';
  document.getElementById('chgNewPwd2').value = '';
  document.getElementById('changePwdModal').classList.remove('hidden');
}

async function submitChangePassword() {
  try {
    const old_password = document.getElementById('chgOldPwd').value;
    const new_password = document.getElementById('chgNewPwd').value;
    const new_password2 = document.getElementById('chgNewPwd2').value;
    if (!old_password) throw new Error('请输入当前旧密码');
    if (new_password.length < 6) throw new Error('新密码长度至少 6 位');
    if (new_password !== new_password2) throw new Error('两次输入的新密码不一致');

    const res = await withLoading('正在更新云端密码并用新密码重新加密上传...', () => api('/api/sync/change-password', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ old_password, new_password })
    }));
    syncState.settings = res.settings;
    closeModals();
    renderSyncSettings();
    toast('密码修改成功，已使用新密码重新加密并备份当前配置');
    await loadCloudOverview();
  } catch (e) { toast(e.message, true); }
}

async function testCloudSync() {
  try {
    const endpoint = document.getElementById('syncEndpoint').value.trim();
    const res = await withLoading('正在测试云端连通...', () => api('/api/sync/test', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ endpoint })
    }));
    const authMsg = res.auth_ok ? ` · 账号 ${res.username} 认证通过（${res.profile_count} 台设备）` : ' · 服务在线（当前未登录）';
    toast(`连接成功 (${res.latency_ms}ms)${authMsg}`);
  } catch (e) { toast(e.message, true); }
}

async function loadCloudOverview() {
  if (!syncState.settings || !syncState.settings.logged_in) {
    const tb = document.getElementById('syncSnapshotsBody');
    if (tb) tb.innerHTML = '<tr><td colspan="6" class="hint">请先登录云端账号以查看历史备份</td></tr>';
    return;
  }
  try {
    const own = (syncState.settings && syncState.settings.profile) || 's8-main';
    const profRes = await api('/api/sync/profiles');
    syncState.profiles = profRes.profiles || [];
    const sel = document.getElementById('syncBrowseProfile');
    const prev = sel ? (sel.value || syncState.browseProfile || own) : own;
    const seen = new Set();
    const opts = [];
    const addOpt = (p, label) => {
      if (!p || seen.has(p)) return;
      seen.add(p);
      opts.push(`<option value="${escapeHtml(p)}" ${p === prev ? 'selected' : ''}>${escapeHtml(label)}</option>`);
    };
    const ownInfo = syncState.profiles.find(x => x.profile === own);
    addOpt(own, `${own} (本机 · ${ownInfo ? ownInfo.count : 0}个版本)`);
    for (const p of syncState.profiles) {
      addOpt(p.profile, `${p.profile} (${p.count}个版本)`);
    }
    if (sel) sel.innerHTML = opts.join('');
    syncState.browseProfile = sel ? sel.value : own;
    // Refresh settings view in case admin role was updated on server
    await loadSyncSettings();
    await loadCloudSnapshots();
    if (syncState.settings && syncState.settings.is_admin) {
      await loadAdminPanel();
    }
  } catch (e) {
    const tb = document.getElementById('syncSnapshotsBody');
    if (tb) tb.innerHTML = `<tr><td colspan="6" class="hint">加载云端列表失败：${escapeHtml(e.message)}</td></tr>`;
  }
}

async function loadCloudSnapshots() {
  const sel = document.getElementById('syncBrowseProfile');
  const profile = (sel && sel.value) || (syncState.settings && syncState.settings.profile) || 's8-main';
  syncState.browseProfile = profile;
  const tb = document.getElementById('syncSnapshotsBody');
  try {
    const res = await api('/api/sync/snapshots?profile=' + encodeURIComponent(profile));
    syncState.snapshots = res.snapshots || [];
    if (!syncState.snapshots.length) {
      tb.innerHTML = `<tr><td colspan="6" class="hint">设备 <code>${escapeHtml(profile)}</code> 暂无云端快照，可点击上方「立即加密上传到云端」创建首个备份。</td></tr>`;
      return;
    }
    tb.innerHTML = syncState.snapshots.map((s, idx) => {
      const sum = s.summary || {};
      const sumText = `节点 ${sum.nodes || 0} · Xray ${sum.xray_nodes || 0} · 规则 ${sum.rules || 0} · 组 ${sum.groups || 0} · 设备 ${sum.devices || 0}`;
      const ts = s.created_at ? new Date(s.created_at).toLocaleString('zh-CN', { hour12: false }) : '-';
      const latestBadge = idx === 0 ? ' <span class="badge ok">最新</span>' : '';
      const modeBadge = s.auto ? '<span class="badge">自动</span>' : '<span class="badge warn">手动</span>';
      const shortHash = s.sha256 ? s.sha256.slice(0, 10) : '-';
      return `
      <tr>
        <td><code>${escapeHtml(s.id)}</code>${latestBadge}<span class="sub-meta">${escapeHtml(ts)}</span></td>
        <td>${modeBadge}</td>
        <td>${escapeHtml(s.note || '-')}</td>
        <td>${escapeHtml(sumText)}</td>
        <td>${fmtBytes(s.size || 0)}<span class="sub-meta"><code>${escapeHtml(shortHash)}</code></span></td>
        <td class="actions-nowrap">
          <button class="btn sm" onclick="restoreCloudSnapshot('${escapeHtml(s.id)}')">恢复此版本</button>
          <button class="btn danger sm" onclick="deleteCloudSnapshot('${escapeHtml(s.id)}')">删除</button>
        </td>
      </tr>`;
    }).join('');
  } catch (e) {
    tb.innerHTML = `<tr><td colspan="6" class="hint">读取快照失败：${escapeHtml(e.message)}</td></tr>`;
  }
}

async function uploadCloudSnapshot() {
  try {
    const note = document.getElementById('syncNoteInput').value.trim();
    const force = document.getElementById('syncForceChk').checked;
    const res = await withLoading('正在加密并上传配置到云端...', () => api('/api/sync/upload', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ note, force })
    }));
    syncState.settings = res.settings;
    renderSyncSettings();
    const r = res.result || {};
    if (r.skipped) {
      toast('配置内容与云端最新版完全一致，已跳过重复上传（可勾选「强制新建版本」强制写入）');
    } else {
      document.getElementById('syncNoteInput').value = '';
      toast(`已加密上传到 ${r.username || ''}/${r.profile}（快照 ${r.snapshot && r.snapshot.id ? r.snapshot.id : ''}，当前保留 ${r.total || '-'} 个版本）`);
    }
    await loadCloudOverview();
  } catch (e) { toast(e.message, true); }
}

async function restoreCloudSnapshot(snapId) {
  const profile = syncState.browseProfile || (syncState.settings && syncState.settings.profile) || 's8-main';
  const label = snapId === 'latest' ? `设备「${profile}」的最新版本` : `设备「${profile}」的快照 ${snapId}`;
  if (!confirm(`确定从云端拉取并恢复 ${label}？\n恢复前会自动备份当前配置，校验通过后重载 sing-box 与 xray。`)) return;
  try {
    const res = await withLoading(`正在从云端拉取、解密并校验恢复 ${label}...`, () => api('/api/sync/restore', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ profile, id: snapId })
    }));
    syncState.settings = res.settings;
    renderSyncSettings();
    const sum = res.summary || {};
    await refreshAll();
    toast(`恢复成功！已生效：节点 ${sum.nodes || 0} · 规则 ${sum.rules || 0} · 策略组 ${sum.groups || 0} · 设备 ${sum.devices || 0}`);
  } catch (e) { toast(e.message, true); }
}

async function deleteCloudSnapshot(snapId) {
  const profile = syncState.browseProfile || (syncState.settings && syncState.settings.profile) || 's8-main';
  if (!confirm(`确定从云端删除 ${profile}/${snapId}？此操作不可撤销。`)) return;
  try {
    await withLoading('正在删除云端快照...', () => api('/api/sync/delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ profile, id: snapId })
    }));
    toast(`已删除云端快照 ${snapId}`);
    await loadCloudOverview();
  } catch (e) { toast(e.message, true); }
}

function exportLocalBackup(encrypted) {
  const note = (document.getElementById('syncNoteInput') && document.getElementById('syncNoteInput').value.trim()) || '';
  const url = `/api/sync/export?encrypted=${encrypted ? '1' : '0'}${note ? '&note=' + encodeURIComponent(note) : ''}`;
  window.location.href = url;
}

function triggerLocalImport() {
  const inp = document.getElementById('localImportFile');
  if (inp) { inp.value = ''; inp.click(); }
}

async function onLocalImportFileChange(ev) {
  const file = ev.target && ev.target.files && ev.target.files[0];
  if (!file) return;
  if (!confirm(`确定从本地文件「${file.name}」恢复配置？\n系统会自动识别加密或明文格式，校验通过后生效。`)) return;
  try {
    const content = await file.text();
    const res = await withLoading('正在校验并恢复本地备份文件...', () => api('/api/sync/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content })
    }));
    syncState.settings = res.settings;
    renderSyncSettings();
    const sum = res.summary || {};
    await refreshAll();
    toast(`本地备份恢复成功！节点 ${sum.nodes || 0} · 规则 ${sum.rules || 0} · 策略组 ${sum.groups || 0}`);
  } catch (e) { toast(e.message, true); }
}

// ===== 管理员：邀请码与账号管理 =====
function formatInviteStatus(st) {
  if (st === 'active') return '<span class="badge ok">可用</span>';
  if (st === 'disabled') return '<span class="badge warn">已停用</span>';
  if (st === 'exhausted') return '<span class="badge">已用完</span>';
  if (st === 'expired') return '<span class="badge err">已过期</span>';
  return `<span class="badge">${escapeHtml(st || '-')}</span>`;
}

async function loadAdminPanel() {
  if (!syncState.settings || !syncState.settings.is_admin) return;
  try {
    const [invRes, usrRes] = await Promise.all([
      api('/api/sync/admin/invites'),
      api('/api/sync/admin/users')
    ]);
    renderAdminInvites(invRes.invites || []);
    renderAdminUsers(usrRes.users || []);
  } catch (e) {
    toast('加载管理员数据失败: ' + e.message, true);
  }
}

function renderAdminInvites(list) {
  const tb = document.getElementById('adminInvitesBody');
  if (!tb) return;
  if (!list.length) {
    tb.innerHTML = '<tr><td colspan="6" class="hint">暂无邀请码，点击上方「+ 生成邀请码」创建</td></tr>';
    return;
  }
  tb.innerHTML = list.map(inv => {
    const maxTxt = inv.max_uses > 0 ? inv.max_uses : '不限';
    const usedBy = (inv.used_by && inv.used_by.length) ? ` · ${inv.used_by.join(', ')}` : '';
    const expTxt = inv.expires_at ? new Date(inv.expires_at).toLocaleString('zh-CN', { hour12: false }) : '永不过期';
    const toggleLabel = inv.enabled ? '停用' : '启用';
    const toggleNext = inv.enabled ? 'false' : 'true';
    const safeCode = escapeHtml(inv.code);
    return `
    <tr>
      <td><code>${safeCode}</code> <button class="btn secondary sm" onclick="copyText('${safeCode}', '邀请码')">复制</button></td>
      <td>${formatInviteStatus(inv.status)}</td>
      <td>${inv.used_count || 0} / ${maxTxt}<span class="sub-meta">${escapeHtml(usedBy || '尚未使用')}</span></td>
      <td>${escapeHtml(expTxt)}</td>
      <td>${escapeHtml(inv.note || '-')}</td>
      <td class="actions-nowrap">
        <button class="btn secondary sm" onclick="toggleAdminInvite('${safeCode}', ${toggleNext})">${toggleLabel}</button>
        <button class="btn danger sm" onclick="deleteAdminInvite('${safeCode}')">删除</button>
      </td>
    </tr>`;
  }).join('');
}

function renderAdminUsers(list) {
  const tb = document.getElementById('adminUsersBody');
  if (!tb) return;
  if (!list.length) {
    tb.innerHTML = '<tr><td colspan="5" class="hint">暂无账号记录</td></tr>';
    return;
  }
  tb.innerHTML = list.map(u => {
    const roleBadge = u.role === 'admin' ? '<span class="badge warn">管理员</span>' : '<span class="badge">普通用户</span>';
    const ts = u.created_at ? new Date(u.created_at).toLocaleString('zh-CN', { hour12: false }) : '-';
    return `
    <tr>
      <td><code>${escapeHtml(u.username)}</code></td>
      <td>${roleBadge}</td>
      <td>${u.device_count || 0} 台</td>
      <td><code>${escapeHtml(u.invite_used || '-')}</code></td>
      <td>${escapeHtml(ts)}</td>
    </tr>`;
  }).join('');
}

async function createAdminInvite() {
  try {
    const code = document.getElementById('invCodeInput').value.trim();
    const note = document.getElementById('invNoteInput').value.trim();
    const max_uses = parseInt(document.getElementById('invMaxUses').value, 10);
    const expires_hours = parseInt(document.getElementById('invExpiresHours').value, 10) || 0;
    const res = await api('/api/sync/admin/invites', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code, note, max_uses: isNaN(max_uses) ? 1 : max_uses, expires_hours })
    });
    document.getElementById('invCodeInput').value = '';
    document.getElementById('invNoteInput').value = '';
    const created = res.invite && res.invite.code ? res.invite.code : '';
    if (created) {
      copyText(created, '新邀请码');
    } else {
      toast('邀请码已生成');
    }
    await loadAdminPanel();
  } catch (e) { toast(e.message, true); }
}

async function toggleAdminInvite(code, enabled) {
  try {
    await api('/api/sync/admin/invites/toggle', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code, enabled })
    });
    toast(`邀请码 ${code} 已${enabled ? '启用' : '停用'}`);
    await loadAdminPanel();
  } catch (e) { toast(e.message, true); }
}

async function deleteAdminInvite(code) {
  if (!confirm(`确定删除邀请码 ${code}？已用该码注册过的账号不受影响。`)) return;
  try {
    await api('/api/sync/admin/invites/delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code })
    });
    toast(`已删除邀请码 ${code}`);
    await loadAdminPanel();
  } catch (e) { toast(e.message, true); }
}

let lastUpdateInfo = null;

async function checkPanelUpdate() {
  const btn = document.getElementById('btnCheckUpdate');
  const hint = document.getElementById('updateStatusHint');
  const notesBox = document.getElementById('updateNotesBox');
  const btnPanel = document.getElementById('btnUpgradePanel');
  const btnFull = document.getElementById('btnUpgradeFull');
  if (btn) { btn.disabled = true; btn.textContent = '检查中...'; }
  try {
    const res = await api('/api/update/check');
    const u = res.update;
    lastUpdateInfo = u;
    const verBadge = document.getElementById('panelVerBadge');
    if (verBadge) verBadge.textContent = u.current_version || 'dev';
    const viaTxt = u.via ? `（经 ${u.via}）` : '';
    const pub = u.published_at ? u.published_at.replace('T', ' ').replace('Z', ' UTC') : '';
    if (u.has_update) {
      hint.innerHTML = `<span class="badge ok">发现新版本 ${escapeHtml(u.latest_version)}</span> 当前 <code>${escapeHtml(u.current_version)}</code> · 发布时间 ${escapeHtml(pub)} ${escapeHtml(viaTxt)} · <a href="${escapeHtml(u.release_url)}" target="_blank" rel="noopener">查看 Release</a>`;
      if (btnPanel && u.panel_asset) {
        btnPanel.textContent = `仅升级面板 (${(u.panel_asset.size / 1048576).toFixed(1)} MB)`;
        btnPanel.classList.remove('hidden');
      }
      if (btnFull && u.magisk_asset) {
        btnFull.textContent = `全量升级含内核 (${(u.magisk_asset.size / 1048576).toFixed(1)} MB)`;
        btnFull.classList.remove('hidden');
      }
      toast(`发现新版本 ${u.latest_version}`);
    } else {
      hint.innerHTML = `<span class="badge ok">已是最新</span> 当前版本 <code>${escapeHtml(u.current_version)}</code>，GitHub 最新 <code>${escapeHtml(u.latest_version)}</code> ${escapeHtml(viaTxt)}`;
      if (btnPanel && u.panel_asset) {
        btnPanel.textContent = `重装面板 (${u.latest_version})`;
        btnPanel.classList.remove('hidden');
      }
      if (btnFull && u.magisk_asset) {
        btnFull.textContent = `全量重装含内核 (${u.latest_version})`;
        btnFull.classList.remove('hidden');
      }
      toast('当前已是最新版本');
    }
    if (notesBox) {
      if (u.release_notes) {
        notesBox.textContent = u.release_notes;
        notesBox.classList.remove('hidden');
      } else {
        notesBox.classList.add('hidden');
      }
    }
  } catch (e) {
    toast('检查更新失败: ' + e.message, true);
    if (hint) hint.textContent = '检查更新失败: ' + e.message;
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = '检查更新'; }
  }
}

async function applyPanelUpdate(mode) {
  const label = mode === 'full' ? '全量升级（s8-panel + sing-box + xray + service.sh，期间短暂断网约 8~12 秒）' : '仅升级面板（约 3~5 秒热重启，期间不断网）';
  const targetVer = (lastUpdateInfo && lastUpdateInfo.latest_version) ? lastUpdateInfo.latest_version : '最新版本';
  if (!confirm(`确认执行 ${label} 至 ${targetVer}？\n\n升级前会自动校验 SHA-256 与配置兼容性，所有节点与规则均完整保留。`)) {
    return;
  }
  const btnCheck = document.getElementById('btnCheckUpdate');
  const btnPanel = document.getElementById('btnUpgradePanel');
  const btnFull = document.getElementById('btnUpgradeFull');
  const hint = document.getElementById('updateStatusHint');
  [btnCheck, btnPanel, btnFull].forEach(b => { if (b) b.disabled = true; });
  if (hint) hint.innerHTML = `<span class="badge warn">正在下载并校验 ${escapeHtml(targetVer)}...</span> 请勿关闭页面（${mode === 'full' ? '约 15~45 秒' : '约 5~15 秒'}）`;
  try {
    const res = await api('/api/update/apply', {
      method: 'POST',
      body: JSON.stringify({ mode })
    });
    const r = res.result || {};
    toast(r.message || '升级包校验并写入成功，正在重启...');
    if (hint) hint.innerHTML = `<span class="badge ok">${escapeHtml(r.message || '正在重启新版本...')}</span> 正在等待面板恢复...`;
    waitForPanelReconnect(r.to_version || targetVer);
  } catch (e) {
    toast('升级失败: ' + e.message, true);
    if (hint) hint.innerHTML = `<span class="badge err">升级失败</span> ${escapeHtml(e.message)}`;
    [btnCheck, btnPanel, btnFull].forEach(b => { if (b) b.disabled = false; });
  }
}

function waitForPanelReconnect(expectVer) {
  let tries = 0;
  const timer = setInterval(async () => {
    tries++;
    try {
      const r = await fetch('/api/status', { cache: 'no-store' });
      if (r.ok) {
        const d = await r.json();
        if (d && d.ok && (tries >= 3 || d.panel_version === expectVer)) {
          clearInterval(timer);
          toast(`升级完成！当前运行版本: ${d.panel_version || expectVer}`);
          setTimeout(() => location.reload(), 600);
        }
      }
    } catch (_) {}
    if (tries >= 35) {
      clearInterval(timer);
      location.reload();
    }
  }, 1500);
}

refreshAll();
