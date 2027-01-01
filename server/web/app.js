/* Crew Platform Web UI — vanilla JavaScript, no build step, no dependencies.
 *
 * Security notes:
 *  - Every piece of dynamic text is written with textContent (see el()); this
 *    file never assigns HTML from user or server data.
 *  - The session token lives in sessionStorage, so closing the tab ends it.
 *  - There is no account-creation UI: accounts are created by admins only.
 */
(function () {
  'use strict';

  var TOKEN_KEY = 'crew.token';
  var USER_KEY = 'crew.user';

  var state = {
    token: '',
    user: null,
    channels: [],
    channelId: '',
    messages: [],
    messageIds: new Set(),
    hasMore: false,
    loadingOlder: false,
    online: [],
    ws: null,
    wsWanted: false,
    wsRetry: 0,
    wsTimer: null,
    wsEverConnected: false,
    activeTab: 'chat',
    catalogEditing: null,
    adminLoading: false
  };

  /** Get an element by id. */
  function $(id) {
    return document.getElementById(id);
  }

  /**
   * Create an element. `text` is always assigned via textContent so server and
   * user supplied strings can never be parsed as markup.
   */
  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) {
      node.className = className;
    }
    if (text !== undefined && text !== null) {
      node.textContent = String(text);
    }
    return node;
  }

  function pad2(n) {
    return n < 10 ? '0' + n : String(n);
  }

  function parseDate(iso) {
    var d = new Date(iso);
    return isNaN(d.getTime()) ? null : d;
  }

  /** Full local timestamp: YYYY-MM-DD HH:MM. */
  function fmtTime(iso) {
    if (!iso) {
      return '—';
    }
    var d = parseDate(iso);
    if (!d) {
      return String(iso);
    }
    return d.getFullYear() + '-' + pad2(d.getMonth() + 1) + '-' + pad2(d.getDate()) +
      ' ' + pad2(d.getHours()) + ':' + pad2(d.getMinutes());
  }

  /** Compact chat bubble timestamp: HH:MM today, MM-DD HH:MM otherwise. */
  function fmtClock(iso) {
    var d = parseDate(iso);
    if (!d) {
      return '';
    }
    var now = new Date();
    var hm = pad2(d.getHours()) + ':' + pad2(d.getMinutes());
    if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) {
      return hm;
    }
    return pad2(d.getMonth() + 1) + '-' + pad2(d.getDate()) + ' ' + hm;
  }

  // ---------------------------------------------------------------------------
  // DOM references
  // ---------------------------------------------------------------------------

  var dom = {
    loginView: $('login-view'),
    appView: $('app-view'),
    loginForm: $('login-form'),
    loginUsername: $('login-username'),
    loginPassword: $('login-password'),
    loginError: $('login-error'),
    loginSubmit: $('login-submit'),

    tabChat: $('tab-chat'),
    tabAdmin: $('tab-admin'),
    onlineBadge: $('online-badge'),
    meName: $('me-name'),
    logoutBtn: $('logout-btn'),

    chatPanel: $('chat-panel'),
    adminPanel: $('admin-panel'),
    channelList: $('channel-list'),
    onlineList: $('online-list'),
    channelTitle: $('channel-title'),
    channelDesc: $('channel-desc'),
    loadMoreWrap: $('load-more-wrap'),
    loadMoreBtn: $('load-more'),
    messages: $('messages'),
    chatForm: $('chat-form'),
    chatInput: $('chat-input'),
    chatSend: $('chat-send'),
    chatError: $('chat-error'),

    adminMessage: $('admin-message'),
    usersRefresh: $('users-refresh'),
    usersTbody: $('users-tbody'),
    myDisplayForm: $('my-display-form'),
    myDisplay: $('my-display'),
    userCreateForm: $('user-create-form'),
    newUserUsername: $('new-user-username'),
    newUserDisplay: $('new-user-display'),
    newUserPassword: $('new-user-password'),
    newUserRole: $('new-user-role'),
    newUserPublicKey: $('new-user-publickey'),

    catalogRefresh: $('catalog-refresh'),
    catalogForm: $('catalog-form'),
    catalogSlug: $('catalog-slug'),
    catalogTitle: $('catalog-title'),
    catalogDescription: $('catalog-description'),
    catalogVersion: $('catalog-version'),
    catalogSha: $('catalog-sha'),
    catalogNote: $('catalog-note'),
    catalogManifest: $('catalog-manifest'),
    catalogSubmit: $('catalog-submit'),
    catalogReset: $('catalog-reset'),
    catalogMode: $('catalog-mode'),
    catalogTbody: $('catalog-tbody'),

    vpnRefresh: $('vpn-refresh'),
    vpnRevokeUser: $('vpn-revoke-user'),
    vpnRevokeAll: $('vpn-revoke-all'),
    vpnTbody: $('vpn-tbody'),

    channelsRefresh: $('channels-refresh'),
    channelCreateForm: $('channel-create-form'),
    newChannelId: $('new-channel-id'),
    newChannelName: $('new-channel-name'),
    newChannelDesc: $('new-channel-desc'),
    adminChannelList: $('admin-channel-list')
  };

  // ---------------------------------------------------------------------------
  // 3-second hover tooltips (v2)
  // Explanations live in data-tip attributes and stay hidden until the pointer
  // rests on the element for TOOLTIP_DELAY_MS; leaving hides them immediately.
  // ---------------------------------------------------------------------------

  var TOOLTIP_DELAY_MS = 3000;

  /** Bind the 3-second hover behaviour to one data-tip host (idempotent). */
  function attachTooltip(host) {
    if (!host || host.getAttribute('data-tip-bound') === '1') {
      return;
    }
    host.setAttribute('data-tip-bound', '1');
    var timer = null;
    function clearTimer() {
      if (timer !== null) {
        window.clearTimeout(timer);
        timer = null;
      }
    }
    function hide() {
      clearTimer();
      host.classList.remove('tip-show');
    }
    function scheduleShow() {
      clearTimer();
      timer = window.setTimeout(function () {
        timer = null;
        host.classList.add('tip-show');
      }, TOOLTIP_DELAY_MS);
    }
    host.addEventListener('mouseenter', scheduleShow);
    host.addEventListener('mouseleave', hide);
    host.addEventListener('focus', scheduleShow);
    host.addEventListener('blur', hide);
    host.addEventListener('keydown', function (ev) {
      if (ev.key === 'Escape') {
        hide();
      }
    });
  }

  function initTooltips() {
    var tips = document.querySelectorAll('[data-tip]');
    Array.prototype.forEach.call(tips, attachTooltip);
  }

  // ---------------------------------------------------------------------------
  // Small UI helpers
  // ---------------------------------------------------------------------------

  function showLoginError(text) {
    dom.loginError.textContent = text || '';
    dom.loginError.hidden = !text;
  }

  function showChatError(text) {
    dom.chatError.textContent = text || '';
    dom.chatError.hidden = !text;
  }

  function adminNotice(text, isError) {
    dom.adminMessage.textContent = text || '';
    dom.adminMessage.hidden = !text;
    dom.adminMessage.classList.toggle('is-error', !!isError);
    dom.adminMessage.classList.toggle('is-success', !!text && !isError);
  }

  function showLogin(message) {
    dom.appView.hidden = true;
    dom.loginView.hidden = false;
    showLoginError(message || '');
    dom.loginUsername.focus();
  }

  function errorMessage(res, fallback) {
    if (res && res.data && typeof res.data.message === 'string' && res.data.message) {
      return res.data.message;
    }
    if (res && res.status === 0) {
      return '无法连接服务器，请检查网络或服务器地址';
    }
    return fallback || '操作失败，请稍后重试';
  }

  function isAdminPath() {
    return location.pathname === '/admin' || location.pathname.indexOf('/admin/') === 0;
  }

  // ---------------------------------------------------------------------------
  // REST helper
  // ---------------------------------------------------------------------------

  /**
   * Call the JSON API. Resolves to {ok, status, data}; never rejects.
   * A 401 on any non-login call ends the local session.
   */
  async function api(method, path, body) {
    var headers = {};
    var opts = { method: method, headers: headers, cache: 'no-store' };
    if (state.token) {
      headers['Authorization'] = 'Bearer ' + state.token;
    }
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    var res;
    try {
      res = await fetch(path, opts);
    } catch (err) {
      return { ok: false, status: 0, data: { error: 'network_error', message: '无法连接服务器，请检查网络' } };
    }
    var text = '';
    try {
      text = await res.text();
    } catch (err) {
      text = '';
    }
    var data = null;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch (err) {
        data = null;
      }
    }
    if (!data || typeof data !== 'object') {
      data = {};
    }
    if (res.status === 401 && path !== '/api/v1/auth/login' && state.token) {
      handleSessionExpired();
    }
    return { ok: res.ok, status: res.status, data: data };
  }

  // ---------------------------------------------------------------------------
  // Session lifecycle
  // ---------------------------------------------------------------------------

  function clearSessionStorage() {
    try {
      sessionStorage.removeItem(TOKEN_KEY);
      sessionStorage.removeItem(USER_KEY);
    } catch (err) {
      /* sessionStorage 不可用时忽略 */
    }
  }

  function resetAppState() {
    state.channels = [];
    state.channelId = '';
    state.messages = [];
    state.messageIds = new Set();
    state.hasMore = false;
    state.loadingOlder = false;
    state.online = [];
    state.wsEverConnected = false;
    state.catalogEditing = null;

    dom.messages.replaceChildren();
    dom.channelList.replaceChildren();
    dom.onlineList.replaceChildren();
    dom.onlineBadge.textContent = '在线 0';
    dom.channelTitle.textContent = '# —';
    dom.channelDesc.textContent = '';
    dom.usersTbody.replaceChildren();
    dom.catalogTbody.replaceChildren();
    dom.vpnTbody.replaceChildren();
    dom.adminChannelList.replaceChildren();
    dom.userCreateForm.reset();
    dom.channelCreateForm.reset();
    dom.chatInput.value = '';
    resetCatalogForm();
    adminNotice('', false);
    showChatError('');
    dom.loadMoreWrap.hidden = true;
    dom.tabAdmin.hidden = true;
    dom.tabAdmin.classList.remove('active');
    dom.tabChat.classList.add('active');
    dom.chatPanel.hidden = false;
    dom.adminPanel.hidden = true;
    state.activeTab = 'chat';
  }

  function handleSessionExpired() {
    if (!state.token) {
      return;
    }
    state.token = '';
    state.user = null;
    closeWS();
    clearSessionStorage();
    resetAppState();
    showLogin('登录已过期，请重新登录');
  }

  async function logout() {
    var token = state.token;
    state.token = '';
    state.user = null;
    closeWS();
    clearSessionStorage();
    resetAppState();
    if (token) {
      try {
        await fetch('/api/v1/auth/logout', {
          method: 'POST',
          headers: { 'Authorization': 'Bearer ' + token },
          cache: 'no-store'
        });
      } catch (err) {
        /* 网络失败时本地已退出，忽略 */
      }
    }
    showLogin('');
    dom.loginPassword.value = '';
  }

  async function enterApp() {
    dom.loginView.hidden = true;
    dom.appView.hidden = false;
    dom.meName.textContent = state.user.displayName
      ? state.user.displayName + ' (@' + state.user.username + ')'
      : state.user.username;
    dom.tabAdmin.hidden = state.user.role !== 'admin';
    dom.myDisplay.value = state.user.displayName || '';

    await loadChannels();
    if (state.channels.length > 0) {
      await selectChannel(state.channels[0].id);
    }
    connectWS();

    if (state.user.role === 'admin' && isAdminPath()) {
      setTab('admin');
    } else {
      setTab('chat');
    }
  }

  // ---------------------------------------------------------------------------
  // Channels & messages
  // ---------------------------------------------------------------------------

  async function loadChannels() {
    var res = await api('GET', '/api/v1/chat/channels');
    if (!res.ok) {
      showChatError(errorMessage(res, '加载频道失败'));
      return;
    }
    state.channels = Array.isArray(res.data.channels) ? res.data.channels : [];
    renderChannels();
  }

  function renderChannels() {
    dom.channelList.replaceChildren();
    state.channels.forEach(function (ch) {
      var li = el('li');
      var btn = el('button', 'channel-btn' + (ch.id === state.channelId ? ' is-active' : ''));
      btn.type = 'button';
      btn.title = ch.description || ch.id;
      btn.appendChild(el('span', 'channel-hash', '#'));
      btn.appendChild(el('span', 'channel-name', ch.name || ch.id));
      btn.addEventListener('click', function () {
        if (state.channelId !== ch.id) {
          selectChannel(ch.id);
        }
      });
      li.appendChild(btn);
      dom.channelList.appendChild(li);
    });
  }

  async function selectChannel(id) {
    state.channelId = id;
    state.messages = [];
    state.messageIds = new Set();
    state.hasMore = false;
    state.loadingOlder = false;
    var ch = null;
    for (var i = 0; i < state.channels.length; i++) {
      if (state.channels[i].id === id) {
        ch = state.channels[i];
        break;
      }
    }
    dom.channelTitle.textContent = '#' + (ch ? (ch.name || ch.id) : id);
    dom.channelDesc.textContent = ch && ch.description ? ch.description : '';
    dom.messages.replaceChildren();
    dom.loadMoreWrap.hidden = true;
    showChatError('');
    renderChannels();
    await loadLatest();
  }

  /** Fetch the newest page of the current channel, replacing local state. */
  async function loadLatest() {
    var channel = state.channelId;
    if (!channel) {
      return;
    }
    var res = await api('GET', '/api/v1/chat/messages?channel=' + encodeURIComponent(channel) + '&limit=50');
    if (channel !== state.channelId) {
      return;
    }
    if (!res.ok) {
      showChatError(errorMessage(res, '加载消息失败'));
      return;
    }
    var list = Array.isArray(res.data.messages) ? res.data.messages : [];
    state.messages = list.slice();
    state.messageIds = new Set();
    list.forEach(function (m) {
      state.messageIds.add(m.id);
    });
    state.hasMore = !!res.data.hasMore;
    renderMessages();
    updateLoadMore();
    scrollToBottom();
  }

  function buildMessageNode(m) {
    var mine = state.user && m.senderId === state.user.id;
    var wrap = el('div', 'msg' + (mine ? ' is-mine' : ''));
    var meta = el('div', 'msg-meta');
    meta.appendChild(el('span', 'msg-sender', m.senderName || '未知用户'));
    var time = el('time', 'msg-time', fmtClock(m.createdAt));
    time.dateTime = m.createdAt || '';
    time.title = fmtTime(m.createdAt);
    meta.appendChild(time);
    wrap.appendChild(meta);
    wrap.appendChild(el('div', 'msg-content', typeof m.content === 'string' ? m.content : ''));
    return wrap;
  }

  function renderMessages() {
    dom.messages.replaceChildren();
    state.messages.forEach(function (m) {
      dom.messages.appendChild(buildMessageNode(m));
    });
  }

  function updateLoadMore() {
    dom.loadMoreWrap.hidden = !state.hasMore;
    dom.loadMoreBtn.disabled = state.loadingOlder;
    dom.loadMoreBtn.textContent = state.loadingOlder ? '加载中…' : '加载更早消息';
  }

  function isNearBottom() {
    return dom.messages.scrollHeight - dom.messages.scrollTop - dom.messages.clientHeight < 96;
  }

  function scrollToBottom() {
    dom.messages.scrollTop = dom.messages.scrollHeight;
  }

  /** Prepend the page of messages older than the current oldest one. */
  async function loadOlder() {
    if (!state.channelId || !state.hasMore || state.loadingOlder || state.messages.length === 0) {
      return;
    }
    state.loadingOlder = true;
    updateLoadMore();
    var channel = state.channelId;
    var oldestId = state.messages[0].id;
    var res = await api('GET', '/api/v1/chat/messages?channel=' + encodeURIComponent(channel) +
      '&before=' + encodeURIComponent(oldestId) + '&limit=50');
    state.loadingOlder = false;
    if (channel !== state.channelId) {
      updateLoadMore();
      return;
    }
    if (!res.ok) {
      updateLoadMore();
      showChatError(errorMessage(res, '加载更早消息失败'));
      return;
    }
    var older = [];
    if (Array.isArray(res.data.messages)) {
      res.data.messages.forEach(function (m) {
        if (!state.messageIds.has(m.id)) {
          older.push(m);
          state.messageIds.add(m.id);
        }
      });
    }
    state.hasMore = !!res.data.hasMore;
    var prevHeight = dom.messages.scrollHeight;
    var prevTop = dom.messages.scrollTop;
    state.messages = older.concat(state.messages);
    renderMessages();
    dom.messages.scrollTop = prevTop + (dom.messages.scrollHeight - prevHeight);
    updateLoadMore();
  }

  /** Append a message exactly once. */
  function addMessage(m, scroll) {
    if (!m || typeof m.id !== 'string' || m.channelId !== state.channelId) {
      return;
    }
    if (state.messageIds.has(m.id)) {
      return;
    }
    var stick = isNearBottom();
    state.messageIds.add(m.id);
    state.messages.push(m);
    dom.messages.appendChild(buildMessageNode(m));
    if (scroll && stick) {
      scrollToBottom();
    }
  }

  async function sendMessage() {
    var content = dom.chatInput.value;
    if (!content.trim()) {
      return;
    }
    if (!state.channelId) {
      showChatError('请先选择频道');
      return;
    }
    var channel = state.channelId;
    dom.chatSend.disabled = true;
    var res = await api('POST', '/api/v1/chat/messages', { channel: channel, content: content });
    dom.chatSend.disabled = false;
    if (!res.ok) {
      showChatError(errorMessage(res, '发送失败'));
      return;
    }
    showChatError('');
    dom.chatInput.value = '';
    // 广播可能先于 HTTP 响应到达；addMessage 按 id 去重。
    addMessage(res.data, true);
    dom.chatInput.focus();
  }

  // ---------------------------------------------------------------------------
  // WebSocket: presence and realtime messages
  // ---------------------------------------------------------------------------

  function wsURL() {
    var proto = location.protocol === 'https:' ? 'wss://' : 'ws://';
    return proto + location.host + '/api/v1/ws?token=' + encodeURIComponent(state.token);
  }

  function closeWS() {
    state.wsWanted = false;
    if (state.wsTimer) {
      clearTimeout(state.wsTimer);
      state.wsTimer = null;
    }
    if (state.ws) {
      var ws = state.ws;
      state.ws = null;
      try {
        ws.close();
      } catch (err) {
        /* 忽略关闭异常 */
      }
    }
  }

  function scheduleReconnect() {
    if (!state.wsWanted || !state.token || state.wsTimer) {
      return;
    }
    state.wsRetry = Math.min(state.wsRetry + 1, 6);
    var delay = Math.min(30000, 1000 * Math.pow(2, state.wsRetry - 1));
    state.wsTimer = setTimeout(function () {
      state.wsTimer = null;
      if (state.wsWanted && state.token) {
        connectWS();
      }
    }, delay);
  }

  function connectWS() {
    if (!state.token) {
      return;
    }
    state.wsWanted = true;
    if (state.ws) {
      var old = state.ws;
      state.ws = null;
      try {
        old.close();
      } catch (err) {
        /* 忽略 */
      }
    }
    if (state.wsTimer) {
      clearTimeout(state.wsTimer);
      state.wsTimer = null;
    }
    var ws;
    try {
      ws = new WebSocket(wsURL());
    } catch (err) {
      scheduleReconnect();
      return;
    }
    state.ws = ws;
    ws.onopen = function () {
      if (state.ws === ws) {
        state.wsRetry = 0;
      }
    };
    ws.onmessage = function (ev) {
      if (state.ws !== ws) {
        return;
      }
      var frame;
      try {
        frame = JSON.parse(ev.data);
      } catch (err) {
        return;
      }
      if (!frame || typeof frame.type !== 'string') {
        return;
      }
      if (frame.type === 'hello') {
        applyOnline(frame);
        if (state.wsEverConnected) {
          // 断线重连后补齐可能错过的消息。
          loadLatest();
        }
        state.wsEverConnected = true;
      } else if (frame.type === 'presence') {
        applyOnline(frame);
      } else if (frame.type === 'message') {
        addMessage(frame.message, true);
      } else if (frame.type === 'error') {
        showChatError(typeof frame.message === 'string' && frame.message ? frame.message : '操作失败');
      }
      // pong 仅用于保持连接，无需处理。
    };
    ws.onclose = function () {
      if (state.ws === ws) {
        state.ws = null;
      }
      if (state.wsWanted && state.token) {
        scheduleReconnect();
      }
    };
    ws.onerror = function () {
      // 随后会触发 onclose，由 onclose 负责重连。
    };
  }

  function applyOnline(frame) {
    state.online = Array.isArray(frame.online) ? frame.online : [];
    var count = typeof frame.onlineCount === 'number' ? frame.onlineCount : state.online.length;
    dom.onlineBadge.textContent = '在线 ' + count;
    dom.onlineList.replaceChildren();
    state.online.forEach(function (u) {
      var li = el('li', 'online-item');
      li.appendChild(el('span', 'online-dot'));
      li.appendChild(el('span', 'online-name', u.displayName || u.username || '未知'));
      if (u.username) {
        li.appendChild(el('span', 'online-username', '@' + u.username));
      }
      dom.onlineList.appendChild(li);
    });
  }

  // ---------------------------------------------------------------------------
  // Tabs
  // ---------------------------------------------------------------------------

  function setTab(tab) {
    if (tab === 'admin' && (!state.user || state.user.role !== 'admin')) {
      tab = 'chat';
    }
    state.activeTab = tab;
    dom.tabChat.classList.toggle('active', tab === 'chat');
    dom.tabAdmin.classList.toggle('active', tab === 'admin');
    dom.chatPanel.hidden = tab !== 'chat';
    dom.adminPanel.hidden = tab !== 'admin';
    if (tab === 'admin') {
      loadAdminAll();
    } else {
      scrollToBottom();
      dom.chatInput.focus();
    }
  }

  // ---------------------------------------------------------------------------
  // Admin: users
  // ---------------------------------------------------------------------------

  function shortValue(value, head, tail) {
    var s = String(value || '');
    if (s.length <= head + tail + 1) {
      return s;
    }
    return s.slice(0, head) + '…' + s.slice(s.length - tail);
  }

  async function loadAdminUsers() {
    var res = await api('GET', '/api/v1/admin/users');
    if (!res.ok) {
      adminNotice(errorMessage(res, '加载用户失败'), true);
      return;
    }
    var users = Array.isArray(res.data.users) ? res.data.users : [];
    dom.usersTbody.replaceChildren();
    if (users.length === 0) {
      appendEmptyRow(dom.usersTbody, 8, '暂无用户');
      return;
    }
    users.forEach(function (u) {
      dom.usersTbody.appendChild(buildUserRow(u));
    });
  }

  function appendEmptyRow(tbody, colspan, text) {
    var tr = el('tr');
    var td = el('td', 'empty', text);
    td.colSpan = colspan;
    tr.appendChild(td);
    tbody.appendChild(tr);
  }

  function buildUserRow(u) {
    var tr = el('tr');
    tr.appendChild(el('td', 'mono', u.username));
    tr.appendChild(el('td', '', u.displayName || ''));
    tr.appendChild(el('td', '', u.role === 'admin' ? '管理员' : '成员'));
    var statusTd = el('td');
    statusTd.appendChild(el('span', 'pill ' + (u.disabled ? 'pill-off' : 'pill-on'), u.disabled ? '已禁用' : '正常'));
    tr.appendChild(statusTd);
    var keyTd = el('td');
    var keyPill = el('span', 'pill ' + (u.hasPublicKey ? 'pill-key' : 'pill-muted'), u.hasPublicKey ? '已绑定公钥' : '未绑定');
    if (u.hasPublicKey && u.publicKey) {
      keyPill.setAttribute('data-tip', u.publicKey);
      keyPill.setAttribute('tabindex', '0');
      attachTooltip(keyPill);
    }
    keyTd.appendChild(keyPill);
    tr.appendChild(keyTd);
    tr.appendChild(el('td', 'nowrap', fmtTime(u.createdAt)));
    tr.appendChild(el('td', 'nowrap', u.lastLoginAt ? fmtTime(u.lastLoginAt) : '—'));

    var actions = el('td', 'actions');
    var uid = encodeURIComponent(u.id);

    var toggleBtn = el('button', 'btn small ' + (u.disabled ? 'ghost' : 'danger'), u.disabled ? '启用' : '禁用');
    toggleBtn.type = 'button';
    toggleBtn.addEventListener('click', async function () {
      if (!u.disabled) {
        var ok = window.confirm('确定禁用用户 ' + u.username + '？其所有会话会被删除、VPN peer 会被撤销、WebSocket 连接会被断开。');
        if (!ok) {
          return;
        }
      }
      var r = await api('POST', '/api/v1/admin/users/' + uid + (u.disabled ? '/enable' : '/disable'));
      if (!r.ok) {
        adminNotice(errorMessage(r, '操作失败'), true);
        return;
      }
      adminNotice(u.disabled ? '已启用用户 ' + u.username : '已禁用用户 ' + u.username, false);
      await loadAdminUsers();
    });
    actions.appendChild(toggleBtn);

    var resetBtn = el('button', 'btn small ghost', '重置密码');
    resetBtn.type = 'button';
    resetBtn.addEventListener('click', async function () {
      var pw = window.prompt('为用户 ' + u.username + ' 设置新密码（至少 10 个字符）：');
      if (pw === null) {
        return;
      }
      if (pw.length < 10) {
        adminNotice('密码至少需要 10 个字符', true);
        return;
      }
      var r = await api('POST', '/api/v1/admin/users/' + uid + '/reset-password', { password: pw });
      if (!r.ok) {
        adminNotice(errorMessage(r, '重置密码失败'), true);
        return;
      }
      adminNotice('已重置 ' + u.username + ' 的密码，其原有会话已失效', false);
      await loadAdminUsers();
    });
    actions.appendChild(resetBtn);

    var newRole = u.role === 'admin' ? 'member' : 'admin';
    var roleBtn = el('button', 'btn small ghost', u.role === 'admin' ? '降为成员' : '设为管理员');
    roleBtn.type = 'button';
    roleBtn.addEventListener('click', async function () {
      var r = await api('POST', '/api/v1/admin/users/' + uid + '/role', { role: newRole });
      if (!r.ok) {
        adminNotice(errorMessage(r, '修改角色失败'), true);
        return;
      }
      adminNotice('已将 ' + u.username + ' 设为' + (newRole === 'admin' ? '管理员' : '成员'), false);
      if (state.user && u.id === state.user.id) {
        await refreshMe();
        if (!state.user || state.user.role !== 'admin') {
          return;
        }
      }
      await loadAdminUsers();
    });
    actions.appendChild(roleBtn);

    var keyBtn = el('button', 'btn small ghost', '设置公钥');
    keyBtn.type = 'button';
    keyBtn.addEventListener('click', async function () {
      var value = window.prompt('为用户 ' + u.username + ' 设置 Ed25519 公钥（base64，32 字节：44 字符带 = 或 43 字符无填充）：', u.publicKey || '');
      if (value === null) {
        return;
      }
      var key = value.trim();
      if (!key) {
        adminNotice('公钥不能为空；如需解除绑定请使用「清除公钥」', true);
        return;
      }
      var r = await api('POST', '/api/v1/admin/users/' + uid + '/public-key', { publicKey: key });
      if (!r.ok) {
        adminNotice(errorMessage(r, '设置公钥失败'), true);
        return;
      }
      adminNotice('已为 ' + u.username + ' 设置公钥', false);
      await loadAdminUsers();
    });
    actions.appendChild(keyBtn);

    if (u.hasPublicKey) {
      var clearKeyBtn = el('button', 'btn small ghost', '清除公钥');
      clearKeyBtn.type = 'button';
      clearKeyBtn.addEventListener('click', async function () {
        var ok = window.confirm('确定清除用户 ' + u.username + ' 的公钥？清除后该用户将无法用私钥登录。');
        if (!ok) {
          return;
        }
        var r = await api('POST', '/api/v1/admin/users/' + uid + '/public-key', { publicKey: '' });
        if (!r.ok) {
          adminNotice(errorMessage(r, '清除公钥失败'), true);
          return;
        }
        adminNotice('已清除 ' + u.username + ' 的公钥', false);
        await loadAdminUsers();
      });
      actions.appendChild(clearKeyBtn);
    }

    tr.appendChild(actions);
    return tr;
  }

  /** Reload GET /api/v1/me (after changing our own account). */
  async function refreshMe() {
    var res = await api('GET', '/api/v1/me');
    if (!res.ok) {
      return;
    }
    state.user = res.data;
    try {
      sessionStorage.setItem(USER_KEY, JSON.stringify(state.user));
    } catch (err) {
      /* 忽略 */
    }
    dom.meName.textContent = state.user.displayName
      ? state.user.displayName + ' (@' + state.user.username + ')'
      : state.user.username;
    dom.tabAdmin.hidden = state.user.role !== 'admin';
    if (state.user.role !== 'admin') {
      setTab('chat');
    }
  }

  /** Save our own display name through PATCH /api/v1/me (v2). */
  async function submitMyDisplay(ev) {
    ev.preventDefault();
    var name = dom.myDisplay.value.trim();
    if (!name) {
      adminNotice('显示名不能为空', true);
      return;
    }
    var r = await api('PATCH', '/api/v1/me', { displayName: name });
    if (!r.ok) {
      adminNotice(errorMessage(r, '修改显示名失败'), true);
      return;
    }
    state.user = r.data;
    try {
      sessionStorage.setItem(USER_KEY, JSON.stringify(state.user));
    } catch (err) {
      /* 忽略 */
    }
    dom.meName.textContent = state.user.displayName
      ? state.user.displayName + ' (@' + state.user.username + ')'
      : state.user.username;
    dom.myDisplay.value = state.user.displayName || '';
    adminNotice('已更新显示名为 ' + state.user.displayName, false);
    await loadAdminUsers();
  }

  async function submitUserCreate(ev) {
    ev.preventDefault();
    var payload = {
      username: dom.newUserUsername.value.trim(),
      displayName: dom.newUserDisplay.value.trim(),
      password: dom.newUserPassword.value,
      role: dom.newUserRole.value
    };
    var publicKey = dom.newUserPublicKey.value.trim();
    if (publicKey) {
      payload.publicKey = publicKey;
    }
    var r = await api('POST', '/api/v1/admin/users', payload);
    if (!r.ok) {
      adminNotice(errorMessage(r, '创建用户失败'), true);
      return;
    }
    adminNotice('已创建用户 ' + r.data.username, false);
    dom.userCreateForm.reset();
    await loadAdminUsers();
  }

  // ---------------------------------------------------------------------------
  // Admin: game catalog
  // ---------------------------------------------------------------------------

  async function loadAdminCatalog() {
    var res = await api('GET', '/api/v1/catalog');
    if (!res.ok) {
      adminNotice(errorMessage(res, '加载游戏清单失败'), true);
      return;
    }
    var games = Array.isArray(res.data.games) ? res.data.games : [];
    dom.catalogTbody.replaceChildren();
    if (games.length === 0) {
      appendEmptyRow(dom.catalogTbody, 6, '暂无清单条目');
      return;
    }
    games.forEach(function (g) {
      var tr = el('tr');
      tr.appendChild(el('td', 'mono', g.slug));
      tr.appendChild(el('td', '', g.title || ''));
      tr.appendChild(el('td', '', g.latestVersion || '—'));
      var shaTd = el('td', 'mono small', g.packageSha256 ? shortValue(g.packageSha256, 12, 6) : '—');
      if (g.packageSha256) {
        shaTd.title = g.packageSha256;
      }
      tr.appendChild(shaTd);
      tr.appendChild(el('td', 'nowrap', fmtTime(g.updatedAt)));

      var actions = el('td', 'actions');
      var editBtn = el('button', 'btn small ghost', '编辑');
      editBtn.type = 'button';
      editBtn.addEventListener('click', function () {
        fillCatalogForm(g);
      });
      actions.appendChild(editBtn);

      var delBtn = el('button', 'btn small danger', '删除');
      delBtn.type = 'button';
      delBtn.addEventListener('click', async function () {
        var ok = window.confirm('确定删除清单条目 ' + g.slug + '（' + (g.title || '') + '）？');
        if (!ok) {
          return;
        }
        var r = await api('DELETE', '/api/v1/admin/catalog/' + encodeURIComponent(g.slug));
        if (!r.ok) {
          adminNotice(errorMessage(r, '删除失败'), true);
          return;
        }
        adminNotice('已删除清单条目 ' + g.slug, false);
        if (state.catalogEditing === g.slug) {
          resetCatalogForm();
        }
        await loadAdminCatalog();
      });
      actions.appendChild(delBtn);
      tr.appendChild(actions);
      dom.catalogTbody.appendChild(tr);
    });
  }

  function fillCatalogForm(g) {
    state.catalogEditing = g.slug;
    dom.catalogSlug.value = g.slug || '';
    dom.catalogTitle.value = g.title || '';
    dom.catalogDescription.value = g.description || '';
    dom.catalogVersion.value = g.latestVersion || '';
    dom.catalogSha.value = g.packageSha256 || '';
    dom.catalogNote.value = g.distributionNote || '';
    dom.catalogManifest.value = g.manifestJson || '';
    dom.catalogSubmit.textContent = '更新条目';
    dom.catalogMode.textContent = '正在编辑：' + g.slug;
    dom.catalogForm.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  function resetCatalogForm() {
    state.catalogEditing = null;
    dom.catalogForm.reset();
    dom.catalogSubmit.textContent = '创建条目';
    dom.catalogMode.textContent = '';
  }

  async function submitCatalog(ev) {
    ev.preventDefault();
    var payload = {
      slug: state.catalogEditing ? '' : dom.catalogSlug.value.trim(),
      title: dom.catalogTitle.value.trim(),
      description: dom.catalogDescription.value.trim(),
      latestVersion: dom.catalogVersion.value.trim(),
      packageSha256: dom.catalogSha.value.trim(),
      manifestJson: dom.catalogManifest.value,
      distributionNote: dom.catalogNote.value.trim()
    };
    var editing = state.catalogEditing;
    var r;
    if (editing) {
      r = await api('PUT', '/api/v1/admin/catalog/' + encodeURIComponent(editing), payload);
    } else {
      r = await api('POST', '/api/v1/admin/catalog', payload);
    }
    if (!r.ok) {
      adminNotice(errorMessage(r, '保存清单失败'), true);
      return;
    }
    adminNotice((editing ? '已更新清单条目 ' : '已创建清单条目 ') + r.data.slug, false);
    resetCatalogForm();
    await loadAdminCatalog();
  }

  // ---------------------------------------------------------------------------
  // Admin: VPN peers
  // ---------------------------------------------------------------------------

  async function loadAdminVPN() {
    var res = await api('GET', '/api/v1/admin/vpn/peers');
    if (!res.ok) {
      adminNotice(errorMessage(res, '加载 VPN peer 失败'), true);
      return;
    }
    var peers = Array.isArray(res.data.peers) ? res.data.peers : [];
    dom.vpnTbody.replaceChildren();
    if (peers.length === 0) {
      appendEmptyRow(dom.vpnTbody, 7, '暂无 VPN peer');
      return;
    }
    peers.forEach(function (p) {
      var tr = el('tr');
      tr.appendChild(el('td', '', p.username || p.userId || ''));
      tr.appendChild(el('td', '', p.label || '—'));
      var keyTd = el('td', 'mono small', p.publicKey ? shortValue(p.publicKey, 10, 6) : '—');
      keyTd.title = p.publicKey || '';
      tr.appendChild(keyTd);
      tr.appendChild(el('td', 'mono', p.address || p.allowedIp || ''));
      var statusTd = el('td');
      statusTd.appendChild(el('span', 'pill ' + (p.revoked ? 'pill-off' : 'pill-on'), p.revoked ? '已撤销' : '启用'));
      tr.appendChild(statusTd);
      tr.appendChild(el('td', 'nowrap', fmtTime(p.createdAt)));

      var actions = el('td', 'actions');
      if (!p.revoked) {
        var btn = el('button', 'btn small danger', '撤销');
        btn.type = 'button';
        btn.addEventListener('click', async function () {
          var ok = window.confirm('确定撤销 ' + (p.username || '该用户') + ' 的 peer（' + (p.address || p.allowedIp || '') + '）？');
          if (!ok) {
            return;
          }
          var r = await api('POST', '/api/v1/admin/vpn/peers/' + encodeURIComponent(p.id) + '/revoke');
          if (!r.ok) {
            adminNotice(errorMessage(r, '撤销失败'), true);
            return;
          }
          adminNotice('已撤销该 peer', false);
          await loadAdminVPN();
        });
        actions.appendChild(btn);
      } else {
        actions.appendChild(el('span', 'muted', '—'));
      }
      tr.appendChild(actions);
      dom.vpnTbody.appendChild(tr);
    });
  }

  async function revokeAllPeers() {
    var userId = dom.vpnRevokeUser.value.trim();
    var label = userId ? ('用户 ' + userId + ' 的所有启用中 peer') : '所有用户的启用中 peer';
    if (!window.confirm('确定撤销' + label + '？此操作不可恢复。')) {
      return;
    }
    var body = userId ? { userId: userId } : {};
    var r = await api('POST', '/api/v1/admin/vpn/peers/revoke-all', body);
    if (!r.ok) {
      adminNotice(errorMessage(r, '撤销失败'), true);
      return;
    }
    adminNotice('已撤销 ' + (typeof r.data.revoked === 'number' ? r.data.revoked : 0) + ' 个 peer', false);
    await loadAdminVPN();
  }

  // ---------------------------------------------------------------------------
  // Admin: channels
  // ---------------------------------------------------------------------------

  async function loadAdminChannels() {
    var res = await api('GET', '/api/v1/admin/channels');
    if (!res.ok) {
      adminNotice(errorMessage(res, '加载频道失败'), true);
      return;
    }
    var channels = Array.isArray(res.data.channels) ? res.data.channels : [];
    dom.adminChannelList.replaceChildren();
    if (channels.length === 0) {
      dom.adminChannelList.appendChild(el('li', 'empty', '暂无频道'));
      return;
    }
    channels.forEach(function (ch) {
      var li = el('li', 'simple-item');
      li.appendChild(el('span', 'mono', '#' + ch.id));
      li.appendChild(el('span', 'simple-name', ch.name || ''));
      li.appendChild(el('span', 'muted', ch.description || ''));
      dom.adminChannelList.appendChild(li);
    });
  }

  async function submitChannelCreate(ev) {
    ev.preventDefault();
    var payload = {
      id: dom.newChannelId.value.trim(),
      name: dom.newChannelName.value.trim(),
      description: dom.newChannelDesc.value.trim()
    };
    var r = await api('POST', '/api/v1/admin/channels', payload);
    if (!r.ok) {
      adminNotice(errorMessage(r, '创建频道失败'), true);
      return;
    }
    adminNotice('已创建频道 #' + r.data.id, false);
    dom.channelCreateForm.reset();
    await loadAdminChannels();
    await loadChannels();
  }

  async function loadAdminAll() {
    if (!state.user || state.user.role !== 'admin' || state.adminLoading) {
      return;
    }
    state.adminLoading = true;
    try {
      await Promise.all([loadAdminUsers(), loadAdminCatalog(), loadAdminVPN(), loadAdminChannels()]);
    } finally {
      state.adminLoading = false;
    }
  }

  // ---------------------------------------------------------------------------
  // Event wiring
  // ---------------------------------------------------------------------------

  dom.loginForm.addEventListener('submit', async function (ev) {
    ev.preventDefault();
    showLoginError('');
    var username = dom.loginUsername.value.trim();
    var password = dom.loginPassword.value;
    if (!username || !password) {
      showLoginError('请输入用户名和密码');
      return;
    }
    dom.loginSubmit.disabled = true;
    var res = await api('POST', '/api/v1/auth/login', { username: username, password: password });
    dom.loginSubmit.disabled = false;
    if (!res.ok) {
      showLoginError(errorMessage(res, '登录失败'));
      return;
    }
    state.token = res.data.token || '';
    state.user = res.data.user || null;
    if (!state.token || !state.user) {
      showLoginError('服务器返回了无法识别的登录响应');
      return;
    }
    try {
      sessionStorage.setItem(TOKEN_KEY, state.token);
      sessionStorage.setItem(USER_KEY, JSON.stringify(state.user));
    } catch (err) {
      /* 无 sessionStorage 时仅当前页面有效 */
    }
    dom.loginPassword.value = '';
    await enterApp();
  });

  dom.logoutBtn.addEventListener('click', function () {
    logout();
  });

  dom.tabChat.addEventListener('click', function () {
    setTab('chat');
  });
  dom.tabAdmin.addEventListener('click', function () {
    setTab('admin');
  });

  dom.chatForm.addEventListener('submit', function (ev) {
    ev.preventDefault();
    sendMessage();
  });
  dom.chatInput.addEventListener('keydown', function (ev) {
    if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) {
      ev.preventDefault();
      dom.chatForm.requestSubmit();
    }
  });
  dom.loadMoreBtn.addEventListener('click', function () {
    loadOlder();
  });

  dom.usersRefresh.addEventListener('click', loadAdminUsers);
  dom.myDisplayForm.addEventListener('submit', submitMyDisplay);
  dom.userCreateForm.addEventListener('submit', submitUserCreate);

  dom.catalogRefresh.addEventListener('click', loadAdminCatalog);
  dom.catalogForm.addEventListener('submit', submitCatalog);
  dom.catalogReset.addEventListener('click', resetCatalogForm);

  dom.vpnRefresh.addEventListener('click', loadAdminVPN);
  dom.vpnRevokeAll.addEventListener('click', revokeAllPeers);

  dom.channelsRefresh.addEventListener('click', loadAdminChannels);
  dom.channelCreateForm.addEventListener('submit', submitChannelCreate);

  // ---------------------------------------------------------------------------
  // Boot
  // ---------------------------------------------------------------------------

  initTooltips();

  async function boot() {
    state.token = '';
    try {
      state.token = sessionStorage.getItem(TOKEN_KEY) || '';
    } catch (err) {
      state.token = '';
    }
    if (!state.token) {
      showLogin('');
      return;
    }
    var res = await api('GET', '/api/v1/me');
    if (!res.ok) {
      if (state.token) {
        // 非 401 的失败（如网络错误）：保留 token 但回到登录页提示。
        var msg = res.status === 0 ? '无法连接服务器，请稍后重试' : '登录已失效，请重新登录';
        if (res.status !== 0) {
          state.token = '';
          clearSessionStorage();
        }
        showLogin(msg);
      }
      return;
    }
    state.user = res.data;
    try {
      sessionStorage.setItem(USER_KEY, JSON.stringify(state.user));
    } catch (err) {
      /* 忽略 */
    }
    await enterApp();
  }

  boot();
})();
