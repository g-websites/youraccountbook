import { Api, AddTransactionAttachments, ExportLedger, ImportAlipayBill, ImportWechatBill, OpenAttachment, PickArchiveDB, PickAttachmentFiles, PickDBFile, RestoreDB } from '/wailsjs/go/main/App.js';
import { EventsOn, BrowserOpenURL, Quit } from '/wailsjs/runtime/runtime.js';

let expenseCategories=['购物','餐饮','交通','居住','医疗','教育','通讯','娱乐','其他'];
let incomeCategories=['工资','兼职','其他'];
let channels=['支付宝','微信','银行卡','信用卡','其他'];
let assets=[];
let selectedAssetFlowId=null;
let editingAssetId=null;
let accounts=[];
let editingAccountId=null;
let currentKind='expense', editingId=null, confirmResolve=null, period='month', statsDateRange=null;
let editingAttachments=[], pendingAttachmentPaths=[], removedAttachmentIds=[], formDetailMode=false;
let archiveState={archive_mode:false,archives:[]};
let ledgerPage=1,ledgerTotal=0,ledgerTotalPages=0;
let assetFlowPage=1,assetFlowTotal=0,assetFlowTotalPages=0;
const PAGE_SIZE=50;
let ledgerInitialized=false;
const $=s=>document.querySelector(s), $$=s=>[...document.querySelectorAll(s)];
const money=n=>'¥'+Number(n||0).toLocaleString('zh-CN',{minimumFractionDigits:2,maximumFractionDigits:2});
const localDate=(date=new Date())=>`${date.getFullYear()}-${String(date.getMonth()+1).padStart(2,'0')}-${String(date.getDate()).padStart(2,'0')}`;
const localTime=(date=new Date())=>`${String(date.getHours()).padStart(2,'0')}:${String(date.getMinutes()).padStart(2,'0')}:${String(date.getSeconds()).padStart(2,'0')}`;
const normalizeTimeText=v=>{const s=String(v||'').trim();if(!s)return '';return /^\d{2}:\d{2}$/.test(s)?`${s}:00`:s.slice(0,8)};
const toDateTimeLocal=(date,time)=>date?`${String(date).slice(0,10)}T${normalizeTimeText(time)||'00:00:00'}`:'';
const splitDateTimeLocal=v=>{const s=String(v||'').trim();const p=s.split('T');return{date:(p[0]||'').slice(0,10),time:normalizeTimeText(p[1]||'')}};
const txTimeText=i=>{const d=String(i?.date||'').trim();const t=normalizeTimeText(i?.time);if(d&&t)return `${d} ${t}`;const v=String(i?.created_at||'').replace('T',' ').slice(0,19);return v||d};
const today=localDate();
function updateClock(){
  $('#todayText').textContent=new Date().toLocaleString('zh-CN',{year:'numeric',month:'long',day:'numeric',weekday:'short',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false});
}
setInterval(updateClock,1000);

// Wails 2.0 架构：前端不再走 HTTP fetch，而是通过 Wails 绑定调用 Go 后端（Api 进程内路由，
// 接口路径/请求体/响应体/错误 detail 与 1.0 完全一致）。
async function api(url,options={}){
  const method=(options.method||'GET').toUpperCase();
  const body=typeof options.body==='string'?options.body:'';
  try{
    const text=await Api(method,url,body);
    return text?JSON.parse(text):null;
  }catch(err){
    const detail=typeof err==='string'?err:(err&&err.message?err.message:'操作失败');
    throw new Error(detail);
  }
}
function toast(text){const el=$('#toast');el.textContent=text;el.classList.add('show');setTimeout(()=>el.classList.remove('show'),2200)}
// 未授权 / 授权已过期：禁止进入业务页面和操作入口（仅设置页可用）
let licenseChecked=false,licenseAuthorized=false;
function licenseGateTip(){return '未授权或授权已过期，请先前往设置完成授权！'}
function licensePageAllowed(page){return page==='system'||page==='accounts'}
function openLicenseBlocked(){toast(licenseGateTip());location.hash='system';navigate('system')}
function confirmAction(title,text,ok='确认'){return new Promise(resolve=>{$('#confirmTitle').textContent=title;$('#confirmText').textContent=text;$('#confirmOk').textContent=ok;$('#confirmModal').classList.add('open');$('#confirmModal').setAttribute('aria-hidden','false');confirmResolve=resolve})}
$('#confirmCancel').onclick=()=>{confirmResolve?.(false);$('#confirmModal').classList.remove('open')};
$('#confirmOk').onclick=()=>{confirmResolve?.(true);$('#confirmModal').classList.remove('open')};

function navigate(page){if(!licensePageAllowed(page)&&licenseChecked&&!licenseAuthorized){toast(licenseGateTip());const cur=document.querySelector('.page.active');page=(cur&&cur.id==='accountsPage')?'accounts':'system';location.hash=page}$$('.nav-item').forEach(n=>n.classList.toggle('active',n.dataset.page===page));$$('.page').forEach(p=>p.classList.remove('active'));const pageMap={home:'home',accounts:'accounts',assets:'assets',assetFlows:'assetFlows',ledger:'ledger',stats:'stats',system:'system'};$(`#${pageMap[page]||'home'}Page`).classList.add('active');$('#pageTitle').textContent=page==='home'?'本月概览':page==='accounts'?'账户管理':page==='assets'?'资产台账':page==='assetFlows'?'资产流水':page==='ledger'?'明细账本':page==='stats'?'统计报表':page==='system'?'设置':'统计报表';if(page==='accounts')loadAccounts();if(page==='ledger'){configureLedgerDateRange();initLedgerPage()}if(page==='stats')loadStats();if(page==='home')loadOverview();if(page==='assets')loadAssets();if(page==='assetFlows')loadAssetFlows();if(page==='system')loadLicenseInfo()}
$$('.nav-item').forEach(n=>n.onclick=()=>{location.hash=n.dataset.page;navigate(n.dataset.page)});$$('[data-go]').forEach(b=>b.onclick=()=>navigate(b.dataset.go));
window.addEventListener('hashchange',()=>{const page=['home','accounts','assets','assetFlows','ledger','stats','system'].includes(location.hash.slice(1))?location.hash.slice(1):'home';navigate(page)});
if(location.hash){const initialPage=location.hash.slice(1);if(['home','accounts','assets','assetFlows','ledger','stats','system'].includes(initialPage))navigate(initialPage)}

const isFlowKind=k=>k==='transfer';
let txCategoryHistory=[];
function categoryHistoryValues(){
  const list=[];
  txCategoryHistory.filter(i=>i&&i.kind===currentKind&&i.category).forEach(i=>{const c=String(i.category).trim();if(c&&!list.includes(c))list.push(c)});
  return list;
}
function renderCategoryCombo(keyword=''){
  const listEl=$('#pcCategoryList');if(!listEl)return;
  const q=String(keyword||'').trim().toLowerCase();
  const items=categoryHistoryValues().filter(c=>!q||c.toLowerCase().includes(q)).slice(0,30);
  listEl.innerHTML=items.length?items.map(c=>`<button type="button" class="combo-option" data-cat-value="${escapeHtml(c)}">${escapeHtml(c)}</button>`).join(''):'<div class="combo-empty">暂无历史分类，直接输入即可</div>';
  listEl.querySelectorAll('[data-cat-value]').forEach(btn=>{btn.onmousedown=e=>e.preventDefault();btn.onclick=()=>{const input=$('#transactionForm [name="category"]');input.value=btn.dataset.catValue;hideCategoryCombo();input.focus()}});
}
function showCategoryCombo(){const listEl=$('#pcCategoryList');if(!listEl)return;renderCategoryCombo('');listEl.classList.add('open')}
function hideCategoryCombo(){const listEl=$('#pcCategoryList');if(listEl)listEl.classList.remove('open')}
function populateCategoryOptions(selectedValue){
  const input=$('#transactionForm [name="category"]');
  if(selectedValue!==undefined&&selectedValue!==null)input.value=selectedValue;
  hideCategoryCombo();
}
(function initCategoryCombo(){
  const input=$('#transactionForm [name="category"]'),listEl=$('#pcCategoryList'),arrow=$('#pcCategoryArrow');
  if(!input||!listEl)return;
  input.onfocus=()=>{if(formDetailMode)return;showCategoryCombo()};
  input.onclick=()=>{if(formDetailMode)return;showCategoryCombo()};
  input.oninput=()=>{if(formDetailMode)return;renderCategoryCombo(input.value);listEl.classList.add('open')};
  if(arrow)arrow.onclick=e=>{e.preventDefault();if(formDetailMode)return;if(listEl.classList.contains('open')){hideCategoryCombo()}else{showCategoryCombo();input.focus()}};
  document.addEventListener('click',e=>{if(!e.target.closest('#pcCategoryCombo'))hideCategoryCombo()});
})();
function populateFlowAccountOptions(){const opts=channels.map(c=>`<option value="${escapeHtml(c)}">${escapeHtml(c)}</option>`).join('');const source=$('#transactionForm [name="source_asset"]');const target=$('#transactionForm [name="target_asset"]');if(source)source.innerHTML=opts;if(target){target.innerHTML=opts;if(channels.length>1)target.selectedIndex=1;}}
function renderFormFields(){const flow=isFlowKind(currentKind);$$('#transactionForm [data-flow]').forEach(el=>{const wantFlow=el.dataset.flow==='flow';el.style.display=(wantFlow===flow)?'':'none';});}
function setTransactionFormReadOnly(readOnly){
  const form=$('#transactionForm');if(!form)return;
  form.classList.toggle('detail-mode',!!readOnly);
  form.querySelectorAll('input,select,textarea').forEach(el=>{el.disabled=!!readOnly});
  $$('#transactionForm .type-switch button').forEach(b=>{b.disabled=!!readOnly});
  const pick=$('#pickAttachmentBtn');if(pick)pick.style.display=readOnly?'none':'';
  const cancel=$('#formCancelBtn');if(cancel)cancel.textContent=readOnly?'关闭':'取消';
  const save=$('#formSaveBtn');if(save)save.style.display=readOnly?'none':'';
  const arrow=$('#pcCategoryArrow');if(arrow)arrow.disabled=!!readOnly;
  if(readOnly)hideCategoryCombo();
}
async function openForm(item=null, detail=false){
  if(!detail&&archiveState.archive_mode)return toast('归档账本为只读，不能修改数据');
  if(licenseChecked&&!licenseAuthorized){openLicenseBlocked();return}
  try{await refreshAssets()}catch(err){}
  if(!channels.length)return toast('请先在资产台账登记收支账户');
  formDetailMode=!!detail;
  editingId=item?.id||null;currentKind=item?.kind||'expense';
  $('#formTitle').textContent=detail?'明细详情':(item?'修改记录':'记一笔');
  const attachmentsHint=$('#txAttachmentsSection .attachments-hint');
  if(attachmentsHint)attachmentsHint.textContent=detail?'点击附件可用系统默认程序打开':'支持图片、PDF 等文件，可一次选择多个；单个不超过 20MB，每笔最多 20 个';
  const form=$('#transactionForm');
  form.reset();
  const txDate=item?.date||localDate();
  const txTime=item?(normalizeTimeText(item?.time||String(item?.created_at||'').replace('T',' ').slice(11,19))||'00:00:00'):localTime();
  form.elements.datetime.value=toDateTimeLocal(txDate,txTime);
  form.elements.amount.value=item?.amount||'';
  form.elements.note.value=item?.note||'';
  if(form.elements.fee)form.elements.fee.value='';
  $$('.type-switch button').forEach(b=>b.classList.toggle('active',b.dataset.kind===currentKind));
  const typeSwitch=$('#transactionForm .type-switch');if(typeSwitch)typeSwitch.style.display=item?'none':'';
  populateFlowAccountOptions();renderFormFields();populateCategoryOptions(item?item.category:'');
  api('/api/transactions').then(items=>{txCategoryHistory=Array.isArray(items)?items:[];if($('#pcCategoryList')?.classList.contains('open'))renderCategoryCombo('')}).catch(()=>{});
  if(item){$('#transactionForm [name="channel"]').innerHTML=channels.map(c=>`<option${item?.channel===c?' selected':''}>${escapeHtml(c)}</option>`).join('');}
  editingAttachments=Array.isArray(item?.attachments)?item.attachments.map(a=>({...a})):[];
  pendingAttachmentPaths=[];removedAttachmentIds=[];
  renderAttachments();
  setTransactionFormReadOnly(formDetailMode);
  $('#formModal').classList.add('open');
}
function closeModal(id){$(`#${id}`).classList.remove('open');if(id==='formModal'){formDetailMode=false;setTransactionFormReadOnly(false);editingAttachments=[];pendingAttachmentPaths=[];removedAttachmentIds=[]}}
$$('[data-close]').forEach(b=>b.onclick=()=>closeModal(b.dataset.close));$('#quickAdd').onclick=()=>openForm();$('#addBtn').onclick=()=>openForm();$$('.type-switch button').forEach(b=>b.onclick=()=>{currentKind=b.dataset.kind;$$('.type-switch button').forEach(x=>x.classList.toggle('active',x===b));const catInput=$('#transactionForm [name="category"]');if(catInput&&catInput.closest('[data-flow="normal"]'))catInput.value='';populateCategoryOptions('');populateFlowAccountOptions();renderFormFields();});

