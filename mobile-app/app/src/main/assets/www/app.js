/* 只为你记账 2.0 · Android 移动端前端（WebView + 原生桥接） */
const $ = s => document.querySelector(s);
const $$ = s => Array.from(document.querySelectorAll(s));
const Android = window.Android;

let assets = [], channels = [], expenseCategories = [], incomeCategories = [];
let currentPage = 'assets';
let editingAssetId = null, editingTxId = null, txKind = 'expense';
let selectedFlowAssetId = null;
let ledgerStartDate = '', ledgerEndDate = '', ledgerChannel = 'all', ledgerFilterReady = false;
let statsPeriod = 'month';
let statsRange = { months: [], years: [] };
let syncInfo = {};
let syncInputsFilled = false;
let txAttachments = [], txPendingAttachments = [], txRemovedAttachmentIds = [];
let previewState = { mode: '', items: [], index: 0, pdfItem: null, pdfPage: 0, pdfPageCount: 0, loadSeq: 0, pageSeq: 0 };
let dtPickerState = null;
const previewImageCache = new Map();
const previewPdfPageCache = new Map();

function pad2(n) { return String(n).padStart(2, '0'); }
function todayStr() {
  const d = new Date();
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}
function nowMonthStr() { return todayStr().slice(0, 7); }
function localTimeStr(date) {
  const d = date || new Date();
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}
function normalizeTimeValue(v) {
  const s = String(v || '').trim();
  if (!s) return '';
  return /^\d{2}:\d{2}$/.test(s) ? `${s}:00` : s.slice(0, 8);
}
function timePartFromCreated(v) {
  const s = String(v || '').replace('T', ' ').trim();
  return s.length >= 19 ? normalizeTimeValue(s.slice(11, 19)) : '';
}
function formatDateTimeValue(date, time) {
  const d = String(date || '').slice(0, 10);
  return d ? `${d} ${normalizeTimeValue(time) || '00:00:00'}` : '';
}
function splitDateTimeLocal(v) {
  const s = String(v || '').trim().replace('T', ' ');
  const p = s.split(/\s+/);
  return { date: (p[0] || '').slice(0, 10), time: normalizeTimeValue(p[1] || '') };
}
const DT_WHEEL_ITEM_H = 48;
function formatPickerDateTime() {
  const st = dtPickerState;
  return `${st.year}-${pad2(st.month + 1)}-${pad2(st.day)} ${pad2(st.hour)}:${pad2(st.minute)}:${pad2(st.second)}`;
}
function renderDtPicker(syncWheels) {
  const st = dtPickerState;
  if (!st) return;
  $('#dtMonthLabel').textContent = `${st.year}年${st.month + 1}月`;
  const first = new Date(st.year, st.month, 1).getDay();
  const days = new Date(st.year, st.month + 1, 0).getDate();
  const today = todayStr();
  let html = '';
  for (let i = 0; i < first; i++) html += '<span class="dt-empty"></span>';
  for (let day = 1; day <= days; day++) {
    const ds = `${st.year}-${pad2(st.month + 1)}-${pad2(day)}`;
    const cls = [day === st.day ? 'sel' : '', ds === today ? 'today' : ''].filter(Boolean).join(' ');
    html += `<button type="button" data-dt-day="${day}"${cls ? ` class="${cls}"` : ''}>${day}</button>`;
  }
  $('#dtDays').innerHTML = html;
  updateDtPreview();
  if (syncWheels !== false) applyDtWheelPositions();
}
function openDateTimePicker() {
  const cur = splitDateTimeLocal($('#txDateTime').value);
  const now = new Date();
  let y = now.getFullYear(), m = now.getMonth(), d = now.getDate();
  let h = now.getHours(), mi = now.getMinutes(), s = now.getSeconds();
  if (cur.date) {
    const dp = cur.date.split('-').map(Number);
    if (dp.length === 3 && dp[0] && dp[1] && dp[2]) { y = dp[0]; m = dp[1] - 1; d = dp[2]; }
  }
  if (cur.time) {
    const tp = cur.time.split(':').map(Number);
    if (tp.length === 3) { h = tp[0] || 0; mi = tp[1] || 0; s = tp[2] || 0; }
  }
  const maxDay = new Date(y, m + 1, 0).getDate();
  dtPickerState = { year: y, month: m, day: Math.min(d, maxDay), hour: h, minute: mi, second: s };
  renderDtPicker(false);
  openModal('dtPickerModal');
  requestAnimationFrame(() => { applyDtWheelPositions(); requestAnimationFrame(applyDtWheelPositions); });
}
function shiftDtMonth(delta) {
  const st = dtPickerState;
  if (!st) return;
  st.month += delta;
  if (st.month < 0) { st.month = 11; st.year -= 1; }
  if (st.month > 11) { st.month = 0; st.year += 1; }
  st.day = Math.min(st.day, new Date(st.year, st.month + 1, 0).getDate());
  renderDtPicker(false);
}
$('#txDateTime').addEventListener('click', openDateTimePicker);
$('#dtPrevMonth').onclick = () => shiftDtMonth(-1);
$('#dtNextMonth').onclick = () => shiftDtMonth(1);
$('#dtDays').addEventListener('click', e => {
  const btn = e.target.closest('[data-dt-day]');
  if (!btn || !dtPickerState) return;
  dtPickerState.day = Number(btn.dataset.dtDay);
  renderDtPicker(false);
});
$('#dtConfirmBtn').onclick = () => {
  if (!dtPickerState) return;
  dtWheelFields.forEach(def => { dtPickerState[def.key] = getDtWheelIndex(def); });
  $('#txDateTime').value = formatPickerDateTime();
  closeModal('dtPickerModal');
};

// 月视图日历下方的时分秒滚轮（直接滑动选择，不触发键盘）
const dtWheelFields = [
  { wheel: $('#dtWheelHour'), max: 23, key: 'hour' },
  { wheel: $('#dtWheelMinute'), max: 59, key: 'minute' },
  { wheel: $('#dtWheelSecond'), max: 59, key: 'second' }
];
function getDtWheelIndex(def) {
  if (!def.wheel) return 0;
  return Math.max(0, Math.min(def.max, Math.round(def.wheel.scrollTop / DT_WHEEL_ITEM_H)));
}
function setDtWheel(def, val, smooth) {
  if (!def.wheel) return;
  const idx = Math.max(0, Math.min(def.max, Number(val) || 0));
  [...def.wheel.children].forEach((it, i) => it.classList.toggle('sel', i === idx));
  const top = idx * DT_WHEEL_ITEM_H;
  if (smooth && def.wheel.scrollTo) def.wheel.scrollTo({ top, behavior: 'smooth' });
  else def.wheel.scrollTop = top;
}
function updateDtPreview() {
  const el = $('#dtPreview');
  if (el && dtPickerState) el.textContent = formatPickerDateTime();
}
function syncDtWheelSelection(def) {
  if (!def.wheel || !dtPickerState) return;
  const idx = getDtWheelIndex(def);
  [...def.wheel.children].forEach((it, i) => it.classList.toggle('sel', i === idx));
  dtPickerState[def.key] = idx;
  updateDtPreview();
}
function initDtWheel(def) {
  if (!def.wheel) return;
  let html = '';
  for (let i = 0; i <= def.max; i++) html += `<div class="dt-wheel-item" data-val="${i}">${pad2(i)}</div>`;
  def.wheel.innerHTML = html;
  def.wheel.addEventListener('scroll', () => syncDtWheelSelection(def), { passive: true });
  def.wheel.addEventListener('click', e => {
    const item = e.target.closest('.dt-wheel-item');
    if (!item) return;
    const idx = Number(item.dataset.val);
    setDtWheel(def, idx, true);
    syncDtWheelSelection(def);
  });
}
dtWheelFields.forEach(initDtWheel);
function applyDtWheelPositions() {
  if (!dtPickerState) return;
  dtWheelFields.forEach(def => setDtWheel(def, dtPickerState[def.key], false));
}
function txTimeText(i) {
  const d = String((i && i.date) || '').trim();
  const t = normalizeTimeValue(i && i.time);
  if (d && t) return `${d} ${t}`;
  const v = String((i && i.created_at) || '').replace('T', ' ').slice(0, 19);
  return v || d;
}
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

