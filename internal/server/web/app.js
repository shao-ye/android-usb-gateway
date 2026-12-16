let state = { status: null, outbounds: [], rules: [], groups: [], subscriptions: [], finalOutbound: '', ports: {}, xrayNodes: {}, testResults: {}, connByIP: {}, localConnCount: 0, hotspotConnCount: 0, hotspotExpanded: localStorage.getItem('s8_hotspot_expanded') === '1', overviewAutoRefresh: localStorage.getItem('s8_overview_auto_refresh') !== '0', groupsAutoRefresh: localStorage.getItem('s8_groups_auto_refresh') !== '0', subExpanded: JSON.parse(localStorage.getItem('s8_sub_expanded') || '{}'), grpExpanded: JSON.parse(localStorage.getItem('s8_grp_expanded') || '{}') };
let editingReplace = false;
let editingOldTag = '';
let editingGroupOldTag = '';
let editingSubId = '';
const subTestState = {};
const groupGeoProgress = {};
const OVERVIEW_LIVE_INTERVAL_MS = 3000;
let overviewLiveTimer = null;
let overviewLiveInFlight = false;
let groupsLiveInFlight = false;
let pendingDevicesRebuild = false;

document.querySelectorAll('#tabs .tab').forEach(btn => {
  btn.addEventListener('click', () => {
    document.querySelectorAll('#tabs .tab').forEach(b => b.classList.remove('active'));
    document.querySelectorAll('.panel').forEach(p => p.classList.add('hidden'));
    btn.classList.add('active');
    document.getElementById('tab-' + btn.dataset.tab).classList.remove('hidden');
    if (btn.dataset.tab === 'overview' && state.overviewAutoRefresh) { refreshOverviewLive(); }
    if (btn.dataset.tab === 'groups') { loadGroups(); }
    if (btn.dataset.tab === 'sync') { loadSyncTab(); }
    if (btn.dataset.tab === 'live') { loadClashConnections(); loadLogs(); loadLoggingSettings(); }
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
  if (textEl) textEl.textContent = msg || t('common.processing');
  if (overlay) overlay.classList.remove('hidden');
  try {
    return await fn();
  } finally {
    if (overlay) overlay.classList.add('hidden');
  }
}

async function api(url, opts) {
  const res = await fetch(url, opts);
  const data = await res.json().catch(() => ({ ok: false, error: t('common.invalid_json') }));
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
    toast(t('common.copied', { label: label ? ' ' + label : '', text }));
  } catch (e) {
    toast(t('common.copy_failed', { text }), true);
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

function outboundSortRank(o) {
  if (!o) return 9;
  if (o.tag === 'direct') return 0;
  if (o.tag === 'cellular-direct') return 1;
  if (o.type === 'selector' || o.type === 'urltest') return 2;
  return 3;
}

function sortedOutbounds() {
  return (state.outbounds || [])
    .map((o, idx) => ({ o, idx }))
    .sort((a, b) => (outboundSortRank(a.o) - outboundSortRank(b.o)) || (a.idx - b.idx))
    .map(it => it.o);
}

function outboundOptions(selected) {
  return sortedOutbounds().map(o => {
    const label = o.tag === 'cellular-direct' ? t('common.cellular_direct') : (o.type === 'selector' ? t('common.proxy_group') : o.type);
    return `<option value="${escapeHtml(o.tag)}" ${o.tag === selected ? 'selected' : ''}>${escapeHtml(o.tag)} (${escapeHtml(label)})</option>`;
  }).join('');
}

function updateConnCountsFromClash(clash) {
  const counts = {};
  let localCount = 0;
  let hotspotCount = 0;
  const conns = (clash && clash.connections) ? clash.connections : [];
  for (const c of conns) {
    const m = (c && c.metadata) ? c.metadata : {};
    if (m.inboundName === 's8-local-tproxy') {
      localCount++;
      continue;
    }
    if (m.inboundName === 's8-hotspot-tproxy') {
      hotspotCount++;
    }
    if (m.sourceIP) counts[m.sourceIP] = (counts[m.sourceIP] || 0) + 1;
  }
  state.connByIP = counts;
  state.localConnCount = localCount;
  state.hotspotConnCount = hotspotCount;
}

function renderOverviewAutoRefreshBtn() {
  const btn = document.getElementById('btnOverviewAutoRefresh');
  const lbl = document.getElementById('overviewAutoRefreshLabel');
  if (!btn || !lbl) return;
  const on = !!state.overviewAutoRefresh;
  btn.classList.toggle('on', on);
  btn.title = t('ov.auto_refresh_title');
  lbl.textContent = on ? t('ov.auto_refresh_on') : t('ov.auto_refresh_off');
}

function toggleOverviewAutoRefresh() {
  state.overviewAutoRefresh = !state.overviewAutoRefresh;
  try { localStorage.setItem('s8_overview_auto_refresh', state.overviewAutoRefresh ? '1' : '0'); } catch (_) {}
  renderOverviewAutoRefreshBtn();
  if (state.overviewAutoRefresh) {
    refreshOverviewLive();
  }
}

function isOverviewLiveActive() {
  if (!state.overviewAutoRefresh || document.hidden) return false;
  const ovTab = document.getElementById('tab-overview');
  if (!ovTab || ovTab.classList.contains('hidden')) return false;
  const overlay = document.getElementById('loadingOverlay');
  if (overlay && !overlay.classList.contains('hidden')) return false;
  return true;
}

async function refreshOverviewLive() {
  if (overviewLiveInFlight || !state.status) return;
  if (document.hidden) return;
  const ovTab = document.getElementById('tab-overview');
  if (!ovTab || ovTab.classList.contains('hidden')) return;
  const overlay = document.getElementById('loadingOverlay');
  if (overlay && !overlay.classList.contains('hidden')) return;
  overviewLiveInFlight = true;
  try {
    const [st, clash] = await Promise.all([
      api('/api/status'),
      fetch('/api/clash/connections', { cache: 'no-store' }).then(r => r.ok ? r.json() : null).catch(() => null)
    ]);
    state.status = st;
    updateConnCountsFromClash(clash);
    renderStatus({ live: true });
    renderDevices({ live: true });
  } catch (e) {
    const dot = document.getElementById('healthDot');
    if (dot) dot.className = 'dot err';
  } finally {
    overviewLiveInFlight = false;
  }
}

function renderGroupsAutoRefreshBtn() {
  const btn = document.getElementById('btnGroupsAutoRefresh');
  const lbl = document.getElementById('groupsAutoRefreshLabel');
  if (!btn || !lbl) return;
  const on = !!state.groupsAutoRefresh;
  btn.classList.toggle('on', on);
  btn.title = t('grp.auto_refresh_title');
  lbl.textContent = on ? t('ov.auto_refresh_on') : t('ov.auto_refresh_off');
}

function toggleGroupsAutoRefresh() {
  state.groupsAutoRefresh = !state.groupsAutoRefresh;
  try { localStorage.setItem('s8_groups_auto_refresh', state.groupsAutoRefresh ? '1' : '0'); } catch (_) {}
  renderGroupsAutoRefreshBtn();
  if (state.groupsAutoRefresh) {
    refreshGroupsLive();
  }
}

function isGroupsLiveActive() {
  if (!state.groupsAutoRefresh || document.hidden) return false;
  const grpTab = document.getElementById('tab-groups');
  if (!grpTab || grpTab.classList.contains('hidden')) return false;
  const overlay = document.getElementById('loadingOverlay');
  if (overlay && !overlay.classList.contains('hidden')) return false;
  const modal = document.getElementById('groupModal');
  if (modal && !modal.classList.contains('hidden')) return false;
  return true;
}

async function refreshGroupsLive() {
  if (groupsLiveInFlight || !isGroupsLiveActive()) return;
  groupsLiveInFlight = true;
  try {
    const res = await fetch('/api/groups', { cache: 'no-store' }).then(r => r.ok ? r.json() : null);
    if (res && res.ok !== false && Array.isArray(res.groups)) {
      state.groups = res.groups;
      renderGroups({ live: true });
    }
  } catch (_) {
    // Silent retry on next 3s tick
  } finally {
    groupsLiveInFlight = false;
  }
}

function startOverviewAutoRefresh() {
  if (overviewLiveTimer) clearInterval(overviewLiveTimer);
  overviewLiveTimer = setInterval(() => {
    if (isOverviewLiveActive()) {
      refreshOverviewLive();
    } else if (isGroupsLiveActive()) {
      refreshGroupsLive();
    }
  }, OVERVIEW_LIVE_INTERVAL_MS);
}

document.addEventListener('visibilitychange', () => {
  if (!document.hidden) {
    if (isOverviewLiveActive()) {
      refreshOverviewLive();
    } else if (isGroupsLiveActive()) {
      refreshGroupsLive();
    }
  }
});

async function refreshAll() {
  try {
    const [st, cfg, clash, grpRes] = await Promise.all([
      api('/api/status'),
      api('/api/config'),
      fetch('/api/clash/connections', { cache: 'no-store' }).then(r => r.ok ? r.json() : null).catch(() => null),
      fetch('/api/groups').then(r => r.ok ? r.json() : null).catch(() => null)
    ]);
    state.status = st;
    state.outbounds = cfg.outbounds || [];
    state.rules = cfg.rules || [];
    state.groups = (grpRes && grpRes.groups) ? grpRes.groups : [];
    state.finalOutbound = cfg.final_outbound || '';
    state.ports = cfg.ports || {};
    state.xrayNodes = cfg.xray_nodes || {};
    state.subscriptions = cfg.subscriptions || [];
    state.testResults = cfg.test_results || {};
    updateConnCountsFromClash(clash);
    pendingDevicesRebuild = false;
    renderStatus();
    renderDevices({ live: false });
    renderSubscriptions();
    renderNodes();
    renderGroups();
    renderRules();
    syncAllInputTitles();
  } catch (e) {
    document.getElementById('healthDot').className = 'dot err';
    document.getElementById('subStatus').textContent = t('common.conn_failed', { msg: e.message });
    toast(e.message, true);
  }
}

function renderStatus(opts = {}) {
  const s = state.status;
  if (!s) return;
  const dot = document.getElementById('healthDot');
  dot.className = 'dot ' + (s.sing_box_running ? 'ok' : 'err');
  const portInfo = s.port_count > 0 ? t('ov.sub_port', { n: s.port_count }) : '';
  const grpInfo = s.group_count > 0 ? t('ov.sub_grp', { n: s.group_count }) : '';
  const xrayInfo = s.xray_count > 0 ? t('ov.sub_xray', { st: s.xray_running ? t('ov.xray_running') : t('ov.xray_stopped'), n: s.xray_count }) : '';
  const wlanIPOnly = s.wlan_ip_only || (s.wlan_ip ? String(s.wlan_ip).split('/')[0] : '');
  const wlanInfo = wlanIPOnly ? t('ov.sub_wlan', { ip: wlanIPOnly }) : '';
  document.getElementById('subStatus').textContent = t('ov.sub_status', {
    nodes: s.node_count,
    grp: grpInfo,
    rules: s.rule_count,
    port: portInfo,
    xray: xrayInfo,
    wlan: wlanInfo,
    pid: s.sing_box_pid || '-'
  });
  document.getElementById('stSingBox').innerHTML = (s.sing_box_running ? `<span class="badge ok">sing-box (PID ${s.sing_box_pid})</span>` : `<span class="badge err">${escapeHtml(t('ov.singbox_stopped'))}</span>`) +
    (s.xray_count > 0 ? ` <span class="badge ${s.xray_running ? 'ok' : 'err'}">xray ${s.xray_running ? 'PID ' + s.xray_pid : escapeHtml(t('ov.xray_stopped'))}</span>` : '');
  document.getElementById('stRndis').textContent = s.rndis_ip || '-';
  const wlanEl = document.getElementById('stWlan');
  const curLang = I18N.getLang();
  if (!opts.live || wlanEl.dataset.wlanIp !== wlanIPOnly || wlanEl.dataset.lang !== curLang) {
    wlanEl.dataset.wlanIp = wlanIPOnly;
    wlanEl.dataset.lang = curLang;
    if (wlanIPOnly) {
      const safeIP = escapeHtml(wlanIPOnly);
      wlanEl.innerHTML = `<div class="ip-row"><span class="ip-highlight">${safeIP}</span><button type="button" class="btn secondary sm" onclick="copyText('${safeIP}', t('ov.wlan_label'))">${escapeHtml(t('ov.copy_ip'))}</button></div>` +
        `<span class="sub-meta" title="${escapeHtml(t('ov.wlan_forward_title'))}">${escapeHtml(t('ov.wlan_forward', { ip: safeIP }))}</span>`;
    } else {
      wlanEl.innerHTML = `<span class="badge warn">${escapeHtml(t('ov.wlan_disconnected'))}</span>`;
    }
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
      const protBadge = b.store_mode ? `<span class="badge ok">${escapeHtml(t('ov.bat_protect_on'))}</span>` : `<span class="badge warn">${escapeHtml(t('ov.bat_protect_off'))}</span>`;
      const healthStr = b.health_pct ? t('ov.bat_health', { pct: b.health_pct }) : '';
      const batStatus = formatBatteryStatus(b.status);
      bEl.innerHTML = `<span class="badge ${capCls}">${b.capacity}% · ${b.temp_c.toFixed(1)}℃</span> ${protBadge}<span class="sub-meta">${escapeHtml(batStatus)} · ${ma} · ${b.voltage_mv}mV${escapeHtml(healthStr)}</span>`;
    }
  }
  renderCellular(opts);
}

function renderCellular(opts = {}) {
  const s = state.status;
  if (!s) return;
  const ci = s.cellular || {};
  const cc = s.cellular_config || {};
  const enabled = !!cc.enabled;
  const lockWiFi = cc.enabled ? !!cc.lock_host_to_wifi : true;
  const port = s.cellular_port || state.ports['cellular-direct'] || 0;

  const badge = document.getElementById('cellStatusBadge');
  const chk = document.getElementById('cellLockWifiChk');
  const btnToggle = document.getElementById('btnCellToggle');
  const btnReconn = document.getElementById('btnCellReconnect');
  const btnPort = document.getElementById('btnCellPort');
  const btnCopy = document.getElementById('btnCellCopyPort');
  const hint = document.getElementById('cellInfoHint');
  if (!badge || !btnToggle) return;

  if (chk && (!opts.live || enabled) && document.activeElement !== chk) {
    chk.checked = lockWiFi;
  }
  if (enabled) {
    if (ci.active) {
      badge.className = 'badge ok';
      const op = ci.operator ? `${ci.operator} · ` : '';
      badge.textContent = `${op}${ci.iface} (${ci.ip})`;
    } else {
      badge.className = 'badge warn';
      badge.textContent = t('cell.waiting');
    }
    btnToggle.className = 'btn danger sm';
    btnToggle.textContent = t('cell.disable');
    if (btnReconn) btnReconn.classList.remove('hidden');
    if (port > 0) {
      if (btnPort) btnPort.classList.add('hidden');
      if (btnCopy) {
        btnCopy.classList.remove('hidden');
        btnCopy.textContent = t('cell.copy_port', { port });
      }
    } else {
      if (btnPort) btnPort.classList.remove('hidden');
      if (btnCopy) btnCopy.classList.add('hidden');
    }
    if (hint) {
      const lockText = lockWiFi ? t('cell.lock_on_desc') : t('cell.lock_off_desc');
      const portText = port > 0 ? t('cell.port_ready', { addr: `192.168.42.129:${port}` }) : t('cell.port_unset');
      hint.innerHTML = `${lockText} · ${portText}`;
    }
  } else {
    badge.className = ci.active ? 'badge info' : 'badge';
    badge.textContent = ci.active ? `${ci.iface} (${ci.ip})` : t('cell.off');
    btnToggle.className = 'btn sm';
    btnToggle.textContent = t('cell.enable');
    if (btnReconn) btnReconn.classList.add('hidden');
    if (btnPort) btnPort.classList.add('hidden');
    if (btnCopy) btnCopy.classList.add('hidden');
    if (hint) hint.innerHTML = t('cell.hint_off');
  }
}

async function toggleCellular() {
  try {
    const cc = (state.status && state.status.cellular_config) || {};
    const nextEnabled = !cc.enabled;
    const chk = document.getElementById('cellLockWifiChk');
    const lockWiFi = chk ? chk.checked : true;
    await withLoading(nextEnabled ? t('cell.toast_enabling') : t('cell.toast_disabling'), async () => {
      await api('/api/cellular/config', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled: nextEnabled, lock_host_to_wifi: lockWiFi })
      });
      await refreshAll();
    });
    toast(nextEnabled ? t('cell.toast_enabled') : t('cell.toast_disabled'));
  } catch (e) { toast(e.message, true); }
}

async function onCellularLockChange() {
  const cc = (state.status && state.status.cellular_config) || {};
  if (!cc.enabled) return;
  try {
    const lockWiFi = document.getElementById('cellLockWifiChk').checked;
    await withLoading(t('cell.toast_updating'), async () => {
      await api('/api/cellular/config', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled: true, lock_host_to_wifi: lockWiFi })
      });
      await refreshAll();
    });
    toast(lockWiFi ? t('cell.toast_lock_on') : t('cell.toast_lock_off'));
  } catch (e) { toast(e.message, true); }
}

