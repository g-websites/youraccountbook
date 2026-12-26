/* 只为你记账 2.0 · Android 移动端前端（WebView + 原生桥接） */
const $ = s => document.querySelector(s);
const $$ = s => Array.from(document.querySelectorAll(s));
const Android = window.Android;

let assets = [], channels = [], expenseCategories = [], incomeCategories = [];
let currentPage = 'assets';
let editingAssetId = null, editingTxId = null, txKind = 'expense';
let selectedFlowAssetId = null;
let ledgerMonth = '';
let statsPeriod = 'month';
let statsRange = { months: [], years: [] };
let syncInfo = {};
let syncInputsFilled = false;

function pad2(n) { return String(n).padStart(2, '0'); }
function todayStr() {
  const d = new Date();
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}
function nowMonthStr() { return todayStr().slice(0, 7); }
function nowYearStr() { return todayStr().slice(0, 4); }
function money(v) {
  const n = Number(v || 0);
  return '¥' + n.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
}
function escapeHtml(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}
function toast(msg) {
  const el = $('#toast');
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(toast._timer);
  toast._timer = setTimeout(() => el.classList.remove('show'), 2200);
}
window.addEventListener('error', function (e) {
  try { toast('页面脚本错误：' + (e.message || '未知错误')); } catch (_) {}
});
window.addEventListener('unhandledrejection', function (e) {
  try { toast('操作异常：' + ((e.reason && e.reason.message) || e.reason || '未知错误')); } catch (_) {}
});
function call(method, path, body) {
  const raw = Android.call(method, path, body == null ? '' : JSON.stringify(body));
  const data = JSON.parse(raw);
  if (data && data.error) throw new Error(data.error);
  return data;
}
function api(url, options = {}) {
  const method = (options.method || 'GET').toUpperCase();
  const body = options.body ? JSON.parse(options.body) : null;
  return call(method, url, body);
}

// ---------- 弹窗 ----------
function openModal(id) { $('#' + id).classList.add('open'); }
function closeModal(id) { $('#' + id).classList.remove('open'); }
$$('[data-close]').forEach(b => b.onclick = () => closeModal(b.dataset.close));
$$('.modal-backdrop').forEach(bg => bg.addEventListener('click', e => { if (e.target === bg && bg.id !== 'confirmModal') closeModal(bg.id); }));

let confirmResolver = null;
function confirmAction(title, message, okText) {
  $('#confirmTitle').textContent = title;
  $('#confirmMessage').textContent = message;
  $('#confirmOk').textContent = okText || '确认';
  $('#confirmModal').classList.add('open');
  return new Promise(resolve => { confirmResolver = resolve; });
}
function closeConfirm(result) {
  $('#confirmModal').classList.remove('open');
  if (confirmResolver) { const r = confirmResolver; confirmResolver = null; r(result); }
}
$('#confirmOk').onclick = () => closeConfirm(true);
$('#confirmCancel').onclick = () => closeConfirm(false);

window.__handleBack = function () {
  if ($('#confirmModal').classList.contains('open')) { closeConfirm(false); return true; }
  for (const id of ['txModal', 'assetModal', 'filterDrawer']) {
    if ($('#' + id).classList.contains('open')) { closeModal(id); return true; }
  }
  if (currentPage === 'assets' && $('#assetFlowView').style.display !== 'none') { showAssetOverview(); loadAssets(); return true; }
  return false;
};

// ---------- 底部导航 ----------
function navigate(page) {
  currentPage = page;
  $$('.nav-item').forEach(n => n.classList.toggle('active', n.dataset.page === page));
  $$('.page').forEach(p => p.classList.remove('active'));
  $('#' + page + 'Page').classList.add('active');
  $('#mainScroll').scrollTop = 0;
  if (page === 'assets') { showAssetOverview(); loadAssets(); }
  else if (page === 'ledger') loadLedgerPage();
  else if (page === 'stats') loadStatsPage();
  else if (page === 'settings') loadSettingsPage();
}
$$('.nav-item').forEach(n => n.onclick = () => navigate(n.dataset.page));
$('#navAddTx').onclick = () => openTxForm(null);