function formatAttachmentSize(size){const n=Number(size||0);if(n<1024)return n+' B';if(n<1024*1024)return (n/1024).toFixed(1)+' KB';return (n/1024/1024).toFixed(1)+' MB'}
function attachmentBaseName(path){return String(path||'').split(/[\\/]/).pop()||'附件'}
function errText(err){return typeof err==='string'?err:(err&&err.message?err.message:'操作失败')}
function renderAttachments(){
  const list=$('#txAttachmentList');if(!list)return;
  const remainingExisting=editingAttachments.filter(a=>!removedAttachmentIds.includes(a.id));
  const html=[
    ...remainingExisting.map(a=>`<span class="attachment-chip existing" data-open-attachment="${a.id}" title="点击打开附件"><span class="chip-name">📎 ${escapeHtml(a.file_name)}</span><small>${formatAttachmentSize(a.size)}</small>${formDetailMode?'':`<button type="button" class="attachment-remove" data-remove-existing="${a.id}" title="移除附件">×</button>`}</span>`),
    ...pendingAttachmentPaths.map((p,i)=>`<span class="attachment-chip pending"><span class="chip-name">📎 ${escapeHtml(attachmentBaseName(p))}</span><small>待上传</small><button type="button" class="attachment-remove" data-remove-pending="${i}" title="移除">×</button></span>`)
  ];
  list.innerHTML=html.join('')||'<div class="attachment-empty">暂无附件</div>';
  list.querySelectorAll('[data-open-attachment]').forEach(chip=>{chip.onclick=async()=>{try{await OpenAttachment(Number(chip.dataset.openAttachment))}catch(err){toast(errText(err))}}});
  list.querySelectorAll('[data-remove-existing]').forEach(btn=>{btn.onclick=e=>{e.stopPropagation();const id=Number(btn.dataset.removeExisting);if(!removedAttachmentIds.includes(id))removedAttachmentIds.push(id);renderAttachments()}});
  list.querySelectorAll('[data-remove-pending]').forEach(btn=>{btn.onclick=e=>{e.stopPropagation();const idx=Number(btn.dataset.removePending);if(idx>=0&&idx<pendingAttachmentPaths.length){pendingAttachmentPaths.splice(idx,1);renderAttachments()}}});
}
$('#pickAttachmentBtn').onclick=async()=>{
  if(formDetailMode)return;
  try{
    const paths=await PickAttachmentFiles();
    if(!Array.isArray(paths)||!paths.length)return;
    const existingCount=editingAttachments.length-removedAttachmentIds.length;
    const remain=20-existingCount-pendingAttachmentPaths.length;
    if(remain<=0)return toast('每笔记录最多上传 20 个附件');
    if(paths.length>remain)toast(`每笔记录最多上传 20 个附件，已保留前 ${remain} 个`);
    pendingAttachmentPaths.push(...paths.slice(0,remain));
    renderAttachments();
  }catch(err){toast(errText(err))}
};

$('#transactionForm').onsubmit=async e=>{e.prevent=e.preventDefault();if(formDetailMode)return;const fd=new FormData(e.target);const dt=splitDateTimeLocal(fd.get('datetime'));const date=dt.date,time=dt.time;const note=(fd.get('note')||'').trim();
  if(isFlowKind(currentKind)){
    const source=fd.get('source_asset'),target=fd.get('target_asset');
    const amount=Number(fd.get('amount')),fee=Number(fd.get('fee')||0);
    if(!date)return toast('请选择记账时间');
    if(!source||!target)return toast('请选择转出和转入账户');
    if(source===target)return toast('转出账户和转入账户不能相同');
    if(!amount||amount<=0)return toast('请输入有效金额');
    if(fee<0)return toast('手续费不能为负数');
    const detail=`确认转账：${source} → ${target} ¥${amount.toFixed(2)}，日期 ${date}${fee>0?'，手续费 ¥'+fee.toFixed(2):''}？`;
    const ok=await confirmAction('确认转账',detail,'确认保存');
    if(!ok)return;
    try{
      await api('/api/transfer',{method:'POST',body:JSON.stringify({source_asset:source,target_asset:target,amount:amount,fee:fee,date:date,note:note})});
      closeModal('formModal');toast('转账已保存');
      await refreshAssets();
      if($('#assetsPage').classList.contains('active'))loadAssets();
      if($('#assetFlowsPage')?.classList?.contains('active'))loadAssetFlows();
      loadOverview();refreshStatsDateRange().then(()=>{if($('#statsPage').classList.contains('active'))configurePeriodPicker()});
      if($('#ledgerPage').classList.contains('active'))populateLedgerChannelFilter();
      if($('#ledgerPage').classList.contains('active'))loadLedger();
      if($('#statsPage').classList.contains('active'))loadStats();
    }catch(err){toast(err.message)}
    return;
  }
  const payload={kind:currentKind,category:(fd.get('category')||'').trim(),channel:fd.get('channel'),amount:Number(fd.get('amount')),note:note,date:date,time:time||'00:00:00'};
  if(!payload.category)return toast('请输入分类');
  if(!payload.amount||payload.amount<=0)return toast('请输入有效金额');
  if(!payload.date||!time)return toast('请选择记账时间');
  const ok=await confirmAction(editingId?'确认修改':'确认新增',editingId?'确认保存对此记录的修改吗？':'确认保存这笔记账记录吗？','确认保存');
  if(!ok)return;
  try{
    let saved=null;
    if(editingId)await api(`/api/transactions/${editingId}`,{method:'PUT',body:JSON.stringify(payload)});
    else saved=await api('/api/transactions',{method:'POST',body:JSON.stringify(payload)});
    const savedTxId=(saved&&saved.id)||editingId;
    let attachmentWarning='';
    for(const rid of removedAttachmentIds){
      try{await api(`/api/attachments/${rid}`,{method:'DELETE'})}catch(err){attachmentWarning=errText(err)}
    }
    if(pendingAttachmentPaths.length){
      try{await AddTransactionAttachments(savedTxId,pendingAttachmentPaths)}catch(err){attachmentWarning=errText(err)}
    }
    closeModal('formModal');
    toast(attachmentWarning?`记录已保存，但附件处理失败：${attachmentWarning}`:(editingId?'记录已修改':'记录已保存'));
    await refreshAssets();
    if($('#assetsPage').classList.contains('active'))loadAssets();
    loadOverview();
    refreshStatsDateRange().then(()=>{if($('#statsPage').classList.contains('active'))configurePeriodPicker()});
    if($('#ledgerPage').classList.contains('active'))populateLedgerChannelFilter();
    if($('#ledgerPage').classList.contains('active'))await populateLedgerCategories();
    if($('#ledgerPage').classList.contains('active'))loadLedger();
    if($('#statsPage').classList.contains('active'))loadStats();
  }catch(err){toast(errText(err))}
};