async function reconnectCellular() {
  try {
    const res = await withLoading(t('cell.toast_reconnecting'), async () => {
      const r = await api('/api/cellular/reconnect', { method: 'POST' });
      await refreshAll();
      return r;
    });
    const ip = (res && res.cellular && res.cellular.ip) ? res.cellular.ip : '-';
    toast(t('cell.toast_reconnected', { ip }));
  } catch (e) { toast(e.message, true); }
}

async function assignCellularPort() {
  try {
    const res = await withLoading(t('nodes.port_auto_loading', { tag: 'cellular-direct' }), async () => {
      const r = await api('/api/nodes/port', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ tag: 'cellular-direct', auto: true })
      });
      await refreshAll();
      return r;
    });
    toast(t('nodes.port_auto_ok', { tag: 'cellular-direct', port: res.port || '' }));
  } catch (e) { toast(e.message, true); }
}

function copyCellularPort() {
  const port = (state.status && state.status.cellular_port) || state.ports['cellular-direct'] || 0;
  if (port > 0) copyAddr(`192.168.42.129:${port}`);
}

function formatBatteryStatus(st) {
  const map = {
    'Charging': t('ov.bat_charging'),
    'Discharging': t('ov.bat_discharging'),
    'Full': t('ov.bat_full'),
    'Not charging': t('ov.bat_not_charging'),
    'Unknown': t('ov.bat_unknown')
  };
  return map[st] || (st ? st : t('ov.bat_unknown'));
}

function formatDevState(st) {
  if (st === 'REACHABLE' || st === 'DELAY' || st === 'PROBE') return `<span class="badge ok">${escapeHtml(t('ov.st_online'))}</span>`;
  if (st === 'STALE' || st === 'ARP' || st === 'DHCP') return `<span class="badge warn">${escapeHtml(t('ov.st_idle'))}</span>`;
  if (st === 'CONFIGURED') return `<span class="badge">${escapeHtml(t('ov.st_configured'))}</span>`;
  if (st === 'PERMANENT' || st === 'NOARP') return `<span class="badge ok">${escapeHtml(t('ov.st_static'))}</span>`;
  if (st === 'FAILED' || st === 'INCOMPLETE') return `<span class="badge err">${escapeHtml(t('ov.st_failed'))}</span>`;
  return `<span class="badge" title="${escapeHtml(st || '')}">${escapeHtml(t('ov.st_offline'))}</span>`;
}

function syncLiveSelectValue(sel, newServerOb, onChangeFn) {
  if (!sel) return;
  const prevServerOb = sel.dataset.serverOb || '';
  const wasDirty = prevServerOb !== '' && sel.value !== prevServerOb;
  sel.dataset.serverOb = newServerOb;
  if (!wasDirty && document.activeElement !== sel && sel.value !== newServerOb) {
    sel.value = newServerOb;
    syncElementTitle(sel);
  }
  if (typeof onChangeFn === 'function') {
    onChangeFn(newServerOb);
  }
}

function patchDevicesInPlace(tb, ctx) {
  const { st, localOb, localStateHtml, localCurrentHtml, hsSubLeft, hsStateHtml, hsCurrentHtml, hsToggleText, hotspotDevs, usbDevs, hsOb } = ctx;
  const localRowEl = tb.querySelector('tr[data-row-id="local"]');
  if (localRowEl) {
    const stCell = localRowEl.querySelector('[data-slot="state"]');
    if (stCell) stCell.innerHTML = localStateHtml;
    const curCell = localRowEl.querySelector('[data-slot="current"]');
    if (curCell) curCell.innerHTML = localCurrentHtml;
    syncLiveSelectValue(document.getElementById('local-ob-sel'), localOb, onLocalSelectChange);
  }
  const hsRowEl = tb.querySelector('tr[data-row-id="hotspot"]');
  if (hsRowEl) {
    const toggleBtn = hsRowEl.querySelector('[data-slot="hs-toggle"]');
    if (toggleBtn && hsToggleText) toggleBtn.textContent = hsToggleText;
    const subEl = hsRowEl.querySelector('[data-slot="hs-sub"]');
    if (subEl) subEl.textContent = hsSubLeft;
    const stCell = hsRowEl.querySelector('[data-slot="state"]');
    if (stCell) stCell.innerHTML = hsStateHtml;
    const curCell = hsRowEl.querySelector('[data-slot="current"]');
    if (curCell) curCell.innerHTML = hsCurrentHtml;
    syncLiveSelectValue(document.getElementById('hotspot-ob-sel'), hsOb, onHotspotSelectChange);
  }
  const patchDev = (d, rowKey) => {
    const rowEl = tb.querySelector(`tr[data-row-id="dev:${CSS.escape(d.ip)}"]`);
    if (!rowEl) return;
    const cnt = state.connByIP[d.ip] || 0;
    const isDirect = d.outbound === 'direct';
    const obBadge = isDirect ? `<span class="badge warn">${escapeHtml(t('common.direct_badge'))}</span>` : `<span class="badge ok">● ${escapeHtml(d.outbound)}</span>`;
    const connMeta = cnt > 0 ? `<span class="sub-meta">${escapeHtml(t('ov.dev_conns', { n: cnt }))}</span>` : `<span class="sub-meta">${escapeHtml(t('ov.dev_no_conns'))}</span>`;
    const stCell = rowEl.querySelector('[data-slot="state"]');
    if (stCell) stCell.innerHTML = `${formatDevState(d.state)}<span class="sub-meta">${escapeHtml(d.mac || '-')}</span>`;
    const curCell = rowEl.querySelector('[data-slot="current"]');
    if (curCell) curCell.innerHTML = `${obBadge}${connMeta}`;
    const devLabel = d.alias || d.hostname || '';
    const inp = rowEl.querySelector('input[data-alias-ip]');
    if (inp) {
      const prevServerAlias = inp.dataset.serverAlias || '';
      const aliasDirty = inp.value !== prevServerAlias;
      inp.dataset.serverAlias = devLabel;
      if (!aliasDirty && document.activeElement !== inp && inp.value !== devLabel) {
        inp.value = devLabel;
        syncElementTitle(inp);
      }
    }
    const sel = rowEl.querySelector('select[data-ob-ip]');
    if (sel) {
      const rk = sel.dataset.rowKey || rowKey;
      syncLiveSelectValue(sel, d.outbound, (ob) => onDevSelectChange(ob, rk));
    }
  };
  hotspotDevs.forEach((d, i) => patchDev(d, 'hs-' + i));
  usbDevs.forEach((d, i) => patchDev(d, 'usb-' + i));
}

function captureDirtyDeviceEdits(tb) {
  const dirty = {};
  if (!tb) return dirty;
  const localSel = tb.querySelector('#local-ob-sel');
  if (localSel && localSel.dataset.serverOb && localSel.value !== localSel.dataset.serverOb) {
    dirty.local = { ob: localSel.value };
  }
  const hsSel = tb.querySelector('#hotspot-ob-sel');
  if (hsSel && hsSel.dataset.serverOb && hsSel.value !== hsSel.dataset.serverOb) {
    dirty.hotspot = { ob: hsSel.value };
  }
  tb.querySelectorAll('tr[data-row-id^="dev:"]').forEach(tr => {
    const id = tr.dataset.rowId;
    const rec = {};
    const inp = tr.querySelector('input[data-alias-ip]');
    if (inp && inp.value !== (inp.dataset.serverAlias || '')) {
      rec.alias = inp.value;
    }
    const sel = tr.querySelector('select[data-ob-ip]');
    if (sel && sel.dataset.serverOb && sel.value !== sel.dataset.serverOb) {
      rec.ob = sel.value;
    }
    if (rec.alias !== undefined || rec.ob !== undefined) {
      dirty[id] = rec;
    }
  });
  return dirty;
}

function restoreDirtyDeviceEdits(tb, dirty) {
  if (!tb || !dirty) return;
  if (dirty.local && dirty.local.ob) {
    const sel = tb.querySelector('#local-ob-sel');
    if (sel) {
      sel.value = dirty.local.ob;
      onLocalSelectChange(sel.dataset.serverOb || '');
      syncElementTitle(sel);
    }
  }
  if (dirty.hotspot && dirty.hotspot.ob) {
    const sel = tb.querySelector('#hotspot-ob-sel');
    if (sel) {
      sel.value = dirty.hotspot.ob;
      onHotspotSelectChange(sel.dataset.serverOb || '');
      syncElementTitle(sel);
    }
  }
  tb.querySelectorAll('tr[data-row-id^="dev:"]').forEach(tr => {
    const rec = dirty[tr.dataset.rowId];
    if (!rec) return;
    if (rec.alias !== undefined) {
      const inp = tr.querySelector('input[data-alias-ip]');
      if (inp) {
        inp.value = rec.alias;
        syncElementTitle(inp);
      }
    }
    if (rec.ob !== undefined) {
      const sel = tr.querySelector('select[data-ob-ip]');
      if (sel) {
        sel.value = rec.ob;
        onDevSelectChange(sel.dataset.serverOb || '', sel.dataset.rowKey || '');
        syncElementTitle(sel);
      }
    }
  });
}

function renderDevices(opts = {}) {
  const tb = document.getElementById('devicesBody');
  if (!tb) return;
  const st = state.status || {};
  const devs = st.devices || [];
  const localOb = st.local_outbound || 'direct';
  const localDirect = localOb === 'direct';
  const localBadge = localDirect ? `<span class="badge warn">${escapeHtml(t('common.direct_badge'))}</span>` : `<span class="badge ok">● ${escapeHtml(localOb)}</span>`;
  const localConnMeta = state.localConnCount > 0 ? `<span class="sub-meta">${escapeHtml(t('ov.dev_conns', { n: state.localConnCount }))}</span>` : `<span class="sub-meta">${escapeHtml(t('ov.dev_no_conns'))}</span>`;
  const localStateHtml = `${st.sing_box_running ? `<span class="badge ok">${escapeHtml(t('ov.local_guard'))}</span>` : `<span class="badge err">${escapeHtml(t('ov.local_stopped'))}</span>`}<span class="sub-meta">${escapeHtml(st.wlan_ip || t('ov.local_net_fallback'))}</span>`;
  const localCurrentHtml = `${localBadge}${localConnMeta}`;

  const blockedList = st.blocked_macs || [];
  const blockedSet = new Set(blockedList.map(b => String(b.mac || '').toLowerCase()));
  const usbDevs = devs.filter(d => d.source !== 'hotspot');
  const hotspotDevs = devs.filter(d => d.source === 'hotspot' && !blockedSet.has(String(d.mac || '').toLowerCase()));
  const hs = st.hotspot || {};
  const hsOb = st.hotspot_outbound || st.final_outbound || 'direct';
  const hsDirect = hsOb === 'direct';
  const hsBadge = hsDirect ? `<span class="badge warn">${escapeHtml(t('common.direct_badge'))}</span>` : `<span class="badge ok">● ${escapeHtml(hsOb)}</span>`;
  let hsConnTotal = state.hotspotConnCount;
  const hsDevConnSum = hotspotDevs.reduce((acc, d) => acc + (state.connByIP[d.ip] || 0), 0);
  if (hsDevConnSum > hsConnTotal) hsConnTotal = hsDevConnSum;
  const hsConnMeta = hsConnTotal > 0 ? `<span class="sub-meta">${escapeHtml(t('ov.dev_conns', { n: hsConnTotal }))}</span>` : `<span class="sub-meta">${escapeHtml(t('ov.dev_no_conns'))}</span>`;
  const hsCurrentHtml = `${hsBadge}${hsConnMeta}`;
  const hsSubLeft = hs.active
    ? `${hs.ssid ? hs.ssid + ' · ' : ''}${hs.iface || 'swlan0'} (${hs.subnet || hs.ip || ''})`
    : (hs.ssid ? `${hs.ssid} · ${t('ov.hotspot_sub_idle')}` : t('ov.hotspot_sub_idle'));
  const hsPowerBtn = hs.active
    ? `<button type="button" class="btn danger sm" onclick="toggleHotspotPower(false)">${escapeHtml(t('ov.hotspot_turn_off'))}</button>`
    : `<button type="button" class="btn sm" onclick="toggleHotspotPower(true)">${escapeHtml(t('ov.hotspot_turn_on'))}</button>`;
  const hsStateHtml = hs.active
    ? `<span class="badge ok">${escapeHtml(t('ov.hotspot_on'))}</span><span class="sub-meta">${escapeHtml(hs.ip || hs.iface || '')}</span>`
    : `<span class="badge">${escapeHtml(t('ov.hotspot_off'))}</span><span class="sub-meta">${escapeHtml(t('ov.hotspot_off_tip'))}</span>`;
  const hsHasChildren = hotspotDevs.length > 0 || blockedList.length > 0;
  const hsArrow = state.hotspotExpanded ? '▾' : '▸';
  const hsCountLabel = blockedList.length > 0
    ? t('ov.hotspot_clients_blocked', { n: hotspotDevs.length, b: blockedList.length })
    : t('ov.hotspot_clients', { n: hotspotDevs.length });
  const hsToggleText = `${hsArrow} ${hsCountLabel}`;

  const dedicatedIPs = new Set();
  for (const r of (state.rules || [])) {
    if (Array.isArray(r.source_ip_cidr) && r.source_ip_cidr.length === 1 && (!r.ip_cidr || !r.ip_cidr.length) && (!r.domain_suffix || !r.domain_suffix.length) && (!r.rule_set || !r.rule_set.length)) {
      const c = String(r.source_ip_cidr[0] || '');
      if (c.endsWith('/32')) dedicatedIPs.add(c.slice(0, -3));
    }
  }

  const devStructPart = (d, isHS) => {
    const isOfflineCfg = d.state === 'CONFIGURED' || d.state === 'FAILED' || d.state === 'INCOMPLETE';
    const canDelete = isOfflineCfg || dedicatedIPs.has(d.ip);
    const hasKick = isHS && !!d.mac;
    return `${d.ip}:${isOfflineCfg ? 1 : 0}:${canDelete ? 1 : 0}:${hasKick ? d.mac : ''}`;
  };
  const structSig = [
    hs.active ? '1' : '0',
    state.hotspotExpanded ? '1' : '0',
    hsHasChildren ? '1' : '0',
    hotspotDevs.map(d => devStructPart(d, true)).join(','),
    blockedList.map(b => `${b.mac}:${b.last_ip || ''}`).join(','),
    usbDevs.map(d => devStructPart(d, false)).join(',')
  ].join('|');
  const curLang = I18N.getLang();
  const patchCtx = { st, localOb, localStateHtml, localCurrentHtml, hsSubLeft, hsStateHtml, hsCurrentHtml, hsToggleText, hotspotDevs, usbDevs, hsOb };

  // Fast path: table structure unchanged -> patch only dynamic cells in-place without touching inputs/selects
  if (opts.live && tb.dataset.structSig === structSig && tb.dataset.lang === curLang) {
    patchDevicesInPlace(tb, patchCtx);
    return;
  }

  // If user is actively focused on an input/select inside the table during a live tick, defer structural rebuild
  if (opts.live && document.activeElement && tb.contains(document.activeElement) &&
      (document.activeElement.tagName === 'INPUT' || document.activeElement.tagName === 'SELECT')) {
    pendingDevicesRebuild = true;
    patchDevicesInPlace(tb, patchCtx);
    return;
  }

  const dirtyEdits = opts.live ? captureDirtyDeviceEdits(tb) : null;
  pendingDevicesRebuild = false;

  const localRow = `
    <tr data-row-id="local">
      <td><code>${escapeHtml(t('ov.local_tag'))}</code><span class="sub-meta">${escapeHtml(t('ov.local_sub'))}</span></td>
      <td><span>${escapeHtml(t('ov.local_name'))}</span><span class="sub-meta">${escapeHtml(t('ov.local_bypass'))}</span></td>
      <td data-slot="state">${localStateHtml}</td>
      <td data-slot="current">${localCurrentHtml}</td>
      <td>
        <select id="local-ob-sel" data-server-ob="${escapeHtml(localOb)}" onchange="onLocalSelectChange('${escapeHtml(localOb)}')">${outboundOptions(localOb)}</select>
      </td>
      <td>
        <button id="local-ob-btn" class="btn secondary sm" onclick="assignLocal()">${escapeHtml(t('common.save_apply'))}</button>
      </td>
    </tr>
  `;
  const hsToggleHtml = hsHasChildren
    ? `<button type="button" class="hs-toggle" data-slot="hs-toggle" onclick="toggleHotspotChildren()" title="${escapeHtml(t('ov.hotspot_toggle_title'))}">${escapeHtml(hsToggleText)}</button>`
    : `<span class="badge info">${escapeHtml(t('ov.src_hotspot'))}</span>`;
  const hotspotRow = `
    <tr class="hotspot-parent-row" data-row-id="hotspot">
      <td><div class="dev-ip-cell"><code>${escapeHtml(t('ov.hotspot_tag'))}</code>${hsToggleHtml}</div><span class="sub-meta" data-slot="hs-sub">${escapeHtml(hsSubLeft)}</span></td>
      <td><span>${escapeHtml(t('ov.hotspot_name'))}</span><span class="sub-meta">${escapeHtml(t('ov.hotspot_tip'))}</span></td>
      <td data-slot="state">${hsStateHtml}</td>
      <td data-slot="current">${hsCurrentHtml}</td>
      <td>
        <select id="hotspot-ob-sel" data-server-ob="${escapeHtml(hsOb)}" onchange="onHotspotSelectChange('${escapeHtml(hsOb)}')">${outboundOptions(hsOb)}</select>
      </td>
      <td class="actions-nowrap">
        <button id="hotspot-ob-btn" class="btn secondary sm" onclick="assignHotspot()">${escapeHtml(t('common.save_apply'))}</button> ${hsPowerBtn}
      </td>
    </tr>
  `;
  const renderDevRow = (d, rowKey, isHotspotChild) => {
    const cnt = state.connByIP[d.ip] || 0;
    const isDirect = d.outbound === 'direct';
    const obBadge = isDirect ? `<span class="badge warn">${escapeHtml(t('common.direct_badge'))}</span>` : `<span class="badge ok">● ${escapeHtml(d.outbound)}</span>`;
    const connMeta = cnt > 0 ? `<span class="sub-meta">${escapeHtml(t('ov.dev_conns', { n: cnt }))}</span>` : `<span class="sub-meta">${escapeHtml(t('ov.dev_no_conns'))}</span>`;
    const srcBadge = isHotspotChild
      ? `<span class="badge info">${escapeHtml(t('ov.src_hotspot'))}</span>`
      : `<span class="badge">${escapeHtml(t('ov.src_usb'))}</span>`;
    const rowCls = isHotspotChild ? (`hotspot-child-row` + (state.hotspotExpanded ? '' : ' hidden')) : '';
    const ipCell = isHotspotChild
      ? `<div class="dev-ip-cell hs-child-indent"><span class="hs-tree-branch">└</span><code>${escapeHtml(d.ip)}</code>${srcBadge}</div>`
      : `<div class="dev-ip-cell"><code>${escapeHtml(d.ip)}</code>${srcBadge}</div>`;
    const isOfflineCfg = d.state === 'CONFIGURED' || d.state === 'FAILED' || d.state === 'INCOMPLETE';
    const canDelete = isOfflineCfg || dedicatedIPs.has(d.ip);
    const delBtn = canDelete
      ? ` <button class="btn danger sm" onclick="deleteDevice('${escapeHtml(d.ip)}', ${isOfflineCfg ? 'true' : 'false'})">${escapeHtml(t('common.delete'))}</button>`
      : '';
    const devLabel = d.alias || d.hostname || '';
    const kickBtn = (isHotspotChild && d.mac)
      ? ` <button class="btn secondary sm" onclick="blockHotspotDevice('${escapeHtml(d.mac)}', '${escapeHtml(d.ip)}', '${escapeHtml(devLabel)}')">${escapeHtml(t('ov.hotspot_kick'))}</button>`
      : '';
    return `
    <tr class="${rowCls}" data-row-id="dev:${escapeHtml(d.ip)}">
      <td>${ipCell}</td>
      <td>
        <input id="alias-${rowKey}" data-alias-ip="${escapeHtml(d.ip)}" data-server-alias="${escapeHtml(devLabel)}" value="${escapeHtml(devLabel)}" placeholder="${escapeHtml(t('ov.dev_alias_ph'))}" style="width:140px" />
        <button class="btn secondary sm" onclick="saveAlias('${escapeHtml(d.ip)}', '${rowKey}')">${escapeHtml(t('ov.dev_save_alias'))}</button>
      </td>
      <td data-slot="state">
        ${formatDevState(d.state)}
        <span class="sub-meta">${escapeHtml(d.mac || '-')}</span>
      </td>
      <td data-slot="current">
        ${obBadge}
        ${connMeta}
      </td>
      <td>
        <select id="dev-ob-${rowKey}" data-ob-ip="${escapeHtml(d.ip)}" data-row-key="${rowKey}" data-server-ob="${escapeHtml(d.outbound)}" onchange="onDevSelectChange('${escapeHtml(d.outbound)}', '${rowKey}')">${outboundOptions(d.outbound)}</select>
      </td>
      <td class="actions-nowrap">
        <button id="dev-btn-${rowKey}" class="btn secondary sm" onclick="assignDevice('${escapeHtml(d.ip)}', '${rowKey}')">${escapeHtml(t('common.save_apply'))}</button>${kickBtn}${delBtn}
      </td>
    </tr>
  `;
  };
  const hotspotChildRows = hotspotDevs.map((d, i) => renderDevRow(d, 'hs-' + i, true)).join('');
  const blockedRows = blockedList.map(b => {
    const rowCls = 'hotspot-child-row hotspot-blocked-row' + (state.hotspotExpanded ? '' : ' hidden');
    return `
    <tr class="${rowCls}" data-row-id="blocked:${escapeHtml(b.mac)}">
      <td><div class="dev-ip-cell hs-child-indent"><span class="hs-tree-branch">└</span><code>${escapeHtml(b.last_ip || b.mac)}</code><span class="badge err">${escapeHtml(t('ov.hotspot_blocked_badge'))}</span></div></td>
      <td><span>${escapeHtml(b.name || t('ov.hotspot_blocked_unnamed'))}</span><span class="sub-meta">${escapeHtml(b.blocked_at || '')}</span></td>
      <td><span class="badge err">${escapeHtml(t('ov.hotspot_blocked_state'))}</span><span class="sub-meta">${escapeHtml(b.mac)}</span></td>
      <td><span class="badge err">DROP</span></td>
      <td><span class="hint">${escapeHtml(t('ov.hotspot_blocked_hint'))}</span></td>
      <td class="actions-nowrap"><button class="btn secondary sm" onclick="unblockHotspotDevice('${escapeHtml(b.mac)}')">${escapeHtml(t('ov.hotspot_unblock'))}</button></td>
    </tr>
    `;
  }).join('');
  const usbRows = usbDevs.map((d, i) => renderDevRow(d, 'usb-' + i, false)).join('');
  tb.dataset.structSig = structSig;
  tb.dataset.lang = curLang;
  if (!devs.length && !blockedList.length) {
    tb.innerHTML = localRow + hotspotRow + `<tr><td colspan="6" class="hint">${escapeHtml(t('ov.dev_empty'))}</td></tr>`;
    if (dirtyEdits) restoreDirtyDeviceEdits(tb, dirtyEdits);
    return;
  }
  tb.innerHTML = localRow + hotspotRow + hotspotChildRows + blockedRows + usbRows;
  if (dirtyEdits) restoreDirtyDeviceEdits(tb, dirtyEdits);
  if (opts.live) syncAllInputTitles();
}

