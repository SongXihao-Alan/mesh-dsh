'use strict';
const $ = (id) => document.getElementById(id);
const fromSite=new URLSearchParams(location.search);
let launchHandled=false;
const token =
  location.hash.slice(1) || sessionStorage.getItem('mesh-token') || '';
if (location.hash) {
  sessionStorage.setItem('mesh-token', token);
  history.replaceState(null, '', location.pathname);
}
const kinds = { video: 'AI 生视频', code: 'AI 生代码', project: '跑项目' };
const states = {
  open: '待接单',
  running: '执行中',
  review: '待验收',
  done: '已验收',
  cancelled: '已撤回',
};
const marks = { video: '▶', code: '‹/›', project: '›_' };
let data,
  tab = 'open',
  category = '',
  selected,
  loading = false,
  busy = false,
  noticeTimer,
  detailKey = '';
let hours = 2,
  publishID;
function el(tag, text, cls) {
  const n = document.createElement(tag);
  if (text !== undefined) n.textContent = text;
  if (cls) n.className = cls;
  return n;
}
function toast(msg) {
  const d = document.querySelector('dialog[open]');
  let t = $('notice');
  if (d) {
    t = d.querySelector('.feedback');
    if (!t) {
      t = el('p', '', 'feedback');
      t.setAttribute('role', 'status');
      d.append(t);
    }
  }
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(noticeTimer);
  if (!d) noticeTimer = setTimeout(() => (t.hidden = true), 4200);
}
async function api(op, body) {
  const options = { headers: { 'X-Mesh-Token': token } };
  if (body !== undefined) {
    options.method = 'POST';
    options.body = body instanceof FormData ? body : JSON.stringify(body);
  }
  const r = await fetch('/market-api' + (op ? '?op=' + op : ''), options);
  if (!r.ok) throw Error((await r.text()).trim());
  return r.json();
}
async function action(fn) {
  if (busy) return;
  busy = true;
  try {
    await fn();
    await refresh(true);
  } catch (e) {
    toast(e.message);
  } finally {
    busy = false;
  }
}
function openDialog(id) {
  const d = $(id);
  d.querySelector('.feedback')?.remove();
  d.showModal();
}
function button(text, fn, primary = false) {
  const b = el('button', text, primary ? 'primary' : '');
  b.type = 'button';
  b.onclick = () => action(fn);
  return b;
}
function price(o) {
  return o.Trial ? (o.Confidential ? '免费 · 保密' : '免费试用') : '历史订单';
}
function identity(o) {
  return {
    ID: o.ID,
    Owner: o.Owner,
    Kind: o.Kind,
    Attempt: o.Attempt,
    Revision: o.Revision,
  };
}
function current() {
  return data?.Orders.find(
    (o) => o.ID === selected?.ID && o.Owner === selected?.Owner,
  );
}
function nodeName(id) {
  return id === data.Self
    ? '本机'
    : data.Nodes.find((n) => n.ID === id)?.Name || id.slice(0, 8);
}
function compose(k) {
  publishID = crypto.randomUUID().replaceAll('-', '');
  $('orderform').reset();
  const list = $('trustedlist');
  list.replaceChildren();
  for (const node of data.Trusted || []) {
    const label = el('label');
    const input = el('input');input.type='checkbox'; input.value=node.ID;
    label.append(input,document.createTextNode(node.Name + ' · ' + node.ID.slice(0,8)));list.append(label);
  }
  if (!list.childElementCount) list.append(el('p','请先在个人工作台的设备页面配对可信电脑。'));
  audienceChanged();
  openDialog('compose');
}
function audienceChanged(){
  const restricted=$('audience').value==='trusted';
  $('trustedbox').hidden=!restricted;
  $('titlelabel').textContent=restricted?'保密订单标题':'公开标题';
  $('sharehint').textContent=restricted?'仅名单中的设备能看到订单，换机时沿用同一名单。':'标题会出现在公开网页和桌面广场，请避开保密信息。';
}
function render() {
  $('setupstatus').textContent = data.VideoSetup?.Message || '';
  $('preparevideo').disabled = Boolean(data.VideoSetup?.Active);
  $('offer').textContent =
    data.OfferUntil > Date.now() / 1000 ? '自动接单中' : '提供算力';
  const now = Date.now() / 1000;
  const online = new Set(
    data.Nodes.filter((n) => n.Seen > now - 150).map((n) => n.ID),
  );
  const discovery = data.Discovery;
  const connected = discovery === 'online' || (data.Enabled && online.size > 0);
  const status = !data.Enabled
    ? '已下线'
    : discovery === 'online'
      ? '广场在线'
      : online.size
        ? '发现参与者'
        : discovery === 'limited'
          ? '连接受限'
          : '正在发现';
  $('offline').hidden = !data.Enabled;
  $('online').hidden = data.Enabled;
  $('ncount').textContent = status;
  $('network').classList.toggle('connected', connected);
  $('nethelp').textContent = !data.Enabled
    ? '重新上线后会自动搜索公开订单。'
    : discovery === 'limited'
      ? '暂时连不上公网发现网络。仍会查找同网参与者，并自动重试。'
      : '应用会自动查找发布者。公开订单由发布人的电脑确认，双方直接传输文件。';
  for (const b of document.querySelectorAll('[data-tab]'))
    b.setAttribute('aria-pressed', String(tab === b.dataset.tab));
  for (const b of document.querySelectorAll('[data-category]'))
    b.setAttribute('aria-pressed', String(category === b.dataset.category));
  const filtered = data.Orders.filter(
    (o) =>
      (!category || o.Kind === category) &&
      ((tab === 'open' &&
        data.Enabled &&
        online.has(o.Owner) &&
        o.Owner !== data.Self &&
        o.Status === 'open') ||
        (tab === 'mine' && o.Owner === data.Self) ||
        (tab === 'work' && o.Worker === data.Self)),
  );
  $('count').textContent = filtered.length ? filtered.length + ' 笔需求' : '';
  const rows = filtered.map((o) => {
    const row = el('article', undefined, 'row');
    const content = el('button', undefined, 'subject');
    const type = el('span', kinds[o.Kind], 'kind ' + o.Kind);
    content.append(type, el('strong', o.Title), el('small', o.Trial ? '832 × 480 · 约 2 秒' : o.Brief));
    const openOrder = () => {
      selected = identity(o);
      detailKey = '';
      showDetail();
      openDialog('detail');
    };
    content.onclick = openOrder;
    const trade = el('div', undefined, 'trade');
    trade.append(el('span', price(o), 'price'));
    if (tab === 'open') {
      const take = button('接单', async () => {
        await api('take', { ...identity(o), Hours: 2 });
        tab = 'work';
        selected = identity(o);
        detailKey = '';
        await refresh(true);
        if (current()) {
          showDetail();
          openDialog('detail');
        }
        toast('已接单，可开始执行');
      });
      take.title = '领取这笔订单，执行时限 2 小时。也可点标题选择时长。';
      trade.append(take);
    } else {
      trade.append(el('small', states[o.Status], 'state'));
    }
    row.append(content, trade);
    return row;
  });
  if (!rows.length) {
    const empty = el('div', undefined, 'empty');
    let title, hint;
    if (tab === 'mine') {
      title = '还没有发布需求';
      hint = '写下你想完成的工作，其他人就可以接单。';
    } else if (tab === 'work') {
      title = '还没有承接订单';
      hint = '在可接订单里选择一笔适合这台电脑的需求。';
    } else if (!data.Enabled) {
      title = '广场已下线';
      hint = '上线后自动发现订单。';
    } else if (category) {
      title = '暂时没有这类订单';
      hint = '可以查看其他类型。';
    } else if (!connected) {
      title = discovery === 'limited' ? '暂未连上公网广场' : '正在寻找公开订单';
      hint =
        discovery === 'limited'
          ? '正在重试，也会查找同网发布者。'
          : '发现在线发布者后，订单会自动出现。';
    } else {
      title = '暂时没有可接订单';
      hint = '有新需求时会自动出现在这里。';
    }
    empty.append(el('h2', title), el('p', hint));
    if (tab === 'work')
      empty.append(
        button('浏览可接订单', () => {
          tab = 'open';
          category = '';
          render();
        }),
      );
    else if (tab === 'open' && !data.Enabled)
      empty.append(button('重新上线', () => api('enable', {})));
    else if (tab === 'open' && category)
      empty.append(
        button('查看全部类型', () => {
          category = '';
          render();
        }),
      );
    else if (tab === 'mine')
      empty.append(button('发布需求', () => compose(category)));
    rows.push(empty);
  }
  $('list').replaceChildren(...rows);
  $('peers').textContent = online.size
    ? '最近连接的参与者 · ' + online.size + ' 位'
    : '';
  if ($('detail').open) showDetail();
  if(!launchHandled && fromSite.get('compose')==='1'){launchHandled=true;compose('video');}
  if(!launchHandled && fromSite.has('id')){
    const match=data.Orders.find(o=>o.ID===fromSite.get('id') && o.DirectoryOwner===fromSite.get('publisher') && o.Trial && !o.Confidential);
    if(match){launchHandled=true;selected=identity(match);detailKey='';showDetail();openDialog('detail');}
    else $('count').textContent='正在查找网页订单，等待发布人上线或直连。';
  }
}
async function refresh(force = false) {
  if (loading && !force) return;
  const seq = ++refresh.seq;
  loading = true;
  try {
    const next = await api('');
    if (seq !== refresh.seq) return;
    const reachable = next.Nodes.filter(
      (n) => n.Seen > Date.now() / 1000 - 150,
    ).map((n) => n.ID);
    const key = JSON.stringify([next, reachable]);
    if (force || key !== refresh.last) {
      if ($('prefs').open && data) {
        for (const [id, field] of Object.entries({
          python: 'Python',
          weights: 'Weights',
          source: 'Source',
        })) {
          if ($(id).value === (data.Settings[field] || ''))
            $(id).value = next.Settings[field] || '';
        }
      }
      data = next;
      refresh.last = key;
      render();
    }
  } catch (e) {
    if (!data || force) toast(e.message);
  } finally {
    if (seq === refresh.seq) loading = false;
  }
}
refresh.seq = 0;
async function getFile(o,slot) {
  const q = new URLSearchParams({
    op: 'download',
    id: o.ID,
    owner: o.Owner,
    slot,
  });
  const r = await fetch('/market-api?' + q, {
    headers: { 'X-Mesh-Token': token },
  });
  if (!r.ok) throw Error((await r.text()).trim());
  return r.blob();
}
async function download(o,slot,blob){
  const u = URL.createObjectURL(await getFile(o,slot));
  const a = el('a');
  a.href = u;
  a.download = blob.Name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(u), 10000);
}
let previewURL='';
function clearPreview(){
  if(previewURL) URL.revokeObjectURL(previewURL);
  previewURL='';const v=$('preview');v.pause();v.removeAttribute('src');v.hidden=true;
}
$('detail').addEventListener('close',clearPreview);
async function previewResult(o){
  const blob=await getFile(o,'result');
  if(!$('detail').open || current()?.ID!==o.ID)return;
  clearPreview();previewURL=URL.createObjectURL(blob.slice(0,blob.size,'video/mp4'));
  const v=$('preview');v.src=previewURL;v.hidden=false;
}
function showDetail() {
  const o = current(),
    body = $('dbody'),
    act = $('dactions');
  if (!o) {
    if ($('detail').open) $('detail').close();
    return;
  }
  const r =
    data.Runner?.ID === o.ID &&
    data.Runner.Owner === o.Owner &&
    data.Runner.Attempt === o.Attempt
      ? data.Runner
      : null;
  const key = JSON.stringify([o, r]);
  if (key === detailKey) return;
  detailKey = key;
  $('dtitle').textContent = o.Title;
  body.replaceChildren(
    el(
      'p',
      kinds[o.Kind] + ' · ' + price(o) + ' · ' + states[o.Status],
      'meta',
    ),
    el('p', o.Brief, 'brief'),
  );
  body.append(
    el(
      'p',
      '发布方　' +
        nodeName(o.Owner) +
        (o.Worker ? '　　接单方　' + nodeName(o.Worker) : ''),
      'meta',
    ),
  );
  if (o.Until)
    body.append(
      el(
        'p',
        '本次执行权到 ' +
          new Date(o.Until * 1000).toLocaleString('zh-CN', { hour12: false }),
        'meta',
      ),
    );
  if (o.Owner === data.Self && o.Trial && !o.Confidential && data.WebsiteStatus) body.append(el('small',data.WebsiteStatus));
  if (o.Checkpoint) body.append(el('p', '已有视频进度，接单后可以继续生成。'));
  if (r)
    body.append(
      el(
        'p',
        (r.Step ? '第 ' + r.Step + ' / 16 步　' : '') + r.Detail,
        'feedback-run',
      ),
    );
  act.replaceChildren();
  const op = (name) => api(name, identity(o));
  if (o.Owner === data.Self) {
    if (o.Input)
      act.append(button('下载项目文件', () => download(o, 'input', o.Input)));
    if(o.Trial && o.Result) act.append(button('预览成片',()=>previewResult(o)));
    if (!o.Result) clearPreview();
    if (o.Result)
      act.append(button('下载交付物', () => download(o, 'result', o.Result)));
    if (o.Status === 'review')
      act.append(
        button('验收通过', () => op('accept'), true),
        button('退回并重新开放', () => op('revise')),
      );
    if (o.Status === 'running')
      act.append(button('收回执行权', () => op('revoke')));
    if (o.Status === 'open' && !o.Public && o.Trial)
      act.append(button('公开到需求广场', () => op('promote'), true));
    if (o.Status === 'open') act.append(button('撤回需求', () => op('cancel')));
    if (['cancelled', 'done'].includes(o.Status))
      act.append(
        button('移除这条记录', async () => {
          await op('remove');
          $('detail').close();
        }),
      );
  } else if (o.Status === 'open') {
    const label = el('label', '本次可提供算力的时间');
    const sel = el('select');
    sel.id = 'hours';
    for (const h of [1, 2, 4, 8, 12, 24]) {
      const item = el('option', h + ' 小时');
      item.value = h;
      sel.append(item);
    }
    sel.value = hours;
    sel.onchange = () => (hours = Number(sel.value));
    label.append(sel);
    body.append(label);
    act.append(
      button(
        '接下需求',
        async () => {
          await api('take', { ...identity(o), Hours: hours });
          toast('已取得执行权');
        },
        true,
      ),
    );
  } else if (o.Worker === data.Self && o.Status === 'running') {
    if (r?.Active) {
      act.append(button('收回本机算力', () => op('reclaim')));
    } else {
      act.append(
        button(
          r?.Phase === 'error' ? '重试本机任务' : '在本机执行',
          () => op('run'),
          true,
        ),
        button('上传交付物', () => {
          const f = $('deliverfile');
          f.accept = o.Kind === 'video' ? '.mp4' : '';
          f.click();
        }),
        button('归还订单', () => op('release')),
      );
    }
    if (o.Input)
      act.append(button('下载项目文件', () => download(o, 'input', o.Input)));
    if (o.Checkpoint)
      act.append(
        button('下载视频进度', () => download(o, 'checkpoint', o.Checkpoint)),
      );
  }
}
$('offer').onclick = () => {
  if (!data) return;
  const live = data.OfferUntil > Date.now() / 1000;
  for (const input of document.querySelectorAll('#supply input[name=type]'))
    input.checked = (data.OfferKinds || []).includes(input.value);
  $('idleonly').checked = live ? data.IdleOnly : true;
  $('endoffer').hidden = !live;
  $('supplystate').textContent = live
    ? '当前开放至 ' +
      new Date(data.OfferUntil * 1000).toLocaleString('zh-CN', {
        hour12: false,
      })
    : '当前按单手动承接。';
  openDialog('supply');
};
$('supplyform').onsubmit = (e) => {
  e.preventDefault();
  action(async () => {
    const kinds = ['video'];
    await api('offer', {
      Hours: Number($('offerhours').value),
      Kinds: kinds,
      IdleOnly: $('idleonly').checked,
    });
    $('supply').close();
    toast('已开启自动接单');
  });
};
$('endoffer').onclick = () =>
  action(async () => {
    await api('offer', { Hours: 0 });
    $('supply').close();
    toast('已停止接新单');
  });