function refreshChannels() {
  assets = api('/api/assets');
  channels = assets.map(a => a.name);
}

// ---------- 资产台账 ----------
function assetIconText(kind) {
  if (kind === '银行卡') return '卡';
  if (kind === '现金') return '现';
  if (kind === '信用卡') return '信';
  if (kind === '电子钱包') return '钱';
  return '资';
}
function loadAssets() {
  refreshChannels();
  const total = assets.reduce((s, a) => s + Number(a.balance || 0), 0);
  $('#assetTotal').textContent = money(total);
  $('#assetCount').textContent = `${assets.length} 个账户`;
  $('#assetList').innerHTML = assets.length ? assets.map(a => `
    <div class="asset-card" data-open-flow="${a.id}">
      <div class="asset-icon">${assetIconText(a.kind)}</div>
      <div class="asset-info"><b>${escapeHtml(a.name)}</b><small>${escapeHtml(a.kind)}${a.note ? ' · ' + escapeHtml(a.note) : ''}</small></div>
      <div class="asset-right">
        <strong class="${Number(a.balance) < 0 ? 'expense-money' : ''}">${money(a.balance)}</strong>
        <button type="button" data-edit-asset="${a.id}">调整</button>
      </div>
    </div>`).join('') : `<div class="empty-box">还没有资产账户<br/>点击右上角「＋ 新增账户」登记第一笔资产</div>`;
  $$('[data-edit-asset]').forEach(btn => btn.onclick = e => {
    e.stopPropagation();
    openAssetForm(assets.find(a => a.id === Number(btn.dataset.editAsset)));
  });
  $$('[data-open-flow]').forEach(card => card.onclick = () => openAssetFlows(Number(card.dataset.openFlow)));
}
function showAssetOverview() {
  selectedFlowAssetId = null;
  const ov = $('#assetOverview'), fv = $('#assetFlowView');
  if (ov) ov.style.display = 'flex';
  if (fv) fv.style.display = 'none';
}
function openAssetForm(item) {
  editingAssetId = item ? item.id : null;
  $('#assetModalTitle').textContent = item ? '调整资产账户' : '新增资产账户';
  const form = $('#assetForm');
  form.reset();
  form.elements.name.value = item ? item.name : '';
  form.elements.name.readOnly = !!item;
  form.elements.kind.value = item ? item.kind : '银行卡';
  form.elements.balance.value = item ? item.balance : '';
  form.elements.note.value = item ? (item.note || '') : '';
  $('#assetFormHint').style.display = item ? 'block' : 'none';
  openModal('assetModal');
}
$('#addAssetBtn').onclick = () => openAssetForm(null);
$('#assetForm').onsubmit = async e => {
  e.preventDefault();
  const fd = new FormData(e.target);
  try {
    if (editingAssetId) {
      const payload = { kind: fd.get('kind'), balance: Number(fd.get('balance') || 0), note: (fd.get('note') || '').trim() };
      api(`/api/assets/${editingAssetId}`, { method: 'PUT', body: JSON.stringify(payload) });
      toast('资产账户已更新');
    } else {
      const payload = { name: (fd.get('name') || '').trim(), kind: fd.get('kind'), balance: Number(fd.get('balance') || 0), note: (fd.get('note') || '').trim() };
      if (!payload.name) return toast('请输入账户名称');
      api('/api/assets', { method: 'POST', body: JSON.stringify(payload) });
      toast('资产账户已登记');
    }
    closeModal('assetModal');
    refreshChannels();
    loadAssets();
    autoSync();
  } catch (err) { toast(err.message); }
};