function toggleHotspotChildren() {
  state.hotspotExpanded = !state.hotspotExpanded;
  try { localStorage.setItem('s8_hotspot_expanded', state.hotspotExpanded ? '1' : '0'); } catch (_) {}
  renderDevices({ live: false });
  syncAllInputTitles();
}

function onLocalSelectChange(currentOb) {
  const sel = document.getElementById('local-ob-sel');
  const btn = document.getElementById('local-ob-btn');
  if (!sel || !btn) return;
  const baseOb = sel.dataset.serverOb || currentOb;
  if (sel.value !== baseOb) {
    btn.className = 'btn sm';
    btn.textContent = t('common.save_apply_dirty');
  } else {
    btn.className = 'btn secondary sm';
    btn.textContent = t('common.save_apply');
  }
}

async function assignLocal() {
  try {
    const outbound = document.getElementById('local-ob-sel').value;
    await withLoading(t('ov.toast_local_loading', { ob: outbound }), async () => {
      await api('/api/local/assign', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ outbound }) });
      await refreshAll();
    });
    toast(t('ov.toast_local_ok', { ob: outbound }));
  } catch (e) { toast(e.message, true); }
}

function onHotspotSelectChange(currentOb) {
  const sel = document.getElementById('hotspot-ob-sel');
  const btn = document.getElementById('hotspot-ob-btn');
  if (!sel || !btn) return;
  const baseOb = sel.dataset.serverOb || currentOb;
  if (sel.value !== baseOb) {
    btn.className = 'btn sm';
    btn.textContent = t('common.save_apply_dirty');
  } else {
    btn.className = 'btn secondary sm';
    btn.textContent = t('common.save_apply');
  }
}

async function assignHotspot() {
  try {
    const outbound = document.getElementById('hotspot-ob-sel').value;
    await withLoading(t('ov.toast_hotspot_loading', { ob: outbound }), async () => {
      await api('/api/hotspot/assign', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ outbound }) });
      await refreshAll();
    });
    toast(t('ov.toast_hotspot_ok', { ob: outbound }));
  } catch (e) { toast(e.message, true); }
}

async function toggleHotspotPower(enable) {
  try {
    await withLoading(enable ? t('ov.toast_hotspot_turning_on') : t('ov.toast_hotspot_turning_off'), async () => {
      await api('/api/hotspot/toggle', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enable })
      });
      await refreshAll();
    });
    toast(enable ? t('ov.toast_hotspot_turned_on') : t('ov.toast_hotspot_turned_off'));
  } catch (e) { toast(e.message, true); }
}

async function blockHotspotDevice(mac, ip, name) {
  if (!confirm(t('ov.hotspot_kick_confirm', { ip: ip || mac, mac }))) return;
  try {
    await withLoading(t('ov.toast_hotspot_kicking', { mac }), async () => {
      await api('/api/hotspot/block', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mac, ip, name })
      });
      state.hotspotExpanded = true;
      await refreshAll();
    });
    toast(t('ov.toast_hotspot_kicked', { mac }));
  } catch (e) { toast(e.message, true); }
}

async function unblockHotspotDevice(mac) {
  try {
    await withLoading(t('ov.toast_hotspot_unblocking', { mac }), async () => {
      await api('/api/hotspot/unblock', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mac })
      });
      await refreshAll();
    });
    toast(t('ov.toast_hotspot_unblocked', { mac }));
  } catch (e) { toast(e.message, true); }
}

function onDevSelectChange(currentOb, idx) {
  const sel = document.getElementById('dev-ob-' + idx);
  const btn = document.getElementById('dev-btn-' + idx);
  if (!sel || !btn) return;
  const baseOb = sel.dataset.serverOb || currentOb;
  if (sel.value !== baseOb) {
    btn.className = 'btn sm';
    btn.textContent = t('common.save_apply_dirty');
  } else {
    btn.className = 'btn secondary sm';
    btn.textContent = t('common.save_apply');
  }
}

async function saveAlias(ip, idx) {
  try {
    const alias = document.getElementById('alias-' + idx).value;
    await api('/api/devices/alias', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip, alias }) });
    toast(t('ov.toast_alias_ok'));
    refreshAll();
  } catch (e) { toast(e.message, true); }
}

async function assignDevice(ip, idx) {
  try {
    const outbound = document.getElementById('dev-ob-' + idx).value;
    await withLoading(t('ov.toast_assign_loading', { ip, ob: outbound }), async () => {
      await api('/api/devices/assign', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip, outbound }) });
      await refreshAll();
    });
    toast(t('ov.toast_assign_ok', { ip, ob: outbound }));
  } catch (e) { toast(e.message, true); }
}

async function deleteDevice(ip, isOffline) {
  const msg = isOffline ? t('ov.del_confirm_offline', { ip }) : t('ov.del_confirm_online', { ip });
  if (!confirm(msg)) return;
  try {
    await withLoading(t('ov.toast_del_loading', { ip }), async () => {
      await api('/api/devices/delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip }) });
      await refreshAll();
    });
    toast(t('ov.toast_del_ok', { ip }));
  } catch (e) { toast(e.message, true); }
}

function copyAddr(text) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).then(() => toast(t('common.copied', { label: '', text }))).catch(() => fallbackCopy(text));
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
  try { document.execCommand('copy'); toast(t('common.copied', { label: '', text })); } catch (e) { toast(t('common.copy_failed', { text }), true); }
  document.body.removeChild(ta);
}

const REGION_NAMES_ZH = {
  US: '美国', JP: '日本', SG: '新加坡', HK: '香港', TW: '台湾', DE: '德国', GB: '英国',
  KR: '韩国', CA: '加拿大', AU: '澳大利亚', NL: '荷兰', FR: '法国', PL: '波兰', IN: '印度',
  TR: '土耳其', RU: '俄罗斯', MY: '马来西亚', CH: '瑞士', SE: '瑞典', IE: '爱尔兰',
  BR: '巴西', TH: '泰国', VN: '越南', PH: '菲律宾', ID: '印尼', IT: '意大利', ES: '西班牙',
  FI: '芬兰', NO: '挪威', MX: '墨西哥', AR: '阿根廷', ZA: '南非', AE: '阿联酋', CN: '中国'
};

function regionLabel(cc) {
  return (cc || '').trim().toUpperCase();
}

function countryFlag(cc) {
  // Windows Chrome renders Unicode regional-indicator flags as duplicate plain letters ("TW TW");
  // keep the compact label clean via regionLabel() instead.
  return '';
}

function renderProbeHtml(res) {
  if (!res || (!res.ok && !res.error && !res.tested_at)) {
    return `<span class="hint">${escapeHtml(t('nodes.untested'))}</span>`;
  }
  const tsLine = res.tested_at ? t('nodes.probe_time', { ts: res.tested_at }) : '';
  if (res.ok) {
    const cc = (res.country_code || '').trim().toUpperCase();
    const seen = Array.isArray(res.seen_countries) && res.seen_countries.length ? res.seen_countries : (cc ? [cc] : []);
    const isUnstable = !!res.unstable_region;
    const mainTxt = isUnstable
      ? `⚠ ${t('nodes.probe_unstable', { ccs: seen.join('/') })} · ${res.latency_ms} ms`
      : (cc ? `${res.latency_ms} ms` : `${res.latency_ms} ms · ${res.exit_ip}`);
    const tipParts = [`${res.latency_ms} ms`];
    if (res.exit_ip) tipParts.push(res.exit_ip);
    if (isUnstable) tipParts.push(t('nodes.probe_unstable', { ccs: seen.join('/') }));
    if (cc) tipParts.push([cc, res.country, res.city].filter(Boolean).join(' / '));
    if (res.org) tipParts.push(res.org);
    const fullTip = tipParts.join(' · ') + tsLine;
    const locTxt = cc ? (res.city ? `${cc} ${res.city}` : cc) : '';
    const subTxt = cc
      ? [res.exit_ip, locTxt].filter(Boolean).join(' · ')
      : (res.tested_at || '');
    const subMeta = subTxt ? `<span class="sub-meta ellipsis ellipsis-probe" title="${escapeHtml(fullTip)}">${escapeHtml(subTxt)}</span>` : '';
    const badgeCls = isUnstable ? 'warn' : 'ok';
    return `<span class="badge ${badgeCls} ellipsis ellipsis-probe" title="${escapeHtml(fullTip)}">${escapeHtml(mainTxt)}</span>${subMeta}`;
  }
  const tsMeta = res.tested_at ? `<span class="sub-meta">${escapeHtml(res.tested_at)}</span>` : '';
  const errTxt = t('nodes.probe_fail', { err: res.error || t('nodes.probe_fail_default') });
  return `<span class="badge err ellipsis ellipsis-probe" title="${escapeHtml(errTxt + tsLine)}">${escapeHtml(errTxt)}</span>${tsMeta}`;
}

