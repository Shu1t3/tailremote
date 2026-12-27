import {Book, local} from './book.js';

const $ = id => document.getElementById(id);
const esc = value => String(value).replaceAll('&', '&amp;').replaceAll('<', '&lt;')
  .replaceAll('>', '&gt;').replaceAll('"', '&quot;').replaceAll("'", '&#39;');
const glyphs = {
  devices: 'M2 3h16v13H2zM8 16v4m-4 0h8M14 9h8v13h-8zM17 19h2',
  computer: 'M4 4h16q2 0 2 2v10q0 2-2 2H4q-2 0-2-2V6q0-2 2-2M12 18v3M8 21h8',
  star: 'm12 2 3.1 6.4 7 1-5.1 5 1.2 7-6.2-3.3-6.2 3.3 1.2-7-5.1-5 7-1Z',
  recent: 'M3 11a9 9 0 1 1 2 7M3 5v6h6M12 7v5l3 2',
  folder: 'M2 7V5q0-1 2-1h5l3 3h8q2 0 2 2v9q0 2-2 2H4q-2 0-2-2V7Zm0 3h20',
  plus: 'M5 12h14M12 5v14', close: 'M6 6l12 12M6 18 18 6',
  arrow: 'M5 12h14m-6-6 6 6-6 6', next: 'm9 6 6 6-6 6',
  edit: 'm4 16 13-13 4 4-13 13-5 1Zm10-10 4 4',
  trash: 'M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0ZM16 16l5 5',
  menu: 'M3 6h18M3 12h18M3 18h18',
  logout: 'M10 3H4v18h6M9 12h12m-5-5 5 5-5 5',
  grid: 'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
  list: 'M3 5h2m4 0h12M3 12h2m4 0h12M3 19h2m4 0h12',
  refresh: 'M20 10A8.3 8.3 0 0 0 5 7l-2 3m0-6v6h6m-5 4a8.3 8.3 0 0 0 15 3l2-3m0 6v-6h-6',
  eye: 'M2 12Q12 -3 22 12Q12 27 2 12ZM15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
  eyeOff: 'M3 3l18 18M2 12l4-5m3-2q7-3 13 7l-4 5m-3 2q-7 3-13-7'
};
const icon = name => '<svg aria-hidden="true" viewBox="0 0 24 24"><path d="' + glyphs[name] + '"/></svg>';
const sections = {all: ['Все компьютеры', 'computer'], favorites: ['Избранное', 'star'], recent: ['Недавние', 'recent'], devices: ['Устройства', 'devices']};
const modal = $('dialog');
let section = 'all', layout = local.read('layout', 'grid'), notice;
const folded = new Set();
const book = new Book(render, signedOut);
const platform = d => ({macos:'macOS',windows:'Windows',linux:'Linux'})[d?.platform] || d?.platform || '';
const address = e => e.publicId ? 'ID ' + e.publicId.replace(/(....)(....)(....)/, '$1 $2 $3') :
  (e.host.includes(':') ? '[' + e.host + ']' : e.host) + ':' + e.port;
const target = e => e.publicId ? address(e) : e.scheme + '://' + address(e);
const byName = (a,b) => a.name.localeCompare(b.name, 'ru', {numeric:true});
const currentFolder = () => book.folders.get(section);
const busyMessage = 'Сервер недоступен. Повторите попытку.';
function toast(message) {
  clearTimeout(notice);
  $('toast').textContent = message;
  $('toast').hidden = false;
  notice = setTimeout(() => $('toast').hidden = true, 3200);
}
function signedOut(message) {
  $('byId').hidden = true;
  clearTimeout(expiry);
  $('approval').hidden = true;
  $('devicePin').value = '';
  modal.close();
  $('shell').hidden = true;
  $('login').hidden = false;
  $('auth').reset();
  $('secret').value = '';
  $('secret').type = 'password';
  revealButton();
  $('auth').querySelector('.error').textContent = message;
  $('offline').hidden = true;
  $('query').value = '';
  $('shell').classList.remove('drawer');
  $('results').replaceChildren();
  $('tree').replaceChildren();
  modal.replaceChildren();
  $('path').replaceChildren();
  $('title').textContent = '';
  section = 'all';
  $('secret').focus();
}

function ancestors(id) {
  const path = [];
  const seen = new Set();
  while (id && book.folders.has(id) && !seen.has(id)) {
    seen.add(id);
    const folder = book.folders.get(id);
    path.unshift(folder);
    id = folder.parentId;
  }
  return path;
}