// ---------- 禁用长按选中文本（输入框 / 文本域保留正常编辑选择） ----------
function allowTextSelection(target) {
  const el = target && target.nodeType === 1 ? target : (target && target.parentElement);
  if (!el || !el.closest) return false;
  if (el.closest('#txCategoryInput')) return false;
  return !!el.closest('input:not([readonly]), textarea:not([readonly]), [contenteditable="true"]');
}
document.addEventListener('selectstart', e => { if (!allowTextSelection(e.target)) e.preventDefault(); }, true);
document.addEventListener('contextmenu', e => { if (!allowTextSelection(e.target)) e.preventDefault(); }, true);

// ---------- 弹窗 ----------
function openModal(id) { $('#' + id).classList.add('open'); }
let sheetPickerOnSelect = null, sheetPickerOpenedAt = 0;
function openSheetPicker(opts) {
  const options = opts || {};
  const items = Array.isArray(options.items) ? options.items : [];
  const title = $('#sheetPickerTitle'), list = $('#sheetPickerList');
  if (!title || !list) return;
  sheetPickerOnSelect = typeof options.onSelect === 'function' ? options.onSelect : null;
  title.textContent = options.title || '请选择';
  const current = String(options.value == null ? '' : options.value);
  if (items.length) {
    list.innerHTML = items.map(item => {
      const val = String(item && typeof item === 'object' ? item.value : item);
      const label = String(item && typeof item === 'object' ? item.label : item);
      const active = val === current;
      return `<button type="button" class="sheet-picker-item${active ? ' active' : ''}" data-picker-value="${escapeHtml(val)}"><span>${escapeHtml(label)}</span>${active ? '<i>✓</i>' : ''}</button>`;
    }).join('');
    list.querySelectorAll('[data-picker-value]').forEach(btn => {
      btn.onclick = () => {
        const value = btn.dataset.pickerValue;
        const callback = sheetPickerOnSelect;
        closeModal('sheetPickerModal');
        if (callback) callback(value);
      };
    });
  } else {
    list.innerHTML = `<div class="sheet-picker-empty">${escapeHtml(options.emptyText || '暂无可选项')}</div>`;
  }
  sheetPickerOpenedAt = Date.now();
  openModal('sheetPickerModal');
  const active = list.querySelector('.sheet-picker-item.active');
  if (active && active.scrollIntoView) {
    setTimeout(() => { try { active.scrollIntoView({ block: 'center' }); } catch (_) {} }, 30);
  } else {
    list.scrollTop = 0;
  }
}
function syncSheetSelect(select) {
  if (!select) return;
  const wrap = select.closest('.sheet-select');
  if (!wrap) return;
  const label = wrap.querySelector('.sheet-select-label');
  const opt = select.options[select.selectedIndex] || select.options[0];
  if (label) label.textContent = opt ? opt.textContent : (select.value || '请选择');
  wrap.classList.toggle('disabled', !!select.disabled);
}
function bindSheetSelect(select) {
  if (!select) return;
  const wrap = select.closest('.sheet-select');
  if (!wrap || wrap.dataset.sheetBound === '1') return;
  wrap.dataset.sheetBound = '1';
  select.addEventListener('click', e => e.preventDefault());
  select.addEventListener('mousedown', e => e.preventDefault());
  wrap.addEventListener('click', e => {
    e.preventDefault();
    if (select.disabled) return;
    openSheetPicker({
      title: wrap.dataset.pickerTitle || '请选择',
      items: Array.from(select.options).map(o => ({ value: o.value, label: o.textContent })),
      value: select.value,
      onSelect: value => {
        select.value = value;
        syncSheetSelect(select);
        select.dispatchEvent(new Event('change', { bubbles: true }));
      }
    });
  });
  if (typeof MutationObserver !== 'undefined') {
    new MutationObserver(() => syncSheetSelect(select)).observe(select, { childList: true, subtree: true, attributes: true, attributeFilter: ['disabled'] });
  }
  syncSheetSelect(select);
}
function initSheetSelects(root) {
  (root || document).querySelectorAll('.sheet-select select').forEach(bindSheetSelect);
}
function cleanupTxPendingAttachments() {
  const ids = txPendingAttachments.map(a => a && a.staging_id).filter(Boolean);
  if (ids.length) {
    try { api('/api/attachments/staging/discard', { method: 'POST', body: JSON.stringify({ staging_ids: ids }) }); } catch (_) {}
  }
  txPendingAttachments = [];
}
function closeModal(id) {
  $('#' + id).classList.remove('open');
  if (id === 'txModal') {
    closeModal('sheetPickerModal');
    setTxFormReadOnly(false);
    cleanupTxPendingAttachments();
    txAttachments = [];
    txRemovedAttachmentIds = [];
  }
  if (id === 'dtPickerModal') {
    try { if (document.activeElement && document.activeElement.blur) document.activeElement.blur(); } catch (_) {}
  }
  if (id === 'attPreviewModal') resetAttachmentPreview();
}
$$('[data-close]').forEach(b => b.onclick = () => closeModal(b.dataset.close));
$$('.modal-backdrop').forEach(bg => bg.addEventListener('click', e => {
  if (e.target !== bg || bg.id === 'confirmModal') return;
  if (bg.id === 'sheetPickerModal' && Date.now() - sheetPickerOpenedAt < 400) return;
  closeModal(bg.id);
}));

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
  for (const id of ['dtPickerModal', 'attPreviewModal', 'txAttachListModal', 'txDetailModal', 'sheetPickerModal', 'txActionModal', 'kindPickerModal', 'txModal', 'assetModal', 'filterDrawer']) {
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
function startAddTx() {
  refreshChannels();
  openModal('kindPickerModal');
}
$('#navAddTx').onclick = () => startAddTx();
$$('#kindPickerModal [data-kind]').forEach(btn => btn.onclick = () => {
  refreshChannels();
  if (!channels.length) { closeModal('kindPickerModal'); toast('请先在资产台账登记资产账户'); navigate('assets'); return; }
  const kind = btn.dataset.kind;
  closeModal('kindPickerModal');
  openTxForm(null, kind);
});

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
      <div class="asset-info"><b>${escapeHtml(a.name)}</b><small>${escapeHtml(a.kind)}${a.note ? ' · ' + escapeHtml(a.note) : ''}${a.balance_pending ? ' · 暂未设置余额' : (a.balance_set_at ? ' · 余额更新于 ' + escapeHtml(String(a.balance_set_at).slice(0, 19)) : '')}</small></div>
      <div class="asset-right">
        <strong class="${a.balance_pending ? 'asset-pending-balance' : (Number(a.balance) < 0 ? 'expense-money' : '')}">${a.balance_pending ? '待设置余额' : money(a.balance)}</strong>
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
  form.elements.balance.value = item ? (item.balance_pending ? '' : item.balance) : '';
  form.elements.balance.placeholder = item && item.balance_pending ? '待设置，可暂不填写' : '不填表示暂不设置';
  form.elements.note.value = item ? (item.note || '') : '';
  $('#assetFormHint').style.display = 'block';
  $('#assetFormHint').textContent = item && item.balance_pending
    ? '填写当前账户余额并保存后，以保存时刻为余额基准；之后记账的明细才会影响余额，之前补记的明细不改变余额。'
    : '余额可暂不设置；填写后以保存时刻为准，只有该时刻之后记账的明细才会影响余额。账户名称为跨端识别标识，创建后不可修改。';
  openModal('assetModal');
}
$('#addAssetBtn').onclick = () => openAssetForm(null);
$('#assetForm').onsubmit = async e => {
  e.preventDefault();
  const fd = new FormData(e.target);
  const rawBalance = String(fd.get('balance') ?? '').trim();
  const pending = rawBalance === '';
  const balance = pending ? 0 : Number(rawBalance);
  if (!pending && !Number.isFinite(balance)) return toast('请输入正确的余额');
  try {
    if (editingAssetId) {
      const payload = { kind: fd.get('kind'), balance, balance_pending: pending, note: (fd.get('note') || '').trim() };
      api(`/api/assets/${editingAssetId}`, { method: 'PUT', body: JSON.stringify(payload) });
      toast(pending ? '已设为暂不设置余额' : '资产账户已更新');
    } else {
      const payload = { name: (fd.get('name') || '').trim(), kind: fd.get('kind'), balance, balance_pending: pending, note: (fd.get('note') || '').trim() };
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
let flowState = { assetId: null, page: 0, totalPages: 0, total: 0, items: [], asset: null };
function fetchFlowPage(page, append) {
  const data = api(`/api/assets/${flowState.assetId}/ledger?page=${page}&page_size=${MOBILE_PAGE_SIZE}`);
  const items = data.items || [];
  flowState.asset = data.asset || flowState.asset;
  flowState.items = append ? flowState.items.concat(items) : items;
  flowState.page = Number(data.page || page);
  flowState.total = Number(data.total || 0);
  flowState.totalPages = Number(data.total_pages || 0);
  renderFlowList(append);
}
function renderFlowList(keepScroll) {
  const a = flowState.asset || {};
  const items = flowState.items;
  $('#flowAssetName').textContent = a.name || '—';
  $('#flowBalance').textContent = a.balance_pending ? '待设置余额' : money(a.balance);
  $('#flowKind').textContent = `${a.kind || ''}${a.note ? ' · ' + a.note : ''}${a.balance_pending ? ' · 请填写当前余额' : ''}`;
  $('#flowCount').textContent = `共 ${flowState.total} 条`;
  const box = $('#flowList'), top = box.scrollTop;
  box.innerHTML = items.length ? items.map(l => {
    const positive = Number(l.change_amount) >= 0;
    return `<div class="flow-row">
      <div class="flow-top"><span class="flow-reason">${escapeHtml(l.reason || '资产变动')}</span>
      <span class="flow-change ${positive ? 'income-money' : 'expense-money'}">${positive ? '+' : ''}${Number(l.change_amount).toFixed(2)}</span></div>
      <div class="flow-meta"><span>${escapeHtml(String(l.created_at || '').replace('T', ' ').slice(0, 19))}</span></div>
    </div>`;
  }).join('') : '<div class="empty-box">该账户暂无流水</div>';
  if (keepScroll) box.scrollTop = top;
}
function loadMoreFlows() {
  if (flowState.page >= flowState.totalPages) return;
  fetchFlowPage(flowState.page + 1, true);
}
function renderFlows() {
  const id = Number(selectedFlowAssetId || 0);
  if (!id) return;
  try {
    flowState = { assetId: id, page: 0, totalPages: 0, total: 0, items: [], asset: null };
    fetchFlowPage(1, false);
  } catch (err) { toast(err.message); }
}
$('#flowList').addEventListener('scroll', () => {
  const el = $('#flowList');
  if (flowState.assetId && flowState.page < flowState.totalPages && el.scrollTop + el.clientHeight >= el.scrollHeight - 120) loadMoreFlows();
});
$('#flowBackBtn').onclick = () => { showAssetOverview(); loadAssets(); };

// ---------- 明细账本 ----------
const MOBILE_PAGE_SIZE = 50;
let ledgerState = { page: 0, totalPages: 0, total: 0, items: [], income: 0, expense: 0 };
function ledgerDefaultDateRange() {
  const today = todayStr();
  return { start: today.slice(0, 8) + '01', end: today };
}
function ensureLedgerDateRange() {
  if (ledgerFilterReady) return;
  const range = ledgerDefaultDateRange();
  ledgerStartDate = range.start;
  ledgerEndDate = range.end;
  ledgerChannel = 'all';
  ledgerFilterReady = true;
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
  syncSheetSelect(sel);
}
function populateLedgerChannelFilter() {
  const sel = $('#ledgerChannelFilter');
  if (!sel) return;
  const names = Array.from(new Set((channels || []).map(n => String(n || '').trim()).filter(Boolean)));
  if (ledgerChannel !== 'all' && !names.includes(ledgerChannel)) ledgerChannel = 'all';
  sel.innerHTML = '<option value="all">全部收支账户</option>' + names.map(n => `<option value="${escapeHtml(n)}">${escapeHtml(n)}</option>`).join('');
  sel.value = ledgerChannel;
  syncSheetSelect(sel);
}
function syncLedgerFilterControls() {
  ensureLedgerDateRange();
  const startEl = $('#ledgerStartDate'), endEl = $('#ledgerEndDate');
  if (startEl) startEl.value = ledgerStartDate;
  if (endEl) endEl.value = ledgerEndDate;
  populateLedgerChannelFilter();
  syncSheetSelect($('#kindFilter'));
  syncSheetSelect($('#categoryFilter'));
}
function updateFilterBadge() {
  ensureLedgerDateRange();
  const def = ledgerDefaultDateRange();
  const kind = $('#kindFilter').value, cat = $('#categoryFilter').value;
  let n = 0;
  if (kind !== 'all') n++;
  if (cat !== 'all') n++;
  if (ledgerChannel !== 'all') n++;
  if (ledgerStartDate !== def.start || ledgerEndDate !== def.end) n++;
  const badge = $('#filterCount');
  if (!badge) return;
  if (n > 0) { badge.textContent = n; badge.style.display = 'inline-block'; }
  else badge.style.display = 'none';
}
function loadLedgerPage() {
  ensureLedgerDateRange();
  refreshChannels();
  populateLedgerChannelFilter();
  populateLedgerCategories();
  loadLedger();
}
function openFilterDrawer() {
  ensureLedgerDateRange();
  refreshChannels();
  populateLedgerCategories();
  syncLedgerFilterControls();
  updateFilterBadge();
  openModal('filterDrawer');
}
function ledgerQueryParams(page) {
  ensureLedgerDateRange();
  const kind = $('#kindFilter').value, cat = $('#categoryFilter').value, kw = $('#searchInput').value.trim();
  const params = new URLSearchParams();
  if (kind !== 'all') params.set('kind', kind);
  if (cat !== 'all') params.set('category', cat);
  if (ledgerChannel !== 'all') params.set('channel', ledgerChannel);
  if (ledgerStartDate) params.set('start', ledgerStartDate);
  if (ledgerEndDate) params.set('end', ledgerEndDate);
  if (kw) params.set('keyword', kw);
  params.set('page', String(page));
  params.set('page_size', String(MOBILE_PAGE_SIZE));
  return params;
}
function loadLedger() {
  refreshChannels();
  updateFilterBadge();
  const params = ledgerQueryParams(1);
  const data = api('/api/transactions?' + params.toString());
  const items = Array.isArray(data) ? data : (data.items || []);
  ledgerState.items = items;
  ledgerState.page = Array.isArray(data) ? 1 : Number(data.page || 1);
  ledgerState.total = Array.isArray(data) ? items.length : Number(data.total || 0);
  ledgerState.totalPages = Array.isArray(data) ? 1 : Number(data.total_pages || 0);
  ledgerState.income = Array.isArray(data) ? items.filter(i => i.kind === 'income').reduce((s, i) => s + Number(i.amount || 0), 0) : Number(data.income_total || 0);
  ledgerState.expense = Array.isArray(data) ? items.filter(i => i.kind === 'expense').reduce((s, i) => s + Number(i.amount || 0), 0) : Number(data.expense_total || 0);
  renderLedgerList();
}
function loadMoreLedger() {
  if (ledgerState.page >= ledgerState.totalPages) return;
  const params = ledgerQueryParams(ledgerState.page + 1);
  const data = api('/api/transactions?' + params.toString());
  const items = Array.isArray(data) ? data : (data.items || []);
  if (!items.length) { ledgerState.page = ledgerState.totalPages; return; }
  ledgerState.items = ledgerState.items.concat(items);
  ledgerState.page = Number(data.page || (ledgerState.page + 1));
  ledgerState.totalPages = Number(data.total_pages || ledgerState.totalPages);
  const box = $('#ledgerList'), top = box.scrollTop;
  renderLedgerList();
  box.scrollTop = top;
}
function renderLedgerList() {
  const items = ledgerState.items;
  $('#ledgerSummary').innerHTML = `<span>共<b>${ledgerState.total}</b>笔　　<b class="income-money">收入${money(ledgerState.income)}元</b>　　<b class="expense-money">支出${money(ledgerState.expense)}元</b></span>`;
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
          <div class="ledger-row" data-tx-id="${i.id}">
            <div class="tx-icon ${i.kind === 'expense' ? 'expense' : ''}">${escapeHtml(i.category.slice(0, 1))}</div>
            <div class="tx-main"><b>${escapeHtml(i.category)}</b><small class="tx-time">${escapeHtml(txTimeText(i))}</small><small>${escapeHtml(i.channel)}${i.note ? ' · ' + escapeHtml(i.note) : ''}${Array.isArray(i.attachments) && i.attachments.length ? ' <span class="tx-attachment-badge">📎' + i.attachments.length + '</span>' : ''}</small></div>
            <span class="tx-amount ${i.kind === 'expense' ? 'expense-money' : 'income-money'}">${i.kind === 'expense' ? '-' : '+'}${Number(i.amount).toFixed(2)}</span>
          </div>`).join('')}
        </div>
      </div>`;
    });
  } else {
    ledgerHtml = '<div class="empty-box">没有找到记录<br/>点击底部「＋ 记一笔」开始记账</div>';
  }
  $('#ledgerList').innerHTML = ledgerHtml;
  bindLedgerRows(items);
}
$('#ledgerList').addEventListener('scroll', () => {
  const el = $('#ledgerList');
  if (ledgerState.page < ledgerState.totalPages && el.scrollTop + el.clientHeight >= el.scrollHeight - 120) loadMoreLedger();
});
let suppressLedgerClickUntil = 0;
let txActionItem = null;
function bindLedgerRows(items) {
  $$('#ledgerList .ledger-row').forEach(row => {
    const item = items.find(i => i.id === Number(row.dataset.txId));
    if (!item) return;
    let timer = null, startX = 0, startY = 0, longPressed = false;
    const cancel = () => { clearTimeout(timer); timer = null; };
    row.addEventListener('pointerdown', e => {
      if (e.pointerType === 'mouse' && e.button !== 0) return;
      startX = e.clientX; startY = e.clientY; longPressed = false;
      cancel();
      timer = setTimeout(() => {
        timer = null; longPressed = true;
        suppressLedgerClickUntil = Date.now() + 700;
        try { if (navigator.vibrate) navigator.vibrate(18); } catch (_) {}
        openTxForm(item, null, true);
      }, 500);
    });
    row.addEventListener('pointermove', e => {
      if (timer && (Math.abs(e.clientX - startX) > 10 || Math.abs(e.clientY - startY) > 10)) cancel();
    });
    row.addEventListener('pointerup', () => {
      const fired = longPressed;
      cancel();
      if (fired) suppressLedgerClickUntil = Date.now() + 700;
    });
    row.addEventListener('pointercancel', cancel);
    row.addEventListener('pointerleave', () => { if (timer) cancel(); });
    row.addEventListener('contextmenu', e => e.preventDefault());
    row.addEventListener('click', () => {
      if (Date.now() < suppressLedgerClickUntil) return;
      openTxForm(item);
    });
  });
}
function txKindLabel(kind) { return kind === 'income' ? '收入' : kind === 'expense' ? '支出' : String(kind || '—'); }
function openTxActionModal(item) {
  if (!item) return;
  txActionItem = item;
  const atts = Array.isArray(item.attachments) ? item.attachments : [];
  $('#txActionSummary').innerHTML = `<span><b>${escapeHtml(item.category || '未分类')}</b><small>${escapeHtml(txTimeText(item))}</small></span><b class="${item.kind === 'expense' ? 'expense-money' : 'income-money'}">${item.kind === 'expense' ? '-' : '+'}${money(item.amount)}</b>`;
  $('#txActionAttachHint').textContent = atts.length ? `共 ${atts.length} 个附件，点击查看` : '暂无附件';
  openModal('txActionModal');
}
function openTxDetail(item) {
  if (!item) return;
  const atts = Array.isArray(item.attachments) ? item.attachments : [];
  const color = item.kind === 'expense' ? 'expense-money' : 'income-money';
  const rows = [
    ['类型', escapeHtml(txKindLabel(item.kind))],
    ['金额', `<b class="${color}">${item.kind === 'expense' ? '-' : '+'}${money(item.amount)}</b>`],
    ['分类', escapeHtml(item.category || '—')],
    ['渠道账户', escapeHtml(item.channel || '—')],
    ['记账时间', escapeHtml(txTimeText(item))],
    ['备注', escapeHtml(item.note || '—')],
    ['附件', atts.length ? `${atts.length} 个` : '暂无附件']
  ];
  $('#txDetailBody').innerHTML = rows.map(([label, value]) => `<div class="tx-detail-row"><span>${label}</span><div>${value}</div></div>`).join('');
  openModal('txDetailModal');
}
function openTxAttachmentList(item) {
  if (!item) return;
  const atts = Array.isArray(item.attachments) ? item.attachments : [];
  const body = $('#txAttachListBody');
  if (!atts.length) {
    body.innerHTML = '<div class="tx-attach-view-empty">该笔记录暂无附件</div>';
  } else {
    const tip = atts.some(a => previewKind(a, false).isImage) ? '点击附件预览，多张图片可左右切换' : '点击附件即可预览或打开';
    body.innerHTML = `<div class="tx-attach-view-tip">${tip}</div>` + atts.map(a => `<button type="button" class="tx-attachment-chip existing tx-attach-view-row" data-view-att="${a.id}"><span class="chip-name">📎 ${escapeHtml(a.file_name || '附件')}</span><small>${formatAttachmentSize(a.size)}</small><span class="tx-attach-view-arrow">›</span></button>`).join('');
    body.querySelectorAll('[data-view-att]').forEach(btn => {
      btn.onclick = () => {
        const att = atts.find(a => a.id === Number(btn.dataset.viewAtt));
        if (att) openAttachmentPreview(att, false, { stored: atts, pending: [] });
      };
    });
  }
  openModal('txAttachListModal');
}
$('#txActionDetailBtn').onclick = () => { const item = txActionItem; closeModal('txActionModal'); if (item) openTxDetail(item); };
$('#txActionAttachBtn').onclick = () => { const item = txActionItem; closeModal('txActionModal'); if (item) openTxAttachmentList(item); };
$('#kindFilter').onchange = () => populateLedgerCategories();
$('#openFilterBtn').onclick = openFilterDrawer;
$('#filterForm').onsubmit = e => {
  e.preventDefault();
  let start = $('#ledgerStartDate').value || '';
  let end = $('#ledgerEndDate').value || '';
  if (start && end && start > end) { const tmp = start; start = end; end = tmp; }
  ledgerStartDate = start;
  ledgerEndDate = end;
  ledgerChannel = $('#ledgerChannelFilter').value || 'all';
  closeModal('filterDrawer');
  loadLedger();
};
$('#filterResetBtn').onclick = () => {
  const range = ledgerDefaultDateRange();
  ledgerStartDate = range.start;
  ledgerEndDate = range.end;
  ledgerChannel = 'all';
  $('#kindFilter').value = 'all';
  populateLedgerCategories();
  $('#categoryFilter').value = 'all';
  closeModal('filterDrawer');
  loadLedger();
};
$('#searchInput').oninput = () => { clearTimeout(loadLedger._t); loadLedger._t = setTimeout(loadLedger, 250); };