async function loadOverview(){const items=await api('/api/transactions');const stats=await api('/api/stats?period=month');$('#monthIncome').textContent=money(stats.income);$('#monthExpense').textContent=money(stats.expense);$('#monthBalance').textContent=money(stats.balance);updateClock();renderDonut(stats.categories,'categoryChart','支出合计','expense');renderDonut(stats.income_categories,'incomeCategoryChart','收入合计','income');renderDonut(stats.expense_channels,'channelChart','支出合计','expense');renderDonut(stats.income_channels,'incomeChannelChart','收入合计','income')}
function iconFor(c){return {'购物':'购','餐饮':'餐','交通':'行','居住':'居','医疗':'医','教育':'学','通讯':'讯','娱乐':'乐','工资':'薪','兼职':'兼','其他':'其'}[c]||'记'}
function renderRecent(items){$('#recentList').innerHTML=items.map(i=>`<div class="transaction-row"><div class="category-icon">${iconFor(i.category)}</div><div class="transaction-info"><b>${i.category}</b><small>${i.date} · ${i.channel}</small></div><div class="money ${i.kind==='expense'?'expense-money':'income-money'}">${i.kind==='expense'?'-':'+'}${money(i.amount)}</div></div>`).join('')||'<div style="padding:40px;text-align:center;color:#aaa;font-size:12px">暂无记录</div>'}
function renderDonut(data,id,totalLabel,type){const el=$('#'+id);const entries=Object.entries(data||{}),total=entries.reduce((a,b)=>a+b[1],0);if(!total){el.innerHTML='<div style="color:#aaa;font-size:12px">暂无'+(type==='income'?'收入':'支出')+'数据</div>';return}const colors=type==='income'?['#587b68','#b9965f','#d49a78','#8da79a','#c6a7a0']:['#587b68','#b9965f','#d49a78','#8da79a','#c6a7a0','#9a9f8f','#6e8175'];const circumference=439.82;let offset=0;const segments=entries.map((e,i)=>{const pct=e[1]/total,len=pct*circumference,segment=`<circle class="donut-segment" cx="100" cy="100" r="70" fill="none" stroke="${colors[i%colors.length]}" stroke-width="26" stroke-dasharray="${len} ${circumference-len}" stroke-dashoffset="${-offset}" data-category="${e[0]}" data-value="${money(e[1])}" data-percent="${(pct*100).toFixed(1)}%"></circle>`;offset+=len;return segment}).join('');el.innerHTML=`<div class="legend">${entries.map((e,i)=>`<div class="legend-item"><span class="legend-dot" style="background:${colors[i%colors.length]}"></span><span>${e[0]}</span><b>${money(e[1])}</b><small>${(e[1]/total*100).toFixed(1)}%</small></div>`).join('')}</div><div class="svg-donut-wrap"><svg class="svg-donut" viewBox="0 0 200 200" transform="rotate(0)"><g transform="rotate(-90 100 100)">${segments}</g></svg><div class="donut-center"><strong>${money(total)}</strong><small>${totalLabel}</small></div><div class="chart-tooltip"></div></div>`;el.querySelectorAll('.donut-segment').forEach(segment=>{segment.addEventListener('mouseenter',event=>showChartTooltip(el,event.currentTarget));segment.addEventListener('mousemove',event=>moveChartTooltip(el,event));segment.addEventListener('mouseleave',()=>el.querySelector('.chart-tooltip').classList.remove('show'))})}
function showChartTooltip(el,segment){const tip=el.querySelector('.chart-tooltip');tip.innerHTML=`<b>${segment.dataset.category}</b><span>${segment.dataset.value} · ${segment.dataset.percent}</span>`;tip.classList.add('show')}function moveChartTooltip(el,event){const tip=el.querySelector('.chart-tooltip'),wrap=el.querySelector('.svg-donut-wrap'),rect=wrap.getBoundingClientRect();tip.style.left=(event.clientX-rect.left+10)+'px';tip.style.top=(event.clientY-rect.top-20)+'px'}

function renderPcPager(el,page,totalPages,total,onChange){
  if(!el)return;
  if(!total){el.innerHTML='';return}
  const pages=Math.max(1,totalPages),cur=Math.min(Math.max(1,page),pages);
  let start=Math.max(1,cur-2),end=Math.min(pages,cur+2);
  if(end-start<4){if(start===1)end=Math.min(pages,5);else if(end===pages)start=Math.max(1,pages-4)}
  let btns='';
  for(let p=start;p<=end;p++)btns+=`<button type="button" class="pager-btn${p===cur?' active':''}" data-page="${p}">${p}</button>`;
  el.innerHTML=`<span class="pager-info">共 ${total} 条 · 第 ${cur} / ${pages} 页</span><div class="pager-actions"><button type="button" class="pager-btn nav" data-page="${cur-1}"${cur<=1?' disabled':''}>上一页</button>${btns}<button type="button" class="pager-btn nav" data-page="${cur+1}"${cur>=pages?' disabled':''}>下一页</button></div>`;
  el.querySelectorAll('button[data-page]').forEach(btn=>btn.onclick=()=>{if(btn.disabled)return;const p=Number(btn.dataset.page);if(p>=1&&p<=pages&&p!==cur)onChange(p)});
}
async function loadLedger(page=ledgerPage){
  ledgerPage=Math.max(1,Number(page)||1);
  const params=new URLSearchParams();
  const kind=$('#kindFilter').value,cat=$('#categoryFilter').value,keyword=$('#searchInput').value.trim();
  if(kind!=='all')params.set('kind',kind);
  if(cat!=='all')params.set('category',cat);
  if(keyword)params.set('keyword',keyword);
  params.set('page',String(ledgerPage));
  params.set('page_size',String(PAGE_SIZE));
  const channel=$('#channelFilter')?.value||'all';if(channel!=='all')params.set('channel',channel);
  const startDate=$('#ledgerStartDate')?.value||'',endDate=$('#ledgerEndDate')?.value||'';
  if(startDate)params.set('start',startDate);if(endDate)params.set('end',endDate);
  const data=await api('/api/transactions?'+params);
  const items=Array.isArray(data)?data:(data.items||[]);
  ledgerTotal=Array.isArray(data)?items.length:Number(data.total||0);
  ledgerTotalPages=Array.isArray(data)?1:Number(data.total_pages||0);
  if(!Array.isArray(data)&&data.page)ledgerPage=Number(data.page)||1;
  const archiveView=!!archiveState.archive_mode;
  $('#ledgerList').innerHTML=items.map(i=>`<div class="ledger-row" data-tx-id="${i.id}"><span class="ledger-time">${escapeHtml(txTimeText(i))}</span><b>${escapeHtml(i.category)}</b><span>${escapeHtml(i.channel)}</span><span style="color:#87918b">${escapeHtml(i.note||'—')}${Array.isArray(i.attachments)&&i.attachments.length?`<span class="attachment-badge" title="附件数量">📎${i.attachments.length}</span>`:''}</span><b class="${i.kind==='expense'?'expense-money':'income-money'}">${i.kind==='expense'?'-':'+'}${Number(i.amount).toFixed(2)}</b><span class="row-actions">${archiveView?`<button class="view" title="查看明细" data-view="${i.id}">详情</button>`:`<button class="edit" title="编辑" data-edit="${i.id}">✎</button><button class="delete" title="删除" data-delete="${i.id}">×</button>`}</span></div>`).join('')||'<div style="padding:50px;text-align:center;color:#aaa;font-size:12px">没有找到记录</div>';
  renderPcPager($('#ledgerPager'),ledgerPage,ledgerTotalPages,ledgerTotal,p=>loadLedger(p));
  bindRows(items);
}
let ledgerContextItem=null;
function hideLedgerContextMenu(){const menu=$('#ledgerContextMenu');if(menu)menu.hidden=true;ledgerContextItem=null}
function showLedgerContextMenu(item,x,y){const menu=$('#ledgerContextMenu');if(!menu||!item)return;ledgerContextItem=item;menu.hidden=false;menu.style.left=x+'px';menu.style.top=y+'px';const rect=menu.getBoundingClientRect();const left=Math.max(6,Math.min(x,window.innerWidth-rect.width-6));const top=Math.max(6,Math.min(y,window.innerHeight-rect.height-6));menu.style.left=left+'px';menu.style.top=top+'px'}
function txKindLabel(kind){return kind==='income'?'收入':kind==='expense'?'支出':String(kind||'—')}
function showLedgerDetail(item){const kindLabel=txKindLabel(item.kind);const amountColor=item.kind==='expense'?'expense-money':'income-money';const sign=item.kind==='expense'?'-':'+';const attachments=Array.isArray(item.attachments)?item.attachments:[];const rows=[['类型',escapeHtml(kindLabel)],['金额',`<b class="${amountColor}">${sign}${money(item.amount)}</b>`],['分类',escapeHtml(item.category||'—')],['渠道',escapeHtml(item.channel||'—')],['记账时间',escapeHtml(txTimeText(item))],['备注',escapeHtml(item.note||'—')],['附件',attachments.length?`${attachments.length} 个`:'暂无附件']];$('#txDetailBody').innerHTML=rows.map(([label,value])=>`<div class="detail-row"><span>${label}</span><div>${value}</div></div>`).join('');const modal=$('#txDetailModal');modal.classList.add('open');modal.setAttribute('aria-hidden','false')}
function showLedgerAttachments(item){const attachments=Array.isArray(item.attachments)?item.attachments:[];const body=$('#txAttachmentsBody');body.innerHTML=attachments.length?`<div class="attachment-view-tip">点击附件可用系统默认程序打开</div>${attachments.map(a=>`<button type="button" class="attachment-view-row" data-open-attachment-id="${a.id}"><span class="attachment-view-icon">📎</span><span class="attachment-view-info"><b>${escapeHtml(a.file_name||'附件')}</b><small>${escapeHtml(a.mime_type||'附件')} · ${formatAttachmentSize(a.size)}</small></span><span class="attachment-view-open">打开</span></button>`).join('')}`:'<div class="attachment-view-empty">该记录暂无附件</div>';body.querySelectorAll('[data-open-attachment-id]').forEach(btn=>{btn.onclick=async()=>{try{await OpenAttachment(Number(btn.dataset.openAttachmentId))}catch(err){toast(errText(err))}}});const modal=$('#txAttachmentsModal');modal.classList.add('open');modal.setAttribute('aria-hidden','false')}
$('#ledgerContextMenu')?.querySelectorAll('[data-context-action]').forEach(btn=>{btn.onclick=()=>{const item=ledgerContextItem;hideLedgerContextMenu();if(!item)return;if(btn.dataset.contextAction==='detail')openForm(item,true)}});
document.addEventListener('click',e=>{if(!e.target.closest('#ledgerContextMenu'))hideLedgerContextMenu()});
document.addEventListener('contextmenu',e=>{if(!e.target.closest('#ledgerList .ledger-row'))hideLedgerContextMenu()});
window.addEventListener('resize',hideLedgerContextMenu);
window.addEventListener('scroll',hideLedgerContextMenu,true);
document.addEventListener('keydown',e=>{if(e.key==='Escape')hideLedgerContextMenu()});
function bindRows(items){$$('#ledgerList .ledger-row').forEach(row=>{const item=items.find(i=>i.id===Number(row.dataset.txId));row.addEventListener('contextmenu',e=>{e.preventDefault();showLedgerContextMenu(item,e.clientX,e.clientY)})});$$('[data-view]').forEach(b=>b.onclick=()=>openForm(items.find(i=>i.id===Number(b.dataset.view)),true));$$('[data-edit]').forEach(b=>b.onclick=()=>openForm(items.find(i=>i.id===Number(b.dataset.edit))));$$('[data-delete]').forEach(b=>b.onclick=async()=>{const id=Number(b.dataset.delete),item=items.find(i=>i.id===id);const ok=await confirmAction('确认删除','删除后无法恢复，确定删除这笔记录吗？','确认删除');if(!ok)return;await api(`/api/transactions/${id}`,{method:'DELETE'});toast('记录已删除');await refreshAssets();if($('#assetsPage').classList.contains('active'))loadAssets();if($('#ledgerPage').classList.contains('active')){await populateLedgerCategories();populateLedgerChannelFilter();loadLedger()}})}
function configureLedgerDateRange(){const s=$('#ledgerStartDate'),e=$('#ledgerEndDate');if(!s||!e||ledgerInitialized)return;const now=new Date();s.value=`${now.getFullYear()}-${String(now.getMonth()+1).padStart(2,'0')}-01`;e.value=localDate(now);ledgerInitialized=true}
function populateLedgerChannelFilter(){const sel=$('#channelFilter');if(!sel)return;const cur=sel.value;const names=Array.from(new Set([...(Array.isArray(assets)?assets.map(a=>a.name):[]),...(Array.isArray(channels)?channels:[])].filter(Boolean)));sel.innerHTML='<option value="all">全部收支账户</option>'+names.map(name=>`<option value="${escapeHtml(name)}">${escapeHtml(name)}</option>`).join('');sel.value=names.includes(cur)?cur:'all'}
async function initLedgerPage(){configureLedgerDateRange();try{await refreshAssets()}catch(e){}populateLedgerChannelFilter();await populateLedgerCategories();loadLedger()}
async function populateLedgerCategories(){const sel=$('#categoryFilter');if(!sel)return;const kind=$('#kindFilter').value,cur=sel.value;let items=[];try{items=await api('/api/transactions')||[]}catch(e){items=[]}const cats=[];items.forEach(i=>{const c=String(i?.category||'').trim();if(c&&(kind==='all'||i.kind===kind)&&!cats.includes(c))cats.push(c)});sel.innerHTML='<option value="all">全部分类</option>'+cats.map(name=>`<option value="${escapeHtml(name)}">${escapeHtml(name)}</option>`).join('');sel.value=cats.includes(cur)?cur:'all'}
$('#kindFilter').onchange=async()=>{await populateLedgerCategories();ledgerPage=1;loadLedger()};
$('#categoryFilter').onchange=()=>{ledgerPage=1;loadLedger()};
$('#channelFilter').onchange=()=>{ledgerPage=1;loadLedger()};
$('#ledgerStartDate').onchange=()=>{const s=$('#ledgerStartDate').value,e=$('#ledgerEndDate').value;if(s&&e&&s>e)$('#ledgerEndDate').value=s;ledgerPage=1;loadLedger()};
$('#ledgerEndDate').onchange=()=>{const s=$('#ledgerStartDate').value,e=$('#ledgerEndDate').value;if(s&&e&&s>e)$('#ledgerStartDate').value=e;ledgerPage=1;loadLedger()};
$('#searchInput').oninput=()=>{clearTimeout(window.searchTimer);window.searchTimer=setTimeout(()=>{ledgerPage=1;loadLedger()},250)};