function treeMarkup() {
  const children = new Map();
  for (const f of [...book.folders.values()].sort(byName)) {
    if (!children.has(f.parentId)) children.set(f.parentId, []);
    children.get(f.parentId).push(f);
  }
  const draw = id => (children.get(id) || []).map(f => {
    const closed = folded.has(f.id);
    return '<div class="branch"><div class="folderRow ' + (section === f.id ? 'active' : '') + '">' +
      (children.has(f.id) ? '<button class="twist" data-fold="' + f.id + '" aria-expanded="' + !closed +
        '" aria-label="Подпапки">' + icon('next') + '</button>' : '<span class="indent"></span>') +
      '<button class="nav" data-section="' + f.id + '">' + icon('folder') + '<span>' + esc(f.name) + '</span></button>' +
      '<button class="icon editFolder" data-edit="' + f.id + '" aria-label="Изменить папку ' + esc(f.name) + '">' + icon('edit') + '</button>' +
      '</div>' + (closed ? '' : draw(f.id)) + '</div>';
  }).join('');
  return draw('') || '<p class="hint">Папок пока нет</p>';
}

function select(id) {
  if (book.cursor === null) return;
  section = id;
  for (const f of ancestors(id)) folded.delete(f.id);
  $('query').value = '';
  $('shell').classList.remove('drawer');
  render();
}

function render() {
  if (book.cursor === null) return;
  $('login').hidden = true;
  $('shell').hidden = false;
  $('invite').hidden = !book.online || !book.serverMode?.invitations || !book.serverMode.connectById;
  $('byId').hidden = !book.online || !book.serverMode?.connectById;
  if (!$('byId').hidden && /^#(?:probe|connect)=[0-9]{12}$/.test(location.hash)) {
    location.replace('/viewer/' + location.hash);
  }
  for (const button of modal.querySelectorAll('form button.primary, #edit, #remove')) {
    if (!book.online) button.disabled = true;
    else if (button.dataset.offline) button.disabled = false;
    button.dataset.offline = book.online ? '' : 'yes';
  }
  if (!sections[section] && !currentFolder()) section = 'all';
  const recent = local.read('recent', []).filter(id => book.entries.has(id));
  const favorites = new Set(local.read('favorites', []).filter(id => book.entries.has(id)));
  const counts = {devices:book.devices.size, all:book.entries.size, recent:recent.length, favorites:favorites.size};
  $('sections').innerHTML = Object.entries(sections).map(([id,[label,glyph]]) =>
    '<button class="nav ' + (id === section ? 'active' : '') + '" data-section="' + id + '">' +
      icon(glyph) + '<span>' + label + '</span><small>' + counts[id] + '</small></button>').join('');
  $('tree').innerHTML = treeMarkup();
  for (const edit of $('tree').querySelectorAll('[data-edit]')) edit.disabled = !book.online;
  $('path').innerHTML = '<button data-section="all">Адресная книга</button>' +
    ancestors(section).map(f => icon('next') + '<button data-section="' + f.id + '">' + esc(f.name) + '</button>').join('');
  $('title').textContent = currentFolder()?.name ?? sections[section][0];
  $('folderEdit').disabled = !book.online;
  $('folderEdit').hidden = !currentFolder();
  $('newFolder').disabled = $('newEntry').disabled = !book.online;
  $('offline').hidden = book.online;
  $('offline').textContent = 'Нет связи · Только чтение. Копия от ' + new Date(book.updated).toLocaleString('ru');
  $('sync').innerHTML = icon('refresh') + (book.online ? 'Синхронизировано' : 'Повторить');
  for (const id of ['grid','list']) $(id).setAttribute('aria-pressed', id === layout);
  const query = $('query').value.trim().toLocaleLowerCase();
  const registry = section === 'devices';
  $('newEntry').hidden = registry;
  document.querySelector('.switch').hidden = registry;
  refreshDetail();
  if (registry) return renderDevices(query);
  const entries = section === 'recent' ? recent.map(id => book.entries.get(id)) : [...book.entries.values()].sort(byName);
  const visible = entries.filter(e => {
    if (section === 'favorites' && !favorites.has(e.id)) return false;
    if (currentFolder() && !ancestors(e.folderId).some(f => f.id === section)) return false;
    return [e.name, target(e), e.publicId || '', platform(book.devices.get(e.deviceId)), ...e.tags].some(s => s.toLocaleLowerCase().includes(query));
  });
  $('count').textContent = visible.length;
  $('results').className = layout;
  $('results').innerHTML = visible.map(e => {
    const fav = favorites.has(e.id);
    return '<article><button class="info" title="' + esc(target(e)) + '" data-entry="' + e.id + '"><span class="machine">' +
      icon('computer') + '</span><span class="summary"><strong>' + esc(e.name) + '</strong><code>' +
      esc(address(e)) + '</code></span></button><button class="icon star" data-star="' + e.id +
      '" aria-pressed="' + fav + '" aria-label="' + (fav ? 'Убрать из избранного' : 'В избранное') + '">' +
      icon('star') + '</button><div class="labels">' + (e.deviceId ? state(book.devices.get(e.deviceId)) : '') +
      (e.publicId ? '<span>' + esc(platform(book.devices.get(e.deviceId))) + '</span>' : '') + tags(e) + '</div><footer><span>' +
      icon('folder') + esc(book.folders.get(e.folderId)?.name ?? 'Без папки') + '</span>' + connect(e) + '</footer></article>';
  }).join('');
  if (!visible.length) {
    const message = query ? 'Ничего не найдено' : section === 'favorites' ? 'Здесь будут избранные компьютеры' :
      section === 'recent' ? 'Здесь появятся недавние подключения' : currentFolder() ? 'В этой папке пока пусто' : 'Добавьте первый компьютер';
    const hint = query ? 'Попробуйте другое имя, адрес или тег.' : section === 'favorites' ? 'Нажмите звезду на карточке компьютера.' :
      section === 'recent' ? 'Откройте компьютер из адресной книги.' : 'Сохраните имя и сетевой адрес для быстрого подключения.';
    $('results').innerHTML = '<div class="empty"><img src="/devices.svg" width="216" alt=""><h2>' +
      message + '</h2><p>' + hint + '</p></div>';
  }
}

