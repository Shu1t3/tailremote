const key = 'tailremote.book.v1.';
export const local = {
  read(name, fallback) {
    try { return JSON.parse(localStorage.getItem(key + name)) ?? fallback; }
    catch { return fallback; }
  },
  save(name, value) {
    try {
      if (value === null) localStorage.removeItem(key + name);
      else localStorage.setItem(key + name, JSON.stringify(value));
      return true;
    } catch { return false; }
  }
};

export class Book {
  folders = new Map();
  entries = new Map();
  devices = new Map();
  cursor = null;
  online = false;
  updated = 0;
  expires = 0;
  cacheSeconds = 0;
  generation = 0;
  pending = Promise.resolve();

  constructor(changed, signedOut) {
    this.changed = changed;
    this.signedOut = signedOut;
  }

  clear(message = '') {
    this.generation++;
    this.folders.clear();
    this.entries.clear();
    this.devices.clear();
    this.cursor = null;
    this.online = false;
    this.updated = this.expires = 0;
    local.save('snapshot', null);
    this.signedOut(message);
  }

  async request(path, method = 'GET', body, headers = {}) {
    const generation = this.generation;
    const response = await fetch('/api/v1/' + path, {
      method, cache: 'no-store', signal: AbortSignal.timeout(10000),
      headers: body ? {...headers, 'Content-Type': 'application/json'} : headers,
      body: body && JSON.stringify(body)
    });
    const data = response.status === 204 ? null : await response.json();
    if (generation !== this.generation) throw new DOMException('Session changed', 'AbortError');
    if (!response.ok) {
      if (response.status === 401 && path !== 'auth') this.clear();
      throw Object.assign(new Error(data?.code), {status: response.status, current: data?.current});
    }
    if (path === 'auth' || (path === 'sessions/current' && method === 'GET')) {
      this.expires = data.expiresAt * 1000;
    }
    if (response.headers.has('X-Book-Cache-Seconds')) {
      this.cacheSeconds = Number(response.headers.get('X-Book-Cache-Seconds')) || 0;
      if (!this.cacheSeconds) local.save('snapshot', null);
    }
    return data;
  }

  async start(secret) {
    try {
      if (secret === undefined) await this.request('sessions/current');
      else await this.request('auth', 'POST', {secret});
    } catch (error) {
      if (error.status || secret !== undefined) throw error;
      const cached = local.read('snapshot');
      if (!cached || cached.expires <= Date.now()) {
        this.clear('Нет связи с сервером. Повторите вход позже.');
        return;
      }
      this.cacheSeconds = 86400;
      this.updated = cached.updated;
      this.expires = cached.expires;
      this.devices = new Map((cached.devices ?? []).map(d => [d.id, d]));
      this.apply(cached);
      this.changed();
      return;
    }
    await this.refresh(true);
  }

  apply(page) {
    for (const folder of page.folders) this.folders.set(folder.id, folder);
    for (const entry of page.entries) this.entries.set(entry.id, entry);
    for (const id of page.deletedFolders ?? []) this.folders.delete(id);
    for (const id of page.deletedEntries ?? []) this.entries.delete(id);
    this.cursor = page.cursor;
  }

  // Serialise polling and refreshes following a save. A late response cannot
  // repopulate the book after logout, or move its cursor backwards.
  refresh(full = false) {
    const generation = this.generation;
    const sync = async () => {
      if (generation !== this.generation) return;
      if (Date.now() >= this.expires) return this.clear('Срок сеанса истёк.');
      const previous = this.cursor;
      const wasOnline = this.online;
      try {
        if (!this.online && this.cursor !== null) {
          await this.request('sessions/current');
          full = true;
        }
        // Apply a complete batch at once. An interrupted multi-page move must
        // not expose a half-updated folder tree.
        const pages = [];
        const reset = this.cursor === null || full;
        if (reset) {
          pages.push(await this.request('snapshot'));
        } else {
          let cursor = this.cursor;
          do {
            const page = await this.request('changes?after=' + cursor);
            pages.push(page);
            cursor = page.cursor;
          } while (pages.at(-1).more);
        }
        // Heartbeats can change without advancing the address-book cursor.
        // An older server may only support manual bookmarks.
        const {devices} = await this.request('devices').catch(error => {
          if (error.status === 404) return {devices: []};
          throw error;
        });
        if (generation !== this.generation) return;
        const registryChanged = JSON.stringify([...this.devices.values()]) !== JSON.stringify(devices);
        this.devices = new Map(devices.map(d => [d.id, d]));
        if (reset) {
          this.entries.clear();
          this.folders.clear();
        }
        for (const page of pages) this.apply(page);
        this.updated = Date.now();
        this.online = true;
        if (this.cacheSeconds && (registryChanged || !wasOnline || previous !== this.cursor)) {
          const saved = local.save('snapshot', {
            updated: this.updated, expires: Math.min(this.expires, this.updated + this.cacheSeconds * 1000),
            cursor: this.cursor, devices, folders: [...this.folders.values()], entries: [...this.entries.values()]
          });
          if (!saved) local.save('snapshot', null);
        }
        if (reset || registryChanged || !wasOnline || previous !== this.cursor) this.changed();
      } catch (error) {
        if (generation !== this.generation) return;
        if (error.status === 410 && this.cursor !== null) {
          this.entries.clear();
          this.folders.clear();
          this.cursor = null;
          local.save('snapshot', null);
          return sync();
        }
        if (!this.cacheSeconds || this.cursor === null) {
          return this.clear('Не удалось загрузить книгу. Повторите вход.');
        }
        this.online = false;
        this.changed();
      }
    };
    this.pending = this.pending.then(sync, sync);
    return this.pending;
  }
}
