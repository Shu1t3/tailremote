// The independent viewer has exactly one admission and one peer per document.
// No fallback to a host-relative HTTP route is allowed.
export const commands = ['status','start','offer','answer','quality','audio','display','stats','end'];
const now = () => Math.floor(Date.now()/1000);
const required = ['status','start','offer','answer','end'];
export function compatible(list) {
  return Array.isArray(list) && required.every(kind => list.includes(kind));
}

export function iceConfig(payload, policy, domain) {
  if (!['auto','relay'].includes(policy) || payload.policy !== policy ||
      !Array.isArray(payload.servers) || payload.servers.length > 8) throw Error('ice');
  const iceServers = payload.servers.map(({url, username, credential, expiresAt}) => {
    if (!domain) throw Error('ice');
    if (policy !== 'relay' && url === 'stun:' + domain + ':3478') return {urls:url};
    if (!['turn:' + domain + ':3478?transport=udp', 'turn:' + domain + ':3478?transport=tcp',
           'turns:' + domain + ':5349?transport=tcp'].includes(url) ||
        typeof username !== 'string' || !username || typeof credential !== 'string' ||
        !credential || !Number.isSafeInteger(expiresAt) || expiresAt <= now()) throw Error('ice');
    return {urls:url, username, credential};
  });
  if (policy === 'relay' && !iceServers.length) throw Error('ice');
  return {iceServers, iceTransportPolicy:policy === 'relay' ? 'relay' : 'all', bundlePolicy:'max-bundle'};
}

// TURN over TCP/TLS still allocates a UDP relay. TailRTC has no ICE-TCP
// candidate support. Never publish host/related addresses in relay-only mode.
export function candidateSDP(sdp, policy) {
  const lines = [];
  let count = 0;
  for (const line of sdp.split('\r\n')) {
    if (!line.startsWith('a=candidate:')) {
      lines.push(line);
      continue;
    }
    const parts = line.split(' ');
    if (parts[1] !== '1' || parts[2]?.toLowerCase() !== 'udp') continue;
    if (policy === 'relay') {
      if (parts[7] !== 'relay') continue;
      for (let i=8; i<parts.length; i+=2) {
        if (parts[i] === 'raddr') parts[i+1] = parts[4].includes(':') ? '::' : '0.0.0.0';
        if (parts[i] === 'rport') parts[i+1] = '0';
      }
    }
    lines.push(parts.join(' '));
    count++;
  }
  if (!count) throw Error('ice');
  return lines.join('\r\n');
}

let session;
export function getClientId() { return session.id; }
export function createPeer() { return session.createPeer(); }
export function api(...args) { return session.api(...args); }

export class Viewer {
  constructor({name, commands, policy, domain, onEnd, onRoute, onReady}) {
    if (!compatible(commands)) throw Error('unsupported_command');
    this.commands = commands;
    this.name = name;
    this.policy = policy;
    this.domain = domain;
    this.onEnd = onEnd;
    this.onRoute = onRoute;
    this.onReady = onReady;
    this.pending = new Map();
    this.closed = false;
  }

  bind({sessionId, generation, ticket, expiresAt}, tabKey) {
    if (session || expiresAt <= now()) throw Error('expired');
    session = this;
    this.id = sessionId;
    this.generation = generation;
    const ws = this.ws = new WebSocket('wss://' + location.host + '/api/v2/ws/viewer');
    ws.onclose = ws.onerror = () => this.end('closed');
    ws.onopen = () => {
      if (expiresAt <= now()) return this.end('expired');
      ws.onopen = null;
      this.send('bind', {ticket:tabKey + '_' + ticket}, expiresAt);
      tabKey = ticket = '';
    };
    return new Promise((resolve, reject) => {
      this.rejectBind = reject;
      this.timeout = setTimeout(() => this.end('timeout'), 10000);
      ws.onmessage = event => {
        if (this.closed) return;
        try {
          const message = JSON.parse(event.data);
          const {version, type, sessionId, generation, requestId, expiresAt, payload} = message;
          if (version !== 1 || generation !== this.generation || sessionId !== this.id ||
              !Number.isSafeInteger(expiresAt) || expiresAt <= now() || expiresAt > now()+30 ||
              !payload || typeof payload !== 'object') throw Error('invalid_message');
          if (type === 'end' || type === 'error') return this.end('closed');
          if (type === 'ice') {
            this.config = iceConfig(payload, this.policy, this.domain);
            if (this.peer) this.peer.setConfiguration(this.config);
            clearTimeout(this.timeout);
            this.rejectBind = null;
            resolve();
            return;
          }
          const call = this.pending.get(requestId);
          if (!call || call.expect !== type) throw Error('unexpected_reply');
          clearTimeout(call.timer);
          this.pending.delete(requestId);
          call.resolve(payload);
        } catch { this.end('invalid_message'); }
      };
    });
  }

  send(type, payload, expiresAt = now()+30) {
    const requestId = crypto.randomUUID();
    this.ws.send(JSON.stringify({version:1,type,requestId,generation:this.generation,
      sessionId:this.id,expiresAt,payload}));
    return requestId;
  }