$('online').onclick = () =>
  action(async () => {
    await api('enable', {});
    $('connect').close();
  });
$('offline').onclick = () =>
  action(async () => {
    await api('offline', {});
    $('connect').close();
    toast('市场已下线');
  });
$('publish').onclick = () => compose(category);
$('audience').onchange = audienceChanged;
$('network').onclick = () => openDialog('connect');
$('settings').onclick = () => {
  if (!data) return;
  for (const [id, k] of Object.entries({
    python: 'Python',
    weights: 'Weights',
    source: 'Source',
  }))
    $(id).value = data.Settings[k] || '';
  openDialog('prefs');
};
for (const b of document.querySelectorAll('[data-close]'))
  b.onclick = () => b.closest('dialog').close();
for (const b of document.querySelectorAll('[data-tab]'))
  b.onclick = () => {
    tab = b.dataset.tab;
    if (data) render();
  };
for (const b of document.querySelectorAll('[data-category]'))
  b.onclick = () => {
    category = b.dataset.category;
    if (data) render();
  };
$('orderform').onsubmit = (e) => {
  e.preventDefault();
  action(async () => {
    const confidential = $('audience').value === 'trusted';
    const allowed = confidential ? [...$('trustedlist').querySelectorAll('input:checked')].map(i=>i.value) : [];
    if(confidential && !allowed.length) throw Error('请选择至少一台已配对的可信设备');
    await api('publish',{ID:publishID,Kind:'video',Title:$('title').value,Brief:$('brief').value,Confidential:confidential,Allowed:allowed,BudgetCents:0});
    $('compose').close();
    tab = 'mine';
    category = '';
    toast('需求已发布');
  });
};
$('preparevideo').onclick = () =>
  action(async () => {
    await api('prepare-video', {});
    toast('已开始准备万相环境');
  });