function formatSubBytes(n) {
  if (!n || n <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return (v >= 100 ? v.toFixed(0) : (v >= 10 ? v.toFixed(1) : v.toFixed(2))) + ' ' + units[i];
}

function formatSubUsage(u) {
  if (!u) return '<span class="hint">-</span>';
  const used = (u.upload || 0) + (u.download || 0);
  const parts = [];
  if (u.total > 0) {
    parts.push(`${formatSubBytes(used)} / ${formatSubBytes(u.total)}`);
  } else if (used > 0) {
    parts.push(formatSubBytes(used));
  }
  let expMeta = '';
  if (u.expire > 0) {
    const d = new Date(u.expire * 1000);
    if (!isNaN(d.getTime())) {
      const ds = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
      expMeta = `<span class="sub-meta">${escapeHtml(t('sub.expire', { date: ds }))}</span>`;
    }
  }
  if (!parts.length && !expMeta) return '<span class="hint">-</span>';
  return `<span class="badge">${escapeHtml(parts.join(' ') || '-')}</span>${expMeta}`;
}

function renderSubscriptions() {
  const tb = document.getElementById('subsBody');
  if (!tb) return;
  const subs = state.subscriptions || [];
  if (!subs.length) {
    tb.innerHTML = `<tr><td colspan="6" class="hint">${escapeHtml(t('sub.empty'))}</td></tr>`;
    return;
  }
  tb.innerHTML = subs.map((s, idx) => {
    const fmtMap = {
      'singbox-json': 'sing-box JSON',
      'base64-uri': 'Base64 URI',
      'uri-list': 'URI List',
      'clash-yaml': 'Clash YAML'
    };
    const fmtLabel = fmtMap[s.format] || s.format || t('sub.fmt_auto');
    const opts = [];
    opts.push(s.proxy_tag ? t('sub.via_proxy', { tag: s.proxy_tag }) : t('sub.via_direct'));
    const grpPrefix = s.group_mode === 'none' ? '' : (s.group_tag || (s.group_mode === 'region' || s.group_mode === 'single' ? s.name : ''));
    if (grpPrefix) {
      if (s.group_mode === 'region') {
        const selRegs = Array.isArray(s.selected_regions) && s.selected_regions.length ? s.selected_regions : null;
        const mgCnt = (s.managed_groups || []).length;
        opts.push(selRegs
          ? `→ ${grpPrefix}-[${selRegs.join(',')}]`
          : `→ ${grpPrefix}-* (${t('sub.gmode_region_short')}${mgCnt > 0 ? ' · ' + mgCnt : ''})`);
      } else {
        opts.push(`→ ${grpPrefix}`);
      }
    }
    if (s.detour) opts.push(`⛓ ${s.detour}`);
    const filterBits = [];
    if (s.include_filter) filterBits.push(`+${s.include_filter}`);
    if (s.exclude_filter) filterBits.push(`-${s.exclude_filter}`);
    if (s.auto_update_min > 0) filterBits.push(t('sub.auto_every', { h: Math.round(s.auto_update_min / 60) }));
    const statusHtml = s.last_error
      ? `<span class="badge err ellipsis ellipsis-probe" title="${escapeHtml(s.last_error)}">${escapeHtml(s.last_error)}</span><span class="sub-meta">${escapeHtml(s.last_updated || '-')}</span>`
      : `<span class="badge ok">${escapeHtml(s.last_updated ? t('sub.synced_ok') : t('sub.never_synced'))}</span><span class="sub-meta">${escapeHtml(s.last_updated || '')}</span>`;
    return `
      <tr>
        <td><b>${escapeHtml(s.name)}</b><span class="sub-meta ellipsis ellipsis-tag" style="display:block" title="${escapeHtml(s.url)}">${escapeHtml(s.url)}</span></td>
        <td><span class="badge info">${escapeHtml(fmtLabel)}</span><span class="sub-meta">${escapeHtml(t('sub.node_cnt', { n: s.node_count || 0 }))}${s.tag_prefix ? ` · ${escapeHtml(s.tag_prefix)}*` : ''}</span></td>
        <td>${formatSubUsage(s.userinfo)}</td>
        <td><span class="sub-meta" style="margin-top:0;color:var(--text)">${escapeHtml(opts.join(' · '))}</span>${filterBits.length ? `<span class="sub-meta ellipsis ellipsis-addr" style="display:block" title="${escapeHtml(filterBits.join(' | '))}">${escapeHtml(filterBits.join(' · '))}</span>` : ''}</td>
        <td>${statusHtml}</td>
        <td class="actions-nowrap">
          <button class="btn sm" onclick="updateSubscription('${escapeHtml(s.id)}', '${escapeHtml(s.name)}')">${escapeHtml(t('sub.update_btn'))}</button>
          <button class="btn secondary sm" onclick="openSubModal(${idx})">${escapeHtml(t('common.edit'))}</button>
          <button class="btn danger sm" onclick="deleteSubscription('${escapeHtml(s.id)}', '${escapeHtml(s.name)}', ${s.node_count || 0})">${escapeHtml(t('common.delete'))}</button>
        </td>
      </tr>
    `;
  }).join('');
}

function subFetchProxyOptions(selected) {
  const opts = [`<option value="" ${!selected ? 'selected' : ''}>${escapeHtml(t('sub.via_direct'))}</option>`];
  for (const o of sortedOutbounds()) {
    if (!o.tag || o.tag === 'direct' || o.type === 'block' || o.type === 'dns') continue;
    const label = o.tag === 'cellular-direct'
      ? t('common.cellular_direct')
      : (o.type === 'selector' ? t('common.proxy_group') : (state.xrayNodes[o.tag] ? state.xrayNodes[o.tag].protocol : o.type));
    opts.push(`<option value="${escapeHtml(o.tag)}" ${o.tag === selected ? 'selected' : ''}>${escapeHtml(o.tag)} (${escapeHtml(label)})</option>`);
  }
  return opts.join('');
}

function inferTagRegionQuick(tag) {
  const s = String(tag || '');
  const tokens = s.toUpperCase().split(/[^A-Z0-9]+/).filter(Boolean);
  const map = { US: 'US', USA: 'US', JP: 'JP', JPN: 'JP', SG: 'SG', SGP: 'SG', HK: 'HK', HKG: 'HK', TW: 'TW', TWN: 'TW', DE: 'DE', GB: 'GB', UK: 'GB', KR: 'KR', CA: 'CA', AU: 'AU', NL: 'NL', FR: 'FR', TR: 'TR', RU: 'RU', MY: 'MY', CH: 'CH', SE: 'SE', IE: 'IE', BR: 'BR', PL: 'PL' };
  for (const tok of tokens) {
    if (map[tok]) return map[tok];
  }
  const kw = [['美国', 'US'], ['日本', 'JP'], ['新加坡', 'SG'], ['香港', 'HK'], ['台湾', 'TW'], ['德国', 'DE'], ['英国', 'GB'], ['韩国', 'KR'], ['加拿大', 'CA'], ['澳洲', 'AU'], ['荷兰', 'NL'], ['法国', 'FR']];
  for (const [k, cc] of kw) {
    if (s.includes(k)) return cc;
  }
  return '';
}

function onSubGroupModeChange() {
  const gmEl = document.getElementById('subGroupModeSelect');
  const wrap = document.getElementById('subRegionPickerWrap');
  if (wrap) wrap.classList.toggle('hidden', gmEl && gmEl.value !== 'region');
}

function subSelectRegionsMode(mode) {
  document.querySelectorAll('.sub-reg-chk').forEach(el => {
    if (mode === 'clear') {
      el.checked = false;
    } else if (mode === 'stable') {
      el.checked = el.dataset.stable === '1';
    }
  });
}

function renderSubRegionPicker(s) {
  const box = document.getElementById('subRegionsBox');
  const hint = document.getElementById('subUnstableHint');
  if (!box) return;
  const stats = new Map();
  const ensure = (cc) => {
    if (!stats.has(cc)) stats.set(cc, { cc, stable: 0, unprobed: 0, unstable: 0 });
    return stats.get(cc);
  };
  const unstableNodes = [];
  for (const tag of (s.node_tags || [])) {
    const tr = state.testResults[tag];
    if (tr && tr.unstable_region) {
      const seen = Array.isArray(tr.seen_countries) && tr.seen_countries.length ? tr.seen_countries : (tr.country_code ? [tr.country_code] : []);
      unstableNodes.push(`${tag} (${seen.join('/')})`);
      for (const sc of seen) {
        if (sc) ensure(sc.toUpperCase()).unstable++;
      }
      continue;
    }
    if (tr && !tr.ok && tr.tested_at) {
      continue;
    }
    if (tr && tr.ok && tr.country_code && tr.country_code.length === 2) {
      ensure(tr.country_code.toUpperCase()).stable++;
      continue;
    }
    const guess = inferTagRegionQuick(tag);
    if (guess) ensure(guess).unprobed++;
  }
  const savedSel = Array.isArray(s.selected_regions) ? s.selected_regions.map(x => String(x).toUpperCase()) : [];
  for (const cc of savedSel) {
    if (cc.length === 2) ensure(cc);
  }
  const list = Array.from(stats.values()).sort((a, b) => (b.stable - a.stable) || (b.unprobed - a.unprobed) || a.cc.localeCompare(b.cc));
  const hasExplicitSel = savedSel.length > 0;
  const selSet = new Set(savedSel);
  if (!list.length) {
    box.innerHTML = `<span class="hint" style="grid-column:1/-1;margin:0">${escapeHtml(t('sub.regions_empty_hint'))}</span>`;
  } else {
    box.innerHTML = list.map(item => {
      const hasStable = item.stable > 0 || item.unprobed > 0;
      const checked = hasExplicitSel ? selSet.has(item.cc) : hasStable;
      const flag = countryFlag(item.cc);
      const bits = [];
      if (item.stable > 0) bits.push(t('sub.region_stable_cnt', { n: item.stable }));
      if (item.unprobed > 0) bits.push(t('sub.region_unprobed_cnt', { n: item.unprobed }));
      if (!hasStable && item.unstable > 0) bits.push(t('sub.region_unstable_only'));
      const badgeCls = item.stable > 0 ? 'ok' : (hasStable ? 'info' : 'warn');
      return `
        <label class="member-chk">
          <input type="checkbox" class="sub-reg-chk" value="${escapeHtml(item.cc)}" data-stable="${hasStable ? '1' : '0'}" ${checked ? 'checked' : ''} />
          <span><b>${escapeHtml(regionLabel(item.cc))}</b> ${bits.length ? `<span class="badge ${badgeCls}">${escapeHtml(bits.join(' · '))}</span>` : ''}</span>
        </label>
      `;
    }).join('');
  }
  if (hint) {
    if (unstableNodes.length) {
      hint.textContent = t('sub.unstable_detected', { n: unstableNodes.length, list: unstableNodes.slice(0, 6).join('、') + (unstableNodes.length > 6 ? ' ...' : '') });
      hint.classList.remove('hidden');
    } else {
      hint.classList.add('hidden');
      hint.textContent = '';
    }
  }
}

function openSubModal(idx) {
  const isEdit = idx !== null && idx !== undefined && state.subscriptions[idx];
  const s = isEdit ? state.subscriptions[idx] : {
    id: '', name: '', url: '', proxy_tag: '', tag_prefix: '', include_filter: '', exclude_filter: '',
    detour: '', auto_port: false, group_tag: '', group_mode: 'region', selected_regions: [], exclude_unstable: true, auto_update_min: 0, enabled: true
  };
  editingSubId = s.id || '';
  document.getElementById('subModalTitle').textContent = isEdit ? t('sub.modal_edit') : t('sub.modal_new');
  document.getElementById('subNameInput').value = s.name || '';
  document.getElementById('subUrlInput').value = s.url || '';
  document.getElementById('subProxySelect').innerHTML = subFetchProxyOptions(s.proxy_tag || '');
  document.getElementById('subAutoUpdateSelect').value = String(s.auto_update_min || 0);
  document.getElementById('subPrefixInput').value = s.tag_prefix || '';
  document.getElementById('subGroupInput').value = s.group_tag || '';
  const gmEl = document.getElementById('subGroupModeSelect');
  if (gmEl) {
    if (s.group_mode === 'region' || s.group_mode === 'single' || s.group_mode === 'none') {
      gmEl.value = s.group_mode;
    } else {
      gmEl.value = s.group_tag ? 'single' : 'none';
    }
  }
  document.getElementById('subIncludeInput').value = s.include_filter || '';
  document.getElementById('subExcludeInput').value = s.exclude_filter || '';
  const exUnstableEl = document.getElementById('subExcludeUnstableChk');
  if (exUnstableEl) exUnstableEl.checked = s.exclude_unstable !== false;
  renderSubRegionPicker(s);
  onSubGroupModeChange();
  document.getElementById('subDetourSelect').innerHTML = detourOptions('', s.detour || '');
  document.getElementById('subAutoPortChk').checked = !!s.auto_port;
  document.getElementById('subSyncNowChk').checked = !(isEdit && (s.node_count || 0) > 0);
  document.getElementById('subModal').classList.remove('hidden');
}

async function submitSubModal() {
  try {
    const groupMode = (document.getElementById('subGroupModeSelect') || {}).value || 'single';
    const selectedRegions = [];
    if (groupMode === 'region') {
      document.querySelectorAll('.sub-reg-chk:checked').forEach(el => {
        if (el.value) selectedRegions.push(el.value.toUpperCase());
      });
    }
    const exUnstableEl = document.getElementById('subExcludeUnstableChk');
    const subscription = {
      id: editingSubId,
      name: document.getElementById('subNameInput').value.trim(),
      url: document.getElementById('subUrlInput').value.trim(),
      proxy_tag: document.getElementById('subProxySelect').value || '',
      tag_prefix: document.getElementById('subPrefixInput').value.trim(),
      include_filter: document.getElementById('subIncludeInput').value.trim(),
      exclude_filter: document.getElementById('subExcludeInput').value.trim(),
      detour: document.getElementById('subDetourSelect').value || '',
      auto_port: document.getElementById('subAutoPortChk').checked,
      group_tag: document.getElementById('subGroupInput').value.trim(),
      group_mode: groupMode,
      selected_regions: selectedRegions,
      exclude_unstable: exUnstableEl ? !!exUnstableEl.checked : true,
      auto_update_min: parseInt(document.getElementById('subAutoUpdateSelect').value || '0', 10) || 0,
      enabled: true
    };
    const sync_now = document.getElementById('subSyncNowChk').checked;
    const res = await withLoading(sync_now ? t('sub.sync_loading', { name: subscription.name || 'Subscription' }) : t('sub.save_loading'), async () => {
      const resp = await fetch('/api/subscriptions/save', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ subscription, sync_now })
      });
      const r = await resp.json();
      if (r && r.subscription && r.subscription.id) {
        editingSubId = r.subscription.id;
      }
      if (!resp.ok || !r.ok) {
        throw new Error((r && r.error) || ('HTTP ' + resp.status));
      }
      closeModals();
      await refreshAll();
      return r;
    });
    if (res.sync) {
      const hint = (subscription.group_mode === 'region' && res.sync.needs_probe && res.sync.needs_probe.length) ? t('sub.sync_reconcile_hint') : '';
      toast(t('sub.sync_ok', { name: subscription.name, n: res.sync.node_count, add: res.sync.added, upd: res.sync.updated, rem: res.sync.removed }) + hint);
    } else if (res.reconciled && ((res.reconciled.updated_groups || 0) > 0 || (res.reconciled.evicted || 0) > 0)) {
      toast(t('sub.save_reconciled_ok', { name: subscription.name, upd: res.reconciled.updated_groups || 0, ev: res.reconciled.evicted || 0 }));
    } else {
      toast(t('sub.save_ok', { name: subscription.name }));
    }
  } catch (e) {
    toast(e.message, true);
    refreshAll();
  }
}

async function updateSubscription(id, name) {
  try {
    const res = await withLoading(t('sub.sync_loading', { name }), async () => {
      const r = await api('/api/subscriptions/update', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id })
      });
      await refreshAll();
      return r;
    });
    const s = res.sync || {};
    const hint = (s.subscription && s.subscription.group_mode === 'region' && s.needs_probe && s.needs_probe.length) ? t('sub.sync_reconcile_hint') : '';
    toast(t('sub.sync_ok', { name, n: s.node_count || 0, add: s.added || 0, upd: s.updated || 0, rem: s.removed || 0 }) + hint);
  } catch (e) {
    toast(e.message, true);
    refreshAll();
  }
}

async function updateAllSubscriptions() {
  if (!(state.subscriptions || []).length) {
    toast(t('sub.empty'), true);
    return;
  }
  try {
    const res = await withLoading(t('sub.update_all_loading'), async () => {
      const r = await api('/api/subscriptions/update', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ all: true })
      });
      await refreshAll();
      return r;
    });
    const okCnt = (res.results || []).length;
    const errCnt = (res.errors || []).length;
    if (errCnt > 0) {
      toast(t('sub.update_all_partial', { ok: okCnt, err: errCnt }), true);
    } else {
      toast(t('sub.update_all_ok', { ok: okCnt }));
    }
  } catch (e) {
    toast(e.message, true);
    refreshAll();
  }
}

async function deleteSubscription(id, name, nodeCount) {
  if (!confirm(t('sub.del_confirm', { name }))) return;
  let remove_nodes = false;
  if (nodeCount > 0) {
    remove_nodes = confirm(t('sub.del_nodes_confirm', { name, n: nodeCount }));
  }
  try {
    await withLoading(t('sub.del_loading', { name }), async () => {
      await api('/api/subscriptions/delete', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id, remove_nodes })
      });
      await refreshAll();
    });
    toast(t('sub.del_ok', { name }));
  } catch (e) { toast(e.message, true); }
}

function detourOptions(curTag, selected) {
  const opts = [`<option value="" ${!selected ? 'selected' : ''}>${escapeHtml(t('nodes.detour_none'))}</option>`];
  const seen = new Set();
  for (const o of sortedOutbounds()) {
    if (!o.tag || o.tag === curTag || o.tag === 'direct' || o.type === 'block' || o.type === 'dns') continue;
    seen.add(o.tag);
    const label = o.tag === 'cellular-direct'
      ? t('common.cellular_direct')
      : (o.type === 'selector' ? t('common.proxy_group') : (state.xrayNodes[o.tag] ? state.xrayNodes[o.tag].protocol : o.type));
    opts.push(`<option value="${escapeHtml(o.tag)}" ${o.tag === selected ? 'selected' : ''}>${escapeHtml(o.tag)} (${escapeHtml(label)})</option>`);
  }
  if (selected && !seen.has(selected)) {
    opts.push(`<option value="${escapeHtml(selected)}" selected>${escapeHtml(selected)}</option>`);
  }
  return opts.join('');
}

function toggleSubNodes(subId) {
  state.subExpanded[subId] = !state.subExpanded[subId];
  try { localStorage.setItem('s8_sub_expanded', JSON.stringify(state.subExpanded)); } catch (_) {}
  renderNodes();
}