// ---------- 资产流水（并入资产台账，点击账户进入） ----------
function openAssetFlows(id) {
  refreshChannels();
  selectedFlowAssetId = id;
  $('#assetOverview').style.display = 'none';
  $('#assetFlowView').style.display = 'flex';
  $('#mainScroll').scrollTop = 0;
  renderFlows();
}
function renderFlows() {
  const id = Number(selectedFlowAssetId || 0);
  if (!id) return;
  try {
    const data = api(`/api/assets/${id}/ledger`);
    const a = data.asset, items = data.items || [];
    $('#flowAssetName').textContent = a.name;
    $('#flowBalance').textContent = money(a.balance);
    $('#flowKind').textContent = `${a.kind}${a.note ? ' · ' + a.note : ''}`;
    $('#flowCount').textContent = `共 ${items.length} 条`;
    $('#flowList').innerHTML = items.length ? items.map(l => {
      const positive = Number(l.change_amount) >= 0;
      return `<div class="flow-row">
        <div class="flow-top"><span class="flow-reason">${escapeHtml(l.reason || '资产变动')}</span>
        <span class="flow-change ${positive ? 'income-money' : 'expense-money'}">${positive ? '+' : ''}${Number(l.change_amount).toFixed(2)}</span></div>
        <div class="flow-meta"><span>${escapeHtml(String(l.created_at || '').slice(0, 16))}</span><span>${Number(l.balance_before).toFixed(2)} → ${Number(l.balance_after).toFixed(2)}</span></div>
      </div>`;
    }).join('') : '<div class="empty-box">该账户暂无流水</div>';
  } catch (err) { toast(err.message); }
}
$('#flowBackBtn').onclick = () => { showAssetOverview(); loadAssets(); };