// ---------- 分类输入：点击手填，长按从底部选择历史分类 ----------
let txCategoryLongPressAt = 0;
function openTxCategoryPicker() {
  const items = [];
  try {
    const all = api('/api/transactions') || [];
    all.filter(i => i && i.kind === txKind && i.category).forEach(i => {
      const c = String(i.category).trim();
      if (c && !items.includes(c)) items.push(c);
    });
  } catch (_) {}
  const label = txKind === 'income' ? '收入' : '支出';
  const input = $('#txCategoryInput');
  openSheetPicker({
    title: `选择历史${label}分类`,
    items: items.map(c => ({ value: c, label: c })),
    value: input ? input.value : '',
    emptyText: '暂无历史分类，关闭后点击输入框手填',
    onSelect: c => {
      if (input) {
        input.value = c;
        try { input.blur(); } catch (_) {}
      }
    }
  });
}
(function initTxCategoryPicker() {
  const input = $('#txCategoryInput');
  if (!input) return;
  let timer = null, startX = 0, startY = 0, longPressed = false;
  const cancel = () => { clearTimeout(timer); timer = null; };
  input.addEventListener('pointerdown', e => {
    if (e.pointerType === 'mouse' && e.button !== 0) return;
    startX = e.clientX;
    startY = e.clientY;
    longPressed = false;
    cancel();
    timer = setTimeout(() => {
      timer = null;
      longPressed = true;
      txCategoryLongPressAt = Date.now();
      try { input.blur(); } catch (_) {}
      try { if (navigator.vibrate) navigator.vibrate(18); } catch (_) {}
      openTxCategoryPicker();
    }, 480);
  });
  input.addEventListener('pointermove', e => {
    if (timer && (Math.abs(e.clientX - startX) > 10 || Math.abs(e.clientY - startY) > 10)) cancel();
  });
  input.addEventListener('pointerup', cancel);
  input.addEventListener('pointercancel', () => { cancel(); longPressed = false; });
  input.addEventListener('click', e => {
    if (longPressed || Date.now() < txCategoryLongPressAt + 600) {
      e.preventDefault();
      e.stopPropagation();
      longPressed = false;
      try { input.blur(); } catch (_) {}
    }
  });
  input.addEventListener('contextmenu', e => e.preventDefault());
})();