$('runnerform').onsubmit = (e) => {
  e.preventDefault();
  action(async () => {
    await api('settings', {
      Settings: {
        Endpoint: data.Settings.Endpoint,
        Model: data.Settings.Model,
        Python: $('python').value,
        Weights: $('weights').value,
        Source: $('source').value,
      },
    });
    $('prefs').close();
    toast('本机设置已保存');
  });
};
$('share').onclick = () =>
  action(async () => {
    await api('enable', {});
    $('mycard').value = data.Card;
    $('cardlabel').hidden = false;
    try {
      await navigator.clipboard.writeText(data.Card);
      toast('市场连接码已复制');
    } catch {
      $('mycard').select();
      toast('可以手动复制连接码');
    }
  });
$('join').onclick = () =>
  action(async () => {
    await api('join', { Card: $('contact').value });
    $('contact').value = '';
    $('connect').close();
    toast('节点已连接');
  });
$('deliverfile').onchange = () =>
  action(async () => {
    const file = $('deliverfile').files[0],
      o = current();
    if (!file || !o) return;
    const f = new FormData();
    f.set('order', JSON.stringify(identity(o)));
    f.set('file', file);
    $('deliverfile').value = '';
    await api('deliver', f);
    toast('交付成功');
  });
api('enter', {})
  .then(() => refresh(true))
  .catch((e) => toast(e.message));
setInterval(() => {
  if (!document.hidden && !busy) refresh();
}, 2500);