// ---------- 明细账本 ----------
function ledgerMonthOptions() {
  const range = api('/api/date-range');
  const set = new Set(range.months || []);
  set.add(nowMonthStr());
  return Array.from(set).sort().reverse();
}
function populateLedgerCategories() {
  const sel = $('#categoryFilter');
  const cur = sel.value;
  const kind = $('#kindFilter').value;
  let items = [];
  try { items = api('/api/transactions') || []; } catch (_) { items = []; }
  const cats = [];
  items.forEach(i => {
    const c = String((i && i.category) || '').trim();
    if (c && (kind === 'all' || i.kind === kind) && !cats.includes(c)) cats.push(c);
  });
  sel.innerHTML = '<option value="all">全部分类</option>' + cats.map(c => `<option value="${escapeHtml(c)}">${escapeHtml(c)}</option>`).join('');
  sel.value = cats.includes(cur) ? cur : 'all';
}
function ensureFilterMonthOptions() {
  const months = ledgerMonthOptions();
  if (!ledgerMonth || (ledgerMonth !== 'all' && !months.includes(ledgerMonth))) ledgerMonth = months[0] || nowMonthStr();
  const msel = $('#ledgerMonthSelect');
  msel.innerHTML = months.map(m => `<option value="${m}">${m.slice(0, 4)}年${Number(m.slice(5, 7))}月</option>`).join('') + '<option value="all">全部月份</option>';
  msel.value = ledgerMonth;
}
function updateFilterBadge() {
  const months = ledgerMonthOptions();
  const def = months[0] || nowMonthStr();
  const kind = $('#kindFilter').value, cat = $('#categoryFilter').value;
  let n = 0;
  if (kind !== 'all') n++;
  if (cat !== 'all') n++;
  if (ledgerMonth && ledgerMonth !== def) n++;
  const badge = $('#filterCount');
  if (!badge) return;
  if (n > 0) { badge.textContent = n; badge.style.display = 'inline-block'; }
  else badge.style.display = 'none';
}
function loadLedgerPage() {
  refreshChannels();
  ensureFilterMonthOptions();
  populateLedgerCategories();
  loadLedger();
}
function openFilterDrawer() {
  refreshChannels();
  ensureFilterMonthOptions();
  populateLedgerCategories();
  updateFilterBadge();
  openModal('filterDrawer');
}
function loadLedger() {
  refreshChannels();
  updateFilterBadge();
  const kind = $('#kindFilter').value, cat = $('#categoryFilter').value, kw = $('#searchInput').value.trim();
  const params = new URLSearchParams();
  if (kind !== 'all') params.set('kind', kind);
  if (cat !== 'all') params.set('category', cat);
  if (kw) params.set('keyword', kw);
  if (ledgerMonth && ledgerMonth !== 'all') { params.set('period', 'month'); params.set('date_key', ledgerMonth); }
  const items = api('/api/transactions?' + params.toString());
  let income = 0, expense = 0;
  items.forEach(i => { if (i.kind === 'income') income += Number(i.amount); else expense += Number(i.amount); });
  $('#ledgerSummary').innerHTML = `<span>共<b>${items.length}</b>笔　　<b class="income-money">收入${money(income).replace('¥','')}元</b>　　<b class="expense-money">支出${money(expense).replace('¥','')}元</b></span>`;
  const groups = {};
  items.forEach(i => {
    const d = i.date || '未知日期';
    if (!groups[d]) groups[d] = [];
    groups[d].push(i);
  });
  const weekNames = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'];
  function dateLabel(d) {
    const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(d);
    if (!m) return d;
    const y = Number(m[1]), mo = Number(m[2]), da = Number(m[3]);
    const w = weekNames[new Date(y, mo - 1, da).getDay()];
    const base = (y === new Date().getFullYear()) ? `${mo}月${da}日` : `${y}年${mo}月${da}日`;
    return `${base} · ${w}`;
  }
  let ledgerHtml = '';
  if (items.length) {
    Object.keys(groups).sort((a, b) => b.localeCompare(a)).forEach(date => {
      const dayItems = groups[date];
      let dayInc = 0, dayExp = 0;
      dayItems.forEach(i => { if (i.kind === 'income') dayInc += Number(i.amount); else dayExp += Number(i.amount); });
      const sumParts = [];
      if (dayExp > 0) sumParts.push(`<i class="expense-money">支出 ${dayExp.toFixed(2)}</i>`);
      if (dayInc > 0) sumParts.push(`<i class="income-money">收入 ${dayInc.toFixed(2)}</i>`);
      ledgerHtml += `<div class="ledger-day-card">
        <div class="ledger-day-head">
          <span class="ledger-day-date">${escapeHtml(dateLabel(date))}</span>
          <span class="ledger-day-sum">${sumParts.join('')}</span>
        </div>
        <div class="ledger-day-items">
          ${dayItems.map(i => `
          <div class="ledger-row" data-edit-tx="${i.id}">
            <div class="tx-icon ${i.kind === 'expense' ? 'expense' : ''}">${escapeHtml(i.category.slice(0, 1))}</div>
            <div class="tx-main"><b>${escapeHtml(i.category)}</b><small>${escapeHtml(i.channel)}${i.note ? ' · ' + escapeHtml(i.note) : ''}</small></div>
            <span class="tx-amount ${i.kind === 'expense' ? 'expense-money' : 'income-money'}">${i.kind === 'expense' ? '-' : '+'}${Number(i.amount).toFixed(2)}</span>
          </div>`).join('')}
        </div>
      </div>`;
    });
  } else {
    ledgerHtml = '<div class="empty-box">没有找到记录<br/>点击底部「＋ 记一笔」开始记账</div>';
  }
  $('#ledgerList').innerHTML = ledgerHtml;
  $$('[data-edit-tx]').forEach(row => row.onclick = () => {
    const item = items.find(i => i.id === Number(row.dataset.editTx));
    if (item) openTxForm(item);
  });
}
$('#kindFilter').onchange = () => populateLedgerCategories();
$('#openFilterBtn').onclick = openFilterDrawer;
$('#filterForm').onsubmit = e => {
  e.preventDefault();
  ledgerMonth = $('#ledgerMonthSelect').value;
  closeModal('filterDrawer');
  loadLedger();
};
$('#filterResetBtn').onclick = () => {
  const months = ledgerMonthOptions();
  $('#ledgerMonthSelect').value = months[0] || nowMonthStr();
  $('#kindFilter').value = 'all';
  populateLedgerCategories();
  $('#categoryFilter').value = 'all';
  ledgerMonth = $('#ledgerMonthSelect').value;
  closeModal('filterDrawer');
  loadLedger();
};
$('#searchInput').oninput = () => { clearTimeout(loadLedger._t); loadLedger._t = setTimeout(loadLedger, 250); };