function renderNodes() {
  const tb = document.getElementById('nodesBody');
  const hostIP = '192.168.42.129';

  const subByTag = new Map();
  const subOrder = [];
  const subById = new Map();
  for (const s of (state.subscriptions || [])) {
    if (!s || !s.id) continue;
    subOrder.push(s.id);
    subById.set(s.id, s);
    for (const tag of (s.node_tags || [])) {
      if (tag && !subByTag.has(tag)) subByTag.set(tag, s.id);
    }
  }

  const renderNodeRow = (o, idx, isSubChild, isHidden) => {
    const xinfo = state.xrayNodes[o.tag];
    const grpIdx = o.type === 'selector' ? (state.groups || []).findIndex(g => g.tag === o.tag) : -1;
    const grp = grpIdx >= 0 ? state.groups[grpIdx] : null;
    const isCell = o.tag === 'cellular-direct';
    const isHTTPS = o.type === 'http' && o.tls && o.tls.enabled;
    const proto = isCell ? t('common.cellular_direct') : (xinfo && xinfo.protocol ? xinfo.protocol : (o.type === 'selector' ? t('common.proxy_group') : (isHTTPS ? 'https' : o.type)));
    let addr = xinfo && xinfo.server ? `${xinfo.server}:${xinfo.port || ''}` : (o.server ? `${o.server}:${o.server_port || ''}` : (o.bind_interface ? `iface: ${o.bind_interface}` : '-'));
    if (o.type === 'selector') {
      const cur = grp ? (grp.effective_current || grp.current || '-') : (o.default || '-');
      const cnt = grp ? (grp.members || []).length : (Array.isArray(o.outbounds) ? o.outbounds.length : 0);
      addr = t('nodes.grp_addr', { cur, cnt });
    }
    const locked = o.type === 'direct' || o.type === 'block' || o.type === 'selector' || o.type === 'urltest';
    const allowPort = o.type !== 'block' && o.type !== 'urltest';
    const allowDetour = !locked && !xinfo;
    const curDetour = (o.detour || '').trim();
    const detourHtml = !allowDetour
      ? (xinfo ? `<span class="hint" title="${escapeHtml(t('nodes.detour_xray_tip'))}">${escapeHtml(t('nodes.detour_relay_only'))}</span>` : '<span class="hint">-</span>')
      : `<select style="width:126px" onchange="saveNodeDetour('${escapeHtml(o.tag)}', this.value)">${detourOptions(o.tag, curDetour)}</select>${curDetour ? `<span class="sub-meta" style="color:var(--accent)">⛓ ${escapeHtml(t('nodes.detour_via', { via: curDetour }))}</span>` : ''}`;
    const port = state.ports[o.tag] || 0;
    const portHtml = !allowPort ? '<span class="hint">-</span>' : `
      <div style="display:flex;align-items:center;gap:4px;flex-wrap:nowrap;white-space:nowrap">
        <input id="node-port-${idx}" type="number" min="0" max="65535" value="${port > 0 ? port : ''}" placeholder="${escapeHtml(t('nodes.port_ph'))}" style="width:68px" />
        <button class="btn secondary sm" onclick="saveNodePort('${escapeHtml(o.tag)}', ${idx})">${escapeHtml(t('nodes.set_port'))}</button>
        ${port > 0 ? `<button class="btn secondary sm" onclick="copyAddr('${hostIP}:${port}')">${escapeHtml(t('nodes.copy_port', { port }))}</button>` : ''}
      </div>
      ${port > 0 ? `<span class="sub-meta">Socks5/HTTP: ${hostIP}:${port}</span>` : ''}
    `;
    const probeHtml = allowPort ? renderProbeHtml(state.testResults[o.tag]) : '<span class="hint">-</span>';
    const editBtn = grpIdx >= 0
      ? `<button class="btn secondary sm" onclick="openGroupModal(${grpIdx})">${escapeHtml(t('common.edit'))}</button>`
      : `<button class="btn secondary sm" onclick="openNodeEditor(${idx})">${escapeHtml(t('common.edit'))}</button>`;
    const protoCls = isCell ? 'info' : (xinfo || grpIdx >= 0 ? 'ok' : (o.type === 'http' || o.type === 'socks' ? 'warn' : ''));
    const rowCls = isSubChild ? ('sub-child-row' + (isHidden ? ' hidden' : '')) : '';
    const tagCell = isSubChild
      ? `<div class="dev-ip-cell hs-child-indent"><span class="hs-tree-branch">└</span><b class="ellipsis ellipsis-tag" title="${escapeHtml(o.tag)}">${escapeHtml(o.tag)}</b></div>`
      : `<b class="ellipsis ellipsis-tag" title="${escapeHtml(o.tag)}">${escapeHtml(o.tag)}</b>`;
    return `
      <tr class="${rowCls}">
        <td>${tagCell}</td>
        <td><span class="badge ${protoCls}">${escapeHtml(proto)}</span></td>
        <td><code class="ellipsis ellipsis-addr" title="${escapeHtml(addr)}">${escapeHtml(addr)}</code></td>
        <td>${detourHtml}</td>
        <td>${portHtml}</td>
        <td id="probe-${idx}">${probeHtml}</td>
        <td class="actions-nowrap">
          ${allowPort ? `<button class="btn sm" onclick="testNode('${escapeHtml(o.tag)}', ${idx})">${escapeHtml(t('nodes.test_btn'))}</button>` : ''}
          ${editBtn}
          ${locked ? '' : `<button class="btn danger sm" onclick="deleteNode('${escapeHtml(o.tag)}')">${escapeHtml(t('common.delete'))}</button>`}
        </td>
      </tr>
    `;
  };

  const manualItems = [];
  const subBuckets = new Map();
  state.outbounds.forEach((o, idx) => {
    const sid = subByTag.get(o.tag);
    if (sid) {
      if (!subBuckets.has(sid)) subBuckets.set(sid, []);
      subBuckets.get(sid).push({ o, idx });
    } else {
      manualItems.push({ o, idx });
    }
  });
  manualItems.sort((a, b) => (outboundSortRank(a.o) - outboundSortRank(b.o)) || (a.idx - b.idx));
  const manualRows = manualItems.map(it => renderNodeRow(it.o, it.idx, false, false));

  const subSectionRows = [];
  const fmtMap = { 'singbox-json': 'sing-box JSON', 'base64-uri': 'Base64 URI', 'uri-list': 'URI List', 'clash-yaml': 'Clash YAML' };
  for (const sid of subOrder) {
    const items = subBuckets.get(sid);
    if (!items || !items.length) continue;
    const s = subById.get(sid);
    const expanded = !!state.subExpanded[sid];
    const arrow = expanded ? '▾' : '▸';
    const boundPorts = items.reduce((acc, it) => acc + ((state.ports[it.o.tag] || 0) > 0 ? 1 : 0), 0);
    const metaBits = [fmtMap[s.format] || s.format || t('sub.fmt_auto')];
    if (boundPorts > 0) metaBits.push(t('nodes.sub_ports_bound', { n: boundPorts }));
    const grpPrefix = s.group_mode === 'none' ? '' : (s.group_tag || (s.group_mode === 'region' || s.group_mode === 'single' ? s.name : ''));
    if (grpPrefix) {
      const selRegs = Array.isArray(s.selected_regions) && s.selected_regions.length ? s.selected_regions : null;
      metaBits.push(s.group_mode === 'region'
        ? (selRegs ? `→ ${grpPrefix}-[${selRegs.join(',')}]` : `→ ${grpPrefix}-* (${t('sub.gmode_region_short')})`)
        : `→ ${grpPrefix}`);
    }
    if (s.detour) metaBits.push(`⛓ ${s.detour}`);
    let testedCnt = 0, okCnt = 0, minMs = Infinity;
    for (const it of items) {
      const tr = state.testResults[it.o.tag];
      if (tr && (tr.ok || tr.error || tr.tested_at)) {
        testedCnt++;
        if (tr.ok) {
          okCnt++;
          if (tr.latency_ms > 0 && tr.latency_ms < minMs) minMs = tr.latency_ms;
        }
      }
    }
    const runSt = subTestState[sid];
    let statBadge = '';
    if (runSt && runSt.running) {
      statBadge = `<span id="sub-test-stat-${escapeHtml(sid)}" class="badge info">${escapeHtml(t('nodes.sub_test_prog', { done: runSt.done, total: runSt.total, ok: runSt.ok }))}</span>`;
    } else if (testedCnt > 0) {
      const cls = okCnt > 0 ? 'ok' : 'err';
      const txt = okCnt > 0 && minMs < Infinity
        ? t('nodes.sub_test_summary', { ok: okCnt, tested: testedCnt, min: minMs })
        : `${okCnt}/${testedCnt}`;
      statBadge = `<span id="sub-test-stat-${escapeHtml(sid)}" class="badge ${cls}">${escapeHtml(txt)}</span>`;
    } else {
      statBadge = `<span id="sub-test-stat-${escapeHtml(sid)}" class="badge hidden"></span>`;
    }
    const testingNow = !!(runSt && runSt.running);
    subSectionRows.push(`
      <tr class="sub-group-row" onclick="toggleSubNodes('${escapeHtml(sid)}')" title="${escapeHtml(t('nodes.sub_toggle_title'))}">
        <td colspan="6">
          <div class="dev-ip-cell">
            <b>${escapeHtml(t('nodes.sub_group_label', { name: s.name }))}</b>
            <button type="button" class="hs-toggle" onclick="event.stopPropagation();toggleSubNodes('${escapeHtml(sid)}')">${arrow} ${escapeHtml(t('sub.node_cnt', { n: items.length }))}</button>
            ${statBadge}
            <span class="hint" style="margin:0">${escapeHtml(metaBits.join(' · '))}</span>
          </div>
        </td>
        <td class="actions-nowrap" onclick="event.stopPropagation()">
          <button id="sub-test-btn-${escapeHtml(sid)}" class="btn ${testingNow ? 'danger ' : ''}sm" onclick="testSubNodes('${escapeHtml(sid)}', '${escapeHtml(s.name)}')">${escapeHtml(testingNow ? t('nodes.sub_test_stop') : t('nodes.sub_test_btn'))}</button>
          <button class="btn secondary sm" onclick="updateSubscription('${escapeHtml(sid)}', '${escapeHtml(s.name)}')">${escapeHtml(t('sub.update_btn'))}</button>
        </td>
      </tr>
    `);
    for (const it of items) {
      subSectionRows.push(renderNodeRow(it.o, it.idx, true, !expanded));
    }
  }

  tb.innerHTML = manualRows.join('') + subSectionRows.join('');
}

async function saveNodeDetour(tag, detour) {
  try {
    await withLoading(t('nodes.detour_loading', { tag }), async () => {
      await api('/api/nodes/detour', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ tag, detour })
      });
      await refreshAll();
    });
    toast(detour ? t('nodes.detour_set_ok', { tag, via: detour }) : t('nodes.detour_clear_ok', { tag }));
  } catch (e) {
    toast(e.message, true);
    renderNodes();
  }
}

async function saveNodePort(tag, idx) {
  try {
    const raw = (document.getElementById('node-port-' + idx).value || '').trim();
    const prevPort = state.ports[tag] || 0;
    if (raw === '' && prevPort === 0) {
      const res = await withLoading(t('nodes.port_auto_loading', { tag }), async () => {
        const r = await api('/api/nodes/port', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag, auto: true }) });
        await refreshAll();
        return r;
      });
      toast(t('nodes.port_auto_ok', { tag, port: res.port || '' }));
      return;
    }
    const port = raw === '' ? 0 : parseInt(raw, 10);
    if (isNaN(port) || port < 0 || port > 65535) {
      throw new Error(t('nodes.port_invalid'));
    }
    await withLoading(t('nodes.port_sync_loading'), async () => {
      await api('/api/nodes/port', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag, port }) });
      await refreshAll();
    });
    toast(port > 0 ? t('nodes.port_bound', { tag, port }) : t('nodes.port_unbound', { tag }));
  } catch (e) { toast(e.message, true); }
}

async function autoAssignPorts() {
  try {
    await withLoading(t('nodes.auto_all_loading'), async () => {
      await api('/api/nodes/auto-ports', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ base_port: 20001, reassign_all: false }) });
      await refreshAll();
    });
    toast(t('nodes.auto_all_ok'));
  } catch (e) { toast(e.message, true); }
}

async function testSubNodes(subId, name) {
  if (subTestState[subId] && subTestState[subId].running) {
    subTestState[subId].cancelled = true;
    return;
  }
  const sub = (state.subscriptions || []).find(s => s.id === subId);
  if (!sub) return;
  const tagSet = new Set(sub.node_tags || []);
  const targets = [];
  state.outbounds.forEach((o, idx) => {
    if (!o || !tagSet.has(o.tag)) return;
    if (o.type === 'direct' || o.type === 'block' || o.type === 'urltest') return;
    targets.push({ tag: o.tag, idx });
  });
  if (!targets.length) return;

  const st = { running: true, cancelled: false, done: 0, total: targets.length, ok: 0, minMs: Infinity };
  subTestState[subId] = st;

  const syncUI = () => {
    const btn = document.getElementById('sub-test-btn-' + subId);
    if (btn) {
      btn.className = st.running ? 'btn danger sm' : 'btn sm';
      btn.textContent = st.running ? t('nodes.sub_test_stop') : t('nodes.sub_test_btn');
    }
    const stat = document.getElementById('sub-test-stat-' + subId);
    if (stat) {
      stat.classList.remove('hidden');
      if (st.running) {
        stat.className = 'badge info';
        stat.textContent = t('nodes.sub_test_prog', { done: st.done, total: st.total, ok: st.ok });
      } else {
        stat.className = 'badge ' + (st.ok > 0 ? 'ok' : 'err');
        stat.textContent = st.ok > 0 && st.minMs < Infinity
          ? t('nodes.sub_test_summary', { ok: st.ok, tested: st.done, min: st.minMs })
          : `${st.ok}/${st.done}`;
      }
    }
  };
  syncUI();

  let cursor = 0;
  const concurrency = Math.min(3, targets.length);
  const worker = async () => {
    while (cursor < targets.length && !st.cancelled) {
      const item = targets[cursor++];
      await testNode(item.tag, item.idx);
      const r = state.testResults[item.tag];
      st.done++;
      if (r && r.ok) {
        st.ok++;
        if (r.latency_ms > 0 && r.latency_ms < st.minMs) st.minMs = r.latency_ms;
      }
      syncUI();
    }
  };
  await Promise.all(Array.from({ length: concurrency }, worker));
  st.running = false;
  syncUI();
  let recUpd = 0, recEv = 0;
  if (st.done > 0) {
    try {
      const rec = await api('/api/subscriptions/reconcile-regions', { method: 'POST' });
      recUpd = rec.updated_groups || 0;
      recEv = rec.evicted || 0;
      if (recUpd > 0 || recEv > 0) {
        await refreshAll();
      }
    } catch (_) {}
  }
  if (st.cancelled) {
    toast(t('nodes.sub_test_stopped', { name, done: st.done, total: st.total, ok: st.ok }));
  } else if (st.ok > 0 && st.minMs < Infinity) {
    if (recUpd > 0 || recEv > 0) {
      toast(t('nodes.sub_test_done_reconciled', { name, ok: st.ok, total: st.total, min: st.minMs, upd: recUpd, ev: recEv }));
    } else {
      toast(t('nodes.sub_test_done', { name, ok: st.ok, total: st.total, min: st.minMs }));
    }
  } else {
    toast(t('nodes.sub_test_done_none', { name, total: st.total }), true);
  }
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
  if (cell) cell.innerHTML = `<span class="hint">${escapeHtml(t('nodes.testing'))}</span>`;
  try {
    const res = await fetch('/api/nodes/test', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag }) }).then(r => r.json());
    state.testResults[tag] = res;
    const curCell = document.getElementById('probe-' + idx);
    if (curCell) curCell.innerHTML = renderProbeHtml(res);
    if (res && res.ok && (res.unstable_region || (state.groups || []).some(g => g.tag === tag && g.locked_region))) {
      refreshAll();
    }
  } catch (e) {
    const curCell = document.getElementById('probe-' + idx);
    if (curCell) curCell.innerHTML = `<span class="badge err ellipsis ellipsis-probe" title="${escapeHtml(e.message)}">${escapeHtml(e.message)}</span>`;
  }
}

