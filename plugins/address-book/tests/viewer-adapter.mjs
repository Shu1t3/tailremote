import {test} from 'node:test';
import assert from 'node:assert/strict';
import {Viewer, candidateSDP, commands, iceConfig} from '../server/portal/adapter/api.js';

test('only configured and live TURN credentials are accepted', () => {
  const domain = 'turn.example.test';
  const turn = {url:'turns:' + domain + ':5349?transport=tcp', username:'test', credential:'test', expiresAt:Math.floor(Date.now()/1000)+60};
  const get = (...servers) => iceConfig({policy:'relay', servers}, 'relay', domain);
  assert.equal(get(turn).iceTransportPolicy,'relay');
  assert.throws(() => get());
  assert.throws(() => get({...turn, expiresAt:1}));
  assert.throws(() => get({...turn, url:'turn:other.example.test:3478?transport=udp'}));
  assert.throws(() => get({...turn, url:'stun:' + domain + ':3478'}));
  assert.throws(() => iceConfig({policy:'auto', servers:[turn]},'relay',domain));
});

test('filter ICE-TCP and related addresses before signaling', () => {
  const host = 'a=candidate:1 1 udp 100 192.0.2.1 5000 typ host\r\n';
  const tcp = 'a=candidate:2 1 tcp 100 192.0.2.1 9 typ host tcptype active\r\n';
  const relay = 'a=candidate:3 1 udp 100 192.0.2.5 5010 typ relay raddr 192.0.2.1 rport 5000\r\n';
  assert.equal(candidateSDP(host + tcp + relay,'auto'), host+relay);
  assert.equal(candidateSDP(host + tcp + relay,'relay'), relay.replace('192.0.2.1 rport 5000','0.0.0.0 rport 0'));
  assert.throws(() => candidateSDP(host + tcp,'relay'));
});

test('only authorized operations on the admitted session are forwarded', async () => {
  const v = new Viewer({commands});
  v.id = 'A';
  v.host = {displays:[{id:'one'}]};
  const base = '/api/sessions/A/';
  v.call = async (type,payload) => ({type,payload});
  await assert.rejects(v.api(base+'stats'));
  v.active = true;
  for (const path of ['/api/sessions/B/stream','/api/wake','/api/update/install','/api/files/upload','/api/clipboard',base+'display']) {
    await assert.rejects(v.api(path,'POST',{displayId:'other'}));
  }
  assert.deepEqual(await v.api(base+'display','POST',{displayId:'one',extra:1}), {type:'display',payload:{displayId:'one'}});
  assert.deepEqual(await v.api(base+'stream','POST',{fps:30,maxBitrateMbps:4}), {type:'quality',payload:{fps:30,kbps:4000}});
  assert.equal((await v.api(base+'stats')).type,'stats');
});

test('one bind per page, stale generation closes the viewer and rejects pending requests', async () => {
  const sent = [];
  globalThis.WebSocket = class {
    static OPEN = 1;
    readyState = 1;
    constructor(url) { this.url = url; }
    send(data) { sent.push(JSON.parse(data)); }
    close() { this.readyState = 3; }
  };
  globalThis.location = {host:'viewer.example.test'};
  const ends = [];
  const v = new Viewer({commands, policy:'auto',onEnd:reason=>ends.push(reason)});
  const grant = {sessionId:'one',generation:'first',ticket:'secret',expiresAt:Math.floor(Date.now()/1000)+9};
  const bound = v.bind(grant, 'tab');
  assert.equal(v.ws.url,'wss://viewer.example.test/api/v2/ws/viewer');
  v.ws.onopen();
  assert.equal(sent[0].payload.ticket,'tab_secret');
  v.ws.onmessage({data:JSON.stringify({...sent[0], type:'ice',payload:{policy:'auto',servers:[]}})});
  await bound;
  assert.throws(() => v.bind(grant,'tab'));
  const response = v.status();
  v.ws.onmessage({data:JSON.stringify({...sent[1], type:'status_result', generation:'other', payload:{displays:['1'],audio:true}})});
  await assert.rejects(response);
  assert.deepEqual(ends,['invalid_message']);
  assert.equal(v.config,null);
  assert.equal(v.ws.readyState,3);
  assert.equal(v.pending.size,0);
});

test('blocked UDP does not stall the TURN/TLS snapshot', async t => {
  t.mock.timers.enable({apis:['setTimeout']});
  const v = new Viewer({commands, policy:'relay'});
  v.id = 'session';
  v.host = {displays:[{id:'one'}]};
  const relay = 'a=candidate:3 1 udp 100 192.0.2.5 5010 typ relay\r\n';
  v.peer = Object.assign(new EventTarget(), {iceGatheringState:'gathering', localDescription:{sdp:relay}});
  const calls = [];
  v.call = async (type,payload) => {
    calls.push([type,payload]);
    return {sdp:'answer'};
  };
  const offer = v.offer({displayID:'one'});
  t.mock.timers.tick(4999);
  assert.equal(calls.length,0);
  t.mock.timers.tick(1);
  assert.equal((await offer).sdp,'answer');
  assert.deepEqual(calls, [['start',undefined],['offer',{sdp:relay}]]);
  await assert.rejects(v.offer({displayID:'one'}));
});