let txCategoryHistory = [];
function renderTxCategoryCombo(keyword = '') {
  const listEl = $('#txCategoryList');
  if (!listEl) return;
  const q = String(keyword || '').trim().toLowerCase();
  const all = [];
  txCategoryHistory.filter(i => i && i.kind === txKind && i.category).forEach(i => {
    const c = String(i.category).trim();
    if (c && !all.includes(c)) all.push(c);
  });
  const items = all.filter(c => !q || c.toLowerCase().includes(q)).slice(0, 30);
  listEl.innerHTML = items.length
    ? items.map(c => `<button type="button" class="combo-option" data-cat-value="${escapeHtml(c)}">${escapeHtml(c)}</button>`).join('')
    : '<div class="combo-empty">暂无历史分类，直接输入即可</div>';
  listEl.querySelectorAll('[data-cat-value]').forEach(btn => {
    btn.onmousedown = e => e.preventDefault();
    btn.onclick = () => {
      const input = $('#txForm [name="category"]');
      input.value = btn.dataset.catValue;
      hideTxCategoryCombo();
      input.blur();
    };
  });
}
function showTxCategoryCombo() {
  const listEl = $('#txCategoryList');
  if (!listEl) return;
  renderTxCategoryCombo('');
  listEl.classList.add('open');
}
function hideTxCategoryCombo() {
  const listEl = $('#txCategoryList');
  if (listEl) listEl.classList.remove('open');
}
function populateTxCategoryOptions(selected) {
  const input = $('#txForm [name="category"]');
  if (selected !== undefined && selected !== null) input.value = selected;
  hideTxCategoryCombo();
}
(function initTxCategoryCombo() {
  const input = $('#txForm [name="category"]'), listEl = $('#txCategoryList'), arrow = $('#txCategoryArrow');
  if (!input || !listEl) return;
  input.onfocus = () => showTxCategoryCombo();
  input.onclick = () => showTxCategoryCombo();
  input.oninput = () => { renderTxCategoryCombo(input.value); listEl.classList.add('open'); };
  if (arrow) arrow.onclick = e => {
    e.preventDefault();
    if (listEl.classList.contains('open')) hideTxCategoryCombo();
    else { showTxCategoryCombo(); input.focus(); }
  };
  document.addEventListener('click', e => {
    if (!e.target.closest('#txCategoryCombo')) hideTxCategoryCombo();
  });
})();
function openTxForm(item) {
  refreshChannels();
  if (!channels.length) { toast('请先在资产台账登记资产账户'); navigate('assets'); return; }
  editingTxId = item ? item.id : null;
  txKind = item ? item.kind : 'expense';
  $('#txModalTitle').textContent = item ? '修改记录' : '记一笔';
  const form = $('#txForm');
  form.reset();
  $$('#txKindSwitch button').forEach(b => b.classList.toggle('active', b.dataset.kind === txKind));
  form.elements.amount.value = item ? item.amount : '';
  form.elements.channel.innerHTML = channels.map(c => `<option value="${escapeHtml(c)}">${escapeHtml(c)}</option>`).join('');
  form.elements.channel.value = item ? item.channel : channels[0];
  form.elements.date.value = item ? item.date : todayStr();
  form.elements.note.value = item ? (item.note || '') : '';
  try { txCategoryHistory = api('/api/transactions') || []; } catch (_) { txCategoryHistory = []; }
  populateTxCategoryOptions(item ? item.category : '');
  $('#txDeleteBtn').style.display = item ? 'inline-block' : 'none';
  openModal('txModal');
}
function refreshAfterDataChange() {
  refreshChannels();
  if (currentPage === 'assets') {
    if ($('#assetFlowView').style.display !== 'none') renderFlows();
    else loadAssets();
  } else if (currentPage === 'ledger') { populateLedgerCategories(); loadLedger(); }
  else if (currentPage === 'stats') loadStatsPage();
}
$$('#txKindSwitch button').forEach(b => b.onclick = () => {
  txKind = b.dataset.kind;
  $$('#txKindSwitch button').forEach(x => x.classList.toggle('active', x === b));
  populateTxCategoryOptions('');
});
$('#txForm').onsubmit = e => {
  e.preventDefault();
  const fd = new FormData(e.target);
  const payload = {
    kind: txKind, category: (fd.get('category') || '').trim(), channel: fd.get('channel'),
    amount: Number(fd.get('amount')), note: (fd.get('note') || '').trim(), date: fd.get('date')
  };
  if (!payload.category) return toast('请输入分类');
  if (!payload.amount || payload.amount <= 0) return toast('请输入有效金额');
  try {
    if (editingTxId) {
      api(`/api/transactions/${editingTxId}`, { method: 'PUT', body: JSON.stringify(payload) });
      toast('记录已修改');
    } else {
      api('/api/transactions', { method: 'POST', body: JSON.stringify(payload) });
      toast('记录已保存');
    }
    closeModal('txModal');
    refreshAfterDataChange();
    autoSync();
  } catch (err) { toast(err.message); }
};
$('#txDeleteBtn').onclick = async () => {
  if (!editingTxId) return;
  const ok = await confirmAction('确认删除', '删除后无法恢复，同时会撤销对应资产余额变动。确定删除这笔记录吗？', '确认删除');
  if (!ok) return;
  try {
    api(`/api/transactions/${editingTxId}`, { method: 'DELETE' });
    closeModal('txModal');
    toast('记录已删除');
    refreshAfterDataChange();
    autoSync();
  } catch (err) { toast(err.message); }
};