async function saveSystemConfig(){await api('/api/system/config',{method:'PUT',body:JSON.stringify({close_to_tray:false,start_minimized:false,autostart:$('#optAutostart').checked})})}
$('#saveSystemConfig').onclick=async()=>{try{await saveSystemConfig();toast('桌面设置已保存')}catch(error){toast(error.message)}};

async function loadSystemConfig(){try{const c=await api('/api/system/config');$('#optAutostart').checked=!!c.autostart}catch(e){console.warn(e)}};

let syncState=null,syncCodeRevealed=false,syncCodeShown=null,syncTick=0;
function maskPairingCode(code){if(!code)return '—';return code.length<=2?code:code[0]+'****'+code[code.length-1]}
function updateSyncCodeDisplay(){const code=syncState?.pairing_code||'';$('#syncCode').textContent=syncCodeRevealed?(code||'—'):maskPairingCode(code);const btn=$('#syncCodeToggle');if(btn){btn.textContent=syncCodeRevealed?'🙈':'👁';btn.title=syncCodeRevealed?'隐藏配对码':'显示配对码';btn.classList.toggle('revealed',syncCodeRevealed)}}
function renderSyncCountdown(){const el=$('#syncCodeCountdown');if(!el)return;if(!syncState?.enabled||!syncState.pairing_expires_at){el.textContent='--:--';return}const diff=Math.max(0,Math.floor((new Date(syncState.pairing_expires_at).getTime()-Date.now())/1000));el.textContent=String(Math.floor(diff/60)).padStart(2,'0')+':'+String(diff%60).padStart(2,'0')}
function syncDeviceValidityText(d){if(!d.expires_at)return '长期有效';const t=new Date(d.expires_at);if(isNaN(t.getTime()))return '有效期至 '+String(d.expires_at).slice(0,16).replace('T',' ');const pad=n=>String(n).padStart(2,'0');const s=`${t.getFullYear()}-${pad(t.getMonth()+1)}-${pad(t.getDate())} ${pad(t.getHours())}:${pad(t.getMinutes())}`;if(d.expired)return `有效期至 ${s}（已过期）`;const days=Math.max(1,Math.ceil((t.getTime()-Date.now())/86400000));return `有效期至 ${s}（剩余 ${days} 天）`}
async function loadSyncState(){try{const s=await api('/api/sync/state');renderSyncState(s)}catch(e){console.warn(e)}}
function renderSyncState(s){
  syncState=s;
  $('#optSyncEnabled').checked=!!s.enabled;
  const detail=$('#syncDetail');
  if(!s.enabled){detail.style.display='none';syncState=null;syncCodeShown=null;syncCodeRevealed=false;return}
  detail.style.display='block';
  $('#syncAddr').textContent=`${s.lan_ip}:${s.port}`;
  const code=s.pairing_code||'';
  if(code!==syncCodeShown){syncCodeShown=code;syncCodeRevealed=false}
  updateSyncCodeDisplay();
  renderSyncCountdown();
  const defaultSel=$('#syncDefaultValidity'),dv=String(s.default_validity_days||7);
  if(defaultSel&&[...defaultSel.options].some(o=>o.value===dv)&&defaultSel.value!==dv)defaultSel.value=dv;
  const list=$('#syncDevices');
  const devs=s.devices||[];
  const options=[1,3,7,15,30].map(n=>`<option value="${n}"${n===7?' selected':''}>${n} 天</option>`).join('');
  list.innerHTML=devs.length?devs.map(d=>`<div class="sync-device-row"><div class="sync-device-info"><div class="sync-device-name"><span class="sync-status-dot${d.online?' online':''}"></span>${escapeHtml(d.name||d.device_id)}<span class="sync-status-tag${d.online?' online':''}">${d.online?'在线':'离线'}</span></div><div class="sync-device-meta">${d.last_seen?('最近：'+d.last_seen.slice(0,16).replace('T',' ')):'最近：尚未连接'} · ${syncDeviceValidityText(d)}</div></div><div class="sync-device-actions"><select class="sync-validity-select" data-validity-select="${d.id}" title="选择续期天数">${options}</select><button class="ghost-btn" data-set-validity="${d.id}" title="在原有效期基础上追加所选天数">续期</button><button class="ghost-btn" data-init-android="${d.id}"${d.online?'' : ' disabled'} title="${d.online?'重置 PC 端数据并用该 Android 设备的数据覆盖':'设备不在线，无法从 Android 端初始化'}">从Android端初始化</button><button class="ghost-btn danger-ghost" data-revoke="${d.id}"${d.online?'' : ' disabled'} title="${d.online?'断开连接':'设备不在线，无法断开连接'}">断开连接</button></div></div>`).join(''):'<div class="sync-device-empty">暂无已配对设备</div>';
  list.querySelectorAll('[data-init-android]').forEach(btn=>btn.onclick=async()=>{
    if(btn.disabled)return;
    const id=btn.dataset.initAndroid;
    if(!await confirmAction('从Android端初始化','将清空 PC 端现有明细、资产账户及资产流水，并用该 Android 设备的数据完整覆盖（计划、账户、授权等配置不受影响）。确认继续？','确认初始化'))return;
    const oldText=btn.textContent;btn.disabled=true;btn.textContent='初始化中…';
    try{
      const res=await api(`/api/sync/devices/${id}/init-from-android`,{method:'POST'});
      toast(`已从 Android 端初始化：明细 ${res.transactions} 条，资产 ${res.assets} 个`);
      await loadConfig();await refreshAssets();populateLedgerCategories();populateCategoryOptions();
      loadSyncState();
    }catch(e){toast(e.message);loadSyncState()}finally{btn.textContent=oldText}
  });
  list.querySelectorAll('[data-set-validity]').forEach(btn=>btn.onclick=async()=>{const id=btn.dataset.setValidity;const sel=list.querySelector(`[data-validity-select="${id}"]`);const days=Number(sel?.value||7);try{const ns=await api(`/api/sync/devices/${id}/validity`,{method:'PUT',body:JSON.stringify({days})});renderSyncState(ns);toast(`已续期 ${days} 天`)}catch(e){toast(e.message)}});
  list.querySelectorAll('[data-revoke]').forEach(btn=>btn.onclick=async()=>{if(btn.disabled)return;const id=btn.dataset.revoke;if(!await confirmAction('断开连接','断开后该设备将无法继续同步，需要重新配对。确认断开？','确认断开'))return;try{await api(`/api/sync/devices/${id}`,{method:'DELETE'});toast('已断开连接');loadSyncState()}catch(e){toast(e.message);loadSyncState()}});
  refreshSyncConflicts();
}
let syncConflictList=[];
async function refreshSyncConflicts(){
  const box=$('#syncConflicts');
  if(!box||!syncState?.enabled)return;
  try{const cs=await api('/api/sync/conflicts');syncConflictList=Array.isArray(cs)?cs:[];renderSyncConflicts()}catch(e){console.warn(e)}
}
function renderSyncConflicts(){
  const box=$('#syncConflicts');
  if(!box)return;
  if(!syncConflictList.length){box.style.display='none';box.innerHTML='';return}
  box.style.display='block';
  box.innerHTML=`<div class="sync-conflicts-title">待处理同步冲突（${syncConflictList.length}）</div><div class="sync-conflicts-tip">PC 端与安卓端同时修改了同一条记录，系统不会自动覆盖。请选择以哪一端为准完成覆盖同步。</div>`+syncConflictList.map((c,idx)=>`<div class="sync-conflict-item"><div class="sync-conflict-row"><span class="sync-conflict-tag">PC 版本</span><span>${escapeHtml(c.pc_summary||'')}</span></div><div class="sync-conflict-row"><span class="sync-conflict-tag android">Android 版本</span><span>${escapeHtml(c.android_summary||'')}</span></div><div class="sync-conflict-actions"><button class="ghost-btn" data-conflict-pc="${idx}">用 PC 覆盖 Android</button><button class="ghost-btn" data-conflict-android="${idx}">用 Android 覆盖 PC</button></div></div>`).join('');
  box.querySelectorAll('[data-conflict-pc],[data-conflict-android]').forEach(btn=>btn.onclick=async()=>{
    const isPc=btn.hasAttribute('data-conflict-pc');
    const c=syncConflictList[Number(isPc?btn.dataset.conflictPc:btn.dataset.conflictAndroid)];
    if(!c)return;
    box.querySelectorAll('button').forEach(b=>b.disabled=true);
    btn.textContent='处理中…';
    try{
      const cs=await api('/api/sync/conflicts/resolve',{method:'POST',body:JSON.stringify({entity_type:c.entity_type,entity_uuid:c.entity_uuid,choice:isPc?'pc':'android'})});
      syncConflictList=Array.isArray(cs)?cs:[];
      toast(isPc?'已选择用 PC 版本覆盖 Android，将在下次同步时下发':'已用 Android 版本覆盖 PC 端数据');
      if(!isPc){await loadConfig();await refreshAssets();populateLedgerCategories();populateCategoryOptions();loadOverview()}
      loadSyncState();
    }catch(e){toast(e.message);refreshSyncConflicts()}
  });
}
$('#syncCodeToggle').onclick=()=>{syncCodeRevealed=!syncCodeRevealed;updateSyncCodeDisplay()};
$('#syncDefaultValidity').onchange=async e=>{const days=Number(e.target.value);try{const ns=await api('/api/sync/default-validity',{method:'PUT',body:JSON.stringify({days})});renderSyncState(ns);toast(`新设备默认有效期已调整为 ${days} 天`)}catch(err){toast(err.message);loadSyncState()}};
$('#optSyncEnabled').onchange=async()=>{try{const s=await api('/api/sync/toggle',{method:'POST'});renderSyncState(s);toast(s.enabled?`同步通道已开启：${s.lan_ip}:${s.port}`:'同步通道已关闭')}catch(e){$('#optSyncEnabled').checked=!$('#optSyncEnabled').checked;toast(e.message)}};
setInterval(()=>{renderSyncCountdown();syncTick++;if(syncTick%2===0&&syncState?.enabled&&$('#systemPage')?.classList.contains('active'))loadSyncState()},1000);
// ---------- 软件授权 ----------
let licenseInfo=null,licenseRemainTimer=null;
function fmtLicenseRemain(sec){sec=Math.floor(sec);if(sec<=0)return '0 秒';const units=[['年',365*24*3600],['天',24*3600],['小时',3600],['分钟',60],['秒',1]];let started=false;const out=[];for(const [name,size] of units){const n=Math.floor(sec/size);if(n>0||started){started=true;out.push(n+' '+name)}sec-=n*size}return out.join(' ')||'0 秒'}
function stopLicenseRemainTimer(){if(licenseRemainTimer){clearInterval(licenseRemainTimer);licenseRemainTimer=null}}
function paintLicense(info,justVerified){
  const wasChecked=licenseChecked,wasAuthorized=licenseAuthorized;
  licenseInfo=info||{};
  licenseAuthorized=!!licenseInfo.authorized;
  licenseChecked=true;
  const cur=licenseInfo,set=(id,v)=>{const n=$('#'+id);if(n)n.textContent=v||'—'};
  set('licSoft',(cur.softwareId||'youraccountbook')+(cur.softwareName?'（'+cur.softwareName+'）':''));
  set('licMachine',cur.machine||'读取失败');
  const copyBtn=$('#licCopyBtn');if(copyBtn)copyBtn.disabled=!cur.machine;
  const hint=$('#licHwHint');
  if(hint){let tip='';if(!cur.machine)tip=cur.hardwareError?('本机硬件读取失败：'+cur.hardwareError):'读不到本机机器码，请稍后重试';else if(cur.hardwareNote)tip=cur.hardwareNote;if(tip){hint.textContent=tip;hint.hidden=false}else{hint.hidden=true}}
  const panel=$('#licInfoPanel');if(panel)panel.hidden=!cur.authorized;
  // 自助授权提示仅在未授权或授权已过期时展示，已授权通过后不再提示
  const selfHelp=$('#licSelfHelp');if(selfHelp)selfHelp.hidden=!!cur.authorized;
  if(cur.authorized){set('liStart',cur.issuedText);set('liExpiry',cur.expiryText);set('liRemain',cur.remainText)}
  const msg=$('#licMsg');
  if(msg){
    let text='',cls='license-msg';
    if(cur.authorized){cls+=' ok';text=justVerified?'✓ 授权验证通过':'✓ 当前已授权';if(justVerified&&cur.warning)text+='（'+cur.warning+'）'}
    else if(cur.reason){cls+=justVerified?'':' warn';text=(justVerified?'✗ 验证未通过：':'')+cur.reason}
    if(text){msg.className=cls;msg.textContent=text;msg.hidden=false}else msg.hidden=true;
  }
  if(!licenseAuthorized){
    $$('.modal-backdrop.open').forEach(m=>{if(m.id!=='confirmModal'){m.classList.remove('open');m.setAttribute('aria-hidden','true')}});
    const ap=document.querySelector('.page.active');
    const freePage=ap&&(ap.id==='systemPage'||ap.id==='accountsPage');
    if(!freePage){location.hash='system';navigate('system')}
    if(!wasChecked||wasAuthorized)toast(licenseGateTip());
  }
  stopLicenseRemainTimer();
  if(cur.authorized&&!cur.permanent&&cur.expiry){
    licenseRemainTimer=setInterval(()=>{
      if(!licenseInfo||!licenseInfo.authorized){stopLicenseRemainTimer();return}
      const left=licenseInfo.expiry-Math.floor(Date.now()/1000);
      const node=$('#liRemain');
      if(left>0){if(node)node.textContent=fmtLicenseRemain(left);return}
      if(node)node.textContent='已过期';
      stopLicenseRemainTimer();loadLicenseInfo();
    },1000);
  }
}
async function loadLicenseInfo(){
  try{const info=await api('/api/license');paintLicense(info,null)}
  catch(e){paintLicense({softwareId:'youraccountbook',softwareName:'只为你记账',authorized:false,reason:(e&&e.message)||'读取授权状态失败'},null)}
}
async function copyText(text){
  try{await navigator.clipboard.writeText(text);return true}catch(e){}
  try{const ta=document.createElement('textarea');ta.value=text;ta.style.position='fixed';ta.style.opacity='0';document.body.appendChild(ta);ta.select();const ok=document.execCommand('copy');ta.remove();return ok}catch(e){return false}
}
$('#licCopyBtn').onclick=async()=>{
  const text=licenseInfo&&licenseInfo.machine;if(!text)return;
  if(await copyText(text))toast('机器码已复制');else toast('复制失败，请手动选中复制');
};
function openExternalSite(url){try{BrowserOpenURL(url)}catch(e){toast('打开浏览器失败，请手动访问 '+url)}}
$('#licOpenSiteBtn').onclick=()=>openExternalSite('https://pdshow.cn');
$('#licVerifyBtn').onclick=async()=>{
  const code=($('#licCode')?.value||'').trim();
  if(!code)return toast('先把授权码粘贴进来');
  const btn=$('#licVerifyBtn');if(btn)btn.disabled=true;
  try{
    const res=await api('/api/license/verify',{method:'POST',body:JSON.stringify({code})});
    paintLicense(res,true);
    if(res.authorized){toast('授权验证通过');const ta=$('#licCode');if(ta)ta.value='';refreshAssets().then(()=>loadOverview()).catch(()=>{})}
    else toast(res.reason||'验证未通过');
  }catch(e){toast((e&&e.message)||'验证失败')}
  finally{if(btn)btn.disabled=false}
};

