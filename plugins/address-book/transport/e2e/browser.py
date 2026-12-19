"""Drive the actual embedded viewer. Observe WebRTC without changing its config."""
import json
import os
import sys
import time
from playwright.sync_api import sync_playwright

os.environ['NODE_EXTRA_CA_CERTS'] = '/lab/ca.crt'
origin = 'https://book.lab.test'
device, scenario = sys.argv[1:]
mode = scenario.split('.')[0]

observe = """
window.RTCPeerConnection = class extends window.RTCPeerConnection {
  constructor(...args) {
    super(...args);
    window.testPC = this;
    this.labErrors = [];
    this.addEventListener('icecandidate', e => { if (e.candidate) this.labErrors.push([e.candidate.type, e.candidate.protocol, e.candidate.relayProtocol]); });
    this.addEventListener('icecandidateerror', e => this.labErrors.push([e.errorCode, e.errorText]));

  }
};
window.samplePair = async () => {
  const pc = window.testPC;
  if (!pc || pc.connectionState !== 'connected') return {};
  const stats = await pc.getStats();
  const reports = Array.from(stats.values());
  const transport = reports.find(s => s.type === 'transport' && s.selectedCandidatePairId);
  const pair = stats.get(transport?.selectedCandidatePairId);
  if (!pair?.nominated || pair.state !== 'succeeded') return {nominated:pair?.nominated, status:pair?.state};
  const local = stats.get(pair.localCandidateId);
  const remote = stats.get(pair.remoteCandidateId);
  const inbound = kind => reports.find(s => s.type === 'inbound-rtp' && s.kind === kind);
  const v = inbound('video'), a = inbound('audio');
  return {pair:[local.candidateType, remote.candidateType], protocol:local.relayProtocol || 'direct',
    frames:v?.framesDecoded, audio:a?.totalSamplesReceived, energy:a?.totalAudioEnergy,
    codec:stats.get(v?.codecId)?.mimeType, audioCodec:stats.get(a?.codecId)?.mimeType};
};
"""