// ---------- 统计报表 ----------
function renderDonut(data, id, totalLabel, type) {
  const el = $('#' + id);
  const entries = Object.entries(data || {}).sort((a, b) => b[1] - a[1]);
  const total = entries.reduce((a, b) => a + b[1], 0);
  if (!total) {
    el.innerHTML = `<div class="donut-empty">暂无${type === 'income' ? '收入' : '支出'}数据</div>`;
    return;
  }
  const colors = type === 'income'
    ? ['#587b68', '#b9965f', '#d49a78', '#8da79a', '#c6a7a0', '#9a9f8f']
    : ['#b25b4b', '#b9965f', '#d49a78', '#8da79a', '#587b68', '#c6a7a0', '#9a9f8f'];
  const r = 70, circumference = 2 * Math.PI * r;
  let offset = 0;
  const segments = entries.map((e, i) => {
    const pct = e[1] / total, len = pct * circumference;
    const seg = `<circle cx="100" cy="100" r="${r}" fill="none" stroke="${colors[i % colors.length]}" stroke-width="26" stroke-dasharray="${len} ${circumference - len}" stroke-dashoffset="${-offset}"></circle>`;
    offset += len;
    return seg;
  }).join('');
  el.innerHTML = `
    <div class="legend">${entries.map((e, i) => `<div class="legend-item"><span class="legend-dot" style="background:${colors[i % colors.length]}"></span><span>${escapeHtml(e[0])}</span><b>${money(e[1])}</b><small>${(e[1] / total * 100).toFixed(1)}%</small></div>`).join('')}</div>
    <div class="svg-donut-wrap">
      <svg class="svg-donut" viewBox="0 0 200 200"><g transform="rotate(-90 100 100)">${segments}</g></svg>
      <div class="donut-center"><strong>${money(total)}</strong><small>${totalLabel}</small></div>
    </div>`;
}
function statsDateOptions() {
  statsRange = api('/api/date-range');
  const sel = $('#statsDate');
  if (statsPeriod === 'month') {
    const months = (statsRange.months || []).slice().reverse();
    sel.innerHTML = months.length ? months.map(m => `<option value="${m}">${m.slice(0, 4)}年${Number(m.slice(5, 7))}月</option>`).join('') : `<option value="${nowMonthStr()}">${nowMonthStr().slice(0, 4)}年${Number(nowMonthStr().slice(5, 7))}月</option>`;
  } else {
    const years = (statsRange.years || []).slice().sort().reverse();
    sel.innerHTML = years.length ? years.map(y => `<option value="${y}">${y}年</option>`).join('') : `<option value="${nowYearStr()}">${nowYearStr()}年</option>`;
  }
}
function loadStatsPage() {
  statsDateOptions();
  loadStats();
}
function loadStats() {
  const date = $('#statsDate').value;
  if (!date) {
    $('#statExpense').textContent = '¥0.00';
    $('#statIncome').textContent = '¥0.00';
    $('#statBalance').textContent = '¥0.00';
    ['statChannels', 'statIncomeChannels', 'statCategories', 'statIncomeCategories'].forEach((id, i) => renderDonut({}, id, i % 2 === 0 ? '支出合计' : '收入合计', i % 2 === 0 ? 'expense' : 'income'));
    return;
  }
  const s = api(`/api/stats?period=${statsPeriod}&date_key=${encodeURIComponent(date)}`);
  $('#statExpense').textContent = money(s.expense);
  $('#statIncome').textContent = money(s.income);
  $('#statBalance').textContent = money(s.balance);
  renderDonut(s.expense_channels, 'statChannels', '支出合计', 'expense');
  renderDonut(s.income_channels, 'statIncomeChannels', '收入合计', 'income');
  renderDonut(s.categories, 'statCategories', '支出合计', 'expense');
  renderDonut(s.income_categories, 'statIncomeCategories', '收入合计', 'income');
}
$$('#periodTabs button').forEach(b => b.onclick = () => {
  $$('#periodTabs button').forEach(x => x.classList.toggle('active', x === b));
  statsPeriod = b.dataset.period;
  statsDateOptions();
  loadStats();
});
$('#statsDate').onchange = loadStats;
$$('#statsTabs button').forEach(b => b.onclick = () => {
  $$('#statsTabs button').forEach(x => x.classList.toggle('active', x === b));
  const tab = b.dataset.tab;
  $('#statsChannelPane').classList.toggle('active', tab === 'channel');
  $('#statsCategoryPane').classList.toggle('active', tab === 'category');
});