function tags(e) {
  return e.tags.map(tag => '<span>' + esc(tag) + '</span>').join('');
}
function state(device) {
  const badge = (text, tone = '') => '<span class="deviceState ' + tone + '">' + text + '</span>';
  if (!device) return badge('Состояние неизвестно');
  if (device.revoked) return badge('Регистрация отозвана', 'revoked');
  if (device.mode === 'server') {
    if (!book.online) return badge('Состояние неизвестно');
    switch (device.state) {
      case 'online': return badge('В сети', 'online');
      case 'offline': return badge('Не в сети');
      case 'pin_required': return badge('Ожидает назначения PIN', 'waiting');
      case 'control_disabled': return badge('Контроль не включён', 'waiting');
      case 'update_required': return badge('Требуется обновление', 'waiting');
      default: return badge('Состояние неизвестно');
    }
  }
  let status = !book.online ? badge('Состояние неизвестно') :
    device.online ? badge('Есть связь с сервером', 'online') : badge('Нет связи с сервером');
  if (!device.pinSet) status += badge('Ожидает назначения PIN', 'waiting');
  if (device.pendingHost) status += badge('Новый адрес на проверке', 'waiting');
  return status;
}

function seen(d) {
  return d.lastSeen ? new Date(d.lastSeen * 1000).toLocaleString('ru') : 'Нет данных';
}

function renderDevices(query) {
  const devices = [...book.devices.values()].sort(byName).filter(d =>
    [d.name, address(d), d.publicId || '', platform(d), d.id].some(value => value.toLocaleLowerCase().includes(query)));
  $('count').textContent = devices.length;
  $('results').className = 'registry';
  $('results').innerHTML = devices.map(d =>
    '<button class="deviceRow" data-device="' + esc(d.id) + '"><span class="machine">' + icon('devices') +
    '</span><span class="summary"><strong>' + esc(d.name) + '</strong><code>' + esc(address(d)) +
    '</code></span><span class="labels">' + state(d) + '</span><span class="hint">' +
    (d.mode === 'server' ? esc(platform(d)) : 'Последняя связь<br>' + esc(seen(d))) + '</span>' + icon('next') + '</button>'
  ).join('') || '<div class="empty"><h2>' + (query ? 'Ничего не найдено' : 'Нет зарегистрированных устройств') +
    '</h2><p>Регистрация выполняется в приложении TailRemote на компьютере.</p></div>';
}

