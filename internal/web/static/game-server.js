// Carry the One for a logged-in player (ADR 0008). The game lives on the
// game service: this page shows its state and sends presses, purchases and
// refactors through the gateway's /web/game routes, which carry the
// session. Amounts arrive as magnitude values with their display text; the
// page shows the text and never computes with them. charts.js gets
// approximate numbers for drawing only. game-kit.js draws the board.
(function () {
  "use strict";

  var kit = window.CarryTheOne;
  if (!kit.serverMode) return;

  var POLL_MS = 2000;
  var FLUSH_MS = 400;
  var state = null;
  var pending = 0; // presses not sent yet
  var sending = false;

  // ----------------------------------------------------------------- server

  function call(method, path, body, keepalive) {
    var opts = { method: method, credentials: "same-origin", headers: { Accept: "application/json" }, keepalive: !!keepalive };
    if (body !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    return fetch("/web/game" + path, opts).then(function (resp) {
      return resp.json().catch(function () { return {}; }).then(function (data) {
        return { ok: resp.ok, status: resp.status, data: data };
      });
    });
  }

  function refresh() {
    return call("GET", "").then(function (r) {
      if (r.ok) show(r.data);
    }).catch(function () { board.log("The game service did not answer. Retrying."); });
  }

  // flush sends the presses made since the last batch; the server caps them.
  // A failed batch is put back unless refused (4xx); on leaving the page it
  // goes as keepalive, which navigation does not cancel.
  function flush(leaving) {
    if ((sending && !leaving) || pending === 0) return;
    var count = Math.min(pending, 1000);
    pending -= count;
    sending = true;
    call("POST", "/presses", { count: count }, leaving).then(function (r) {
      if (r.ok) {
        show(r.data.game);
        if (r.data.accepted < count) board.log("The server counts at most 20 presses a second.");
      } else if (r.status >= 500) pending += count;
    }).catch(function () { pending += count; board.log("A press did not reach the server."); }).then(function () { sending = false; });
  }

  // ------------------------------------------------------------------- view

  var board = kit.board({
    press: function () {
      pending++;
      if (state) board.float("+" + state.press_yield.display);
    },
    buy: function (kind, id) {
      flush();
      call("POST", "/purchases", { kind: kind, id: id }).then(function (r) {
        if (r.ok) {
          show(r.data);
          board.log(kit.bought(kind, id));
        } else {
          board.log(r.data.detail || "The purchase did not go through.");
          refresh();
        }
      }).catch(function () { board.log("The purchase did not reach the server."); });
    }
  });
  var refactorButton = board.el("refactor");
  var achievementList = board.el("achievements");
  var leaderboardList = board.el("leaderboard");

  // approx is an amount as a JavaScript number, for charts only.
  function approx(a) { return Number(a.mantissa + "e" + a.exponent); }

  // model turns the server's state into the board's.
  function model(s) {
    return {
      digits: s.balance.display, rate: s.rate_now.display, total: s.total_produced.display, calcs: String(s.calculations),
      presses: String(s.presses), pressYield: s.press_yield.display,
      note: { idle: " · idle: half rate", away: " · away: stopped" }[s.presence] || "",
      operators: s.operators.map(function (o) {
        return { id: o.id, locked: !o.discovered, owned: o.owned, rate: o.rate_each.display, price: o.price.display,
          discoverAt: o.discover_at.display, affordable: o.affordable };
      }),
      upgrades: s.upgrades.map(function (u) { return { id: u.id, state: u.state, price: u.price.display, affordable: u.affordable }; })
    };
  }

  function show(s) {
    var before = state;
    state = s;
    board.render(model(s));
    if (before && s.calculations > before.calculations) {
      var n = s.calculations - before.calculations;
      kit.notify([kit.make("strong", "", n === 1 ? "A calculation paid out" : n + " calculations paid out"), ". Balance " + s.balance.display + "."]);
      board.log("Calculation bonus received. Balance " + s.balance.display + ".");
    }
    if (!board.root) return;
    board.el("refactor-threshold").textContent = s.refactor.threshold.display;
    board.el("multiplier").textContent = s.multiplier.display;
    refactorButton.disabled = !s.refactor.ready;
    refactorButton.textContent = s.refactor.ready ? "Refactor for ×" + s.refactor.next_multiplier.display : "Refactor";
    var titles = s.achievements.map(function (a) { return a.title; }).join("\n");
    if (achievementList.getAttribute("data-shown") !== titles) {
      achievementList.setAttribute("data-shown", titles);
      achievementList.textContent = "";
      s.achievements.forEach(function (a) { achievementList.appendChild(kit.make("li", "achievement", a.title)); });
      if (!s.achievements.length) achievementList.appendChild(kit.make("li", "upgrade-none", "Make a real calculation on the calculator."));
    }
  }

  function leaderboard() {
    if (!leaderboardList) return;
    call("GET", "/leaderboard?limit=10").then(function (r) {
      if (!r.ok) return;
      var me = document.querySelector(".nav-user");
      leaderboardList.textContent = "";
      r.data.entries.forEach(function (e) {
        leaderboardList.appendChild(kit.make("li", me && me.textContent === e.username ? "is-me" : "", e.username + " · " + e.total_produced.display));
      });
      if (!r.data.entries.length) leaderboardList.appendChild(kit.make("li", "upgrade-none", "Nobody yet."));
    }).catch(function () { /* the next round tries again */ });
  }

  // ----------------------------------------------------------------- events

  if (refactorButton) refactorButton.addEventListener("click", function () {
    if (!window.confirm("Refactor? Your digits, operators and upgrades go; the multiplier doubles.")) return;
    call("POST", "/refactor").then(function (r) {
      if (!r.ok) { board.log(r.data.detail || "Not ready to refactor yet."); return; }
      show(r.data);
      board.log("Refactored. Multiplier ×" + r.data.multiplier.display + ".");
      leaderboard();
    }).catch(function () { board.log("The refactor did not reach the server."); });
  });

  // The server pays a real calculation from its event; look a little later.
  document.addEventListener("oec:calculated", function () {
    setTimeout(refresh, 800);
    setTimeout(refresh, 2500);
  });

  // ------------------------------------------------------------------- loop

  // Polling settles the game on the server, so only the game page polls.
  setInterval(function () { flush(false); }, FLUSH_MS);
  if (board.root) setInterval(function () { if (!document.hidden && !sending) refresh(); }, POLL_MS);
  setInterval(function () { if (!document.hidden) leaderboard(); }, 30000);
  document.addEventListener("visibilitychange", function () { if (document.hidden) flush(true); else refresh(); });
  window.addEventListener("pagehide", function () { flush(true); });

  kit.feed(function () {
    return state && { digits: approx(state.balance), rate: approx(state.rate_now),
      operators: state.operators.filter(function (o) { return o.discovered; }).map(function (o) { return { id: o.id, rate: approx(o.rate) }; }) };
  });

  refresh().then(function () {
    if (state) board.log("Your game is kept on the server. Operators produce digits even while you are away.");
  });
  leaderboard();
})();