// ---------- 设置 & 同步 ----------
function getSyncInfo() {
  try { syncInfo = JSON.parse(Android.getSyncInfo()); } catch (e) { syncInfo = {}; }
  return syncInfo;
}
function fillSyncInputs(info) {
  if (syncInputsFilled) return;
  syncInputsFilled = true;
  $('#syncHost').value = info.host || '';
  $('#syncPort').value = info.port || '8765';
  $('#syncDeviceName').value = info.device_name || '';
}
function formatDateTime(s) {
  if (!s) return '—';
  return String(s).slice(0, 16).replace('T', ' ');
}
function renderSyncPanel() {
  const info = getSyncInfo();
  const badge = $('#syncBadge');
  badge.textContent = info.paired ? '已连接' : '未连接';
  badge.className = 'badge ' + (info.paired ? 'on' : 'off');
  fillSyncInputs(info);
  const panel = $('#syncInfoPanel');
  const connectBox = $('#syncConnectBox');
  if (!info.paired) {
    // 未连接 / 手动断开 / 被 PC 端断开：显示输入框和连接按钮
    if (connectBox) connectBox.style.display = '';
    panel.style.display = 'none';
    return;
  }
  // 已连接：隐藏输入框和连接按钮，只显示连接成功后的信息
  if (connectBox) connectBox.style.display = 'none';
  panel.style.display = 'block';
  $('#syncServerText').textContent = `${info.host}:${info.port}`;
  $('#syncExpiresText').textContent = info.expires_at ? formatDateTime(info.expires_at) : '—';
  $('#syncLastText').textContent = info.last_sync_at ? formatDateTime(info.last_sync_at) : '尚未同步';
  $('#syncQueueText').textContent = `${info.pending || 0} / ${info.failed || 0} / ${info.synced || 0}`;
}
function loadSettingsPage() {
  getSyncInfo();
  renderSyncPanel();
  if (!expenseCategories.length || !incomeCategories.length || !syncInputsFilled) loadConfigAndRender();
  else populateLedgerCategories();
}
function loadConfigAndRender() {
  const cfg = api('/api/config');
  expenseCategories = cfg.expense_categories || [];
  incomeCategories = cfg.income_categories || [];
  populateLedgerCategories();
}