function deviceInfo(d) {
  if (!d) return '<p>Данные регистрации недоступны.</p>';
  if (d.mode === 'server') {
    return '<div class="labels">' + state(d) + '</div><p>' + esc(platform(d)) + ' · ' + esc(d.version) +
      '</p><p class="hint">Для подключения потребуется PIN компьютера.</p>';
  }
  const id = esc(d.id);
  const commands = [];
  if (d.pendingHost && !d.revoked) commands.push('approve-address ' + id + ' ' + esc(d.pendingHost) + ' ' + esc(d.pendingPort));
  if (d.pinSet && !d.revoked) commands.push('reset-pin ' + id);
  if (!d.revoked) commands.push('revoke ' + id);
  return '<div class="labels">' + state(d) + '</div><p>' + esc(d.platform) + ' · ' + esc(d.version) +
    '<br>Последняя связь с сервером · ' + esc(seen(d)) + '</p>' +
    (d.pendingHost && !d.revoked ? '<p>Запрошен адрес <code>' + esc(d.pendingHost) + ':' + esc(d.pendingPort) + '</code></p>' : '') +
    '<p class="hint">Связь с сервером не гарантирует доступ с этого браузера. Подключение пока проверяет сам компьютер.</p>' +
    '<details><summary>Данные регистрации</summary><code>ID ' + id + '</code>' +
    (commands.length ? '<p>Локальные команды администратора в контейнере сервера</p>' +
      commands.map(command => '<code>/server ' + command + '</code>').join('') : '') + '</details>';
}

function deviceDetail(d) {
  if (d.mode === 'server') {
    const entry = [...book.entries.values()].find(e => e.deviceId === d.id && e.publicId === d.publicId);
    if (entry) return detail(entry);
    show(d.name, '<div class="detail" data-registry="' + esc(d.id) + '"><code>' + esc(address(d)) +
      '</code>' + deviceInfo(d) + '</div>' + connect({deviceId:d.id, publicId:d.publicId}));
    return;
  }
  show(d.name, '<div class="detail" data-registry="' + esc(d.id) + '"><code>https://' + esc(address(d)) + '</code>' +
    deviceInfo(d) + '</div><div class="actions"><button id="linkDevice" class="primary" ' +
    (d.revoked || !book.online ? 'disabled' : '') + '>Добавить в книгу</button></div>');
  $('linkDevice').onclick = () => editor('entries', {
    name:d.name, deviceId:d.id, scheme:'https', host:d.host, port:d.port
  });
}

// Keep status and links current while a card is open. Never replace an active form.
function refreshDetail() {
  if (!modal.open) return;
  const panel = modal.querySelector('.detail');
  if (!panel) return;
  const {registry, linked} = panel.dataset;
  if (!registry && !linked) return;
  const current = registry ? book.devices.get(registry) : book.entries.get(linked);
  if (!current) return modal.close();
  const expanded = panel.querySelector('details')?.open;
  const focused = document.activeElement?.id;
  if (registry) deviceDetail(current);
  else detail(current);
  if (expanded && modal.querySelector('details')) modal.querySelector('details').open = true;
  if (focused) $(focused)?.focus({preventScroll:true});
}

function connect(e) {
  if (e.publicId) {
    const d = book.devices.get(e.deviceId);
    if (!book.online || !book.serverMode?.connectById || d?.mode !== 'server' ||
        d.state !== 'online' || d.revoked || !d.pinSet || d.publicId !== e.publicId || !/^[0-9]{12}$/.test(e.publicId)) return '';
    return '<a data-open="' + esc(e.id || '') + '" href="/viewer/#connect=' + e.publicId +
      '" target="_blank" rel="noopener noreferrer">Подключиться' + icon('arrow') + '</a>';
  }
  if (e.deviceId) {
    if (!book.legacy) return '';
    const d = book.devices.get(e.deviceId);
    if (!book.online || !d?.pinSet || d.revoked || e.host !== d.host || e.port !== d.port || e.scheme !== 'https') return '';
  }
  return '<a data-open="' + e.id + '" href="' + esc(target(e)) + '" target="_blank" rel="noopener noreferrer">Открыть' + icon('arrow') + '</a>';
}
function show(title, content) {
  modal.innerHTML = '<div class="dialogHead"><h2 id="modalTitle">' + esc(title) +
    '</h2><button class="icon" aria-label="Закрыть" data-close>' + icon('close') + '</button></div>' + content;
  modal.showModal();
  modal.querySelector('[autofocus]')?.focus();
}