def exercise(page):
    errors = []
    unexpected = []
    def check_response(r):
        if r.url.startswith(origin + '/viewer/') or '/api/v2/' in r.url:
            if 'no-store' not in r.headers.get('cache-control', ''):
                errors.append('cache policy')
        if r.status >= 400:
            errors.append(r.status)
    page.on('response', check_response)
    messages = []
    def listen(ws):
        for event in ('framesent','framereceived'):
            ws.on(event, lambda data: messages.append(json.loads(data)['type']))
    page.on('websocket', listen)
    page.on('pageerror', lambda e: errors.append(type(e).__name__))
    page.on('request', lambda r: unexpected.append('legacy HTTP') if
            '/api/' in r.url and not r.url.startswith((origin + '/api/v1/', origin + '/api/v2/')) else None)
    page.add_init_script(observe)
    if mode == 'probe':
        page.goto(origin + '/#probe=' + device)
        page.fill('#secret', os.environ['TAILREMOTE_SERVER_SECRET'])
        page.click('#auth .primary')
        page.wait_for_url(origin + '/viewer/')
        assert page.is_checked('#probe') and page.input_value('#publicId').replace(' ', '') == device
        assert page.is_hidden('#policy')
        page.uncheck('#probe')
        page.click('#lookup')
        page.get_by_text('Контроль выключен', exact=False).wait_for()
        assert page.is_hidden('#bookPIN')
        page.check('#probe')
        page.click('#lookup')
        page.fill('#pin', '123456')
        page.click('#connect')
        page.get_by_text('Неверный PIN', exact=False).wait_for()
        assert page.input_value('#pin') == ''
        page.fill('#pin', '001234')
        assert page.inner_text('#connect') == 'Проверить'
        with page.expect_response(lambda r: '/api/v2/access-requests/' in r.url) as reply:
            page.click('#connect')
        assert reply.value.json() == {'probe': True}
        page.get_by_text('Проверка прошла успешно', exact=False).wait_for()
        assert page.input_value('#pin') == '' and page.is_hidden('#bookControls')
        assert not messages and page.evaluate('!window.testPC')
        assert not unexpected and errors == [401, 409, 403], (unexpected, errors)
        print('PIN probe without WebRTC OK')
        return
    res = page.request.post(origin + '/api/v1/auth', headers={'Origin': origin},
                            data={'secret': os.environ['TAILREMOTE_SERVER_SECRET']})
    assert res.ok, res.status
    if mode == 'direct':
        page.goto(origin + '/#connect=' + device)
    else:
        page.goto(origin + '/')
        page.locator('#byId').click()
    page.wait_for_url(origin + '/viewer/')
    page.set_default_timeout(12000)
    try:
        if mode == 'direct':
            assert not page.is_checked('#probe')
            assert page.input_value('#publicId').replace(' ', '') == device
        else:
            page.fill('#publicId', device)
        page.select_option('#policy', 'auto' if mode == 'direct' else 'relay')
        page.click('#lookup')
        page.fill('#pin', '001234')
        page.click('#connect')
        page.wait_for_function("() => window.testPC?.connectionState === 'connected' || document.querySelector('#bookError').textContent", timeout=45000)
        for _ in range(60):
            first = page.evaluate('samplePair()')
            if first.get('frames', 0) >= 5 or page.locator('#bookError').text_content():
                break
            page.wait_for_timeout(100)
        assert first.get('frames', 0) >= 5, first
        assert first['protocol'] == mode and first['pair'] == ['host' if mode == 'direct' else 'relay']*2, first
        assert first['codec'].lower() == 'video/h264'
        page.locator('#stage').click()
        page.select_option('#bookQuality', '15')
        page.select_option('#bookDisplay', '2')
        page.uncheck('#bookAudio')
        page.check('#bookAudio')
        page.wait_for_function('() => !document.querySelector("#bookAudio").disabled')
        page.wait_for_timeout(1700)
        if scenario.endswith('.revoke'):
            # Wait through the first real lease renewal and verify media
            # continues before invalidating the signed-in book session.
            deadline = time.monotonic() + 38
            while messages.count('ice') < 2 and time.monotonic() < deadline:
                page.wait_for_timeout(250)
            assert messages.count('ice') >= 2
            before = page.evaluate('samplePair()')
            page.wait_for_timeout(1000)
            assert page.evaluate('samplePair()')['frames'] > before['frames']
        for command in ('status_result','start','answer','stats_result','quality','display','audio'):
            assert command in messages, (command, messages)
        assert page.evaluate("document.querySelector('#screen').currentTime > 0")
        # Chromium can briefly omit the nominated pair from a stats sample
        # while multiple TURN allocations settle. Require the same route again.
        for _ in range(30):
            final = page.evaluate('samplePair()')
            if final.get('frames') and final.get('audio') and final.get('energy'):
                break
            page.wait_for_timeout(100)
        assert final.get('protocol') == mode and final.get('pair') == first['pair'], final
        assert final['frames'] > first['frames'] + 2 and final['audio'] > 0 and final['energy'] > 0, final
        assert final['audioCodec'].lower() == 'audio/opus'
        assert not errors and not unexpected, (errors, unexpected)
        assert page.evaluate(r'''async () => {
          for (const name of await caches.keys()) {
            for (const req of await (await caches.open(name)).keys()) {
              if (/^\/(viewer|api)\//.test(new URL(req.url).pathname)) return false;
            }
          }
          return true;
        }''')
        if scenario.endswith('.revoke'):
            response = page.request.delete(origin + '/api/v1/sessions/current', headers={'Origin': origin})
            assert response.status == 204
        else:
            page.click('#bookEnd')
        page.wait_for_function("() => testPC.connectionState === 'closed' && !document.querySelector('#screen').srcObject")
        print(json.dumps({'scenario':scenario, **final}))
    except Exception:
        print('Viewer diagnostics', messages, errors, unexpected, page.evaluate("""() => ({
            codes:window.testPC?.labErrors, count:window.testPC?.getConfiguration().iceServers.length, error:document.querySelector('#bookError')?.textContent,
            state:window.testPC?.connectionState, ice:window.testPC?.iceConnectionState,
            gathering:window.testPC?.iceGatheringState, signal:window.testPC?.signalingState
        })"""), file=sys.stderr)
        raise

with sync_playwright() as pw:
    browser = pw.chromium.launch(executable_path=os.environ['CHROME_BIN'],
        args=['--disable-features=WebRtcHideLocalIpsWithMdns', '--disable-background-networking',
              '--autoplay-policy=no-user-gesture-required'])
    try:
        exercise(browser.new_page())
    finally:
        browser.close()