async function deleteNode(tag) {
  if (!confirm(t('nodes.del_confirm', { tag }))) return;
  try {
    await withLoading(t('nodes.del_loading', { tag }), async () => {
      await api('/api/nodes/delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag }) });
      await refreshAll();
    });
    toast(t('nodes.del_ok', { tag }));
  } catch (e) { toast(e.message, true); }
}

function renderRules() {
  const finalSel = document.getElementById('finalSelect');
  finalSel.innerHTML = outboundOptions(state.finalOutbound);
  const topBtn = document.getElementById('saveRulesBtn');
  if (topBtn) {
    topBtn.textContent = t('rules.save_btn');
  }
  const tb = document.getElementById('rulesBody');
  tb.innerHTML = state.rules.map((r, idx) => {
    const enabled = r.enabled !== false;
    const isDom = Array.isArray(r.domain_suffix) && r.domain_suffix.length > 0 && (!r.source_ip_cidr || !r.source_ip_cidr.length);
    const isDst = !isDom && Array.isArray(r.ip_cidr) && r.ip_cidr.length > 0 && (!r.source_ip_cidr || !r.source_ip_cidr.length);
    const isRS  = !isDom && !isDst && Array.isArray(r.rule_set) && r.rule_set.length > 0 && (!r.source_ip_cidr || !r.source_ip_cidr.length);
    const rType = isDom ? 'domain' : (isDst ? 'dst' : (isRS ? 'ruleset' : 'src'));
    const vals = isDom ? r.domain_suffix : (isDst ? r.ip_cidr : (isRS ? r.rule_set : (r.source_ip_cidr || [])));
    const ph = isDom ? t('rules.ph_domain') : (isDst ? t('rules.ph_dst') : (isRS ? t('rules.ph_ruleset') : t('rules.ph_src')));
    const isDirty = !!r._dirty;
    return `
    <tr class="${enabled ? '' : 'rule-disabled'}">
      <td>#${idx + 1}</td>
      <td>
        <label class="switch" title="${escapeHtml(enabled ? t('rules.toggle_off') : t('rules.toggle_on'))}">
          <input type="checkbox" data-rule-enabled="${idx}" ${enabled ? 'checked' : ''} onchange="onRuleToggle(${idx})" />
          <span class="slider"></span>
        </label>
      </td>
      <td><input data-rule-note="${idx}" value="${escapeHtml(r.note || '')}" placeholder="${escapeHtml(t('rules.note_ph'))}" oninput="markRulesDirty(${idx})" style="width:140px" /></td>
      <td>
        <select data-rule-type="${idx}" onchange="markRulesDirty(${idx})">
          <option value="domain" ${rType === 'domain' ? 'selected' : ''}>${escapeHtml(t('rules.opt_domain'))}</option>
          <option value="dst" ${rType === 'dst' ? 'selected' : ''}>${escapeHtml(t('rules.opt_dst'))}</option>
          <option value="ruleset" ${rType === 'ruleset' ? 'selected' : ''}>${escapeHtml(t('rules.opt_ruleset'))}</option>
          <option value="src" ${rType === 'src' ? 'selected' : ''}>${escapeHtml(t('rules.opt_src'))}</option>
        </select>
      </td>
      <td><input data-rule-cidr="${idx}" value="${escapeHtml(vals.join(', '))}" placeholder="${escapeHtml(ph)}" oninput="markRulesDirty(${idx})" style="width:100%" /></td>
      <td><select data-rule-ob="${idx}" onchange="markRulesDirty(${idx})">${outboundOptions(r.outbound)}</select></td>
      <td class="actions">
        <button id="rule-save-${idx}" class="btn ${isDirty ? '' : 'secondary '}sm" onclick="saveRules()">${escapeHtml(isDirty ? t('common.save_dirty') : t('common.save'))}</button>
        <button class="btn secondary sm" onclick="moveRule(${idx}, -1)">${escapeHtml(t('rules.move_up'))}</button>
        <button class="btn secondary sm" onclick="moveRule(${idx}, 1)">${escapeHtml(t('rules.move_down'))}</button>
        <button class="btn danger sm" onclick="removeRule(${idx})">${escapeHtml(t('common.delete'))}</button>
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
    rowBtn.textContent = t('common.save_dirty');
  }
  const topBtn = document.getElementById('saveRulesBtn');
  if (topBtn) {
    topBtn.textContent = t('rules.save_btn_dirty');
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
    toast(t('rules.toggle_blank_toast'));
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
    const newRow = { rule_set: ['geoip-cn'], outbound: 'direct', enabled: true, note: t('rules.geoip_note'), _dirty: true };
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
    topBtn.textContent = t('rules.save_btn_dirty');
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
    await withLoading(t('rules.save_loading'), async () => {
      await api('/api/rules/save', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ rules: payloadRules, final_outbound: state.finalOutbound })
      });
      await refreshAll();
    });
    toast(t('rules.save_ok'));
  } catch (e) { toast(e.message, true); }
}

function openImportModal() {
  document.getElementById('importText').value = '';
  const detourSel = document.getElementById('importDetourSelect');
  if (detourSel) detourSel.innerHTML = detourOptions('', '');
  document.getElementById('importModal').classList.remove('hidden');
}

async function submitImport() {
  try {
    const links = document.getElementById('importText').value;
    const replace = document.getElementById('importReplace').checked;
    const autoPortEl = document.getElementById('importAutoPort');
    const auto_port = autoPortEl ? autoPortEl.checked : false;
    const detourEl = document.getElementById('importDetourSelect');
    const detour = detourEl ? (detourEl.value || '') : '';
    const res = await withLoading(t('nodes.import_loading'), async () => {
      const r = await api('/api/nodes/import', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ links, apply: true, replace, auto_port, detour })
      });
      closeModals();
      await refreshAll();
      return r;
    });
    toast(t('nodes.import_ok', { n: res.imported.length }));
  } catch (e) { toast(e.message, true); }
}

function openNodeEditor(idx) {
  editingReplace = idx !== null;
  editingOldTag = editingReplace && state.outbounds[idx] ? (state.outbounds[idx].tag || '') : '';
  document.getElementById('nodeModalTitle').textContent = editingReplace ? t('nodes.json_edit_title') : t('nodes.json_new_title');
  const obj = editingReplace ? state.outbounds[idx] : {
    type: 'vless', tag: 'New-Node', server: '1.2.3.4', server_port: 443, uuid: ''
  };
  document.getElementById('nodeJsonText').value = JSON.stringify(obj, null, 2);
  document.getElementById('nodeModal').classList.remove('hidden');
}

async function submitNodeJson() {
  try {
    const outbound = JSON.parse(document.getElementById('nodeJsonText').value);
    await withLoading(t('nodes.json_save_loading'), async () => {
      await api('/api/nodes/save', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ outbound, replace: editingReplace, old_tag: editingOldTag })
      });
      closeModals();
      await refreshAll();
    });
    toast(t('nodes.json_save_ok'));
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
    toast(t('mod.dev_assigned', { ip, ob: outbound }));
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

let lastClashData = null;

function renderClashConnections(data) {
  if (!data) return;
  document.getElementById('clashTraffic').textContent = t('live.traffic', { up: fmtBytes(data.uploadTotal), down: fmtBytes(data.downloadTotal) });
  const conns = data.connections || [];
  const tb = document.getElementById('connBody');
  if (!conns.length) {
    tb.innerHTML = `<tr><td colspan="5" class="hint">${escapeHtml(t('live.no_conns'))}</td></tr>`;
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
}

async function loadClashConnections() {
  try {
    const data = await fetch('/api/clash/connections').then(r => r.json());
    lastClashData = data;
    renderClashConnections(data);
  } catch (e) {
    document.getElementById('connBody').innerHTML = `<tr><td colspan="5" class="hint">${escapeHtml(t('live.clash_err', { msg: e.message }))}</td></tr>`;
  }
}

async function closeAllConnections() {
  await fetch('/api/clash/connections', { method: 'DELETE' });
  toast(t('live.closed_toast'));
  loadClashConnections();
}

async function loadLogs() {
  try {
    const res = await api('/api/logs');
    const el = document.getElementById('logView');
    el.textContent = res.log || t('live.no_log');
    el.scrollTop = el.scrollHeight;
    if (res.logging) renderLoggingSettings(res.logging);
  } catch (e) { toast(e.message, true); }
}

function renderLoggingSettings(settings) {
  const toggle = document.getElementById('debugLogToggle');
  const status = document.getElementById('debugLogStatus');
  if (!toggle || !settings) return;
  toggle.checked = !!settings.enabled;
  if (status) {
    const max = fmtBytes(settings.max_bytes || 0);
    const size = fmtBytes(settings.bytes || 0);
    status.textContent = settings.enabled ? t('live.log_enabled', { size, max }) : t('live.log_disabled');
  }
}

async function loadLoggingSettings() {
  try {
    const res = await api('/api/logging');
    renderLoggingSettings(res.logging);
  } catch (e) { toast(e.message, true); }
}

async function setDebugLogging(enabled) {
  const toggle = document.getElementById('debugLogToggle');
  if (toggle) toggle.disabled = true;
  try {
    const res = await api('/api/logging', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enabled })
    });
    renderLoggingSettings(res.logging);
    toast(enabled ? t('live.log_enabled_toast') : t('live.log_disabled_toast'));
    await loadLogs();
  } catch (e) {
    if (toggle) toggle.checked = !enabled;
    toast(e.message, true);
  } finally {
    if (toggle) toggle.disabled = false;
  }
}

function fmtRelTime(isoStr) {
  return I18N.fmtLocaleTime(isoStr);
}

async function loadGroups() {
  try {
    const res = await api('/api/groups');
    state.groups = res.groups || [];
    renderGroups();
    syncAllInputTitles();
  } catch (e) { toast(e.message, true); }
}

function toggleGroupCard(tag) {
  state.grpExpanded[tag] = !state.grpExpanded[tag];
  try { localStorage.setItem('s8_grp_expanded', JSON.stringify(state.grpExpanded)); } catch (_) {}
  renderGroups();
}

function toggleAllGroups() {
  const groups = state.groups || [];
  const anyCollapsed = groups.some(g => !state.grpExpanded[g.tag]);
  for (const g of groups) {
    state.grpExpanded[g.tag] = anyCollapsed;
  }
  try { localStorage.setItem('s8_grp_expanded', JSON.stringify(state.grpExpanded)); } catch (_) {}
  renderGroups();
}

function renderGroups(opts = {}) {
  const wrap = document.getElementById('groupsList');
  if (!wrap) return;
  const toggleAllBtn = document.getElementById('btnToggleAllGroups');
  if (toggleAllBtn) {
    const anyCollapsed = (state.groups || []).some(g => !state.grpExpanded[g.tag]);
    toggleAllBtn.textContent = anyCollapsed ? t('grp.expand_all') : t('grp.collapse_all');
  }
  if (!state.groups || !state.groups.length) {
    wrap.innerHTML = `<p class="hint">${escapeHtml(t('grp.empty'))}</p>`;
    return;
  }
  const cards = state.groups.map((g, gi) => {
    const stLabel = g.strategy === 'latency' ? t('grp.strategy_latency') : t('grp.strategy_stable');
    const enBadge = g.enabled !== false ? `<span class="badge ok">${escapeHtml(t('grp.auto_on'))}</span>` : `<span class="badge warn">${escapeHtml(t('grp.auto_off'))}</span>`;
    const cur = g.effective_current || g.current || '-';
    const evalMeta = g.last_eval_at ? t('grp.last_eval', { ts: fmtRelTime(g.last_eval_at) }) : t('grp.wait_eval');
    const swMeta = g.last_switch_reason ? t('grp.last_sw', { ts: fmtRelTime(g.last_switch_at), reason: escapeHtml(g.last_switch_reason) }) : '';
    const metrics = g.members_metrics || [];
    const memberCnt = metrics.length || (g.members || []).length;
    const expanded = !!state.grpExpanded[g.tag];
    const arrow = expanded ? '▾' : '▸';
    let healthyCnt = 0;
    let sampledCnt = 0;
    for (const m of metrics) {
      if (m.sample_count > 0) {
        sampledCnt++;
        if (m.last_ok && m.score > 0 && m.consec_fails < (g.fail_threshold || 2)) healthyCnt++;
      }
    }
    const healthBadge = sampledCnt > 0
      ? `<span class="badge ${healthyCnt > 0 ? 'ok' : 'err'}">${escapeHtml(t('grp.healthy_cnt', { ok: healthyCnt, n: memberCnt }))}</span>`
      : '';
    const lockedCC = (g.locked_region || '').trim().toUpperCase();
    const lockBadge = lockedCC
      ? `<span class="badge info">🔒 ${escapeHtml(t('grp.locked_badge', { cc: regionLabel(lockedCC) }))}</span>`
      : '';
    let activityBadge = '';
    if (g.enabled !== false) {
      if ((g.active_conns || 0) > 0) {
        activityBadge = `<span class="badge ok">${escapeHtml(t('grp.mode_active', { n: g.active_conns }))}</span>`;
      } else if (g.idle_mode) {
        const effSec = g.effective_interval_sec || 300;
        const effMin = Math.max(1, Math.round(effSec / 60));
        activityBadge = `<span class="badge" title="${escapeHtml(t('grp.mode_idle_tip', { sec: effSec }))}">${escapeHtml(t('grp.mode_idle', { min: effMin }))}</span>`;
      }
    }
    const rows = metrics.map(m => {
      const isCur = m.tag === cur;
      let statusHtml = `<span class="badge">${escapeHtml(t('grp.st_pending'))}</span>`;
      if (m.sample_count > 0) {
        if (m.score <= 0 || m.consec_fails >= (g.fail_threshold || 2)) {
          statusHtml = `<span class="badge err" title="${escapeHtml(m.last_error || '')}">${escapeHtml(t('grp.st_err', { n: m.consec_fails }))}</span>`;
        } else if (!m.last_ok) {
          statusHtml = `<span class="badge warn" title="${escapeHtml(m.last_error || '')}">${escapeHtml(t('grp.st_flaky'))}</span>`;
        } else {
          statusHtml = `<span class="badge ok">${escapeHtml(t('grp.st_ok'))}</span>`;
        }
      }
      const mCC = (m.country_code || '').trim().toUpperCase();
      const mFlag = countryFlag(mCC);
      const geoTip = [m.exit_ip, m.country || mCC, m.city, m.org].filter(Boolean).join(' · ');
      let geoBadge = '';
      if (m.unstable_region) {
        const seen = Array.isArray(m.seen_countries) && m.seen_countries.length ? m.seen_countries.join('/') : mCC;
        geoBadge = ` <span class="badge err" title="${escapeHtml(geoTip)}">⚠ ${escapeHtml(t('grp.region_unstable', { ccs: seen }))}</span>`;
      } else if (mCC) {
        if (m.region_mismatch && lockedCC) {
          geoBadge = ` <span class="badge err" title="${escapeHtml(geoTip)}">${escapeHtml(mFlag ? mFlag + ' ' : '')}${escapeHtml(t('grp.region_mismatch', { cc: mCC, locked: lockedCC }))}</span>`;
        } else {
          const locLabel = [mCC, m.city].filter(Boolean).join(' · ');
          geoBadge = ` <span class="badge info" title="${escapeHtml(geoTip)}">${escapeHtml(mFlag ? mFlag + ' ' : '')}${escapeHtml(locLabel)}</span>`;
        }
      }
      const geoSub = (m.exit_ip || m.org)
        ? `<span class="sub-meta ellipsis ellipsis-addr" title="${escapeHtml(geoTip)}">${escapeHtml([m.exit_ip, m.org].filter(Boolean).join(' · '))}</span>`
        : '';
      const succPct = m.sample_count > 0 ? Math.round((m.success_rate || 0) * 100) + '%' : '-';
      const latStr = m.sample_count > 0 && m.avg_latency_ms > 0 ? `${m.avg_latency_ms} ms (±${m.jitter_ms || 0})` : '-';
      const lastStr = m.sample_count > 0 ? (m.last_ok ? `${m.last_latency_ms} ms` : t('grp.timeout')) : '-';
      const scoreCls = m.score >= 80 ? 'ok' : (m.score > 0 ? 'warn' : 'err');
      return `
        <tr>
          <td><b>${escapeHtml(m.tag)}</b> ${isCur ? `<span class="badge ok">${escapeHtml(t('grp.active_badge'))}</span>` : ''}${geoBadge}${geoSub}</td>
          <td>${m.sample_count > 0 ? `<span class="badge ${scoreCls}">${m.score.toFixed(1)}</span>` : '-'}</td>
          <td>${succPct} <small class="hint">${escapeHtml(t('grp.samples', { n: m.sample_count }))}</small></td>
          <td><code>${latStr}</code></td>
          <td>${escapeHtml(lastStr)}</td>
          <td>${statusHtml}</td>
          <td>
            ${isCur ? `<span class="hint">${escapeHtml(t('grp.in_use'))}</span>` : `<button class="btn secondary sm" onclick="selectGroupMember('${escapeHtml(g.tag)}', '${escapeHtml(m.tag)}')">${escapeHtml(t('grp.set_cur'))}</button>`}
          </td>
        </tr>
      `;
    }).join('');
    const histHtml = (g.switch_history && g.switch_history.length)
      ? `<div class="hint" style="margin-top:8px">${escapeHtml(t('grp.history_label'))}` + g.switch_history.slice(0, 4).map(h =>
          `${fmtRelTime(h.at)} <code>${escapeHtml(h.from || '-')}</code> → <code>${escapeHtml(h.to)}</code> (${escapeHtml(h.reason)})`
        ).join('; ') + `</div>`
      : '';
    const geoProg = groupGeoProgress[g.tag];
    const geoBtnText = geoProg ? t('grp.probe_geo_prog', geoProg) : t('grp.probe_geo_btn');
    const geoBtnDisabled = geoProg ? ' disabled' : '';
    const innerHtml = `
        <div class="group-head" style="cursor:pointer;${expanded ? '' : 'margin-bottom:0'}" onclick="toggleGroupCard('${escapeHtml(g.tag)}')" title="${escapeHtml(t('grp.toggle_title'))}">
          <div>
            <b style="font-size:15px">${escapeHtml(g.tag)}</b>
            <button type="button" class="hs-toggle" onclick="event.stopPropagation();toggleGroupCard('${escapeHtml(g.tag)}')">${arrow} ${escapeHtml(t('grp.members_cnt', { n: memberCnt }))}</button>
            ${lockBadge}
            ${healthBadge}
            ${activityBadge}
            <span class="badge">${escapeHtml(stLabel)}</span>
            ${enBadge}
            <span class="badge ok">${escapeHtml(t('grp.cur_badge', { cur }))}</span>
            <span class="sub-meta">${escapeHtml(t('grp.meta_line', { intv: g.interval_sec || 60, fail: g.fail_threshold || 2, cool: g.cooldown_sec || 300, margin: g.switch_margin_pct || 25, eval: evalMeta, sw: '' }))}${swMeta}</span>
          </div>
          <div class="actions" onclick="event.stopPropagation()">
            <button id="grp-geo-btn-${gi}" class="btn secondary sm"${geoBtnDisabled} onclick="probeGroupGeo(${gi})">${escapeHtml(geoBtnText)}</button>
            <button class="btn sm" onclick="evaluateGroup('${escapeHtml(g.tag)}')">${escapeHtml(t('grp.eval_one'))}</button>
            <button class="btn secondary sm" onclick="openGroupModal(${gi})">${escapeHtml(t('common.edit'))}</button>
            <button class="btn danger sm" onclick="deleteGroup('${escapeHtml(g.tag)}')">${escapeHtml(t('common.delete'))}</button>
          </div>
        </div>
        <div class="${expanded ? '' : 'hidden'}">
          <table>
            <thead>
              <tr>
                <th>${escapeHtml(t('grp.th_member'))}</th>
                <th>${escapeHtml(t('grp.th_score'))}</th>
                <th>${escapeHtml(t('grp.th_succ'))}</th>
                <th>${escapeHtml(t('grp.th_lat'))}</th>
                <th>${escapeHtml(t('grp.th_last'))}</th>
                <th>${escapeHtml(t('grp.th_health'))}</th>
                <th>${escapeHtml(t('grp.th_action'))}</th>
              </tr>
            </thead>
            <tbody>${rows}</tbody>
          </table>
          ${histHtml}
        </div>
      `;
    return { tag: g.tag, innerHtml };
  });

  if (opts.live) {
    const existing = wrap.querySelectorAll(':scope > .group-card');
    if (existing.length === cards.length && Array.from(existing).every((el, idx) => el.dataset.groupTag === cards[idx].tag)) {
      cards.forEach((c, idx) => {
        const el = existing[idx];
        if (el.dataset.cardHtml !== c.innerHtml) {
          el.innerHTML = c.innerHtml;
          el.dataset.cardHtml = c.innerHtml;
        }
      });
      return;
    }
  }

  wrap.innerHTML = cards.map(c => `<div class="group-card" data-group-tag="${escapeHtml(c.tag)}">${c.innerHtml}</div>`).join('');
  wrap.querySelectorAll(':scope > .group-card').forEach((el, idx) => {
    if (cards[idx]) el.dataset.cardHtml = cards[idx].innerHtml;
  });
}

function openGroupModal(idx) {
  const g = (idx !== null && state.groups[idx]) ? state.groups[idx] : null;
  editingGroupOldTag = g ? g.tag : '';
  document.getElementById('groupModalTitle').textContent = g ? t('grp.modal_edit', { tag: g.tag }) : t('grp.modal_new');
  document.getElementById('grpTagInput').value = g ? g.tag : t('grp.default_name');
  document.getElementById('grpStrategySelect').value = g ? (g.strategy || 'stable') : 'stable';
  const regEl = document.getElementById('grpLockedRegionInput');
  if (regEl) regEl.value = g ? (g.locked_region || '') : '';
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
  box.innerHTML = candidates.map(o => {
    const tr = state.testResults[o.tag];
    const cc = tr && tr.ok && tr.country_code ? tr.country_code.toUpperCase() : '';
    const geoTag = cc ? ` <span class="badge info">${escapeHtml(countryFlag(cc) ? countryFlag(cc) + ' ' : '')}${escapeHtml(cc)}</span>` : '';
    return `
      <label class="member-chk">
        <input type="checkbox" class="grp-mem-chk" value="${escapeHtml(o.tag)}" ${selected[o.tag] ? 'checked' : ''} />
        <span>${escapeHtml(o.tag)}${geoTag} <small class="hint">(${escapeHtml(o.type)})</small></span>
      </label>
    `;
  }).join('');
  document.getElementById('groupModal').classList.remove('hidden');
  syncAllInputTitles();
}

async function submitGroupModal() {
  try {
    const tag = document.getElementById('grpTagInput').value.trim();
    const strategy = document.getElementById('grpStrategySelect').value;
    const locked_region = ((document.getElementById('grpLockedRegionInput') || {}).value || '').trim().toUpperCase();
    const interval_sec = parseInt(document.getElementById('grpIntervalInput').value, 10) || 60;
    const fail_threshold = parseInt(document.getElementById('grpFailInput').value, 10) || 2;
    const cooldown_sec = parseInt(document.getElementById('grpCooldownInput').value, 10);
    const switch_margin_pct = parseInt(document.getElementById('grpMarginInput').value, 10) || 25;
    const enabled = !!document.getElementById('grpEnabledChk').checked;
    const members = [];
    document.querySelectorAll('.grp-mem-chk:checked').forEach(el => members.push(el.value));
    if (!tag) throw new Error(t('grp.err_no_tag'));
    if (!members.length) throw new Error(t('grp.err_no_members'));

    await withLoading(t('grp.save_loading', { tag }), async () => {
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
          locked_region,
          enabled
        })
      });
      closeModals();
      await refreshAll();
    });
    toast(t('grp.save_ok', { tag }));
  } catch (e) { toast(e.message, true); }
}

async function deleteGroup(tag) {
  if (!confirm(t('grp.del_confirm', { tag }))) return;
  try {
    await withLoading(t('grp.del_loading', { tag }), async () => {
      await api('/api/groups/delete', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag }) });
      await refreshAll();
    });
    toast(t('grp.del_ok', { tag }));
  } catch (e) { toast(e.message, true); }
}

async function selectGroupMember(tag, member) {
  try {
    await api('/api/groups/select', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag, member }) });
    toast(t('grp.sw_ok', { tag, member }));
    loadGroups();
  } catch (e) { toast(e.message, true); }
}

async function probeGroupGeo(gi) {
  const g = state.groups && state.groups[gi];
  if (!g || !(g.members || []).length) return;
  const members = g.members.filter(m => m && m !== 'direct');
  if (!members.length) return;
  if (groupGeoProgress[g.tag]) return;
  const btn = document.getElementById('grp-geo-btn-' + gi);
  if (btn && btn.disabled) return;
  let done = 0, ok = 0;
  groupGeoProgress[g.tag] = { done: 0, total: members.length };
  const setBtn = () => {
    groupGeoProgress[g.tag] = { done, total: members.length };
    const b = document.getElementById('grp-geo-btn-' + gi);
    if (!b) return;
    b.disabled = true;
    b.textContent = t('grp.probe_geo_prog', { done, total: members.length });
  };
  setBtn();
  try {
    let cursor = 0;
    const concurrency = Math.min(3, members.length);
    const worker = async () => {
      while (cursor < members.length) {
        const tag = members[cursor++];
        try {
          const res = await fetch('/api/nodes/test', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ tag })
          }).then(r => r.json());
          state.testResults[tag] = res;
          if (res && res.ok) ok++;
        } catch (_) {}
        done++;
        setBtn();
      }
    };
    await Promise.all(Array.from({ length: concurrency }, worker));
    let ev = 0;
    try {
      const rec = await api('/api/subscriptions/reconcile-regions', { method: 'POST' });
      ev = rec.evicted || 0;
    } catch (_) {}
    delete groupGeoProgress[g.tag];
    await refreshAll();
    toast(t('grp.probe_geo_done', { tag: g.tag, ok, total: members.length, ev }));
  } finally {
    delete groupGeoProgress[g.tag];
  }
}

async function evaluateGroup(tag) {
  try {
    toast(t('grp.eval_one_toast', { tag }));
    const res = await api('/api/groups/evaluate', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tag }) });
    state.groups = res.groups || [];
    renderGroups();
    toast(t('grp.eval_one_done', { tag }));
  } catch (e) { toast(e.message, true); }
}

async function evaluateAllGroups() {
  try {
    toast(t('grp.eval_all_toast'));
    const res = await api('/api/groups/evaluate', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({}) });
    state.groups = res.groups || [];
    renderGroups();
    toast(t('grp.eval_all_done'));
  } catch (e) { toast(e.message, true); }
}

// ===== 云端备份与恢复 =====
let syncState = { settings: null, profiles: [], snapshots: [], browseProfile: '', adminInvites: [], adminUsers: [] };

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
    toast(t('sync.read_err', { msg: e.message }), true);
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
      const roleBadge = s.is_admin ? ` <span class="badge warn">${escapeHtml(t('sync.admin_badge'))}</span>` : '';
      const lastSync = s.last_synced_at
        ? t('sync.last_sync', { ts: escapeHtml(s.last_synced_at), reason: escapeHtml(s.last_reason || t('sync.sync_word')), snap: s.last_snap_id ? ' · ' + escapeHtml(s.last_snap_id) : '' })
        : escapeHtml(t('sync.never_synced'));
      const errHtml = s.last_error ? ` <span class="badge err" title="${escapeHtml(s.last_error)}">${escapeHtml(t('sync.last_err', { err: s.last_error }))}</span>` : '';
      bar.innerHTML = `<span class="badge ok">${escapeHtml(t('sync.logged_in'))}</span>${roleBadge} <span>${escapeHtml(t('sync.bar_account'))}<code>${escapeHtml(s.username)}</code></span> · <span>${escapeHtml(t('sync.bar_device'))}<code>${escapeHtml(s.profile || 's8-main')}</code></span> · <span>${lastSync}</span>${errHtml}`;
    } else {
      bar.innerHTML = `<span class="badge warn">${escapeHtml(t('sync.not_logged_in'))}</span> <span>${escapeHtml(t('sync.not_logged_in_hint'))}</span>`;
    }
  }

  const sel = document.getElementById('syncBrowseProfile');
  if (sel && sel.options.length === 0) {
    const own = s.profile || 's8-main';
    sel.innerHTML = `<option value="${escapeHtml(own)}">${escapeHtml(own)} (${escapeHtml(t('sync.this_dev'))})</option>`;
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
    toast(t('sync.saved_toast'));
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
    if (!username || !password) throw new Error(t('sync.err_user_pwd'));
    const res = await withLoading(t('sync.login_loading'), () => api('/api/sync/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ endpoint, username, password, profile })
    }));
    syncState.settings = res.settings;
    renderSyncSettings();
    const cnt = (res.profiles || []).length;
    toast(t('sync.login_ok', { user: res.settings.username, cnt }));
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
    if (!username) throw new Error(t('sync.err_no_user'));
    if (password.length < 6) throw new Error(t('sync.err_pwd_len'));
    if (password !== password2) throw new Error(t('sync.err_pwd_diff'));
    if (!invite_code) throw new Error(t('sync.err_no_invite'));

    const res = await withLoading(t('sync.reg_loading'), () => api('/api/sync/register', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ endpoint, username, password, invite_code, profile })
    }));
    syncState.settings = res.settings;
    closeModals();
    renderSyncSettings();
    toast(t('sync.reg_ok', { user: res.settings.username }));
    await loadCloudOverview();
  } catch (e) { toast(e.message, true); }
}

async function logoutCloudAccount() {
  if (!confirm(t('sync.logout_confirm'))) return;
  try {
    const res = await api('/api/sync/logout', { method: 'POST' });
    syncState.settings = res.settings;
    syncState.profiles = [];
    syncState.snapshots = [];
    renderSyncSettings();
    const tb = document.getElementById('syncSnapshotsBody');
    if (tb) tb.innerHTML = `<tr><td colspan="6" class="hint">${escapeHtml(t('sync.logout_empty'))}</td></tr>`;
    toast(t('sync.logout_ok'));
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
    if (!old_password) throw new Error(t('sync.err_old_pwd'));
    if (new_password.length < 6) throw new Error(t('sync.err_new_pwd_len'));
    if (new_password !== new_password2) throw new Error(t('sync.err_new_pwd_diff'));

    const res = await withLoading(t('sync.chg_pwd_loading'), () => api('/api/sync/change-password', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ old_password, new_password })
    }));
    syncState.settings = res.settings;
    closeModals();
    renderSyncSettings();
    toast(t('sync.chg_pwd_ok'));
    await loadCloudOverview();
  } catch (e) { toast(e.message, true); }
}

async function testCloudSync() {
  try {
    const endpoint = document.getElementById('syncEndpoint').value.trim();
    const res = await withLoading(t('sync.test_loading'), () => api('/api/sync/test', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ endpoint })
    }));
    const authMsg = res.auth_ok ? t('sync.test_auth_ok', { user: res.username, cnt: res.profile_count }) : t('sync.test_online');
    toast(t('sync.test_ok', { ms: res.latency_ms, msg: authMsg }));
  } catch (e) { toast(e.message, true); }
}

function renderSyncProfilesSelect() {
  const own = (syncState.settings && syncState.settings.profile) || 's8-main';
  const sel = document.getElementById('syncBrowseProfile');
  if (!sel) return;
  const prev = sel.value || syncState.browseProfile || own;
  const seen = new Set();
  const opts = [];
  const addOpt = (p, label) => {
    if (!p || seen.has(p)) return;
    seen.add(p);
    opts.push(`<option value="${escapeHtml(p)}" ${p === prev ? 'selected' : ''}>${escapeHtml(label)}</option>`);
  };
  const ownInfo = (syncState.profiles || []).find(x => x.profile === own);
  addOpt(own, t('sync.this_dev_cnt', { p: own, n: ownInfo ? ownInfo.count : 0 }));
  for (const p of (syncState.profiles || [])) {
    addOpt(p.profile, t('sync.other_dev_cnt', { p: p.profile, n: p.count }));
  }
  sel.innerHTML = opts.join('');
  syncState.browseProfile = sel.value;
}

async function loadCloudOverview() {
  if (!syncState.settings || !syncState.settings.logged_in) {
    const tb = document.getElementById('syncSnapshotsBody');
    if (tb) tb.innerHTML = `<tr><td colspan="6" class="hint">${escapeHtml(t('sync.login_prompt'))}</td></tr>`;
    return;
  }
  try {
    const profRes = await api('/api/sync/profiles');
    syncState.profiles = profRes.profiles || [];
    renderSyncProfilesSelect();
    await loadSyncSettings();
    await loadCloudSnapshots();
    if (syncState.settings && syncState.settings.is_admin) {
      await loadAdminPanel();
    }
  } catch (e) {
    const tb = document.getElementById('syncSnapshotsBody');
    if (tb) tb.innerHTML = `<tr><td colspan="6" class="hint">${escapeHtml(t('sync.load_list_err', { msg: e.message }))}</td></tr>`;
  }
}

function renderCloudSnapshots() {
  const profile = syncState.browseProfile || (syncState.settings && syncState.settings.profile) || 's8-main';
  const tb = document.getElementById('syncSnapshotsBody');
  if (!tb) return;
  if (!syncState.settings || !syncState.settings.logged_in) {
    tb.innerHTML = `<tr><td colspan="6" class="hint">${escapeHtml(t('sync.login_prompt'))}</td></tr>`;
    return;
  }
  if (!syncState.snapshots.length) {
    tb.innerHTML = `<tr><td colspan="6" class="hint">${t('sync.no_snaps', { p: escapeHtml(profile) })}</td></tr>`;
    return;
  }
  tb.innerHTML = syncState.snapshots.map((s, idx) => {
    const sum = s.summary || {};
    const sumText = t('sync.snap_summary', { nodes: sum.nodes || 0, xray: sum.xray_nodes || 0, rules: sum.rules || 0, groups: sum.groups || 0, devices: sum.devices || 0 });
    const ts = s.created_at ? I18N.fmtLocaleDateTime(s.created_at) : '-';
    const latestBadge = idx === 0 ? ` <span class="badge ok">${escapeHtml(t('sync.badge_latest'))}</span>` : '';
    const modeBadge = s.auto ? `<span class="badge">${escapeHtml(t('sync.badge_auto'))}</span>` : `<span class="badge warn">${escapeHtml(t('sync.badge_manual'))}</span>`;
    const shortHash = s.sha256 ? s.sha256.slice(0, 10) : '-';
    return `
    <tr>
      <td><code>${escapeHtml(s.id)}</code>${latestBadge}<span class="sub-meta">${escapeHtml(ts)}</span></td>
      <td>${modeBadge}</td>
      <td>${escapeHtml(s.note || '-')}</td>
      <td>${escapeHtml(sumText)}</td>
      <td>${fmtBytes(s.size || 0)}<span class="sub-meta"><code>${escapeHtml(shortHash)}</code></span></td>
      <td class="actions-nowrap">
        <button class="btn sm" onclick="restoreCloudSnapshot('${escapeHtml(s.id)}')">${escapeHtml(t('sync.restore_this'))}</button>
        <button class="btn danger sm" onclick="deleteCloudSnapshot('${escapeHtml(s.id)}')">${escapeHtml(t('common.delete'))}</button>
      </td>
    </tr>`;
  }).join('');
}

async function loadCloudSnapshots() {
  const sel = document.getElementById('syncBrowseProfile');
  const profile = (sel && sel.value) || (syncState.settings && syncState.settings.profile) || 's8-main';
  syncState.browseProfile = profile;
  const tb = document.getElementById('syncSnapshotsBody');
  try {
    const res = await api('/api/sync/snapshots?profile=' + encodeURIComponent(profile));
    syncState.snapshots = res.snapshots || [];
    renderCloudSnapshots();
  } catch (e) {
    tb.innerHTML = `<tr><td colspan="6" class="hint">${escapeHtml(t('sync.read_snaps_err', { msg: e.message }))}</td></tr>`;
  }
}

async function uploadCloudSnapshot() {
  try {
    const note = document.getElementById('syncNoteInput').value.trim();
    const force = document.getElementById('syncForceChk').checked;
    const res = await withLoading(t('sync.upload_loading'), () => api('/api/sync/upload', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ note, force })
    }));
    syncState.settings = res.settings;
    renderSyncSettings();
    const r = res.result || {};
    if (r.skipped) {
      toast(t('sync.upload_skipped'));
    } else {
      document.getElementById('syncNoteInput').value = '';
      toast(t('sync.upload_ok', { user: r.username || '', profile: r.profile, id: (r.snapshot && r.snapshot.id) ? r.snapshot.id : '', total: r.total || '-' }));
    }
    await loadCloudOverview();
  } catch (e) { toast(e.message, true); }
}

async function restoreCloudSnapshot(snapId) {
  const profile = syncState.browseProfile || (syncState.settings && syncState.settings.profile) || 's8-main';
  const label = snapId === 'latest' ? t('sync.restore_label_latest', { p: profile }) : t('sync.restore_label_id', { p: profile, id: snapId });
  if (!confirm(t('sync.restore_confirm', { label }))) return;
  try {
    const res = await withLoading(t('sync.restore_loading', { label }), () => api('/api/sync/restore', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ profile, id: snapId })
    }));
    syncState.settings = res.settings;
    renderSyncSettings();
    const sum = res.summary || {};
    await refreshAll();
    toast(t('sync.restore_ok', { nodes: sum.nodes || 0, rules: sum.rules || 0, groups: sum.groups || 0, devices: sum.devices || 0 }));
  } catch (e) { toast(e.message, true); }
}

async function deleteCloudSnapshot(snapId) {
  const profile = syncState.browseProfile || (syncState.settings && syncState.settings.profile) || 's8-main';
  if (!confirm(t('sync.del_snap_confirm', { p: profile, id: snapId }))) return;
  try {
    await withLoading(t('sync.del_snap_loading'), () => api('/api/sync/delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ profile, id: snapId })
    }));
    toast(t('sync.del_snap_ok', { id: snapId }));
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
  if (!confirm(t('sync.local_import_confirm', { name: file.name }))) return;
  try {
    const content = await file.text();
    const res = await withLoading(t('sync.local_import_loading'), () => api('/api/sync/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content })
    }));
    syncState.settings = res.settings;
    renderSyncSettings();
    const sum = res.summary || {};
    await refreshAll();
    toast(t('sync.local_import_ok', { nodes: sum.nodes || 0, rules: sum.rules || 0, groups: sum.groups || 0 }));
  } catch (e) { toast(e.message, true); }
}

// ===== 管理员：邀请码与账号管理 =====
function formatInviteStatus(st) {
  if (st === 'active') return `<span class="badge ok">${escapeHtml(t('adm.st_active'))}</span>`;
  if (st === 'disabled') return `<span class="badge warn">${escapeHtml(t('adm.st_disabled'))}</span>`;
  if (st === 'exhausted') return `<span class="badge">${escapeHtml(t('adm.st_exhausted'))}</span>`;
  if (st === 'expired') return `<span class="badge err">${escapeHtml(t('adm.st_expired'))}</span>`;
  return `<span class="badge">${escapeHtml(st || '-')}</span>`;
}

async function loadAdminPanel() {
  if (!syncState.settings || !syncState.settings.is_admin) return;
  try {
    const [invRes, usrRes] = await Promise.all([
      api('/api/sync/admin/invites'),
      api('/api/sync/admin/users')
    ]);
    syncState.adminInvites = invRes.invites || [];
    syncState.adminUsers = usrRes.users || [];
    renderAdminInvites(syncState.adminInvites);
    renderAdminUsers(syncState.adminUsers);
  } catch (e) {
    toast(t('adm.load_err', { msg: e.message }), true);
  }
}

function renderAdminInvites(list) {
  const tb = document.getElementById('adminInvitesBody');
  if (!tb) return;
  if (!list.length) {
    tb.innerHTML = `<tr><td colspan="6" class="hint">${escapeHtml(t('adm.no_invites'))}</td></tr>`;
    return;
  }
  tb.innerHTML = list.map(inv => {
    const maxTxt = inv.max_uses > 0 ? inv.max_uses : t('adm.unlimited');
    const usedBy = (inv.used_by && inv.used_by.length) ? ` · ${inv.used_by.join(', ')}` : '';
    const expTxt = inv.expires_at ? I18N.fmtLocaleDateTime(inv.expires_at) : t('adm.never_exp');
    const toggleLabel = inv.enabled ? t('adm.disable_btn') : t('adm.enable_btn');
    const toggleNext = inv.enabled ? 'false' : 'true';
    const safeCode = escapeHtml(inv.code);
    return `
    <tr>
      <td><code>${safeCode}</code> <button class="btn secondary sm" onclick="copyText('${safeCode}', t('adm.copy_inv_label'))">${escapeHtml(t('common.copy'))}</button></td>
      <td>${formatInviteStatus(inv.status)}</td>
      <td>${inv.used_count || 0} / ${escapeHtml(maxTxt)}<span class="sub-meta">${escapeHtml(usedBy || t('adm.unused'))}</span></td>
      <td>${escapeHtml(expTxt)}</td>
      <td>${escapeHtml(inv.note || '-')}</td>
      <td class="actions-nowrap">
        <button class="btn secondary sm" onclick="toggleAdminInvite('${safeCode}', ${toggleNext})">${escapeHtml(toggleLabel)}</button>
        <button class="btn danger sm" onclick="deleteAdminInvite('${safeCode}')">${escapeHtml(t('common.delete'))}</button>
      </td>
    </tr>`;
  }).join('');
}

function renderAdminUsers(list) {
  const tb = document.getElementById('adminUsersBody');
  if (!tb) return;
  if (!list.length) {
    tb.innerHTML = `<tr><td colspan="5" class="hint">${escapeHtml(t('adm.no_users'))}</td></tr>`;
    return;
  }
  tb.innerHTML = list.map(u => {
    const roleBadge = u.role === 'admin' ? `<span class="badge warn">${escapeHtml(t('sync.admin_badge'))}</span>` : `<span class="badge">${escapeHtml(t('sync.user_badge'))}</span>`;
    const ts = u.created_at ? I18N.fmtLocaleDateTime(u.created_at) : '-';
    return `
    <tr>
      <td><code>${escapeHtml(u.username)}</code></td>
      <td>${roleBadge}</td>
      <td>${escapeHtml(t('adm.dev_count', { n: u.device_count || 0 }))}</td>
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
      copyText(created, t('adm.copy_new_inv_label'));
    } else {
      toast(t('adm.inv_created'));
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
    toast(t('adm.inv_toggled', { code, act: enabled ? t('adm.enable_btn') : t('adm.disable_btn') }));
    await loadAdminPanel();
  } catch (e) { toast(e.message, true); }
}

async function deleteAdminInvite(code) {
  if (!confirm(t('adm.inv_del_confirm', { code }))) return;
  try {
    await api('/api/sync/admin/invites/delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code })
    });
    toast(t('adm.inv_del_ok', { code }));
    await loadAdminPanel();
  } catch (e) { toast(e.message, true); }
}

function extractLangReleaseNotes(raw, lang) {
  const text = String(raw || '').replace(/\r\n/g, '\n').trim();
  if (!text) return '';
  const lines = text.split('\n');
  const preamble = [];
  const sections = { zh: [], en: [] };
  const footer = [];
  let curLang = null;
  let curLevel = 0;
  let seenLangHeading = false;

  for (const line of lines) {
    const trimmed = line.trim();
    if (/^\*\*Full Changelog\*\*\s*:/i.test(trimmed)) {
      footer.push(trimmed);
      continue;
    }
    const hm = trimmed.match(/^(#{1,6})\s+(.+)$/);
    if (hm) {
      const level = hm[1].length;
      const title = hm[2].trim();
      if (/^(简体中文|繁體中文|中文|chinese(\b|$))/i.test(title)) {
        curLang = 'zh';
        curLevel = level;
        seenLangHeading = true;
        continue;
      }
      if (/^(english(\b|$)|英文)/i.test(title)) {
        curLang = 'en';
        curLevel = level;
        seenLangHeading = true;
        continue;
      }
      if (curLang && level <= curLevel) {
        curLang = null;
      }
    }
    if (curLang) {
      sections[curLang].push(line);
    } else if (!seenLangHeading) {
      preamble.push(line);
    } else {
      footer.push(line);
    }
  }

  const target = lang === 'en' ? 'en' : 'zh';
  const hasBoth = sections.zh.some(l => l.trim()) && sections.en.some(l => l.trim());
  if (!hasBoth) return text;

  const out = [];
  for (const line of preamble) {
    if (target === 'zh') {
      out.push(line.replace(/^(#{1,6}\s+)What's Changed\b/i, '$1更新说明'));
    } else {
      out.push(line);
    }
  }
  out.push(...sections[target]);
  if (footer.length) {
    out.push('');
    for (const line of footer) {
      if (target === 'zh') {
        out.push(line.replace(/^\*\*Full Changelog\*\*\s*:\s*/i, '**完整变更对比**：'));
      } else {
        out.push(line);
      }
    }
  }
  return out.join('\n').trim();
}

function renderReleaseNotesMarkdown(md) {
  const fmtInline = (raw) => {
    const codes = [];
    const withCodeSlots = String(raw || '').replace(/`([^`]+)`/g, (_, c) => {
      const idx = codes.push(`<code>${escapeHtml(c)}</code>`) - 1;
      return `\u0000CODE${idx}\u0000`;
    });
    let s = escapeHtml(withCodeSlots);
    const links = [];
    s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, (_, label, href) => {
      const idx = links.push(`<a href="${href}" target="_blank" rel="noopener">${label}</a>`) - 1;
      return `\u0000LINK${idx}\u0000`;
    });
    s = s.replace(/(https?:\/\/[^\s<]+)/g, (href) => {
      const clean = href.replace(/[.,;:!?)]+$/, '');
      const trail = href.slice(clean.length);
      const idx = links.push(`<a href="${clean}" target="_blank" rel="noopener">${clean}</a>`) - 1;
      return `\u0000LINK${idx}\u0000${trail}`;
    });
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/\u0000LINK(\d+)\u0000/g, (_, i) => links[Number(i)]);
    s = s.replace(/\u0000CODE(\d+)\u0000/g, (_, i) => codes[Number(i)]);
    return s;
  };

  const lines = String(md || '').replace(/\r\n/g, '\n').split('\n');
  const html = [];
  let inList = false;
  const closeList = () => {
    if (inList) {
      html.push('</ul>');
      inList = false;
    }
  };
  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line) {
      closeList();
      continue;
    }
    if (/^-{3,}$/.test(line)) {
      closeList();
      html.push('<hr class="rn-hr" />');
      continue;
    }
    const hm = line.match(/^(#{1,6})\s+(.+)$/);
    if (hm) {
      closeList();
      const cls = hm[1].length <= 2 ? 'rn-h2' : 'rn-h3';
      html.push(`<div class="${cls}">${fmtInline(hm[2])}</div>`);
      continue;
    }
    const lm = line.match(/^[-*]\s+(.+)$/);
    if (lm) {
      if (!inList) {
        html.push('<ul class="rn-list">');
        inList = true;
      }
      html.push(`<li>${fmtInline(lm[1])}</li>`);
      continue;
    }
    closeList();
    html.push(`<p class="rn-p">${fmtInline(line)}</p>`);
  }
  closeList();
  return html.join('');
}

let lastUpdateInfo = null;

function renderUpdateInfo(u) {
  if (!u) return;
  const hint = document.getElementById('updateStatusHint');
  const notesBox = document.getElementById('updateNotesBox');
  const btnPanel = document.getElementById('btnUpgradePanel');
  const btnFull = document.getElementById('btnUpgradeFull');
  const verBadge = document.getElementById('panelVerBadge');
  if (verBadge) verBadge.textContent = u.current_version || 'dev';
  const viaTxt = u.via ? t('upd.via', { via: u.via }) : '';
  const pub = u.published_at ? u.published_at.replace('T', ' ').replace('Z', ' UTC') : '';
  if (u.has_update) {
    hint.innerHTML = `<span class="badge ok">${escapeHtml(t('upd.new_badge', { ver: u.latest_version }))}</span> ${t('upd.new_detail', { cur: escapeHtml(u.current_version), pub: escapeHtml(pub), via: escapeHtml(viaTxt), url: escapeHtml(u.release_url) })}`;
    if (btnPanel && u.panel_asset) {
      btnPanel.textContent = t('upd.panel_mb', { mb: (u.panel_asset.size / 1048576).toFixed(1) });
      btnPanel.classList.remove('hidden');
    }
    if (btnFull && u.magisk_asset) {
      btnFull.textContent = t('upd.full_mb', { mb: (u.magisk_asset.size / 1048576).toFixed(1) });
      btnFull.classList.remove('hidden');
    }
  } else {
    hint.innerHTML = `<span class="badge ok">${escapeHtml(t('upd.latest_badge'))}</span> ${t('upd.latest_detail', { cur: escapeHtml(u.current_version), latest: escapeHtml(u.latest_version), via: escapeHtml(viaTxt) })}`;
    if (btnPanel && u.panel_asset) {
      btnPanel.textContent = t('upd.reinstall_panel', { ver: u.latest_version });
      btnPanel.classList.remove('hidden');
    }
    if (btnFull && u.magisk_asset) {
      btnFull.textContent = t('upd.reinstall_full', { ver: u.latest_version });
      btnFull.classList.remove('hidden');
    }
  }
  if (notesBox) {
    if (u.release_notes) {
      const lang = (window.I18N && typeof window.I18N.getLang === 'function')
        ? window.I18N.getLang()
        : (document.documentElement.lang === 'en' ? 'en' : 'zh');
      const localized = extractLangReleaseNotes(u.release_notes, lang);
      notesBox.innerHTML = renderReleaseNotesMarkdown(localized);
      notesBox.classList.remove('hidden');
    } else {
      notesBox.classList.add('hidden');
    }
  }
}

async function checkPanelUpdate() {
  const btn = document.getElementById('btnCheckUpdate');
  const hint = document.getElementById('updateStatusHint');
  if (btn) { btn.disabled = true; btn.textContent = t('upd.checking'); }
  try {
    const res = await api('/api/update/check');
    const u = res.update;
    lastUpdateInfo = u;
    renderUpdateInfo(u);
    toast(u.has_update ? t('upd.toast_new', { ver: u.latest_version }) : t('upd.toast_latest'));
  } catch (e) {
    toast(t('upd.check_err', { msg: e.message }), true);
    if (hint) hint.textContent = t('upd.check_err', { msg: e.message });
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = t('upd.check'); }
  }
}

async function applyPanelUpdate(mode) {
  const label = mode === 'full' ? t('upd.mode_full') : t('upd.mode_panel');
  const targetVer = (lastUpdateInfo && lastUpdateInfo.latest_version) ? lastUpdateInfo.latest_version : t('upd.latest_word');
  if (!confirm(t('upd.confirm', { label, ver: targetVer }))) {
    return;
  }
  const btnCheck = document.getElementById('btnCheckUpdate');
  const btnPanel = document.getElementById('btnUpgradePanel');
  const btnFull = document.getElementById('btnUpgradeFull');
  const hint = document.getElementById('updateStatusHint');
  [btnCheck, btnPanel, btnFull].forEach(b => { if (b) b.disabled = true; });
  if (hint) hint.innerHTML = `<span class="badge warn">${escapeHtml(t('upd.downloading', { ver: targetVer }))}</span> ${escapeHtml(t('upd.wait_hint', { eta: mode === 'full' ? t('upd.eta_full') : t('upd.eta_panel') }))}`;
  try {
    const res = await api('/api/update/apply', {
      method: 'POST',
      body: JSON.stringify({ mode })
    });
    const r = res.result || {};
    toast(r.message || t('upd.restarting_toast'));
    if (hint) hint.innerHTML = `<span class="badge ok">${escapeHtml(r.message || t('upd.restarting_badge'))}</span> ${escapeHtml(t('upd.waiting_reconnect'))}`;
    waitForPanelReconnect(r.to_version || targetVer);
  } catch (e) {
    toast(t('upd.failed_toast', { msg: e.message }), true);
    if (hint) hint.innerHTML = `<span class="badge err">${escapeHtml(t('upd.failed_badge'))}</span> ${escapeHtml(e.message)}`;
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
          toast(t('upd.done_toast', { ver: d.panel_version || expectVer }));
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

window.onPanelLangChanged = function () {
  renderOverviewAutoRefreshBtn();
  renderGroupsAutoRefreshBtn();
  if (state.status) {
    renderStatus();
    renderDevices({ live: false });
    renderSubscriptions();
    renderNodes();
    renderGroups();
    renderRules();
  }
  if (syncState.settings) {
    renderSyncSettings();
    if (syncState.settings.logged_in) {
      renderSyncProfilesSelect();
      renderCloudSnapshots();
      if (syncState.settings.is_admin) {
        renderAdminInvites(syncState.adminInvites || []);
        renderAdminUsers(syncState.adminUsers || []);
      }
    }
  }
  if (lastClashData) {
    renderClashConnections(lastClashData);
  }
  if (lastUpdateInfo) {
    renderUpdateInfo(lastUpdateInfo);
  }
  syncAllInputTitles();
};

const devicesBodyEl = document.getElementById('devicesBody');
if (devicesBodyEl) {
  devicesBodyEl.addEventListener('focusout', () => {
    if (!pendingDevicesRebuild) return;
    setTimeout(() => {
      if (!pendingDevicesRebuild) return;
      const tb = document.getElementById('devicesBody');
      if (tb && document.activeElement && tb.contains(document.activeElement) &&
          (document.activeElement.tagName === 'INPUT' || document.activeElement.tagName === 'SELECT')) {
        return;
      }
      renderDevices({ live: true });
    }, 150);
  });
}

I18N.applyI18nDOM();
renderOverviewAutoRefreshBtn();
renderGroupsAutoRefreshBtn();
refreshAll();
startOverviewAutoRefresh();
