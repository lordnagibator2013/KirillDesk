(function () {
  'use strict';

  const state = {
    status: null,
    files: [],
    notes: [],
    filter: 'all',
    search: '',
    selectedIp: '',
    sse: null,
    toastTimer: null,
  };

  const $ = (id) => document.getElementById(id);

  // --- Utilities ---
  function getClientId() {
    let cid = localStorage.getItem('kd_client_id');
    if (!cid) {
      cid = 'c_' + Math.random().toString(36).slice(2, 10) + Date.now().toString(36);
      localStorage.setItem('kd_client_id', cid);
    }
    return cid;
  }

  function detectDeviceLabel() {
    const custom = (localStorage.getItem('kd_device_name') || '').trim();
    if (custom) return custom;
    const ua = navigator.userAgent || '';
    if (/iPhone/i.test(ua)) return 'iPhone';
    if (/iPad/i.test(ua)) return 'iPad';
    if (/Android/i.test(ua)) return 'Android';
    if (/Windows/i.test(ua)) return 'ПК (Windows)';
    if (/Mac/i.test(ua)) return 'Mac';
    return 'Устройство';
  }

  function updateMyDeviceBadge() {
    const el = $('myDeviceNameLabel');
    if (el) el.textContent = detectDeviceLabel();
  }

  function formatBytes(bytes) {
    if (!Number.isFinite(bytes) || bytes < 0) return '0 Б';
    if (bytes < 1024) return bytes + ' Б';
    const units = ['КБ', 'МБ', 'ГБ', 'ТБ'];
    let v = bytes / 1024;
    let i = 0;
    while (v >= 1024 && i < units.length - 1) {
      v /= 1024;
      i++;
    }
    return v.toFixed(v >= 100 ? 0 : 1) + ' ' + units[i];
  }

  function formatRelTime(ts) {
    const diff = Math.max(0, Math.floor(Date.now() / 1000 - ts));
    if (diff < 15) return 'только что';
    if (diff < 60) return diff + ' сек назад';
    if (diff < 3600) return Math.floor(diff / 60) + ' мин назад';
    if (diff < 86400) return Math.floor(diff / 3600) + ' ч назад';
    const d = new Date(ts * 1000);
    return d.toLocaleDateString('ru-RU', { day: '2-digit', month: '2-digit' });
  }

  function showToast(msg) {
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(state.toastTimer);
    state.toastTimer = setTimeout(() => el.classList.add('hidden'), 2400);
  }

  async function copyText(text) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        showToast('Скопировано!');
        return true;
      }
    } catch (_) {}
    // Fallback для локального HTTP (192.168.x.x) на телефонах
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.focus();
    ta.select();
    let ok = false;
    try {
      ok = document.execCommand('copy');
    } catch (_) {}
    document.body.removeChild(ta);
    showToast(ok ? 'Скопировано!' : 'Не удалось скопировать');
    return ok;
  }

  async function api(url, opts = {}) {
    const res = await fetch(url, {
      headers: { 'Content-Type': 'application/json', ...(opts.headers || {}) },
      ...opts,
    });
    if (res.status === 401) {
      showAuthScreen();
      throw new Error('Требуется авторизация');
    }
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || 'Ошибка запроса (' + res.status + ')');
    return data;
  }

  // --- Theme ---
  function initTheme() {
    const saved = localStorage.getItem('kd_theme') || 'dark';
    applyTheme(saved);
    $('btnTheme').addEventListener('click', () => {
      const next = document.documentElement.dataset.theme === 'light' ? 'dark' : 'light';
      localStorage.setItem('kd_theme', next);
      applyTheme(next);
    });
  }

  const SVG = {
    sun: '<svg class="ic" viewBox="0 0 24 24"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg>',
    moon: '<svg class="ic" viewBox="0 0 24 24"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg>',
    monitor: '<svg class="ic" viewBox="0 0 24 24"><rect x="2" y="3" width="20" height="14" rx="2"/><line x1="8" y1="21" x2="16" y2="21"/><line x1="12" y1="17" x2="12" y2="21"/></svg>',
    phone: '<svg class="ic" viewBox="0 0 24 24"><rect x="5" y="2" width="14" height="20" rx="2"/><line x1="12" y1="18" x2="12.01" y2="18"/></svg>',
    pin: '<svg class="ic ic-sm ic-pin" viewBox="0 0 24 24"><path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/></svg>',
    video: '<svg class="ic-lg" viewBox="0 0 24 24"><rect x="2" y="5" width="15" height="14" rx="2"/><polygon points="23 7 17 12 23 17 23 7"/></svg>',
    audio: '<svg class="ic-lg" viewBox="0 0 24 24"><path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/></svg>',
    pdf: '<svg class="ic-lg" viewBox="0 0 24 24"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="8" y1="13" x2="16" y2="13"/><line x1="8" y1="17" x2="13" y2="17"/></svg>',
    archive: '<svg class="ic-lg" viewBox="0 0 24 24"><rect x="2" y="4" width="20" height="5" rx="1"/><path d="M4 9v10a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9"/><path d="M10 13h4"/></svg>',
    text: '<svg class="ic-lg" viewBox="0 0 24 24"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="8" y1="13" x2="16" y2="13"/><line x1="8" y1="17" x2="16" y2="17"/></svg>',
    file: '<svg class="ic-lg" viewBox="0 0 24 24"><path d="M13 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z"/><polyline points="13 2 13 9 20 9"/></svg>',
  };

  function applyTheme(theme) {
    document.documentElement.dataset.theme = theme;
    $('btnTheme').innerHTML = theme === 'light' ? SVG.moon : SVG.sun;
  }

  // --- Auth ---
  function showAuthScreen() {
    $('appShell').classList.add('hidden');
    $('stoppedScreen').classList.add('hidden');
    $('authScreen').classList.remove('hidden');
    setTimeout(() => $('authInput').focus(), 50);
  }

  function showStoppedScreen(customMsg) {
    if (state.sse) {
      state.sse.close();
      state.sse = null;
    }
    $('appShell').classList.add('hidden');
    $('authScreen').classList.add('hidden');
    if (customMsg) $('stoppedHint').textContent = customMsg;
    $('stoppedScreen').classList.remove('hidden');
  }

  $('btnRetryConnect').addEventListener('click', () => {
    $('stoppedScreen').classList.add('hidden');
    bootstrap();
  });

  $('authForm').addEventListener('submit', async (e) => {
    e.preventDefault();
    const err = $('authError');
    err.classList.add('hidden');
    try {
      await api('/api/auth', {
        method: 'POST',
        body: JSON.stringify({ token: $('authInput').value.trim() }),
      });
      $('authInput').value = '';
      await bootstrap();
    } catch (ex) {
      err.textContent = ex.message;
      err.classList.remove('hidden');
    }
  });

  // --- PC QR & Settings ---
  function updateQrDisplay() {
    const s = state.status;
    if (!s || !s.is_localhost) return;
    const ip = state.selectedIp || (s.ips && s.ips[0]) || '127.0.0.1';
    const pairUrl = s.auth_enabled && s.token
      ? `http://${ip}:${s.port}/?t=${encodeURIComponent(s.token)}`
      : `http://${ip}:${s.port}/`;
    $('pairUrlText').textContent = pairUrl;
    $('qrImage').src = `/api/qr.svg?ip=${encodeURIComponent(ip)}&_=${Date.now()}`;
    $('tokenValue').textContent = s.token || '';
    $('tokenRow').classList.toggle('hidden', !s.auth_enabled);
    $('authToggle').checked = !!s.auth_enabled;
    $('inboxPathText').textContent = s.inbox_dir || '';
  }

  function setupPcPanel() {
    const s = state.status;
    const isLocal = !!(s && s.is_localhost);
    const layout = document.querySelector('.layout');
    // Панель с QR-кодом по умолчанию свернута — открывается кнопкой «QR-код» в шапке
    $('pcPanel').classList.add('hidden');
    $('btnOpenInboxTop').classList.toggle('hidden', !isLocal);
    $('btnQrToggle').classList.toggle('hidden', !isLocal);
    $('btnStopHostTop').classList.toggle('hidden', !isLocal);
    layout.classList.remove('has-sidebar');

    if (!isLocal) return;

    const sel = $('ipSelect');
    sel.innerHTML = '';
    (s.ips || []).forEach((ip) => {
      const opt = document.createElement('option');
      opt.value = ip;
      opt.textContent = ip;
      sel.appendChild(opt);
    });
    state.selectedIp = (s.ips && s.ips[0]) || '127.0.0.1';
    sel.value = state.selectedIp;
    updateQrDisplay();
  }

  $('ipSelect').addEventListener('change', (e) => {
    state.selectedIp = e.target.value;
    updateQrDisplay();
  });

  $('btnCopyPairUrl').addEventListener('click', () => copyText($('pairUrlText').textContent));

  $('btnQrToggle').addEventListener('click', () => {
    const panel = $('pcPanel');
    panel.classList.toggle('hidden');
    document.querySelector('.layout').classList.toggle('has-sidebar', !panel.classList.contains('hidden'));
  });

  $('authToggle').addEventListener('change', async (e) => {
    try {
      const res = await api('/api/settings', {
        method: 'POST',
        body: JSON.stringify({ auth_enabled: e.target.checked }),
      });
      state.status.auth_enabled = res.auth_enabled;
      state.status.token = res.token;
      updateQrDisplay();
      showToast(res.auth_enabled ? 'Код доступа включён' : 'Свободный доступ в домашней Wi-Fi');
    } catch (ex) {
      showToast(ex.message);
    }
  });

  $('btnRegenToken').addEventListener('click', async () => {
    try {
      const res = await api('/api/settings', {
        method: 'POST',
        body: JSON.stringify({ regenerate_token: true }),
      });
      state.status.token = res.token;
      updateQrDisplay();
      showToast('Новый код создан: ' + res.token);
    } catch (ex) {
      showToast(ex.message);
    }
  });

  async function openInboxOnPc() {
    try {
      await api('/api/modules/pc_tools/open_inbox', { method: 'POST', body: '{}' });
      showToast('Папка inbox открыта');
    } catch (ex) {
      showToast(ex.message);
    }
  }
  $('btnOpenInboxTop').addEventListener('click', openInboxOnPc);
  $('btnOpenInboxSide').addEventListener('click', openInboxOnPc);

  $('btnDeviceName').addEventListener('click', () => {
    const current = detectDeviceLabel();
    const next = prompt('Как назвать это устройство? (будет видно в списке подключений)', current);
    if (next === null) return;
    const trimmed = next.trim().slice(0, 32);
    if (trimmed) {
      localStorage.setItem('kd_device_name', trimmed);
    } else {
      localStorage.removeItem('kd_device_name');
    }
    updateMyDeviceBadge();
    connectEvents();
    showToast('Имя устройства обновлено: ' + detectDeviceLabel());
  });

  function renderConnectedDevices(clients) {
    const list = $('devicesList');
    const pill = $('clientsPill');
    const qrLabel = $('qrToggleLabel');
    const items = Array.isArray(clients) ? clients : [];
    const count = items.length || 1;
    if (pill) pill.textContent = count + ' онлайн';
    if (qrLabel) qrLabel.textContent = `QR-код (${count})`;
    if (!list) return;
    list.innerHTML = '';
    items.forEach((c) => {
      const li = document.createElement('li');
      li.className = 'device-row' + (c.is_localhost ? '' : ' remote');
      const icon = c.is_localhost ? SVG.monitor : SVG.phone;
      const label = c.device || 'Устройство';
      const sub = `${c.browser || 'Браузер'} • ${c.ip || ''}`;
      li.innerHTML = `
        <span class="device-icon">${icon}</span>
        <div class="device-info">
          <div class="device-name">${escapeHtml(label)}</div>
          <div class="device-sub">${escapeHtml(sub)}</div>
        </div>
        <span class="live-dot online"></span>
      `;
      list.appendChild(li);
    });
  }

  $('btnKickClients').addEventListener('click', async () => {
    if (!confirm('Отключить все внешние сессии и сменить код доступа? Телефону нужно будет заново отсканировать QR-код.')) return;
    try {
      const res = await api('/api/clients/kick', { method: 'POST', body: '{}' });
      state.status.token = res.token;
      state.status.auth_enabled = res.auth_enabled;
      updateQrDisplay();
      renderConnectedDevices(res.connected_devices);
      showToast(`Сессии сброшены, новый код: ${res.token}`);
    } catch (ex) {
      showToast(ex.message);
    }
  });

  async function stopHostFromUi() {
    if (!confirm('Остановить локальный хост KirillDesk? Чтобы запустить снова, нажми ярлык KirillDesk на рабочем столе.')) return;
    try {
      await api('/api/modules/pc_tools/stop_server', { method: 'POST', body: '{}' });
    } catch (_) {}
    showStoppedScreen('Локальный сервер остановлен. Чтобы снова начать хостить, нажми ярлык KirillDesk на рабочем столе.');
  }
  $('btnStopHostTop').addEventListener('click', stopHostFromUi);
  $('btnStopHostSide').addEventListener('click', stopHostFromUi);

  // --- Tabs ---
  document.querySelectorAll('.tab').forEach((btn) => {
    btn.addEventListener('click', () => {
      const target = btn.dataset.tab;
      document.querySelectorAll('.tab').forEach((b) => {
        const active = b.dataset.tab === target;
        b.classList.toggle('active', active);
        b.setAttribute('aria-selected', String(active));
      });
      ['files', 'notes', 'tools'].forEach((id) => {
        $('tab-' + id).classList.toggle('hidden', id !== target);
      });
    });
  });

  // --- Upload Queue (Streaming XHR with speed & progress) ---
  function enqueueFiles(fileList) {
    const files = Array.from(fileList || []);
    if (!files.length) return;
    const queueEl = $('uploadQueue');
    queueEl.classList.remove('hidden');

    files.forEach((file) => uploadSingleFile(file, queueEl));
  }

  function uploadSingleFile(file, queueEl) {
    const row = document.createElement('div');
    row.className = 'upload-item';
    row.innerHTML = `
      <div class="upload-item-head">
        <span class="upload-name"></span>
        <span class="upload-stat">Подготовка…</span>
      </div>
      <div class="progress-track"><div class="progress-bar"></div></div>
    `;
    row.querySelector('.upload-name').textContent = file.name;
    const statEl = row.querySelector('.upload-stat');
    const barEl = row.querySelector('.progress-bar');
    queueEl.prepend(row);

    const xhr = new XMLHttpRequest();
    const startedAt = Date.now();
    xhr.open('POST', '/api/files/upload');
    xhr.setRequestHeader('X-Filename', encodeURIComponent(file.name));
    xhr.setRequestHeader('X-Device', encodeURIComponent(detectDeviceLabel()));
    xhr.setRequestHeader('Content-Type', 'application/octet-stream');

    xhr.upload.onprogress = (ev) => {
      if (!ev.lengthComputable) return;
      const pct = Math.min(100, Math.round((ev.loaded / ev.total) * 100));
      const elapsed = Math.max(0.1, (Date.now() - startedAt) / 1000);
      const speed = ev.loaded / elapsed;
      barEl.style.width = pct + '%';
      statEl.textContent = `${pct}% • ${formatBytes(speed)}/с`;
    };

    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        barEl.style.width = '100%';
        barEl.classList.add('done');
        statEl.textContent = 'Готово (' + formatBytes(file.size) + ')';
        loadFiles();
        setTimeout(() => {
          row.remove();
          if (!queueEl.children.length) queueEl.classList.add('hidden');
        }, 2200);
      } else {
        barEl.classList.add('error');
        statEl.textContent = 'Ошибка (' + xhr.status + ')';
      }
    };

    xhr.onerror = () => {
      barEl.classList.add('error');
      statEl.textContent = 'Сбой сети';
    };

    xhr.send(file);
  }

  $('btnPickFiles').addEventListener('click', () => $('fileInput').click());
  $('fileInput').addEventListener('change', (e) => {
    enqueueFiles(e.target.files);
    e.target.value = '';
  });

  // Global Drag & Drop
  let dragDepth = 0;
  window.addEventListener('dragenter', (e) => {
    if (!e.dataTransfer || !Array.from(e.dataTransfer.types).includes('Files')) return;
    e.preventDefault();
    dragDepth++;
    $('dragOverlay').classList.remove('hidden');
  });
  window.addEventListener('dragover', (e) => {
    if (!e.dataTransfer || !Array.from(e.dataTransfer.types).includes('Files')) return;
    e.preventDefault();
  });
  window.addEventListener('dragleave', () => {
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth === 0) $('dragOverlay').classList.add('hidden');
  });
  window.addEventListener('drop', (e) => {
    e.preventDefault();
    dragDepth = 0;
    $('dragOverlay').classList.add('hidden');
    if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) {
      enqueueFiles(e.dataTransfer.files);
    }
  });

  // --- Files List & Preview ---
  async function loadFiles() {
    try {
      const data = await api('/api/files');
      state.files = data.files || [];
      renderFiles();
    } catch (_) {}
  }

  function fileIconSvg(kind) {
    return SVG[kind] || SVG.file;
  }

  function renderFiles() {
    $('filesCount').textContent = String(state.files.length);
    const grid = $('filesGrid');
    const empty = $('filesEmpty');
    const q = state.search.trim().toLowerCase();

    const filtered = state.files.filter((f) => {
      if (state.filter === 'image' && f.kind !== 'image') return false;
      if (state.filter === 'video' && f.kind !== 'video') return false;
      if (state.filter === 'other' && (f.kind === 'image' || f.kind === 'video')) return false;
      if (q && !f.name.toLowerCase().includes(q)) return false;
      return true;
    });

    grid.innerHTML = '';
    empty.classList.toggle('hidden', filtered.length > 0);

    const isLocal = !!(state.status && state.status.is_localhost);

    filtered.forEach((f) => {
      const enc = encodeURIComponent(f.name);
      const rawUrl = `/api/files/${enc}`;
      const dlUrl = `${rawUrl}?download=1`;
      const ext = f.name.includes('.') ? f.name.split('.').pop().slice(0, 6) : '';

      const card = document.createElement('article');
      card.className = 'file-card';

      const thumb = document.createElement('div');
      thumb.className = 'file-thumb';
      if (f.kind === 'image') {
        const img = document.createElement('img');
        img.src = rawUrl;
        img.alt = f.name;
        img.loading = 'lazy';
        thumb.appendChild(img);
      } else {
        const ic = document.createElement('div');
        ic.className = 'file-icon-big';
        ic.innerHTML = fileIconSvg(f.kind);
        thumb.appendChild(ic);
      }
      if (ext) {
        const badge = document.createElement('span');
        badge.className = 'file-ext';
        badge.textContent = ext;
        thumb.appendChild(badge);
      }
      thumb.addEventListener('click', () => openPreview(f, rawUrl, dlUrl));

      const body = document.createElement('div');
      body.className = 'file-body';

      const nameEl = document.createElement('div');
      nameEl.className = 'file-name';
      nameEl.textContent = f.name;
      nameEl.title = f.name;

      const meta = document.createElement('div');
      meta.className = 'file-meta';
      meta.innerHTML = `<span>${formatBytes(f.size)} • ${escapeHtml(f.sender || '')}</span><span>${formatRelTime(f.mtime)}</span>`;

      const actions = document.createElement('div');
      actions.className = 'file-actions';

      const dlBtn = document.createElement('a');
      dlBtn.className = 'btn btn-primary btn-xs';
      dlBtn.href = dlUrl;
      dlBtn.download = f.name;
      dlBtn.textContent = 'Скачать';
      actions.appendChild(dlBtn);

      if (isLocal) {
        const openBtn = document.createElement('button');
        openBtn.type = 'button';
        openBtn.className = 'btn btn-secondary btn-xs';
        openBtn.textContent = 'Открыть';
        openBtn.addEventListener('click', async () => {
          try {
            await api(`/api/files/${enc}/open`, { method: 'POST', body: '{}' });
          } catch (ex) {
            showToast(ex.message);
          }
        });
        actions.appendChild(openBtn);
      }

      const delBtn = document.createElement('button');
      delBtn.type = 'button';
      delBtn.className = 'btn btn-danger btn-xs';
      delBtn.textContent = '✕';
      delBtn.title = 'Удалить файл';
      delBtn.style.flex = '0 0 auto';
      delBtn.addEventListener('click', async () => {
        if (!confirm(`Удалить файл «${f.name}»?`)) return;
        try {
          await api(`/api/files/${enc}`, { method: 'DELETE' });
          showToast('Файл удалён');
          loadFiles();
        } catch (ex) {
          showToast(ex.message);
        }
      });
      actions.appendChild(delBtn);

      body.appendChild(nameEl);
      body.appendChild(meta);
      body.appendChild(actions);
      card.appendChild(thumb);
      card.appendChild(body);
      grid.appendChild(card);
    });
  }

  function openPreview(f, rawUrl, dlUrl) {
    if (!['image', 'video', 'audio'].includes(f.kind)) {
      window.open(rawUrl, '_blank');
      return;
    }
    $('previewTitle').textContent = f.name;
    $('previewDownload').href = dlUrl;
    $('previewDownload').download = f.name;
    const body = $('previewBody');
    body.innerHTML = '';
    if (f.kind === 'image') {
      const img = document.createElement('img');
      img.src = rawUrl;
      body.appendChild(img);
    } else if (f.kind === 'video') {
      const v = document.createElement('video');
      v.src = rawUrl;
      v.controls = true;
      v.playsInline = true;
      body.appendChild(v);
    } else if (f.kind === 'audio') {
      const a = document.createElement('audio');
      a.src = rawUrl;
      a.controls = true;
      body.appendChild(a);
    }
    $('previewModal').classList.remove('hidden');
  }

  function closePreview() {
    $('previewBody').innerHTML = '';
    $('previewModal').classList.add('hidden');
  }
  $('previewClose').addEventListener('click', closePreview);
  $('previewBackdrop').addEventListener('click', closePreview);
  window.addEventListener('keydown', (e) => { if (e.key === 'Escape') closePreview(); });

  $('fileFilters').addEventListener('click', (e) => {
    const btn = e.target.closest('button[data-filter]');
    if (!btn) return;
    state.filter = btn.dataset.filter;
    $('fileFilters').querySelectorAll('.filter-pill').forEach((b) => {
      b.classList.toggle('active', b.dataset.filter === state.filter);
    });
    renderFiles();
  });
  $('fileSearch').addEventListener('input', (e) => {
    state.search = e.target.value;
    renderFiles();
  });
  $('btnRefreshFiles').addEventListener('click', () => {
    loadFiles();
    showToast('Список обновлён');
  });

  // --- Notes / Shared Clipboard ---
  function escapeHtml(str) {
    return str.replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  }

  function linkify(text) {
    const escaped = escapeHtml(text);
    return escaped.replace(/(https?:\/\/[^\s<]+)/g, '<a href="$1" target="_blank" rel="noopener noreferrer">$1</a>');
  }

  async function loadNotes() {
    try {
      const data = await api('/api/notes');
      state.notes = data.notes || [];
      renderNotes();
    } catch (_) {}
  }

  function renderNotes() {
    $('notesCount').textContent = String(state.notes.length);
    const list = $('notesList');
    const empty = $('notesEmpty');
    list.innerHTML = '';
    empty.classList.toggle('hidden', state.notes.length > 0);

    state.notes.forEach((n) => {
      const card = document.createElement('article');
      card.className = 'note-card' + (n.pinned ? ' pinned' : '');

      const txt = document.createElement('div');
      txt.className = 'note-text';
      txt.innerHTML = linkify(n.text);

      const foot = document.createElement('div');
      foot.className = 'note-foot';

      const meta = document.createElement('span');
      meta.className = 'muted';
      meta.innerHTML = `${n.pinned ? SVG.pin : ''}${escapeHtml(n.sender || 'Устройство')} • ${escapeHtml(formatRelTime(n.created_at))}`;

      const acts = document.createElement('div');
      acts.className = 'note-actions';

      const copyBtn = document.createElement('button');
      copyBtn.type = 'button';
      copyBtn.className = 'btn btn-secondary btn-xs';
      copyBtn.textContent = 'Копировать';
      copyBtn.addEventListener('click', () => copyText(n.text));

      const isLocal = !!(state.status && state.status.is_localhost);
      const pcClipBtn = !isLocal ? document.createElement('button') : null;
      if (pcClipBtn) {
        pcClipBtn.type = 'button';
        pcClipBtn.className = 'btn btn-ghost btn-xs';
        pcClipBtn.textContent = 'Скопировать на ПК';
        pcClipBtn.addEventListener('click', async () => {
          try {
            const r = await api('/api/modules/pc_tools/pc_clipboard_set', {
              method: 'POST',
              body: JSON.stringify({ text: n.text }),
            });
            showToast(r.message || 'Скопировано на ПК');
          } catch (ex) {
            showToast(ex.message);
          }
        });
      }

      const pinBtn = document.createElement('button');
      pinBtn.type = 'button';
      pinBtn.className = 'btn btn-ghost btn-xs';
      pinBtn.textContent = n.pinned ? 'Открепить' : 'Закрепить';
      pinBtn.addEventListener('click', async () => {
        try {
          await api(`/api/notes/${encodeURIComponent(n.id)}/pin`, { method: 'POST', body: '{}' });
          loadNotes();
        } catch (ex) {
          showToast(ex.message);
        }
      });

      const delBtn = document.createElement('button');
      delBtn.type = 'button';
      delBtn.className = 'btn btn-danger btn-xs';
      delBtn.textContent = '✕';
      delBtn.addEventListener('click', async () => {
        try {
          await api(`/api/notes/${encodeURIComponent(n.id)}`, { method: 'DELETE' });
          loadNotes();
        } catch (ex) {
          showToast(ex.message);
        }
      });

      if (pcClipBtn) {
        acts.append(copyBtn, pcClipBtn, pinBtn, delBtn);
      } else {
        acts.append(copyBtn, pinBtn, delBtn);
      }
      foot.append(meta, acts);
      card.append(txt, foot);
      list.appendChild(card);
    });
  }

  $('noteForm').addEventListener('submit', async (e) => {
    e.preventDefault();
    const input = $('noteInput');
    const text = input.value.trim();
    if (!text) return;
    try {
      await api('/api/notes', {
        method: 'POST',
        body: JSON.stringify({ text, sender: detectDeviceLabel() }),
      });
      input.value = '';
      loadNotes();
      showToast('Отправлено');
    } catch (ex) {
      showToast(ex.message);
    }
  });

  $('noteInput').addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
      $('noteForm').requestSubmit();
    }
  });

  $('btnSendToPcClip').addEventListener('click', async () => {
    const text = $('noteInput').value.trim();
    if (!text) {
      showToast('Сначала введи текст');
      return;
    }
    try {
      const res = await api('/api/modules/pc_tools/pc_clipboard_set', {
        method: 'POST',
        body: JSON.stringify({ text }),
      });
      showToast(res.message || 'Готово');
    } catch (ex) {
      showToast(ex.message);
    }
  });

  $('btnPullPcClip').addEventListener('click', async () => {
    try {
      const res = await api('/api/modules/pc_tools/pc_clipboard_get', {
        method: 'POST',
        body: '{}',
      });
      if (res.text) {
        $('noteInput').value = res.text;
        showToast('Текст из буфера ПК вставлен');
      } else {
        showToast(res.message || 'Буфер ПК пуст');
      }
    } catch (ex) {
      showToast(ex.message);
    }
  });

  // --- Modules ---
  function renderModules() {
    const grid = $('modulesGrid');
    grid.innerHTML = '';
    const mods = (state.status && state.status.modules) || [];
    mods.forEach((mod) => {
      const card = document.createElement('div');
      card.className = 'card module-card';

      const head = document.createElement('div');
      head.innerHTML = `<h3>${escapeHtml(mod.name)}</h3><div class="muted">${escapeHtml(mod.description)}</div>`;

      const actionsWrap = document.createElement('div');
      actionsWrap.className = 'module-actions';

      const resBox = document.createElement('div');
      resBox.className = 'module-result hidden';

      mod.actions.forEach((act) => {
        if (act.id === 'pc_clipboard_set') return; // уже есть в Буфере
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'btn btn-secondary module-action-btn';
        btn.innerHTML = `<span>${escapeHtml(act.label)}</span><span class="muted">→</span>`;
        btn.title = act.description;
        btn.addEventListener('click', async () => {
          try {
            const res = await api(`/api/modules/${encodeURIComponent(mod.id)}/${encodeURIComponent(act.id)}`, {
              method: 'POST',
              body: '{}',
            });
            resBox.textContent = res.text || res.message || JSON.stringify(res);
            resBox.classList.remove('hidden');
            if (res.message) showToast(res.message);
          } catch (ex) {
            showToast(ex.message);
          }
        });
        actionsWrap.appendChild(btn);
      });

      card.append(head, actionsWrap, resBox);
      grid.appendChild(card);
    });
  }

  // --- SSE Live Sync ---
  function connectEvents() {
    if (state.sse) {
      state.sse.close();
      state.sse = null;
    }
    const qs = new URLSearchParams({
      cid: getClientId(),
      device: detectDeviceLabel(),
    });
    const es = new EventSource('/api/events?' + qs.toString());
    state.sse = es;

    es.addEventListener('connected', (e) => {
      $('liveDot').classList.add('online');
      $('statusText').textContent = state.status.device_name + ' • Онлайн';
      try {
        const d = JSON.parse(e.data);
        if (d.clients) renderConnectedDevices(d.clients);
      } catch (_) {}
    });

    es.addEventListener('clients', (e) => {
      try {
        const d = JSON.parse(e.data);
        if (d.clients) {
          renderConnectedDevices(d.clients);
        } else {
          $('clientsPill').textContent = (d.count || 1) + ' онлайн';
        }
      } catch (_) {}
    });

    es.addEventListener('kicked', (e) => {
      es.close();
      state.sse = null;
      showToast('Доступ был сброшен с ПК — введи новый код');
      showAuthScreen();
    });

    es.addEventListener('host_stopped', () => {
      showStoppedScreen('Хост KirillDesk был остановлен с ПК.');
    });

    es.addEventListener('file_added', (e) => {
      loadFiles();
      try {
        const d = JSON.parse(e.data);
        if (d.file && d.file.name) showToast('Новый файл: ' + d.file.name);
      } catch (_) {}
    });

    es.addEventListener('file_deleted', () => loadFiles());
    es.addEventListener('note_added', () => {
      loadNotes();
      showToast('Новая запись в буфере');
    });
    es.addEventListener('notes_changed', () => loadNotes());

    es.onerror = () => {
      $('liveDot').classList.remove('online');
      $('statusText').textContent = 'Переподключение…';
    };
  }

  window.addEventListener('beforeunload', () => {
    if (state.sse) {
      state.sse.close();
      state.sse = null;
    }
  });

  // --- Bootstrap ---
  async function bootstrap() {
    try {
      const res = await fetch('/api/status');
      const status = await res.json();
      state.status = status;

      if (!status.authenticated) {
        showAuthScreen();
        return;
      }

      $('authScreen').classList.add('hidden');
      $('appShell').classList.remove('hidden');
      updateMyDeviceBadge();
      setupPcPanel();
      if (status.connected_devices) renderConnectedDevices(status.connected_devices);
      renderModules();
      await Promise.all([loadFiles(), loadNotes()]);
      connectEvents();
    } catch (ex) {
      $('statusText').textContent = 'Нет связи с сервером';
    }
  }

  initTheme();
  bootstrap();
})();