function detail(e) {
  const path = ancestors(e.folderId).map(f => f.name).join(' / ') || 'Без папки';
  show(e.name, '<div class="detail"' + (e.deviceId ? ' data-linked="' + esc(e.id) + '"' : '') + '><code>' + esc(target(e)) + '</code><p>' + icon('folder') + esc(path) +
    '</p><div class="labels">' + tags(e) + '</div><div class="note">' + esc(e.note) + '</div>' +
    (e.deviceId ? deviceInfo(book.devices.get(e.deviceId)) : '<p class="hint">Ручная закладка. Доступ проверяет сам компьютер.</p>') + '</div>' +
    '<div class="actions"><button id="edit" ' + (!book.online ? 'disabled' : '') + '>Изменить</button>' + connect(e) + '</div>');
  $('edit').onclick = () => editor('entries', e);
}

function options(selected, exclude) {
  const folders = [...book.folders.values()].map(f => ({id:f.id, path:ancestors(f.id)}))
    .filter(f => !f.path.some(p => p.id === exclude))
    .map(f => ({id:f.id,name:f.path.map(p => p.name).join(' / ')})).sort(byName);
  return [{id:'',name:'Без папки'},...folders].map(f =>
    '<option value="' + f.id + '"' + (f.id === selected ? ' selected' : '') + '>' + esc(f.name) + '</option>').join('');
}

function serverError(error) {
  return ({invalid_parent:'Папка недоступна. Выберите другую.', invalid_address:'Укажите DNS-имя или IP без пути, пароля и параметров.',
    invalid_body:'Проверьте поля и длину тегов.', folder_cycle:'Нельзя переместить папку внутрь себя.',
    folder_not_empty:'В папке появились записи. Откройте её заново и выберите перенос.',
    not_found:'Запись уже удалена на другом устройстве.', idempotency_conflict:'Проверьте, не создана ли запись ранее.'
  })[error.message] || busyMessage;
}

function editor(kind, item = {}) {
  const entry = kind === 'entries', id = item.id;
  const title = entry ? (id ? 'Изменить компьютер' : 'Новый компьютер') : (id ? 'Изменить папку' : 'Новая папка');
  const folderKey = entry ? 'folderId' : 'parentId';
  const parent = item[folderKey] ?? currentFolder()?.id ?? '';
  const fields = '<label>Название<input name="name" required autofocus maxlength="100" placeholder="' +
    (entry ? 'Рабочий компьютер' : 'Например, Офис') + '" value="' + esc(item.name ?? '') + '"></label>' +
    (item.publicId ? '<p class="hint">' + esc(address(item)) + '</p>' : entry ? '<div class="address"><label>Протокол<select name="scheme"><option>https</option><option' +
      (item.scheme === 'http' ? ' selected' : '') + '>http</option></select></label>' +
      '<label>DNS или IP<input name="host" required placeholder="192.168.1.20" value="' + esc(item.host ?? '') +
      '"></label><label>Порт<input type="number" name="port" required min="1" max="65535" value="' + (item.port ?? 7443) + '"></label></div>' : '') +
    '<label>' + (entry ? 'Папка' : 'Родительская папка') + '<select name="' + folderKey + '">' +
    options(parent, entry ? undefined : id) + '</select></label>' +
    (entry ? '<label>Теги<input name="tags" placeholder="Через запятую" value="' + esc(item.tags?.join(', ') ?? '') +
      '"></label><label>Заметка<textarea name="note" rows="3" maxlength="2000">' + esc(item.note ?? '') + '</textarea></label>' : '');
  show(title, '<form id="editForm">' + fields + '<div id="conflict" hidden></div><p role="alert" class="error"></p>' +
    '<div class="actions">' + (id && !item.publicId ? '<button type="button" class="danger" id="remove">' + icon('trash') + 'Удалить</button>' : '') +
    '<button type="button" data-close>Отмена</button><button class="primary" id="save">Сохранить</button></div></form>');
  if (id && !item.publicId) $('remove').onclick = () => confirmDelete(kind,item);
  const form = $('editForm');
  if (item.deviceId && !item.publicId) {
    for (const control of form.querySelectorAll('.address input, .address select')) control.disabled = true;
    form.querySelector('.address').insertAdjacentHTML('afterend', '<p class="hint">Адрес меняется только через регистрацию устройства.</p>');
  }
  let version = item.version;
  let key = crypto.randomUUID();
  form.oninput = () => {key = crypto.randomUUID();};
  form.onsubmit = async event => {
    event.preventDefault();
    const data = Object.fromEntries(new FormData(form));
    for (const k in data) data[k] = data[k].trim();
    const errorBox = form.querySelector('.error');
    if (!data.name) {errorBox.textContent = 'Укажите название.';return;}
    if (entry) {
      if (item.deviceId && !item.publicId) {
        Object.assign(data, {scheme:item.scheme, host:item.host, port:item.port});
        if (!id) data.deviceId = item.deviceId;
      } else if (!item.publicId) data.port = Number(data.port);
      data.tags = [...new Set(data.tags.split(',').map(t => t.trim()).filter(Boolean))];
      if (data.tags.length > 20 || data.tags.some(t => [...t].length > 32)) {
        errorBox.textContent = 'До 20 тегов по 32 символа.';return;
      }
    }
    const save = $('save');
    save.disabled = true;
    try {
      if (!book.online) throw new Error();
      const saved = await book.request(id ? kind + '/' + id : kind, id ? 'PUT' : 'POST', data,
        id ? {'If-Match':'"' + version + '"'} : {'Idempotency-Key':key}, item.publicId ? 2 : 1);
      await book.refresh();
      if (!form.isConnected) return;
      modal.close();
      select(entry ? saved.folderId || 'all' : saved.id);
      toast('Изменения сохранены');
    } catch (error) {
      if (!form.isConnected) return;
      if (error.status === 412) {
        const other = error.current;
        version = other.version;
        const compare = row => [row.name, entry ? target(item.publicId ? item : row) : '', book.folders.get(row[folderKey])?.name ?? 'Без папки',
          row.tags?.join(', '), row.note].filter(Boolean).map(esc).join('<br>');
        $('conflict').hidden = false;
        $('conflict').innerHTML = '<strong>Запись изменена на другом устройстве</strong><div><b>Ваша версия</b><br>' +
          compare(data) + '</div><div><b>На сервере</b><br>' + compare(other) + '</div>';
        save.textContent = 'Сохранить мою';
        errorBox.textContent = 'Отмените правку или замените версию на сервере.';
        $('conflict').scrollIntoView({block:'center'});
        await book.refresh();
      } else if (item.deviceId && [403,409].includes(error.status)) {
        errorBox.textContent = 'Регистрация или адрес изменились. Обновите книгу и откройте карточку заново.';
      } else errorBox.textContent = serverError(error);
    } finally { save.disabled = false; }
  };
}

