// Carry the One: a small idle game about digits, for visitors who are not
// logged in. Client-side only; state lives in localStorage under STORE_KEY.
// It runs on every page, so the header badge counts and a real calculation
// pays; the shop is on /game. A logged-in player's game is the server's
// (ADR 0008), run by game-server.js with the same rules; both draw
// through game-kit.js.
//
// Rules:
// - Press "=" for digits. Operators produce digits every second.
// - An operator's price grows by 15% with each one you own, unrounded.
// - Upgrades are one-off multipliers that unlock as you play.
// - Each real calculation pays 30 s of production plus 10 per digit of the
//   answer (at least 25), doubled when the answer is exact.
// - Away time pays half rate, up to 8 hours.
// - Numbers print like magnitude's to_suffix(PLACES, Standard): 1.500K,
//   12.345M, then 1.000e27 once the suffixes run out. PLACES is the runtime
//   setting game.mantissa_places, 3 by default, passed by the page. The
//   timings are this file's own and do not follow the server's settings.
(function () {
  "use strict";

  var kit = window.CarryTheOne;
  if (kit.serverMode) return;

  var STORE_KEY = "oec.carry-the-one.v1";
  var GROWTH = 1.15;
  var OFFLINE_RATE = 0.5;
  var OFFLINE_CAP_S = 8 * 3600;
  var PLACES = kit.places;

  // Costs and rates by id; names and blurbs are the kit's.
  var GENERATORS = [
    { id: "add", cost: 10, rate: 0.5 },
    { id: "mul", cost: 100, rate: 4 },
    { id: "pow", cost: 1200, rate: 25 },
    { id: "fac", cost: 13000, rate: 140 },
    { id: "relay", cost: 140000, rate: 800 },
    { id: "topic", cost: 1.5e6, rate: 4500 },
    { id: "svc", cost: 2e7, rate: 26000 },
    { id: "adr", cost: 3.3e8, rate: 150000 },
    { id: "dlq", cost: 5.1e9, rate: 900000 },
    { id: "otel", cost: 7.5e10, rate: 5400000 },
    { id: "gke", cost: 1.1e12, rate: 33000000 }
  ];

  var UPGRADES = [
    { id: "carry", cost: 50, ready: function (s) { return s.presses >= 5; } },
    { id: "exact", cost: 300, ready: function (s) { return s.owned.add >= 5; } },
    { id: "contract", cost: 2000, ready: function (s) { return s.calcs >= 2; } },
    { id: "prec", cost: 2500, ready: function (s) { return s.owned.mul >= 5; } },
    { id: "rassoc", cost: 25000, ready: function (s) { return s.owned.pow >= 5; } },
    { id: "bignum", cost: 250000, ready: function (s) { return s.owned.fac >= 5; } },
    { id: "skip", cost: 2.5e6, ready: function (s) { return s.owned.relay >= 5; } },
    { id: "idem", cost: 1e7, ready: function (s) { return s.owned.topic >= 3; } },
    { id: "redeliver", cost: 2.5e7, ready: function (s) { return s.owned.topic >= 5; } },
    { id: "replica", cost: 3e8, ready: function (s) { return s.owned.svc >= 5; } },
    { id: "accepted", cost: 5e9, ready: function (s) { return s.owned.adr >= 5; } },
    { id: "replay", cost: 8e10, ready: function (s) { return s.owned.dlq >= 5; } }
  ];

  var GEN_UPGRADE = { add: "exact", mul: "prec", pow: "rassoc", fac: "bignum", relay: "skip",
    topic: "redeliver", svc: "replica", adr: "accepted", dlq: "replay" };

  // --------------------------------------------------------------- format

  var SUFFIXES = ["", "K", "M", "B", "T", "Qa", "Qi", "Sx", "Sp"];

  // Like magnitude's to_suffix(PLACES, Standard). Below 1000 the game shows
  // whole numbers (counters), one decimal (rates) or, for 3, PLACES places
  // (prices).
  function fmt(n, small) {
    if (!isFinite(n)) return n > 0 ? "inf" : "NaN";
    if (n < 0) return "-" + fmt(-n, small);
    if (n < 999.5) {
      if (small === 3) return n.toFixed(PLACES); // prices, like the server's
      if (small) return (Math.round(n * 10) / 10).toString();
      return Math.floor(n).toString();
    }
    var e3 = Math.floor(Math.log10(n) / 3);
    var text = (n / Math.pow(1000, e3)).toFixed(PLACES);
    if (parseFloat(text) >= 1000) { e3++; text = (n / Math.pow(1000, e3)).toFixed(PLACES); }
    if (e3 < SUFFIXES.length) return text + SUFFIXES[e3];
    var exp = Math.floor(Math.log10(n));
    var mant = (n / Math.pow(10, exp)).toFixed(PLACES);
    if (parseFloat(mant) >= 10) { exp++; mant = (n / Math.pow(10, exp)).toFixed(PLACES); }
    return mant + "e" + exp;
  }

  // ---------------------------------------------------------------- state

  function fresh() {
    var owned = {};
    GENERATORS.forEach(function (g) { owned[g.id] = 0; });
    return { digits: 0, total: 0, presses: 0, calcs: 0, owned: owned, upgrades: {}, savedAt: Date.now() };
  }

  function load() {
    var s = fresh();
    try {
      var raw = localStorage.getItem(STORE_KEY);
      if (raw) {
        var saved = JSON.parse(raw);
        ["digits", "total", "presses", "calcs", "savedAt"].forEach(function (k) {
          if (typeof saved[k] === "number" && isFinite(saved[k]) && saved[k] >= 0) s[k] = saved[k];
        });
        GENERATORS.forEach(function (g) {
          var n = saved.owned && saved.owned[g.id];
          if (typeof n === "number" && n >= 0) s.owned[g.id] = Math.floor(n);
        });
        UPGRADES.forEach(function (u) {
          if (saved.upgrades && saved.upgrades[u.id] === true) s.upgrades[u.id] = true;
        });
      }
    } catch (err) { /* private mode or bad data: start fresh */ }
    return s;
  }

  function save() {
    state.savedAt = Date.now();
    try { localStorage.setItem(STORE_KEY, JSON.stringify(state)); } catch (err) { /* ignore */ }
  }

  var state = load();

  // ----------------------------------------------------------------- rules

  function cost(g) { return g.cost * Math.pow(GROWTH, state.owned[g.id]); }

  function eachRate(g) {
    var r = g.rate;
    if (GEN_UPGRADE[g.id] && state.upgrades[GEN_UPGRADE[g.id]]) r *= 2;
    if (state.upgrades.idem) r *= 1.5;
    return r;
  }

  function genRate(g) { return eachRate(g) * state.owned[g.id]; }

  function rate() {
    return GENERATORS.reduce(function (sum, g) { return sum + genRate(g); }, 0);
  }

  function pressYield() {
    return (1 + rate() * 0.05) * (state.upgrades.carry ? 3 : 1);
  }

  function calcBonus(detail) {
    var digits = (detail.result.match(/[0-9]/g) || []).length;
    var b = Math.max(25, 30 * rate() + 10 * digits);
    if (detail.exact) b *= 2;
    if (state.upgrades.contract) b *= 3;
    return b;
  }

  function earn(n) {
    state.digits += n;
    state.total += n;
  }

  function upgradeState(u) {
    if (state.upgrades[u.id]) return "owned";
    return u.ready(state) ? "available" : "locked";
  }

  // The board's model. An operator is known when it is the first, owned,
  // after an owned one, or half its first price has been produced.
  function model() {
    var ops = GENERATORS.map(function (g, i) {
      var known = i === 0 || state.owned[g.id] > 0 || state.owned[GENERATORS[i - 1].id] > 0 || state.total >= g.cost * 0.5;
      var c = cost(g);
      return { id: g.id, locked: !known, owned: state.owned[g.id], rate: fmt(eachRate(g), true), price: fmt(c, 3),
        discoverAt: fmt(g.cost * 0.5), affordable: state.digits >= c };
    });
    return {
      digits: fmt(state.digits), rate: fmt(rate(), true), total: fmt(state.total), calcs: fmt(state.calcs),
      presses: fmt(state.presses), pressYield: fmt(pressYield(), true), operators: ops,
      upgrades: UPGRADES.map(function (u) {
        return { id: u.id, state: upgradeState(u), price: fmt(u.cost, 3), affordable: state.digits >= u.cost };
      })
    };
  }

  // ----------------------------------------------------------------- view

  var board = kit.board({
    press: function () {
      var y = pressYield();
      earn(y);
      state.presses++;
      board.float("+" + fmt(y, true));
      render();
    },
    buy: function (kind, id) {
      if (kind === "operator") {
        var g = GENERATORS.filter(function (x) { return x.id === id; })[0];
        var c = cost(g);
        if (state.digits < c) return;
        state.digits -= c;
        state.owned[g.id]++;
      } else {
        var u = UPGRADES.filter(function (x) { return x.id === id; })[0];
        if (state.digits < u.cost || upgradeState(u) !== "available") return;
        state.digits -= u.cost;
        state.upgrades[u.id] = true;
      }
      board.log(kit.bought(kind, id));
      render();
      save();
    }
  });

  function render() { board.render(model()); }

  var reset = board.el("reset");
  if (reset) reset.addEventListener("click", function () {
    if (!window.confirm("Reset Carry the One? Your digits go back to zero.")) return;
    state = fresh();
    save();
    board.log("A clean slate. Press = to begin.");
    board.redraw();
    render();
  });

  document.addEventListener("oec:calculated", function (evt) {
    var b = calcBonus(evt.detail);
    earn(b);
    state.calcs++;
    var strong = kit.make("strong", "", "+" + fmt(b) + " digits");
    kit.notify([strong, " for a real calculation" + (evt.detail.exact ? ", doubled for being exact." : ".")]);
    board.log("Calculation bonus: +" + fmt(b) + " digits.");
    render();
    save();
  });

  // ------------------------------------------------------------------ loop

  var elapsed = Math.min(Math.max((Date.now() - state.savedAt) / 1000, 0), OFFLINE_CAP_S);
  var away = rate() * elapsed * OFFLINE_RATE;
  if (away >= 1) {
    earn(away);
    board.log("While you were away your operators made " + fmt(away) + " digits, at half rate.");
  }

  var last = performance.now();
  setInterval(function () {
    var now = performance.now();
    earn(rate() * (now - last) / 1000);
    last = now;
    render();
  }, 100);

  kit.feed(function () {
    return { digits: state.digits, rate: rate(), operators: GENERATORS.map(function (g) { return { id: g.id, rate: genRate(g) }; }) };
  });

  setInterval(save, 5000);
  document.addEventListener("visibilitychange", function () { if (document.hidden) save(); });
  window.addEventListener("pagehide", save);
  // Another tab saved: carry on from its state.
  window.addEventListener("storage", function (evt) {
    if (evt.key !== STORE_KEY) return;
    state = load();
    board.redraw();
    render();
  });

  render();
})();
