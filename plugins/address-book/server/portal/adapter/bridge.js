import {Viewer, commands, compatible} from './api.js';

const $ = id => document.getElementById(id);
const errors = {
  unauthorized:'Войдите в адресную книгу заново.',
  invalid_request:'Проверьте ID и PIN.',
  invalid_pin:'Неверный PIN. Повторите ввод.',
  control_disabled:'Контроль выключен. Для проверки отметьте флажок под маршрутом.',
  host_offline:'Компьютер сейчас не в сети.',
  invalid_state:'Компьютер занят или этот режим проверки недоступен.',
  relay_unavailable:'Ретранслятор недоступен. Повторите попытку позже.',
  unsupported_version:'Обновите сервер и приложение на компьютере.',
  unsupported_command:'Требуется совместимая версия приложения на компьютере.',
  rate_limited:'Слишком много попыток. Подождите минуту.',
  expired:'Срок запроса истёк. Начните заново.',
  no_display:'Нет доступных экранов.',
  access_denied:'Доступ отклонён. Проверьте ID, наличие PIN и состояние компьютера.',
  timeout:'Время ожидания истекло. Проверьте сеть и повторите вход.',
  ice:'Не удалось установить сетевой маршрут.',
  closed:'Соединение прервано или доступ отозван.',
};
const describe = code => errors[code] || 'Не удалось подключиться. Проверьте связь и версии приложений.';
let request, viewer, probe, policy;
async function json(path, body) {
  const response = await fetch('/api/' + path, {cache:'no-store', redirect:'error',
    method:body ? 'POST' : 'GET', signal:AbortSignal.timeout(16000),
    headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)});
  const data = await response.json();
  if (!response.ok) throw Error(data.code);
  return data;
}

function finish(reason) {
  request = null;
  $('screen').srcObject = null;
  $('viewer').hidden = $('bookControls').hidden = $('bookPIN').hidden = $('bookLookup').hidden = true;
  $('bookGate').hidden = $('bookAgain').hidden = false;
  $('bookState').textContent = reason === 'probe'
    ? 'Проверка прошла успешно. Подтвердите включение контроля на компьютере и перезапустите приложение.'
    : 'Сеанс завершён';
  $('bookError').textContent = ['ended','probe'].includes(reason) ? '' : describe(reason);
}

const targetLink = /^#(probe|connect)=([0-9]{12})$/.exec(location.hash);
if (targetLink) {
  history.replaceState(null, '', '/viewer/');
  $('publicId').value = targetLink[2].match(/.{4}/g).join(' ');
  $('probe').checked = targetLink[1] === 'probe';
}
function showMode() {
  $('bookTitle').textContent = $('probe').checked ? 'Проверка перед включением контроля' : 'Подключение по ID';
  $('policy').parentElement.hidden = $('probe').checked;
}
$('probe').onchange = showMode;
showMode();

$('bookLookup').onsubmit = async event => {
  event.preventDefault();
  if ($('lookup').disabled) return;
  const publicId = $('publicId').value.replaceAll(' ','');
  $('lookup').disabled = true;
  $('bookError').textContent = '';
  probe = $('probe').checked;
  policy = probe ? 'auto' : $('policy').value;
  try {
    if (!/^[0-9]{12}$/.test(publicId)) throw Error('invalid_request');
    const {serverMode} = await json('v1/capabilities');
    if (!serverMode?.connectById || serverMode.signalingVersion !== 1 || !compatible(serverMode.commands)) {
      throw Error('unsupported_version');
    }
    request = await json('v2/access-requests', {publicId,signalingVersion:1,policy,commands,probe});
    if (request.publicId !== publicId || !compatible(request.commands)) throw Error('unsupported_command');
    $('bookState').textContent = request.name + '\n' + publicId.match(/.{4}/g).join(' ');
    $('bookLookup').hidden = true;
    $('bookPIN').hidden = $('bookAgain').hidden = false;
    $('connect').textContent = probe ? 'Проверить' : 'Подключиться';
    $('pin').focus();
  } catch (error) { $('bookError').textContent = describe(error.message); }
  finally { $('lookup').disabled = false; }
};

$('bookPIN').onsubmit = async event => {
  event.preventDefault();
  if (!request || $('connect').disabled) return;
  $('connect').disabled = true;
  $('bookError').textContent = '';
  const pin = $('pin').value;
  $('pin').value = '';
  try {
    if (request.expiresAt <= Date.now()/1000) throw Error('expired');
    const admission = await json('v2/access-requests/' + request.id, {pin,tabKey:request.tabKey});
    if (probe && admission.probe === true && !admission.ticket) return finish('probe');
    if (probe || !admission.ticket) throw Error('access_denied');
    viewer = new Viewer({name:request.name, commands:request.commands, policy,
      domain:document.querySelector('meta[name=turn-domain]').content,
      onEnd:finish, onRoute:label => $('bookRoute').textContent = label,
      onReady:() => setControls(false)});
    $('bookPIN').hidden = true;
    $('bookState').textContent = 'Подключение…';
    await viewer.bind(admission, request.tabKey);
    request = null;
    const host = await viewer.status();
    for (const display of host.displays) $('bookDisplay').add(new Option(display.name, display.id));
    $('bookDisplay').hidden = host.displays.length < 2 || !viewer.commands.includes('display');
    $('bookAudio').parentElement.hidden = !host.audio || !viewer.commands.includes('audio');
    $('bookQuality').hidden = !viewer.commands.includes('quality');
    setControls(true);
    $('bookControls').hidden = false;
    $('bookGate').hidden = true;
    window.__TAILREMOTE_I18N_BASE__ = '/viewer/i18n';
    $('screen').addEventListener('playing', () => viewer.ready(), {once:true});
    await import('./app.js');
  } catch (error) {
    if (viewer) viewer.end(error.message);
    else {
      $('bookError').textContent = describe(error.message);
      $('connect').disabled = !['invalid_pin','rate_limited'].includes(error.message);
      $('pin').focus();
    }
  }
};

function setControls(disabled) {
  for (const id of ['bookQuality','bookDisplay','bookAudio']) $(id).disabled = disabled;
}
async function control(action, body) {
  setControls(true);
  try {
    await viewer.api('/api/sessions/' + viewer.id + '/' + action, 'POST', body);
    if (action === 'audio') {
      $('screen').muted = !body.enabled;
      if (body.enabled) await $('screen').play();
    }
  } catch (error) { viewer.end(error.message); }
  finally { setControls(false); }
}
$('bookQuality').onchange = e => control('stream', {fps:Number(e.target.value),maxBitrateMbps:({15:2,30:4,60:8})[e.target.value]});
$('bookDisplay').onchange = e => control('display', {displayId:e.target.value});
$('bookAudio').onchange = e => control('audio', {enabled:e.target.checked});
$('bookEnd').onclick = () => viewer.end();
window.addEventListener('pagehide', () => { $('pin').value = ''; request = null; viewer?.end(); });
window.addEventListener('pageshow', event => { if (event.persisted) location.reload(); });