function formatAttachmentSize(size) {
  const n = Number(size || 0);
  if (n < 1024) return n + ' B';
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
  return (n / 1024 / 1024).toFixed(1) + ' MB';
}
function currentAttachmentCount() {
  return txAttachments.filter(a => !txRemovedAttachmentIds.includes(a.id)).length + txPendingAttachments.length;
}
function renderTxAttachments() {
  const list = $('#txAttachmentList');
  if (!list) return;
  const existing = txAttachments.filter(a => !txRemovedAttachmentIds.includes(a.id));
  const parts = [];
  existing.forEach(a => {
    parts.push(`<div class="tx-attachment-chip existing" data-open-attachment="${a.id}"><span class="chip-name">📎 ${escapeHtml(a.file_name)}</span><small>${formatAttachmentSize(a.size)}</small>${txDetailMode ? '' : `<button type="button" class="tx-attachment-remove" data-remove-existing="${a.id}" aria-label="移除附件">×</button>`}</div>`);
  });
  txPendingAttachments.forEach((a, i) => {
    parts.push(`<div class="tx-attachment-chip pending" data-open-pending="${i}"><span class="chip-name">📎 ${escapeHtml(a.name || '附件')}</span><small>待上传</small><button type="button" class="tx-attachment-remove" data-remove-pending="${i}" aria-label="移除附件">×</button></div>`);
  });
  const count = existing.length + txPendingAttachments.length;
  list.innerHTML = parts.join('') || '<div class="tx-attachment-empty">暂无附件</div>';
  const badge = $('#txAttachmentTabCount');
  if (badge) {
    badge.textContent = String(count);
    badge.style.display = count ? 'inline-block' : 'none';
  }
  list.querySelectorAll('[data-open-attachment]').forEach(chip => {
    chip.onclick = () => {
      const att = txAttachments.find(a => a.id === Number(chip.dataset.openAttachment));
      if (att) openAttachmentPreview(att, false);
    };
  });
  list.querySelectorAll('[data-open-pending]').forEach(chip => {
    chip.onclick = () => {
      const idx = Number(chip.dataset.openPending);
      const att = txPendingAttachments[idx];
      if (att) openAttachmentPreview(att, true);
    };
  });
  list.querySelectorAll('[data-remove-existing]').forEach(btn => {
    btn.onclick = e => {
      e.stopPropagation();
      const id = Number(btn.dataset.removeExisting);
      if (!txRemovedAttachmentIds.includes(id)) txRemovedAttachmentIds.push(id);
      renderTxAttachments();
    };
  });
  list.querySelectorAll('[data-remove-pending]').forEach(btn => {
    btn.onclick = e => {
      e.stopPropagation();
      const idx = Number(btn.dataset.removePending);
      const item = txPendingAttachments[idx];
      if (!item) return;
      txPendingAttachments.splice(idx, 1);
      if (item.staging_id) {
        try { api('/api/attachments/staging/discard', { method: 'POST', body: JSON.stringify({ staging_ids: [item.staging_id] }) }); } catch (_) {}
      }
      renderTxAttachments();
    };
  });
}
function previewKind(att, pending) {
  const mime = String((pending ? att.mime : att.mime_type) || '').toLowerCase();
  const name = String((pending ? att.name : att.file_name) || '附件');
  const isPdf = mime.startsWith('application/pdf') || /\.pdf$/i.test(name);
  const isImage = mime.startsWith('image/') || /\.(jpe?g|png|gif|webp|bmp|heic|heif)$/i.test(name);
  return {
    source: pending ? 'staging' : 'stored',
    key: String(pending ? (att.staging_id || '') : (att.stored_name || '')),
    mime, name, isPdf, isImage
  };
}
function previewKey(item) { return item.source + ':' + item.key; }
function currentPreviewableImages(context) {
  const items = [];
  const stored = context && Array.isArray(context.stored) ? context.stored : txAttachments;
  stored.filter(a => context ? true : !txRemovedAttachmentIds.includes(a.id)).forEach(a => {
    const p = previewKind(a, false);
    if (p.key && p.isImage) items.push(p);
  });
  const pending = context ? (context.pending || []) : txPendingAttachments;
  pending.forEach(a => {
    const p = previewKind(a, true);
    if (p.key && p.isImage) items.push(p);
  });
  return items;
}
function openAttachmentPreview(att, pending, context) {
  const item = previewKind(att, pending);
  if (!item.key) return toast('附件不存在');
  if (item.isPdf) return openPdfPreview(item);
  if (item.isImage) {
    const list = currentPreviewableImages(context);
    let idx = list.findIndex(x => x.source === item.source && x.key === item.key);
    if (idx < 0) { list.push(item); idx = list.length - 1; }
    return openImagePreview(list, idx);
  }
  if (pending) return toast('保存后可打开此类型附件');
  try { Android.openAttachment(att.stored_name || '', att.mime_type || '', att.file_name || ''); }
  catch (_) { toast('无法打开附件'); }
}
function updatePreviewHeader() {
  const titleEl = $('#previewTitle'), subEl = $('#previewSubTitle');
  const prevBtn = $('#previewPrevBtn'), nextBtn = $('#previewNextBtn'), counter = $('#previewCounter');
  prevBtn.disabled = false;
  nextBtn.disabled = false;
  if (previewState.mode === 'image' && previewState.items.length) {
    const len = previewState.items.length;
    const item = previewState.items[previewState.index];
    titleEl.textContent = item.name || '图片';
    subEl.textContent = len > 1 ? `图片 · ${previewState.index + 1} / ${len}` : '图片';
    prevBtn.textContent = '‹ 上一张';
    nextBtn.textContent = '下一张 ›';
    prevBtn.style.visibility = len > 1 ? 'visible' : 'hidden';
    nextBtn.style.visibility = len > 1 ? 'visible' : 'hidden';
    counter.textContent = len > 1 ? `${previewState.index + 1} / ${len}` : '1 / 1';
  } else if (previewState.mode === 'pdf' && previewState.pdfItem) {
    const count = previewState.pdfPageCount;
    titleEl.textContent = previewState.pdfItem.name || 'PDF';
    subEl.textContent = count > 0 ? `PDF · 第 ${previewState.pdfPage + 1} / ${count} 页` : 'PDF';
    prevBtn.textContent = '‹ 上一页';
    nextBtn.textContent = '下一页 ›';
    const show = count > 1;
    prevBtn.style.visibility = show ? 'visible' : 'hidden';
    nextBtn.style.visibility = show ? 'visible' : 'hidden';
    prevBtn.disabled = !show || previewState.pdfPage <= 0;
    nextBtn.disabled = !show || previewState.pdfPage >= count - 1;
    counter.textContent = count > 0 ? `第 ${previewState.pdfPage + 1} / ${count} 页` : '加载中…';
  }
}
function showPreviewLoading(msg) {
  const img = $('#previewImage');
  if (img) img.style.display = 'none';
  const loading = $('#previewLoading');
  if (!loading) return;
  loading.classList.remove('error');
  loading.textContent = msg || '加载中…';
  loading.style.display = 'block';
}
function showPreviewError(msg) {
  const img = $('#previewImage');
  if (img) img.style.display = 'none';
  const loading = $('#previewLoading');
  if (!loading) return;
  loading.classList.add('error');
  loading.textContent = msg || '预览失败';
  loading.style.display = 'block';
}
function renderPreviewData(data) {
  const img = $('#previewImage');
  const loading = $('#previewLoading');
  img.onload = () => {
    img.style.display = 'block';
    if (loading) loading.style.display = 'none';
    const stage = $('#previewStage');
    if (stage && previewState.mode === 'pdf') stage.scrollTop = 0;
  };
  img.onerror = () => showPreviewError('图片显示失败');
  img.src = data.dataUrl;
}
function showImageAt(index) {
  if (previewState.mode !== 'image' || !previewState.items.length) return;
  const len = previewState.items.length;
  const i = ((index % len) + len) % len;
  previewState.index = i;
  const item = previewState.items[i];
  updatePreviewHeader();
  const seq = ++previewState.loadSeq;
  const key = previewKey(item);
  if (previewImageCache.has(key)) {
    renderPreviewData(previewImageCache.get(key));
    return;
  }
  showPreviewLoading('加载中…');
  bridgeCall('previewAttachment', item.source, item.key, item.mime, item.name).then(res => {
    if (previewState.mode !== 'image' || seq !== previewState.loadSeq) return;
    if (!res || !res.ok) { showPreviewError((res && res.error) || '无法预览该图片'); return; }
    if (res.kind !== 'image') { showPreviewError('无法预览该图片'); return; }
    const data = { dataUrl: res.data_url, width: res.width, height: res.height };
    previewImageCache.set(key, data);
    renderPreviewData(data);
  }).catch(err => {
    if (previewState.mode === 'image' && seq === previewState.loadSeq) {
      showPreviewError((err && err.message) || '无法预览该图片');
    }
  });
}
function openImagePreview(items, index) {
  previewState = { mode: 'image', items, index, pdfItem: null, pdfPage: 0, pdfPageCount: 0, loadSeq: 0, pageSeq: 0 };
  $('#previewStage').className = 'preview-stage mode-image';
  openModal('attPreviewModal');
  showImageAt(index);
}
function loadPdfPage(page) {
  if (previewState.mode !== 'pdf' || !previewState.pdfItem) return;
  const count = previewState.pdfPageCount;
  if (page < 0 || page >= count) return;
  previewState.pdfPage = page;
  updatePreviewHeader();
  const seq = ++previewState.pageSeq;
  const item = previewState.pdfItem;
  const key = previewKey(item) + ':p' + page;
  if (previewPdfPageCache.has(key)) {
    renderPreviewData(previewPdfPageCache.get(key));
    return;
  }
  showPreviewLoading('正在加载第 ' + (page + 1) + ' 页…');
  bridgeCall('renderPdfPage', item.source, item.key, page).then(res => {
    if (previewState.mode !== 'pdf' || seq !== previewState.pageSeq) return;
    if (!res || !res.ok) { showPreviewError((res && res.error) || 'PDF 页面加载失败'); return; }
    const data = { dataUrl: res.data_url, width: res.width, height: res.height };
    previewPdfPageCache.set(key, data);
    renderPreviewData(data);
  }).catch(err => {
    if (previewState.mode === 'pdf' && seq === previewState.pageSeq) {
      showPreviewError((err && err.message) || 'PDF 页面加载失败');
    }
  });
}
function openPdfPreview(item) {
  previewState = { mode: 'pdf', items: [item], index: 0, pdfItem: item, pdfPage: 0, pdfPageCount: 0, loadSeq: 0, pageSeq: 0 };
  $('#previewStage').className = 'preview-stage mode-pdf';
  openModal('attPreviewModal');
  updatePreviewHeader();
  showPreviewLoading('正在打开 PDF…');
  const seq = ++previewState.loadSeq;
  bridgeCall('previewAttachment', item.source, item.key, item.mime, item.name).then(res => {
    if (previewState.mode !== 'pdf' || seq !== previewState.loadSeq) return;
    if (!res || !res.ok) { showPreviewError((res && res.error) || 'PDF 打开失败'); return; }
    if (res.kind !== 'pdf' || !(res.page_count > 0)) { showPreviewError('PDF 打开失败'); return; }
    previewState.pdfPageCount = Number(res.page_count) || 0;
    previewState.pdfPage = 0;
    updatePreviewHeader();
    loadPdfPage(0);
  }).catch(err => {
    if (previewState.mode === 'pdf' && seq === previewState.loadSeq) {
      showPreviewError((err && err.message) || 'PDF 打开失败');
    }
  });
}
function previewGo(delta) {
  if (!$('#attPreviewModal').classList.contains('open')) return;
  if (previewState.mode === 'image') {
    if (previewState.items.length <= 1) return;
    showImageAt(previewState.index + delta);
  } else if (previewState.mode === 'pdf') {
    if (previewState.pdfPageCount <= 1) return;
    const target = previewState.pdfPage + delta;
    if (target < 0 || target >= previewState.pdfPageCount) return;
    loadPdfPage(target);
  }
}
function resetAttachmentPreview() {
  previewState = { mode: '', items: [], index: 0, pdfItem: null, pdfPage: 0, pdfPageCount: 0, loadSeq: 0, pageSeq: 0 };
  previewImageCache.clear();
  previewPdfPageCache.clear();
  const img = $('#previewImage');
  if (img) { img.onload = null; img.onerror = null; img.removeAttribute('src'); img.style.display = 'none'; }
  const loading = $('#previewLoading');
  if (loading) { loading.style.display = 'none'; loading.classList.remove('error'); loading.textContent = '加载中…'; }
  const stage = $('#previewStage');
  if (stage) stage.className = 'preview-stage';
}
$('#previewPrevBtn').onclick = () => previewGo(-1);
$('#previewNextBtn').onclick = () => previewGo(1);
(function () {
  let touchX = 0, touchY = 0;
  const stage = $('#previewStage');
  stage.addEventListener('touchstart', e => {
    if (e.touches.length !== 1) return;
    touchX = e.touches[0].clientX;
    touchY = e.touches[0].clientY;
  }, { passive: true });
  stage.addEventListener('touchend', e => {
    if (!$('#attPreviewModal').classList.contains('open') || !e.changedTouches.length) return;
    const dx = e.changedTouches[0].clientX - touchX;
    const dy = e.changedTouches[0].clientY - touchY;
    if (Math.abs(dx) < 45 || Math.abs(dx) < Math.abs(dy)) return;
    previewGo(dx < 0 ? 1 : -1);
  }, { passive: true });
})();
$('#txTakePhotoBtn').onclick = async () => {
  if (txDetailMode) return;
  if (currentAttachmentCount() >= 20) return toast('每笔记录最多上传 20 个附件');
  try {
    const res = await bridgeCall('takePhoto');
    if (!res || res.cancelled) return;
    const items = Array.isArray(res.items) ? res.items : [];
    if (items.length) {
      txPendingAttachments.push(items[0]);
      renderTxAttachments();
      toast('照片已添加');
    } else {
      toast((res && (res.error || (res.errors && res.errors[0]))) || '拍照失败');
    }
  } catch (err) { toast((err && err.message) || '拍照失败'); }
};
$('#txPickAttachmentsBtn').onclick = async () => {
  if (txDetailMode) return;
  const remain = 20 - currentAttachmentCount();
  if (remain <= 0) return toast('每笔记录最多上传 20 个附件');
  try {
    const res = await bridgeCall('pickAttachments');
    if (!res || res.cancelled) return;
    const items = Array.isArray(res.items) ? res.items : [];
    if (items.length) {
      const accepted = items.slice(0, remain);
      if (items.length > remain) {
        const extra = items.slice(remain).map(a => a && a.staging_id).filter(Boolean);
        if (extra.length) {
          try { api('/api/attachments/staging/discard', { method: 'POST', body: JSON.stringify({ staging_ids: extra }) }); } catch (_) {}
        }
      }
      txPendingAttachments.push(...accepted);
      renderTxAttachments();
    }
    if (res.errors && res.errors.length) {
      toast(items.length ? `部分附件未添加：${res.errors[0]}` : (res.error || res.errors[0] || '读取附件失败'));
    }
  } catch (err) { toast((err && err.message) || '选择附件失败'); }
};
function setTxTab(tab) {
  $$('#txTabs .tx-tab').forEach(b => {
    const active = b.dataset.txTab === tab;
    b.classList.toggle('active', active);
    b.setAttribute('aria-selected', active ? 'true' : 'false');
  });
  $$('#txForm .tx-tab-pane').forEach(p => p.classList.toggle('active', p.dataset.txPane === tab));
}
$$('#txTabs .tx-tab').forEach(b => b.onclick = () => setTxTab(b.dataset.txTab));
let txDetailMode = false;
function setTxFormReadOnly(readOnly) {
  txDetailMode = !!readOnly;
  const form = $('#txForm');
  if (!form) return;
  form.classList.toggle('detail-mode', txDetailMode);
  form.querySelectorAll('input,select,textarea').forEach(el => { el.disabled = txDetailMode; });
  form.querySelectorAll('.sheet-select select').forEach(syncSheetSelect);
  const actions = $('.tx-attachment-actions'); if (actions) actions.style.display = txDetailMode ? 'none' : '';
  const hint = $('.tx-attachment-hint');
  if (hint) hint.textContent = txDetailMode ? '点击附件可预览，多张图片可左右切换' : '支持拍照或一次选择多个图片、PDF 等文件；单个不超过 20MB，每笔最多 20 个';
  const cancel = $('#txCancelBtn'); if (cancel) cancel.textContent = txDetailMode ? '关闭' : '取消';
  const save = $('#txSaveBtn'); if (save) save.style.display = txDetailMode ? 'none' : '';
}
function openTxForm(item, initialKind, detail) {
  refreshChannels();
  if (!channels.length) { toast('请先在资产台账登记资产账户'); navigate('assets'); return; }
  txDetailMode = !!(detail && item);
  editingTxId = item ? item.id : null;
  txKind = item ? item.kind : (initialKind || 'expense');
  $('#txModalTitle').textContent = txDetailMode ? '明细详情' : `${item ? '修改记录' : '记一笔'} · ${txKind === 'income' ? '收入' : '支出'}`;
  const form = $('#txForm');
  form.reset();
  setTxTab('form');
  form.elements.amount.value = item ? item.amount : '';
  form.elements.channel.innerHTML = channels.map(c => `<option value="${escapeHtml(c)}">${escapeHtml(c)}</option>`).join('');
  form.elements.channel.value = item ? item.channel : channels[0];
  syncSheetSelect(form.elements.channel);
  const txDate = item ? (item.date || '') : todayStr();
  const itemTime = item ? (normalizeTimeValue(item.time) || timePartFromCreated(item.created_at) || '00:00:00') : localTimeStr();
  const dtInput = $('#txDateTime');
  if (dtInput) dtInput.value = formatDateTimeValue(txDate, itemTime);
  form.elements.note.value = item ? (item.note || '') : '';
  form.elements.category.value = item ? (item.category || '') : '';
  txAttachments = Array.isArray(item && item.attachments) ? item.attachments.map(a => ({ ...a })) : [];
  txPendingAttachments = [];
  txRemovedAttachmentIds = [];
  $('#txDeleteBtn').style.display = (!txDetailMode && item) ? 'inline-block' : 'none';
  renderTxAttachments();
  setTxFormReadOnly(txDetailMode);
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
$('#txForm').onsubmit = async e => {
  e.preventDefault();
  if (txDetailMode) return;
  const fd = new FormData(e.target);
  const dt = splitDateTimeLocal(fd.get('datetime'));
  const payload = {
    kind: txKind, category: (fd.get('category') || '').trim(), channel: fd.get('channel'),
    amount: Number(fd.get('amount')), note: (fd.get('note') || '').trim(), date: dt.date,
    time: dt.time || '00:00:00'
  };
  if (!payload.category) { setTxTab('form'); return toast('请输入分类'); }
  if (!payload.amount || payload.amount <= 0) { setTxTab('form'); return toast('请输入有效金额'); }
  if (!dt.date || !dt.time) { setTxTab('form'); return toast('请选择记账时间'); }
  try {
    let savedTxId = editingTxId;
    if (editingTxId) {
      api(`/api/transactions/${editingTxId}`, { method: 'PUT', body: JSON.stringify(payload) });
    } else {
      const saved = api('/api/transactions', { method: 'POST', body: JSON.stringify(payload) });
      savedTxId = saved && saved.id;
    }
    let warning = '';
    for (const rid of txRemovedAttachmentIds) {
      try { api(`/api/attachments/${rid}`, { method: 'DELETE' }); } catch (err) { warning = err.message; }
    }
    const stagedIds = txPendingAttachments.map(a => a && a.staging_id).filter(Boolean);
    if (stagedIds.length && savedTxId) {
      try {
        api(`/api/transactions/${savedTxId}/attachments`, { method: 'POST', body: JSON.stringify({ staging_ids: stagedIds }) });
      } catch (err) {
        warning = err.message;
        try { api('/api/attachments/staging/discard', { method: 'POST', body: JSON.stringify({ staging_ids: stagedIds }) }); } catch (_) {}
      }
    }
    txPendingAttachments = [];
    txAttachments = [];
    txRemovedAttachmentIds = [];
    closeModal('txModal');
    toast(warning ? `记录已保存，但附件处理失败：${warning}` : (editingTxId ? '记录已修改' : '记录已保存'));
    refreshAfterDataChange();
    autoSync();
  } catch (err) { toast(err.message); }
};
$('#txDeleteBtn').onclick = async () => {
  if (txDetailMode || !editingTxId) return;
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
    const cbox = $('#syncConflictBox');
    if (cbox) { cbox.style.display = 'none'; cbox.innerHTML = ''; }
    return;
  }
  // 已连接：隐藏输入框和连接按钮，只显示连接成功后的信息
  if (connectBox) connectBox.style.display = 'none';
  panel.style.display = 'block';
  $('#syncServerText').textContent = `${info.host}:${info.port}`;
  $('#syncExpiresText').textContent = info.expires_at ? formatDateTime(info.expires_at) : '—';
  $('#syncLastText').textContent = info.last_sync_at ? formatDateTime(info.last_sync_at) : '尚未同步';
  $('#syncQueueText').textContent = `${info.pending || 0} / ${info.failed || 0} / ${info.synced || 0}`;
  renderSyncConflicts();
}
function conflictEsc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
}
function renderSyncConflicts() {
  const box = $('#syncConflictBox');
  if (!box) return;
  let list = [];
  try { list = JSON.parse(Android.getSyncConflicts()); } catch (_) { list = []; }
  if (!list || !list.length) { box.style.display = 'none'; box.innerHTML = ''; return; }
  box.style.display = 'block';
  let html = `<div class="conflict-title">待处理冲突（${list.length}）</div><p class="hint">两端同时修改了同一条记录，系统不会自动覆盖。请选择要以哪一端为准。</p>`;
  list.forEach((c, idx) => {
    html += `<div class="conflict-item">
      <div class="conflict-row"><span class="conflict-tag">PC 版本</span><div>${conflictEsc(c.pc_summary || c.pc_payload)}</div></div>
      <div class="conflict-row"><span class="conflict-tag android">本机版本</span><div>${conflictEsc(c.android_summary || c.android_payload)}</div></div>
      <div class="conflict-actions">
        <button type="button" class="secondary-btn conflict-btn" data-idx="${idx}" data-choice="pc">用 PC 覆盖本机</button>
        <button type="button" class="secondary-btn conflict-btn" data-idx="${idx}" data-choice="android">用本机覆盖 PC</button>
      </div>
    </div>`;
  });
  box.innerHTML = html;
  box.querySelectorAll('.conflict-btn').forEach(btn => {
    btn.onclick = async () => {
      const c = list[Number(btn.dataset.idx)];
      if (!c) return;
      const choice = btn.dataset.choice;
      box.querySelectorAll('button').forEach(b => b.disabled = true);
      btn.textContent = '处理中…';
      try {
        const res = await bridgeCall('resolveSyncConflict', c.entity_type, c.entity_uuid, choice);
        toast(res.message || (res.ok ? '已完成冲突处理' : '处理失败'));
        getSyncInfo();
        if (res.ok) refreshAfterRemoteSync();
        renderSyncPanel();
      } finally {
        box.querySelectorAll('button').forEach(b => b.disabled = false);
      }
    };
  });
}
function loadSettingsPage() {
  getSyncInfo();
  renderSyncPanel();
  if (!expenseCategories.length || !incomeCategories.length || !syncInputsFilled) loadConfigAndRender();
  else populateLedgerCategories();
}
function renderBillImportResult(r) {
  const box = $('#billImportResult');
  if (!box) return;
  box.style.display = 'block';
  const created = Array.isArray(r.created_accounts) ? r.created_accounts : [];
  const existing = Array.isArray(r.existing_accounts) ? r.existing_accounts : [];
  let html = `<div><b>${escapeHtml(r.file_name || '账单')}</b></div>`;
  html += `<div>共 ${Number(r.total || 0)} 条，成功导入 ${Number(r.imported || 0)} 条（支出 ${Number(r.expense_count || 0)} / 收入 ${Number(r.income_count || 0)}）</div>`;
  if (Number(r.duplicate_count || 0)) html += `<div>重复跳过 ${Number(r.duplicate_count || 0)} 条</div>`;
  if (Number(r.internal_count || 0)) html += `<div>内部划转跳过 ${Number(r.internal_count || 0)} 条</div>`;
  if (Number(r.invalid_count || 0)) html += `<div>无效跳过 ${Number(r.invalid_count || 0)} 条</div>`;
  if (created.length) html += `<div>新建账户（待设置余额）：${created.map(escapeHtml).join('、')}</div>`;
  if (existing.length) html += `<div>已有账户（已重建流水）：${existing.map(escapeHtml).join('、')}</div>`;
  if (created.length) html += `<div class="bill-import-tip">请到「资产台账」点击对应账户填写当前余额，系统会自动倒推期初余额并重建流水。</div>`;
  box.innerHTML = html;
}
async function runBillImport(btn, provider) {
  const label = provider === 'wechat' ? '微信支付账单' : '支付宝账单';
  if (!btn) return;
  btn.disabled = true;
  try {
    const res = await bridgeCall('pickBillFile');
    if (!res || res.cancelled) return;
    if (!res.ok) return toast(res.error || `${label}导入失败`);
    const r = res.result || {};
    renderBillImportResult(r);
    const created = Array.isArray(r.created_accounts) ? r.created_accounts : [];
    toast(`${label}导入完成：成功 ${Number(r.imported || 0)} 笔` + (created.length ? `，新建账户 ${created.length} 个，请到资产台账填写余额` : ''));
    closeModal('kindPickerModal');
    try { refreshChannels(); loadAssets(); loadConfigAndRender(); } catch (_) {}
    navigate('ledger');
    autoSync(true);
  } catch (err) {
    toast((err && err.message) || `${label}导入失败`);
  } finally {
    btn.disabled = false;
  }
}
$('#importAlipayBtn').onclick = () => runBillImport($('#importAlipayBtn'), 'alipay');
$('#importWechatBtn').onclick = () => runBillImport($('#importWechatBtn'), 'wechat');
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
function refreshAfterRemoteSync() {
  try { loadConfigAndRender(); } catch (_) {}
  refreshAfterDataChange();
  getSyncInfo();
  if (currentPage === 'settings') renderSyncPanel();
}
window.__onRemoteSync = function () {
  refreshAfterRemoteSync();
};
let syncing = false;
async function autoSync(silent) {
  const info = getSyncInfo();
  if (!info.paired || syncing) return;
  syncing = true;
  try {
    const res = await bridgeCall('syncNow');
    getSyncInfo();
    if (res && res.applied) refreshAfterRemoteSync();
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
      if (res.push && res.push.ok && res.push.applied) msg += '，' + res.push.message;
      toast(msg);
      refreshAfterRemoteSync();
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
      refreshAfterRemoteSync();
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
  initSheetSelects();
  loadConfigAndRender();
  getSyncInfo();
  refreshChannels();
  navigate('assets');
  // 停留在设置页时定期刷新配对状态（被 PC 端断开或有效期过期后自动恢复显示输入框）
  setInterval(() => { if (currentPage === 'settings') renderSyncPanel(); }, 3000);
})();
