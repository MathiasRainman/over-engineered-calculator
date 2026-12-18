// A stand-in for the browser, just big enough for the page scripts under
// test. Each script runs unchanged in a fresh node:vm context whose globals
// are the fakes below; anything a script touches that is not here fails the
// test with a ReferenceError, which is the cue to add it.
import { readFileSync } from "node:fs";
import vm from "node:vm";

const staticDir = new URL("../static/", import.meta.url);

// eventTarget gives an object addEventListener and dispatchEvent.
function eventTarget(target) {
  const listeners = new Map();
  target.addEventListener = (type, listener) => {
    if (!listeners.has(type)) listeners.set(type, []);
    listeners.get(type).push(listener);
  };
  target.dispatchEvent = (event) => {
    for (const listener of listeners.get(event.type) || []) listener(event);
    return true;
  };
  return target;
}

// element is a node with attributes and events; selectors maps the CSS
// selectors its querySelector answers to other elements.
export function element(fields = {}, selectors = {}) {
  const attributes = new Map();
  return eventTarget({
    hidden: false,
    ...fields,
    getAttribute: (name) => (attributes.has(name) ? attributes.get(name) : null),
    setAttribute: (name, value) => attributes.set(name, String(value)),
    removeAttribute: (name) => attributes.delete(name),
    querySelector: (selector) => selectors[selector] || null,
    querySelectorAll: () => [],
  });
}

// clock runs setTimeout and setInterval on fake time, moved by tick.
function fakeClock() {
  let now = 0;
  let nextId = 1;
  const timers = new Map();
  const add = (callback, delay, repeat) => {
    const id = nextId++;
    timers.set(id, { callback, delay: delay || 0, due: now + (delay || 0), repeat });
    return id;
  };
  return {
    now: () => now,
    setTimeout: (callback, delay) => add(callback, delay, false),
    setInterval: (callback, delay) => add(callback, delay, true),
    clear: (id) => timers.delete(id),
    tick(duration) {
      const end = now + duration;
      for (;;) {
        let next = null;
        for (const [id, timer] of timers) {
          if (timer.due <= end && (!next || timer.due < next[1].due)) next = [id, timer];
        }
        if (!next) break;
        const [id, timer] = next;
        now = timer.due;
        if (timer.repeat) timer.due += Math.max(timer.delay, 1);
        else timers.delete(id);
        timer.callback();
      }
      now = end;
    },
  };
}

// storage is localStorage over a Map; broken makes every call throw, as in
// a browser with storage turned off.
export function storage(entries = {}, broken = false) {
  const items = new Map(Object.entries(entries));
  const guard = () => {
    if (broken) throw new Error("storage is off");
  };
  return {
    items,
    getItem: (key) => (guard(), items.has(key) ? items.get(key) : null),
    setItem: (key, value) => (guard(), items.set(key, String(value))),
    removeItem: (key) => (guard(), items.delete(key)),
  };
}

// fakeKit stands in for game-kit.js (window.CarryTheOne). It keeps the
// handlers the game gives its board, so a test can press "=".
export function fakeKit({ serverMode, places = 3 }) {
  const kit = {
    serverMode,
    places,
    handlers: null,
    model: null,
    logs: [],
    board(handlers) {
      kit.handlers = handlers;
      return {
        root: null,
        el: () => null,
        render: (model) => { kit.model = model; },
        redraw() {},
        log: (text) => kit.logs.push(text),
        float() {},
      };
    },
    feed() {},
    notify() {},
    make() {},
    bought: () => "",
  };
  return kit;
}

// loadPage runs the named scripts from internal/web/static in a new page.
// answer(request) gives fetch its response as { status, body }; it may
// throw for a request that never reaches the server.
export function loadPage({ scripts, kit, localStorage = storage(), answer = () => ({ status: 404, body: {} }), selectors = {} }) {
  const clock = fakeClock();
  const requests = [];
  const document = eventTarget({
    hidden: false,
    body: element(),
    documentElement: element(),
    querySelector: (selector) => selectors[selector] || null,
    querySelectorAll: () => [],
  });
  const page = eventTarget({
    document,
    localStorage,
    CarryTheOne: kit,
    setTimeout: clock.setTimeout,
    setInterval: clock.setInterval,
    clearTimeout: clock.clear,
    clearInterval: clock.clear,
    performance: { now: clock.now },
    confirm: () => true,
    fetch(url, options = {}) {
      const request = {
        url,
        method: options.method || "GET",
        keepalive: options.keepalive === true,
        credentials: options.credentials,
        headers: options.headers || {},
        body: options.body === undefined ? undefined : JSON.parse(options.body),
      };
      requests.push(request);
      return Promise.resolve()
        .then(() => answer(request))
        .then(({ status, body }) => ({
          ok: status >= 200 && status < 300,
          status,
          json: () => Promise.resolve(body),
        }));
    },
  });
  page.window = page;
  const context = vm.createContext(page);
  for (const name of scripts) {
    const url = new URL(name, staticDir);
    vm.runInContext(readFileSync(url, "utf8"), context, { filename: url.pathname });
  }
  return {
    page,
    document,
    clock,
    requests,
    // hide and show switch the tab away and back.
    hide() {
      document.hidden = true;
      document.dispatchEvent({ type: "visibilitychange" });
    },
    show() {
      document.hidden = false;
      document.dispatchEvent({ type: "visibilitychange" });
    },
    // leave fires pagehide, as closing the page or navigating away does.
    leave: () => page.dispatchEvent({ type: "pagehide", persisted: false }),
  };
}

// settle lets every pending promise run.
export async function settle() {
  for (let round = 0; round < 5; round++) await new Promise((resolve) => setImmediate(resolve));
}