function escapeHtml(s){return String(s||'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]))}

$('#restoreBtn').onclick=async()=>{
  let filePath;
  try{filePath=await PickDBFile();}catch(e){return toast(typeof e==='string'?e:(e.message||'选择文件失败'));}
  if(!filePath)return toast('请先选择一个 .db 备份文件');
  const fileName=filePath.split(/[\\/]/).pop();
  const ok=await confirmAction('确认恢复数据',`将用文件「${fileName}」覆盖当前所有数据（当前库会先自动备份为 account.db.bak.*）。恢复后需要重启应用生效。确认继续？`,'确认恢复');
  if(!ok)return;
  try{
    const data=await RestoreDB(filePath);
    toast('已恢复：当前库已备份为 '+data.backup);
    await loadConfig();
    await refreshAssets();
    populateLedgerCategories();populateCategoryOptions();
    loadOverview();
    if($('#ledgerPage').classList.contains('active'))loadLedger();
    setTimeout(()=>confirmAction('需要重启','数据库已切换，建议立即重启应用以加载新数据。是否现在退出？','立即退出').then(yes=>{if(yes)api('/api/system/quit',{method:'POST',body:JSON.stringify({reason:'restore'})})}),800);
  }catch(e){toast(typeof e==='string'?e:(e.message||'恢复失败'))}
};

// ---------- 账单导入 ----------
function showBillImportResult(res){
  const box=$('#billImportResult');if(!box)return;
  const parts=[`<div><b>文件：</b>${escapeHtml(res.file_name||'')}</div>`];
  parts.push(`<div><b>已导入：</b>${Number(res.imported||0)} 笔（支出 ${Number(res.expense_count||0)} 笔 / 收入 ${Number(res.income_count||0)} 笔）</div>`);
  if(Number(res.duplicate_count||0)>0)parts.push(`<div><b>重复跳过：</b>${Number(res.duplicate_count)} 笔</div>`);
  if(Number(res.internal_count||0)>0)parts.push(`<div><b>内部划转跳过：</b>${Number(res.internal_count)} 笔</div>`);
  if(Number(res.invalid_count||0)>0)parts.push(`<div><b>无效跳过：</b>${Number(res.invalid_count)} 笔</div>`);
  if(Array.isArray(res.created_accounts)&&res.created_accounts.length)parts.push(`<div><b>自动创建资产账户：</b>${res.created_accounts.map(escapeHtml).join('、')}</div>`);
  if(Array.isArray(res.existing_accounts)&&res.existing_accounts.length)parts.push(`<div><b>并入已有资产账户：</b>${res.existing_accounts.map(escapeHtml).join('、')}</div>`);
  if(Array.isArray(res.created_accounts)&&res.created_accounts.length)parts.push('<div class="bill-import-tip">自动创建的账户余额尚未设置，请前往「资产台账」编辑对应账户并填写当前余额，系统会自动倒推期初余额并生成完整资产流水。</div>');
  box.innerHTML=parts.join('');
  $('#billImportModal').classList.add('open');
  $('#billImportModal').setAttribute('aria-hidden','false');
}
async function refreshAfterBillImport(){
  await refreshAssets();await loadConfig();loadOverview();await refreshStatsDateRange();
  if($('#assetsPage').classList.contains('active'))loadAssets();
  if($('#assetFlowsPage').classList.contains('active'))loadAssetFlows();
  if($('#ledgerPage').classList.contains('active')){populateLedgerChannelFilter();await populateLedgerCategories();loadLedger()}
  if($('#statsPage').classList.contains('active'))configurePeriodPicker();
}
async function runAlipayImport(){
  if(archiveState.archive_mode)return toast('归档账本为只读，不能修改数据');
  const btns=$$('.js-import-alipay');btns.forEach(b=>b.disabled=true);
  try{
    const res=await ImportAlipayBill();
    if(!res)return;
    showBillImportResult(res);
    toast(`支付宝账单导入完成：成功 ${res.imported} 笔`);
    await refreshAfterBillImport();
  }catch(error){toast(typeof error==='string'?error:(error.message||'支付宝账单导入失败'))}
  finally{btns.forEach(b=>b.disabled=false)}
}
async function runWechatImport(){
  if(archiveState.archive_mode)return toast('归档账本为只读，不能修改数据');
  const btns=$$('.js-import-wechat');btns.forEach(b=>b.disabled=true);
  try{
    const res=await ImportWechatBill();
    if(!res)return;
    showBillImportResult(res);
    toast(`微信支付账单导入完成：成功 ${res.imported} 笔`);
    await refreshAfterBillImport();
  }catch(error){toast(typeof error==='string'?error:(error.message||'微信支付账单导入失败'))}
  finally{btns.forEach(b=>b.disabled=false)}
}
$$('.js-import-alipay').forEach(btn=>btn.onclick=()=>runAlipayImport());
$$('.js-import-wechat').forEach(btn=>btn.onclick=()=>runWechatImport());

// ---------- 账本归档 / 归档只读查看 ----------
function formatArchiveSize(size){
  const n=Number(size||0);
  if(n<1024)return n+' B';
  if(n<1024*1024)return (n/1024).toFixed(1)+' KB';
  return (n/1024/1024).toFixed(1)+' MB';
}
function renderArchiveList(){
  const list=$('#archiveList');if(!list)return;
  const items=Array.isArray(archiveState.archives)?archiveState.archives:[];
  if(!items.length){list.innerHTML='<div class="archive-empty">暂无归档账本</div>';return}
  list.innerHTML=items.map((it,idx)=>`<div class="archive-item"><div class="archive-item-info"><b>${escapeHtml(it.name)}</b><small>${it.from?escapeHtml(it.from)+' 至 '+escapeHtml(it.to)+' · ':''}${formatArchiveSize(it.size)} · ${escapeHtml(it.mod_time||'')}</small></div><button type="button" class="ghost-btn" data-open-archive="${idx}">查看</button></div>`).join('');
  list.querySelectorAll('[data-open-archive]').forEach(btn=>btn.onclick=()=>{const it=items[Number(btn.dataset.openArchive)];if(it)openArchivePath(it.path)});
}
function renderArchivePending(){
  const pending=archiveState?.pending_archive||null;
  const box=$('#archivePending');
  if(box){box.hidden=!pending;if(pending&&$('#archivePendingName'))$('#archivePendingName').textContent=pending.file||''}
  const archiveBtn=$('#archiveBtn');if(archiveBtn)archiveBtn.disabled=!!pending;
}
function applyArchiveUI(state){
  archiveState=state||{archive_mode:false,archives:[]};
  const mode=!!archiveState.archive_mode;
  if(mode){syncState=null}
  document.body.classList.toggle('archive-mode',mode);
  const showBanner=mode&&!archiveState.viewer_only;
  const banner=$('#archiveModeBanner');if(banner){banner.hidden=!showBanner;if(showBanner){if($('#archiveModeName'))$('#archiveModeName').textContent=archiveState.archive_file||'';if($('#archiveModeHint'))$('#archiveModeHint').textContent='（只读，不能修改数据）';if($('#archiveModeReturn'))$('#archiveModeReturn').textContent='返回当前账本'}}
  renderArchivePending();
  renderArchiveList();
}
async function loadArchiveState(){
  try{const s=await api('/api/archive/state');applyArchiveUI(s);return s}
  catch(e){console.warn(e);applyArchiveUI({archive_mode:false,archives:archiveState?.archives||[]});return archiveState}
}
async function reloadAllDataAfterArchive(){
  try{await loadConfig()}catch(e){console.warn(e)}
  try{await refreshAssets()}catch(e){console.warn(e)}
  populateLedgerCategories();populateCategoryOptions();
  try{await loadOverview()}catch(e){console.warn(e)}
  const active=document.querySelector('.page.active');
  if(!active)return;
  if(active.id==='ledgerPage'){populateLedgerChannelFilter();await populateLedgerCategories();loadLedger()}
  else if(active.id==='assetsPage')await loadAssets();
  else if(active.id==='assetFlowsPage')await loadAssetFlows();
  else if(active.id==='statsPage')await configurePeriodPicker();
  else if(active.id==='accountsPage')await loadAccounts();
}
async function openArchivePath(path){
  try{
    const name=String(path||'').split(/[\\/]/).pop()||'';
    await api('/api/archive/open',{method:'POST',body:JSON.stringify({path})});
    toast('已在新窗口打开归档账本'+(name?'：'+name:''));
  }catch(e){toast(errText(e))}
}
async function closeArchiveView(){
  try{
    const st=await api('/api/archive/close',{method:'POST'});
    applyArchiveUI(st);
    toast('已返回当前账本');
    await loadSystemConfig();
    await loadSyncState();
    await reloadAllDataAfterArchive();
  }catch(e){toast(errText(e))}
}
$('#archiveBtn').onclick=async()=>{
  if(archiveState.archive_mode)return toast('归档账本为只读，不能修改数据');
  if(archiveState.pending_archive)return toast('已有待初始化的归档版本，请先验证归档版本并点击「立即初始化」');
  const ok=await confirmAction('确认生成归档副本','请确认手机端已完成同步并与 PC 端数据一致。点击「立即归档」只会生成归档数据库副本，当前账本不会变化；请先查看并验证归档版本，确认无误后点击「立即初始化」才会清空当前明细和资产流水。确认生成归档副本？','确认归档');
  if(!ok)return;
  const btn=$('#archiveBtn');if(btn)btn.disabled=true;
  try{
    const res=await api('/api/archive',{method:'POST'});
    toast('归档副本已生成：'+res.file+'，请先验证归档版本');
    await loadArchiveState();
  }catch(e){toast(errText(e))}
  finally{if(btn)btn.disabled=!!archiveState.pending_archive}
};
$('#viewPendingArchiveBtn').onclick=()=>{
  const pending=archiveState.pending_archive;
  if(!pending||!pending.path)return toast('暂无待初始化的归档版本');
  openArchivePath(pending.path);
};
$('#initArchiveBtn').onclick=async()=>{
  if(!archiveState.pending_archive)return toast('暂无待初始化的归档版本');
  const ok=await confirmAction('确认初始化当前账本','您是否已确认归档版本正常，初始化后将不能回滚，谨慎操作。','确认初始化');
  if(!ok)return;
  const btn=$('#initArchiveBtn');if(btn)btn.disabled=true;
  try{
    await api('/api/archive/initialize',{method:'POST'});
    toast('当前账本已初始化');
    await loadArchiveState();
    await loadSystemConfig();
    await loadSyncState();
    await reloadAllDataAfterArchive();
  }catch(e){toast(errText(e))}
  finally{if(btn)btn.disabled=false}
};
$('#openArchiveBtn').onclick=async()=>{
  let filePath;
  try{filePath=await PickArchiveDB()}catch(e){return toast(errText(e))}
  if(!filePath)return;
  await openArchivePath(filePath);
};
const closeArchiveBtn=$('#closeArchiveBtn');
if(closeArchiveBtn)closeArchiveBtn.onclick=closeArchiveView;
$('#archiveModeReturn').onclick=()=>{
  if(archiveState.viewer_only){try{Quit()}catch(e){window.close()}return}
  closeArchiveView();
};

async function loadStats(){const control=$('#statsDate');let date=control?.value||'';if(period==='month'&&statsDateRange&&(statsDateRange.min_month||statsDateRange.max_month)&&( (!statsDateRange.min_month||date<statsDateRange.min_month)||(!statsDateRange.max_month||date>statsDateRange.max_month)))date='';if(!date){$('#statIncome').textContent='¥0.00';$('#statExpense').textContent='¥0.00';$('#statBalance').textContent='¥0.00';renderDonut({},'statCategories','支出合计','expense');renderDonut({},'statIncomeCategories','收入合计','income');renderDonut({},'statChannels','支出合计','expense');renderDonut({},'statIncomeChannels','收入合计','income');return}const dateKey=date;const s=await api(`/api/stats?period=${period}&date_key=${encodeURIComponent(dateKey)}`);$('#statIncome').textContent=money(s.income);$('#statExpense').textContent=money(s.expense);$('#statBalance').textContent=money(s.balance);renderDonut(s.categories,'statCategories','支出合计','expense');renderDonut(s.income_categories,'statIncomeCategories','收入合计','income');renderDonut(s.expense_channels,'statChannels','支出合计','expense');renderDonut(s.income_channels,'statIncomeChannels','收入合计','income')}
function renderBars(data,id,color){const entries=Object.entries(data||{}).sort((a,b)=>b[1]-a[1]),total=entries.reduce((a,b)=>a+b[1],0);$('#'+id).innerHTML=entries.length?`<div class="bar-list">${entries.map(e=>`<div class="bar-row"><span>${e[0]}</span><div class="bar-track"><div class="bar-fill" style="width:${total?e[1]/total*100:0}%;background:${color}"></div></div><span class="bar-value">${money(e[1])}</span></div>`).join('')}</div>`:'<div style="padding:50px;text-align:center;color:#aaa;font-size:12px">暂无统计数据</div>'}
async function refreshStatsDateRange(){statsDateRange=await api('/api/date-range');}
function replaceStatsControl(html){const old=$('#statsDate');old.outerHTML=html;const control=$('#statsDate');control.onchange=loadStats;return control}
async function configurePeriodPicker(){await refreshStatsDateRange();if(period==='month'){const months=statsDateRange?.months||[];const options=[...months].reverse().map(month=>{const [year,monthNumber]=month.split('-');return `<option value="${month}">${year}年${Number(monthNumber)}月</option>`}).join('');replaceStatsControl(`<select id="statsDate"><option value="">${months.length?'请选择月份':'暂无入账月份'}</option>${options}</select>`);if(months.length)$('#statsDate').value=months[months.length-1];$('#statsDate').disabled=!months.length}else{const years=statsDateRange?.years||[];const options=years.map(year=>`<option value="${year}">${year}年</option>`).join('');replaceStatsControl(`<select id="statsDate"><option value="">${years.length?'请选择年份':'暂无入账年份'}</option>${options}</select>`);if(years.length)$('#statsDate').value=years[0];$('#statsDate').disabled=!years.length}loadStats() }
$$('#periodTabs button').forEach(b=>b.onclick=()=>{$$('#periodTabs button').forEach(x=>x.classList.toggle('active',x===b));period=b.dataset.period;configurePeriodPicker()});
function bindStatsModuleTabs(tabsId,panes){$$(`#${tabsId} button`).forEach(b=>b.onclick=()=>{$$(`#${tabsId} button`).forEach(x=>x.classList.toggle('active',x===b));Object.entries(panes).forEach(([tab,id])=>$('#'+id).classList.toggle('active',tab===b.dataset.tab))})}
bindStatsModuleTabs('homeStatsTabs',{channel:'homeChannelPane',category:'homeCategoryPane'});
bindStatsModuleTabs('statsTabs',{channel:'statsChannelPane',category:'statsCategoryPane'});
$('#statsDate').onchange=loadStats;

async function loadAIChatHistory(){
  try{
    const rows=await api('/api/ai/messages?session=accounting');
    return Array.isArray(rows)?rows:[];
  }catch(e){return[]}
}
async function persistAIMessage(role,content){
  try{await api('/api/ai/messages',{method:'POST',body:JSON.stringify({session:'accounting',role,content})})}catch(e){}
}
async function clearAIChatHistory(){
  try{await api('/api/ai/messages?session=accounting',{method:'DELETE'})}catch(e){}
}
function openAIAccountModal(){
  const modal=$('#aiModal');modal.classList.add('open');modal.setAttribute('aria-hidden','false');
  const chat=$('#aiChat');
  if(!chat.dataset.loaded){
    chat.innerHTML='';
    loadAIChatHistory().then(rows=>{
      rows.forEach(m=>appendAIMessage(m.role,m.content,false));
      chat.dataset.loaded='1';
    });
  }
  setTimeout(()=>$('#aiInput').focus(),50);
}
// AI记账入口按钮已移除（保留弹窗与接口兼容）
function appendAIMessage(role,text,persist=true){
  const chat=$('#aiChat');
  const message=document.createElement('div');
  message.className='ai-message '+role;message.textContent=text;
  chat.appendChild(message);chat.scrollTop=chat.scrollHeight;
  if(persist&&(role==='user'||role==='assistant')&&text&&!text.startsWith('正在分析')){persistAIMessage(role,text)}
}
function bindAIClear(){
  const btn=$('#aiClear');
  if(btn)btn.onclick=async()=>{
    const ok=await confirmAction('清空对话','确定清空 AI 记账的聊天记录吗？','清空');
    if(!ok)return;
    await clearAIChatHistory();
    const chat=$('#aiChat');chat.innerHTML='';chat.dataset.loaded='';
  }
}
bindAIClear();


async function sendAIMessage(){const input=$('#aiInput');const text=input.value.trim();if(!text)return;input.value='';appendAIMessage('user',text);$('#aiSend').disabled=true;appendAIMessage('assistant','正在分析记账内容…');try{const result=await api('/api/ai/parse',{method:'POST',body:JSON.stringify({message:text})});const chat=$('#aiChat');chat.lastElementChild.remove();if(result.action==='confirm_transaction'){const item=result.transaction;appendAIMessage('assistant',result.reply||'识别到一笔记账请求，请确认后保存。');const ok=await confirmAction('确认AI记账','确认登记：'+(item.kind==='income'?'收入':'支出')+' ¥'+Number(item.amount).toFixed(2)+'，分类“'+item.category+'”，渠道“'+item.channel+'”，日期 '+item.date+'？','确认登记');if(!ok){appendAIMessage('assistant','已取消登记。');return}await api('/api/transactions',{method:'POST',body:JSON.stringify({kind:item.kind,category:item.category,channel:item.channel,amount:Number(item.amount),note:item.note||text,date:item.date})});appendAIMessage('assistant','记账已保存。');toast('AI记账已保存');await refreshAssets();if($('#assetsPage').classList.contains('active'))loadAssets();loadOverview();if($('#ledgerPage').classList.contains('active'))loadLedger();refreshStatsDateRange()}else if(result.action==='confirm_transfer'||result.action==='confirm_repayment'){const item=result.transaction,isRepayment=result.action==='confirm_repayment';appendAIMessage('assistant',result.reply||'识别到一笔资产操作，请确认后保存。');const title=isRepayment?'确认AI还款':'确认AI资产转账';const fee=Number(item.fee||0);const detail=isRepayment?`确认还款：${item.source_asset} → ${item.target_asset} ¥${Number(item.amount).toFixed(2)}，日期 ${item.date}${fee?'，手续费 ¥'+fee.toFixed(2):''}？`:`确认转账：${item.source_asset} → ${item.target_asset} ¥${Number(item.amount).toFixed(2)}，日期 ${item.date}${fee?'，手续费 ¥'+fee.toFixed(2):''}？`;const ok=await confirmAction(title,detail,'确认保存');if(!ok){appendAIMessage('assistant','已取消操作。');return}await api(isRepayment?'/api/ai/repayment':'/api/ai/transfer',{method:'POST',body:JSON.stringify({...item,note:item.note||text})});appendAIMessage('assistant',isRepayment?'还款已保存，仅更新资产/负债流水，未登记还款本金。':'资产转账已保存，仅更新资产流水，未登记转账本金。'+(fee?' 手续费已记支出。':''));toast(isRepayment?'AI还款已保存':'AI资产转账已保存');await refreshAssets();if($('#assetsPage').classList.contains('active'))loadAssets();if($('#assetFlowsPage')?.classList?.contains('active'))loadAssetFlows();if($('#ledgerPage').classList.contains('active'))loadLedger();loadOverview()}else appendAIMessage('assistant',result.reply)}catch(error){const chat=$('#aiChat');chat.lastElementChild?.className==='ai-message assistant'&&chat.lastElementChild.textContent.startsWith('正在分析')?chat.lastElementChild.remove():null;appendAIMessage('assistant','处理失败：'+error.message)}finally{$('#aiSend').disabled=false}}
$('#aiSend').onclick=sendAIMessage;
$('#aiInput').onkeydown=e=>{if(e.key==='Enter'&&!e.shiftKey){e.preventDefault();sendAIMessage()}};

async function exportLedger(){
  const params=new URLSearchParams();
  const kind=$('#kindFilter').value,cat=$('#categoryFilter').value,keyword=$('#searchInput').value.trim();
  if(kind!=='all')params.set('kind',kind);
  if(cat!=='all')params.set('category',cat);
  const channel=$('#channelFilter')?.value||'all';if(channel!=='all')params.set('channel',channel);
  if(keyword)params.set('keyword',keyword);
  const startDate=$('#ledgerStartDate')?.value||'',endDate=$('#ledgerEndDate')?.value||'';
  if(startDate)params.set('start',startDate);if(endDate)params.set('end',endDate);
  try{
    const saved=await ExportLedger(params.toString());
    if(saved)toast('Excel 已导出：'+saved);
  }catch(error){
    const detail=typeof error==='string'?error:(error&&error.message?error.message:'导出失败');
    toast(detail)
  }
}
$('#exportBtn').onclick=exportLedger;

function openAssetForm(item=null){if(archiveState.archive_mode)return toast('归档账本为只读，不能修改数据');editingAssetId=item?.id||null;const form=$('#assetForm');form.reset();$('#assetFormTitle').textContent=item?'编辑资产账户':'新增资产账户';form.elements.name.value=item?.name||'';form.elements.kind.value=item?.kind||'电子钱包';const balanceInput=form.elements.balance;balanceInput.value=item?.balance_pending?'':(item?.balance??'');balanceInput.placeholder=item?.balance_pending?'待设置，可暂不填写':'不填表示暂不设置';form.elements.note.value=item?.note||'';$('#assetModal').classList.add('open');$('#assetModal').setAttribute('aria-hidden','false')}
async function loadAssets(){updateAssetCache(await api('/api/assets'));const total=assets.reduce((sum,item)=>sum+(item.balance_pending?0:Number(item.balance||0)),0);$('#assetTotal').textContent=money(total);$('#assetList').innerHTML=assets.length?assets.map(item=>`<article class="asset-card"><div class="asset-icon">${item.kind==='信用卡'||item.kind==='银行卡'?'卡':item.kind==='现金'?'现':item.kind==='投资账户'?'投':'账'}</div><div class="asset-info"><button type="button" class="asset-name-link" data-flow-asset="${item.id}">${escapeHtml(item.name)}</button><small>${escapeHtml(item.kind)}${item.note?' · '+escapeHtml(item.note):''}${item.balance_pending?' · 暂未设置余额':(item.balance_set_at?' · 余额更新于 '+escapeHtml(String(item.balance_set_at).slice(0,19)):'')}</small></div><strong class="${item.balance_pending?'asset-pending-balance':''}">${item.balance_pending?'待设置余额':money(item.balance)}</strong><div class="asset-actions"><button type="button" data-edit-asset="${item.id}" title="编辑">✎</button><button type="button" data-delete-asset="${item.id}" title="删除" class="delete">×</button></div></article>`).join(''):'<div class="empty-assets">暂无资产账户，请先新增微信、支付宝、银行卡等账户</div>';$$('[data-flow-asset]').forEach(button=>button.onclick=()=>openAssetFlowPage(Number(button.dataset.flowAsset)));$$('[data-edit-asset]').forEach(button=>button.onclick=()=>openAssetForm(assets.find(item=>item.id===Number(button.dataset.editAsset))));$$('[data-delete-asset]').forEach(button=>button.onclick=async()=>{const item=assets.find(asset=>asset.id===Number(button.dataset.deleteAsset));const ok=await confirmAction('确认删除资产','确认删除资产账户“'+item.name+'”吗？若该账户已有记账记录，将不能删除。','确认删除');if(!ok)return;await api('/api/assets/'+item.id,{method:'DELETE'});toast('资产账户已删除');await refreshAssets();loadAssets()})}
function openAssetFlowPage(assetId){selectedAssetFlowId=assetId;assetFlowPage=1;location.hash='assetFlows';navigate('assetFlows')}
async function loadAssetFlows(page=assetFlowPage){assetFlowPage=Math.max(1,Number(page)||1);updateAssetCache(await api('/api/assets'));if(!assets.length){$('#assetFlowSelect').innerHTML='<option value="">暂无资产账户</option>';$('#assetFlowName').textContent='—';$('#assetFlowBalance').textContent='¥0.00';$('#assetFlowChange').textContent='¥0.00';$('#assetFlowList').innerHTML='<tr><td colspan="3" class="empty-assets">请先在资产台账新增账户</td></tr>';$('#assetFlowPager').innerHTML='';return}if(!assets.some(asset=>asset.id===selectedAssetFlowId))selectedAssetFlowId=assets[0].id;$('#assetFlowSelect').innerHTML=assets.map(asset=>`<option value="${asset.id}"${asset.id===selectedAssetFlowId?' selected':''}>${escapeHtml(asset.name)}</option>`).join('');const item=assets.find(asset=>asset.id===selectedAssetFlowId);const params=new URLSearchParams();const start=$('#assetFlowStart').value,end=$('#assetFlowEnd').value;if(start)params.set('start',start);if(end)params.set('end',end);params.set('page',String(assetFlowPage));params.set('page_size',String(PAGE_SIZE));const data=await api('/api/assets/'+selectedAssetFlowId+'/ledger?'+params);const rows=Array.isArray(data)?data:(data.items||[]);assetFlowTotal=Array.isArray(data)?rows.length:Number(data.total||0);assetFlowTotalPages=Array.isArray(data)?1:Number(data.total_pages||0);if(!Array.isArray(data)&&data.page)assetFlowPage=Number(data.page)||1;$('#assetFlowName').textContent=item.name;$('#assetFlowBalance').textContent=item.balance_pending?'待设置余额':money(item.balance);const change=Array.isArray(data)?rows.reduce((sum,row)=>sum+Number(row.change_amount||0),0):Number(data.change_total||0);$('#assetFlowChange').textContent=(change>=0?'':'-')+'¥'+Math.abs(change).toFixed(2);$('#assetFlowList').innerHTML=rows.length?rows.map(row=>{const value=Number(row.change_amount||0),time=String(row.created_at||'').replace('T',' ').slice(0,19);return `<tr class="asset-flow-row"><td>${escapeHtml(time)}</td><td class="${value>=0?'income-money':'expense-money'}">${value>=0?'+':'-'}${Math.abs(value).toFixed(2)}</td><td>${escapeHtml(row.reason||'—')}</td></tr>`}).join(''):'<tr><td colspan="3" class="empty-assets">所选时间范围内暂无流水记录</td></tr>';renderPcPager($('#assetFlowPager'),assetFlowPage,assetFlowTotalPages,assetFlowTotal,p=>loadAssetFlows(p));}
function updateAssetCache(list){assets=Array.isArray(list)?list:[];channels=assets.map(item=>item.name);const sel=$('[name="channel"]');if(sel)sel.innerHTML=channels.length?channels.map(name=>`<option>${escapeHtml(name)}</option>`).join(''):'<option value="">请先登记资产账户</option>'}
async function refreshAssets(){updateAssetCache(await api('/api/assets'))}
$('#assetFlowSelect').onchange=()=>{selectedAssetFlowId=Number($('#assetFlowSelect').value);assetFlowPage=1;loadAssetFlows()};
$('#assetFlowStart').onchange=()=>{const start=$('#assetFlowStart').value,end=$('#assetFlowEnd').value;if(start&&end&&start>end){$('#assetFlowStart').value=end};assetFlowPage=1;loadAssetFlows()};
$('#assetFlowEnd').onchange=()=>{const start=$('#assetFlowStart').value,end=$('#assetFlowEnd').value;if(start&&end&&start>end){$('#assetFlowEnd').value=start};assetFlowPage=1;loadAssetFlows()};
$('#assetFlowClear').onclick=()=>{$('#assetFlowStart').value='';$('#assetFlowEnd').value='';assetFlowPage=1;loadAssetFlows()};
$('#addAssetBtn').onclick=()=>openAssetForm();
$('#assetForm').onsubmit=async event=>{event.preventDefault();const fd=new FormData(event.target);const rawBalance=String(fd.get('balance')??'').trim();const pending=rawBalance==='';const payload={name:String(fd.get('name')||'').trim(),kind:fd.get('kind'),balance:pending?0:Number(rawBalance),balance_pending:pending,note:fd.get('note').trim()};if(!payload.name)return toast('请输入账户名称');if(!pending&&!Number.isFinite(payload.balance))return toast('请输入正确的余额');const ok=await confirmAction(editingAssetId?'确认修改资产':'确认新增资产',editingAssetId?'确认保存对该资产账户的修改吗？':'确认新增该资产账户吗？','确认保存');if(!ok)return;try{await api(editingAssetId?'/api/assets/'+editingAssetId:'/api/assets',{method:editingAssetId?'PUT':'POST',body:JSON.stringify(payload)});closeModal('assetModal');toast(editingAssetId?'资产账户已修改':'资产账户已新增');await refreshAssets();loadAssets()}catch(error){toast(error.message)}};

/* ============ 账户管理（独立平台账号密码登记） ============ */
async function loadAccounts(){
  accounts=await api('/api/accounts');
  const box=$('#accountList');
  if(!accounts.length){box.innerHTML='<div class="empty-assets">暂无平台账户，点击右上角「新增账户」登记</div>';return}
  box.innerHTML=accounts.map(item=>`
    <article class="account-card">
      <div class="account-icon">${escapeHtml((item.platform||'平').slice(0,1))}</div>
      <div class="account-info">
        <div class="account-head">
          <b class="account-name">${escapeHtml(item.platform)}</b>
          ${item.url?`<a class="account-url" href="${escapeHtml(item.url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(item.url)}</a>`:''}
        </div>
        <div class="account-meta">
          <span class="account-field">账户：${escapeHtml(item.account)}</span>
          <span class="account-field account-pwd">密码：<span class="pwd-text" data-pwd data-real="${escapeHtml(item.password)}" data-visible="0">••••••</span><button type="button" class="eye-btn card-eye" title="显示/隐藏密码">👁</button></span>
        </div>
        ${item.note?`<small class="account-note">备注：${escapeHtml(item.note)}</small>`:''}
      </div>
      <div class="asset-actions">
        <button type="button" data-edit-account="${item.id}" title="编辑">✎</button>
        <button type="button" data-delete-account="${item.id}" title="删除" class="delete">×</button>
      </div>
    </article>`).join('');
  $$('[data-edit-account]').forEach(b=>b.onclick=()=>openAccountForm(accounts.find(a=>a.id===Number(b.dataset.editAccount))));
  $$('[data-delete-account]').forEach(b=>b.onclick=async()=>{
    const item=accounts.find(a=>a.id===Number(b.dataset.deleteAccount));
    const ok=await confirmAction('确认删除账户',`确认删除平台「${item.platform}」的账户记录吗？删除后无法恢复。`,'确认删除');
    if(!ok)return;
    await api('/api/accounts/'+item.id,{method:'DELETE'});
    toast('账户已删除');loadAccounts();
  });
  box.querySelectorAll('.card-eye').forEach(btn=>btn.onclick=()=>{
    const span=btn.closest('.account-pwd').querySelector('[data-pwd]');
    const visible=span.dataset.visible==='1';
    span.dataset.visible=visible?'0':'1';
    span.textContent=visible?'••••••':span.dataset.real;
  });
}
function openAccountForm(item=null){
  if(archiveState.archive_mode)return toast('归档账本为只读，不能修改数据');
  editingAccountId=item?.id||null;
  const form=$('#accountForm');form.reset();
  $('#accountFormTitle').textContent=item?'编辑账户':'新增账户';
  form.elements.platform.value=item?.platform||'';
  form.elements.url.value=item?.url||'';
  form.elements.account.value=item?.account||'';
  form.elements.password.value=item?.password||'';
  form.elements.note.value=item?.note||'';
  form.elements.password.type='password';
  $('#accountModal').classList.add('open');$('#accountModal').setAttribute('aria-hidden','false');
}
$('#addAccountBtn').onclick=()=>openAccountForm();
$('#accountPwdEye').onclick=()=>{
  const pwd=$('#accountForm').elements.password;
  pwd.type=pwd.type==='password'?'text':'password';
};
$('#accountForm').onsubmit=async event=>{
  event.preventDefault();
  const fd=new FormData(event.target);
  const payload={platform:fd.get('platform').trim(),url:fd.get('url').trim(),account:fd.get('account').trim(),password:fd.get('password'),note:fd.get('note').trim()};
  if(!payload.platform||!payload.account)return toast('请填写平台名称和账户');
  const ok=await confirmAction(editingAccountId?'确认修改账户':'确认新增账户',editingAccountId?'确认保存对该账户记录的修改吗？':'确认新增这条平台账户记录吗？','确认保存');
  if(!ok)return;
  try{
    await api(editingAccountId?'/api/accounts/'+editingAccountId:'/api/accounts',{method:editingAccountId?'PUT':'POST',body:JSON.stringify(payload)});
    closeModal('accountModal');toast(editingAccountId?'账户已修改':'账户已新增');loadAccounts();
  }catch(error){toast(error.message)}
};

async function loadConfig(){
  try{
    const config=await api('/api/config');
    expenseCategories=config.expense_categories;
    incomeCategories=config.income_categories;
    populateLedgerCategories();populateCategoryOptions();
  }catch(error){console.warn(error)}
}

(async()=>{$('#statsDate').value=today;updateClock();await loadArchiveState();await loadConfig();loadSystemConfig();if(!archiveState.archive_mode)loadSyncState();await loadLicenseInfo();if(licenseAuthorized){await refreshAssets();populateLedgerCategories();populateCategoryOptions();configurePeriodPicker();loadOverview()}else{populateLedgerCategories();populateCategoryOptions()}})();

// 系统托盘事件（对应 1.0 托盘菜单：显示主窗口 / 设置 / 记一笔 / AI记账 / 退出）
EventsOn('tray-action',action=>{
  if(action==='system'){location.hash='system';navigate('system')}
  else if(action==='add'){openForm()}
});
// 兼容调试/外部脚本调用
window.openForm=openForm;window.navigate=navigate;