  async call(type, payload = {}, expect = 'ack') {
    if (this.closed || !this.commands.includes(type)) throw Error('unsupported_command');
    const id = this.send(type, payload);
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => this.end('timeout'), 20000);
      this.pending.set(id, {resolve, reject, expect, timer});
    });
  }

  end(reason = 'ended') {
    if (this.closed) return;
    this.closed = true;
    clearTimeout(this.timeout);
    clearTimeout(this.setupTimeout);
    clearInterval(this.monitor);
    this.rejectBind?.(Error(reason));
    for (const {timer,reject} of this.pending.values()) {
      clearTimeout(timer);
      reject(Error(reason));
    }
    this.pending.clear();
    if (this.ws?.readyState === WebSocket.OPEN) this.send('end', {});
    this.ws?.close();
    this.peer?.close();
    this.config = null;
    this.onEnd(reason);
  }

  createPeer() {
    if (this.closed || !this.host || this.peer || !this.config) throw Error('invalid_state');
    const pc = this.peer = new RTCPeerConnection(this.config);
    pc.addEventListener('connectionstatechange', () => {
      if (['closed','failed','disconnected'].includes(pc.connectionState)) this.end('closed');
      if (pc.connectionState === 'connected') {
        this.checkRoute();
        this.monitor ??= setInterval(() => this.checkRoute(), 3000);
      }
    });
    pc.addEventListener('datachannel', event => event.channel.close());
    return pc;
  }

  async checkRoute() {
    try {
      const stats = await this.peer.getStats();
      const reports = Array.from(stats.values());
      const transport = reports.find(s => s.type === 'transport' && s.selectedCandidatePairId);
      const pair = stats.get(transport?.selectedCandidatePairId) ||
        reports.find(s => s.type === 'candidate-pair' && s.nominated && s.state === 'succeeded');
      if (!pair || this.closed) return;
      const local = stats.get(pair.localCandidateId);
      const remote = stats.get(pair.remoteCandidateId);
      if (!local || !remote) return;
      if (this.policy === 'relay' && (local.candidateType !== 'relay' || remote.candidateType !== 'relay')) {
        return this.end('invalid_message');
      }
      this.onRoute(local.candidateType === 'relay' || remote.candidateType === 'relay'
        ? ('TURN ' + (local.relayProtocol || '').toUpperCase()).trim() : 'Напрямую');
    } catch { /* Stats can disappear while closing a peer. */ }
  }

  async status() {
    const result = await this.call('status', {}, 'status_result');
    if (!result.displays?.length) throw Error('no_display');
    this.setupTimeout = setTimeout(() => this.end('timeout'), 45000);
    this.host = {name:this.name, platform:'server', virtualDisplays:false,
      audio:result.audio, codecs:['H264'], displays:result.displays.map((id,i) =>
        ({id,name:'Экран ' + (i+1), primary:i===0, width:screen.width,height:screen.height,
          pixelWidth:screen.width,pixelHeight:screen.height}))};
    return this.host;
  }

  async offer(body) {
    const pc = this.peer;
    if (!pc || this.offered || body.switchDirection || body.displayID !== this.host.displays[0].id) throw Error('invalid_state');
    this.offered = true;
    // Send one snapshot. A blocked UDP route can keep ICE gathering long
    // after a usable TURN/TLS candidate has already been gathered.
    if (pc.iceGatheringState !== 'complete') {
      await new Promise(resolve => {
        const finish = () => {
          clearTimeout(timer);
          pc.removeEventListener('icegatheringstatechange', complete);
          resolve();
        };
        const complete = () => {
          if (pc.iceGatheringState === 'complete') finish();
        };
        const timer = setTimeout(finish, 5000);
        pc.addEventListener('icegatheringstatechange', complete);
        complete();
      });
    }
    if (this.closed) throw Error('closed');
    const sdp = candidateSDP(pc.localDescription.sdp, this.policy);
    await this.call('start');
    const answer = await this.call('offer', {sdp}, 'answer');
    return {sessionID:this.id, sdp:answer.sdp};
  }

  ready() {
    if (!this.closed && !this.active) {
      this.active = true;
      clearTimeout(this.setupTimeout);
      this.onReady();
    }
  }

  async api(path, method = 'GET', body) {
    if (this.closed) throw Error('closed');
    if (path === '/api/status' && method === 'GET') return this.host;
    if (path === '/api/offer' && method === 'POST') {
      try { return await this.offer(body); }
      catch (error) { this.end(error.message); throw error; }
    }
    const base = '/api/sessions/' + this.id;
    if (method === 'DELETE' && path === base) return this.end();
    if (!this.active) throw Error('invalid_state');
    if (method === 'GET' && path === base + '/stats') return this.call('stats', {}, 'stats_result');
    if (method === 'POST') {
      if (path === base + '/stream') return this.call('quality',
        {fps:body.fps, kbps:body.maxBitrateMbps ? body.maxBitrateMbps * 1000 : 8000});
      if (path === base + '/audio' && typeof body.enabled === 'boolean') return this.call('audio',{enabled:body.enabled});
      if (path === base + '/display' && this.host.displays.some(d=>d.id===body.displayId)) {
        return this.call('display', {displayId:body.displayId});
      }
    }
    throw Error('unsupported_command');
  }
}