function confirmDelete(kind, item) {
  const folder = kind === 'folders';
  const move = folder && ([...book.folders.values()].some(f => f.parentId === item.id) ||
    [...book.entries.values()].some(e => e.folderId === item.id));
  show(folder ? 'Удалить папку?' : 'Удалить компьютер?', '<form id="deleteForm"><p>«' + esc(item.name) +
    '» исчезнет из общей книги.</p>' + (item.deviceId ? '<p>Регистрация устройства сохранится.</p>' : '') + (move ? '<label>Перенести содержимое в<select id="move">' +
      options(item.parentId,item.id) + '</select></label>' : '') + '<p class="error" role="alert"></p>' +
    '<div class="actions"><button type="button" data-close>Отмена</button><button class="primary destructive">Удалить</button></div></form>');
  const form = $('deleteForm');
  form.onsubmit = async event => {
    event.preventDefault();
    const submit = form.querySelector('.primary');
    submit.disabled = true;
    try {
      if (!book.online) throw new Error();
      const path = kind + '/' + item.id + (move ? '?moveTo=' + encodeURIComponent($('move').value) : '');
      await book.request(path, 'DELETE', undefined, {'If-Match':'"' + item.version + '"'},
        folder && book.serverMode?.apiVersion === 2 ? 2 : 1);
      if (form.isConnected) modal.close();
      await book.refresh();
      toast('Удалено из книги');
    } catch (error) {
      form.querySelector('.error').textContent = error.status === 412 ? 'Запись изменилась. Откройте её заново.' : serverError(error);
      await book.refresh();
    } finally { submit.disabled = false; }
  };
}

function revealButton() {
  const hidden = $('secret').type === 'password';
  $('reveal').innerHTML = icon(hidden ? 'eye' : 'eyeOff');
  $('reveal').setAttribute('aria-label', hidden ? 'Показать пароль' : 'Скрыть пароль');
}
for (const el of document.querySelectorAll('.serverName')) el.textContent = location.host;
for (const [id,glyph] of Object.entries({menu:'menu',newFolder:'plus',logout:'logout',grid:'grid',list:'list',folderEdit:'edit'})) {
  $(id).innerHTML = icon(glyph);
  $(id).title = $(id).getAttribute('aria-label');
}
$('newEntry').innerHTML = icon('plus') + 'Добавить компьютер';
$('searchBox').insertAdjacentHTML('afterbegin',icon('search'));
$('reveal').onclick = () => {
  $('secret').type = $('secret').type === 'password' ? 'text' : 'password';
  revealButton();
};