let cbSeq = 0;
const cbMap = {};
window.__bridgeResult = function (id, res) {
  const cb = cbMap[id];
  delete cbMap[id];
  if (cb) cb(res);
};
function bridgeCall(method, ...args) {
  return new Promise(resolve => {
    const id = 'cb' + (++cbSeq);
    cbMap[id] = resolve;
    Android[method](...args, id);
  });
}
let syncing = false;
async function autoSync(silent) {
  const info = getSyncInfo();
  if (!info.paired || syncing) return;
  syncing = true;
  try {
    const res = await bridgeCall('syncNow');
    getSyncInfo();
    if (currentPage === 'settings') renderSyncPanel();
    if (!silent && res && res.message) toast(res.message);
    if (!res.ok && currentPage === 'settings') renderSyncPanel();
  } finally { syncing = false; }
}
$('#connectBtn').onclick = async () => {
  const host = $('#syncHost').value.trim(), port = $('#syncPort').value.trim(), code = $('#syncCodeInput').value.trim(), name = $('#syncDeviceName').value.trim();
  if (!host) return toast('请输入 PC 端 IP 地址');
  if (!/^\d{1,5}$/.test(port)) return toast('请输入正确端口（默认 8765）');
  if (!/^\d{6}$/.test(code)) return toast('请输入 6 位数字配对码');
  const btn = $('#connectBtn');
  btn.disabled = true; btn.textContent = '正在连接…';
  try {
    const res = await bridgeCall('connectPc', host, port, code, name);
    getSyncInfo();
    if (res.ok) {
      syncInputsFilled = true;
      $('#syncCodeInput').value = '';
      renderSyncPanel();
      let msg = res.message || '已连接 PC 端';
      if (res.push && res.push.ok && res.push.pushed > 0) msg += '，' + res.push.message;
      toast(msg);
      if (currentPage === 'assets') { if ($('#assetFlowView').style.display !== 'none') { loadAssets(); renderFlows(); } else loadAssets(); }
      else if (currentPage === 'ledger') loadLedgerPage();
      else if (currentPage === 'stats') loadStatsPage();
    } else {
      renderSyncPanel();
      toast(res.message || '连接失败');
    }
  } finally { btn.disabled = false; btn.textContent = '连接 PC 端'; }
};
$('#syncNowBtn').onclick = async () => {
  const btn = $('#syncNowBtn');
  btn.disabled = true; btn.textContent = '同步中…';
  try { await autoSync(false); } finally { btn.disabled = false; btn.textContent = '立即同步'; }
};
$('#initFromPcBtn').onclick = async () => {
  const ok = await confirmAction('从 PC 初始化', '将用 PC 端数据覆盖本机明细、资产、流水与分类，并清空待同步队列。确定继续？', '确认初始化');
  if (!ok) return;
  const btn = $('#initFromPcBtn');
  btn.disabled = true; btn.textContent = '初始化中…';
  try {
    const res = await bridgeCall('initFromPc');
    getSyncInfo();
    renderSyncPanel();
    toast(res.message || (res.ok ? '已初始化' : '初始化失败'));
    if (res.ok) {
      loadConfigAndRender();
      refreshChannels();
      loadSettingsPage();
    }
  } finally { btn.disabled = false; btn.textContent = '从 PC 初始化'; }
};
$('#disconnectBtn').onclick = async () => {
  const ok = await confirmAction('断开连接', '断开后本机将不再向 PC 端同步，需要重新输入配对码才能连接。确认断开？', '确认断开');
  if (!ok) return;
  const res = await bridgeCall('disconnectPc');
  getSyncInfo();
  renderSyncPanel();
  toast(res.message || '已断开连接');
};

// ---------- 启动 ----------
(function init() {
  loadConfigAndRender();
  getSyncInfo();
  refreshChannels();
  navigate('assets');
  // 停留在设置页时定期刷新配对状态（被 PC 端断开或有效期过期后自动恢复显示输入框）
  setInterval(() => { if (currentPage === 'settings') renderSyncPanel(); }, 3000);
})();