// The approval page never loads a cached book or accepts a destination from the URL.
const incoming = location.hash.startsWith('#enroll=') ? location.hash : '';
if (incoming) history.replaceState(null, '', '/');
const approving = location.hash.startsWith('#access=');
const requestID = location.hash.slice('#access='.length);
const accessPath = 'access-requests/' + requestID;
let expiry;
function approvalState(title, message, retry = false) {
  clearTimeout(expiry);
  $('login').hidden = true;
  $('approval').hidden = false;
  $('approvalTitle').textContent = title;
  $('approvalHint').textContent = message;
  $('destination').hidden = $('approve').hidden = true;
  $('devicePin').value = '';
  $('retryApproval').hidden = !retry;
}
function denied() {
  approvalState('Запрос недоступен', 'Повторите запрос во вкладке компьютера или в приложении TailRemote.');
}
function approvalError(error) {
  if (error.status === 401 || error.name === 'AbortError') return;
  if (error.status === 429) {
    approvalState('Слишком много попыток', 'Повторите через минуту.', true);
  } else if (error.status >= 400 && error.status < 500) {
    denied();
  } else {
    approvalState('Нет связи с сервером', 'Для подтверждения подключения требуется связь с сервером.', true);
  }
}
async function loadApproval() {
  if (!/^[A-Z2-7]{26}$/.test(requestID)) return denied();
  approvalState('Проверяем запрос', 'Запрашиваем сведения о компьютере…');
  try {
    const device = await book.request(accessPath);
    if (device.id !== requestID || !Number.isFinite(device.expiresAt)) return denied();
    approvalState('Подключение к компьютеру',
      'Сверьте адрес. Подтверждайте только собственный запрос из открытой вкладки компьютера или приложения TailRemote.');
    $('deviceName').textContent = device.name;
    $('deviceAddress').textContent = 'https://' + address(device);
    $('destination').hidden = $('approve').hidden = false;
    $('approve').querySelector('.error').textContent = '';
    $('devicePin').focus();
    expiry = setTimeout(denied, Math.max(0, device.expiresAt * 1000 - Date.now()));
  } catch (error) { approvalError(error); }
}
$('retryApproval').onclick = loadApproval;
$('approve').onsubmit = async event => {
  event.preventDefault();
  const button = $('approve').querySelector('button');
  if (button.disabled || $('approve').hidden) return;
  button.disabled = true;
  const pin = $('devicePin').value;
  $('devicePin').value = '';
  try {
    await book.request(accessPath, 'POST', {pin});
    history.replaceState(null, '', '/');
    approvalState('Подключение разрешено', 'Вернитесь в исходную вкладку компьютера или в приложение TailRemote. Эту вкладку можно закрыть.');
  } catch (error) {
    if (error.status === 403 && error.message === 'invalid_pin') {
      $('approve').querySelector('.error').textContent = 'Неверный PIN компьютера. Повторите ввод.';
      $('devicePin').focus();
    } else approvalError(error);
  } finally { button.disabled = false; }
};
window.addEventListener('hashchange', () => {
  if (approving || location.hash.startsWith('#enroll=') || location.hash.startsWith('#access=') || /^#(?:probe|connect)=/.test(location.hash)) location.reload();
});

$('auth').onsubmit = async event => {
  event.preventDefault();
  const button = $('auth').querySelector('.primary');
  button.disabled = true;
  try {
    if (approving) {
      await book.request('auth', 'POST', {secret: $('secret').value});
      await loadApproval();
    } else await book.start($('secret').value);
    $('secret').value = '';
  } catch (error) {
    $('auth').querySelector('.error').textContent = ({
      401:'Неверный пароль или PIN.', 429:'Слишком много попыток. Подождите минуту.',
      403:'Проверьте HTTPS и внешний адрес сервера.'
    })[error.status] ?? busyMessage;
  } finally { button.disabled = false; }
};
$('logout').onclick = async () => {
  try {
    await book.request('sessions/current', 'DELETE');
    book.clear();
    local.save('logout', Date.now());
  } catch (error) {
    if (error.status !== 401) toast('Для завершения сеанса нужна связь с сервером.');
  }
};
$('menu').onclick = () => $('shell').classList.add('drawer');
$('shade').onclick = () => $('shell').classList.remove('drawer');
$('query').oninput = render;
function showInvitation(link, expiresAt) {
  const hint = expiresAt ? 'Ссылка действует до ' + new Date(expiresAt * 1000).toLocaleTimeString('ru') +
    ' или до выхода из книги. Передайте её только владельцу компьютера.' : 'Ссылка действует до 10 минут после создания.';
  show('Регистрация компьютера', '<div class="detail"><p>Скопируйте ссылку. В приложении TailRemote выберите «Сервер», вставьте ссылку и задайте PIN.</p>' +
    '<label>Одноразовая ссылка<input id="inviteURL" readonly autocomplete="off"></label>' +
    '<p class="hint">' + esc(hint) + '</p><div class="actions"><button id="copyInvite" class="primary">Скопировать ссылку</button></div></div>');
  const field = $('inviteURL'), button = $('copyInvite');
  field.value = link;
  field.onclick = () => field.select();
  button.onclick = async () => {
    try {
      await navigator.clipboard.writeText(field.value);
      button.textContent = 'Ссылка скопирована';
    } catch {
      field.select();
      button.textContent = 'Скопируйте выделенную ссылку';
    }
  };
  modal.addEventListener('close', () => {
    field.value = '';
    if (incoming) location.replace('/');
  }, {once:true});
}

$('invite').onclick = async () => {
  $('invite').disabled = true;
  try {
    const {token, expiresAt} = await book.request('invitations', 'POST', undefined, {}, 2);
    if (!modal.open) showInvitation(location.origin + '/#enroll=' + token, expiresAt);
  } catch (error) {
    if (error.status !== 401) toast(error.status === 429 ? 'Слишком много приглашений. Повторите позже.' : busyMessage);
  } finally { $('invite').disabled = false; }
};
$('newEntry').onclick = () => editor('entries');
$('newFolder').onclick = () => editor('folders');
$('folderEdit').onclick = () => editor('folders',currentFolder());
$('sync').onclick = async () => {
  await book.refresh(true);
  if (book.online) toast('Книга обновлена');
};
for (const id of ['grid','list']) $(id).onclick = () => {
  layout = id;
  local.save('layout', id);
  render();
};

document.addEventListener('click', event => {
  const node = event.target.closest('button,a');
  if (!node) return;
  const d = node.dataset;
  if ('close' in d) modal.close();
  if (d.section) select(d.section);
  if (d.fold) {
    if (folded.has(d.fold)) folded.delete(d.fold);
    else folded.add(d.fold);
    render();
  }
  if (d.edit && book.online) editor('folders',book.folders.get(d.edit));
  if (d.device) deviceDetail(book.devices.get(d.device));
  if (d.entry) detail(book.entries.get(d.entry));
  if (d.star) {
    const favorites = new Set(local.read('favorites', []));
    if (favorites.has(d.star)) favorites.delete(d.star);
    else favorites.add(d.star);
    if (!local.save('favorites',[...favorites])) toast('Хранилище браузера недоступно.');
    render();
  }
  if (d.open && book.cursor !== null) {
    const ids = local.read('recent',[]).filter(id => id !== d.open);
    local.save('recent',[d.open,...ids].slice(0,50));
    setTimeout(render,0);
  }
});
document.addEventListener('keydown', event => {
  if (event.key === 'Escape') $('shell').classList.remove('drawer');
});
window.addEventListener('storage', event => {
  if (event.key === 'tailremote.book.v1.logout') book.clear();
  if (!$('shell').hidden && /\.(favorites|recent)$/.test(event.key)) render();
});
const poll = () => { if (!$('shell').hidden && !document.hidden) book.refresh(); };
document.addEventListener('visibilitychange', poll);
window.addEventListener('online',poll);
window.addEventListener('offline',poll);
if ('serviceWorker' in navigator) navigator.serviceWorker.register('/worker.js').catch(() => {});
if (incoming) {
  if (/^#enroll=tr1_[A-Za-z0-9_-]{43}$/.test(incoming)) {
    showInvitation(location.origin + '/' + incoming);
  } else {
    approvalState('Неверная ссылка', 'Попросите новую ссылку на регистрацию.');
  }
} else if (approving) loadApproval();
else book.start().catch(error => {
  if (error.status !== 401) signedOut(busyMessage);
});
setInterval(poll, 5000);
