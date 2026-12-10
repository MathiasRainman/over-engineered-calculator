// The view half of Carry the One, shared by its two modes: game.js (in this
// browser, for visitors) and game-server.js (on the game service, for
// logged-in players, ADR 0008). A mode keeps the state and the rules; it hands
// the board a model of display strings, and the board draws it, patching the
// shop in place so a button keeps focus while the numbers change.
//
// The model:
//   digits, rate, total, calcs, presses, pressYield   display strings
//   note (optional): a short line after the rate
//   operators: [{ id, locked, owned, rate, price, discoverAt, affordable }]
//   upgrades:  [{ id, state: "locked"|"available"|"owned", price, affordable }]
// where rate, price and discoverAt are display strings too.
window.CarryTheOne = (function () {
  "use strict";

  // Names and blurbs; costs and rates belong to the mode.
  var OPERATORS = [
    { id: "add", key: "+", name: "Adder", blurb: "Adds one. Checks it twice." },
    { id: "mul", key: "×", name: "Multiplier", blurb: "Repeated addition, minus the repetition." },
    { id: "pow", key: "^", name: "Exponent", blurb: "Right-associative, as it should be." },
    { id: "fac", key: "!", name: "Factorial", blurb: "Gets out of hand fast. Capped at 1000." },
    { id: "relay", key: "↻", name: "Outbox relay", blurb: "Polls every 500 ms. Never drops a digit." },
    { id: "topic", key: "⇉", name: "Pub/Sub topic", blurb: "Delivers at least once. Often more." },
    { id: "svc", key: "▣", name: "Microservice", blurb: "Does one thing. Needs three others to do it." },
    { id: "adr", key: "§", name: "Decision record", blurb: "Produces digits by precedent." },
    { id: "dlq", key: "☠", name: "Dead-letter queue", blurb: "Keeps what nobody could read. It still counts." },
    { id: "otel", key: "◔", name: "Collector", blurb: "Counts the digits that count the digits." },
    { id: "gke", key: "☸", name: "Cluster", blurb: "Runs all of it. Takes a node away when you look elsewhere." }
  ];
  var UPGRADES = [
    { id: "carry", name: "Carry the one", effect: "Presses pay ×3" },
    { id: "exact", name: "Exact decimals", effect: "Adders ×2" },
    { id: "contract", name: "Contract first", effect: "Calculation bonus ×3" },
    { id: "prec", name: "Operator precedence", effect: "Multipliers ×2" },
    { id: "rassoc", name: "Right-associative", effect: "Exponents ×2" },
    { id: "bignum", name: "Arbitrary precision", effect: "Factorials ×2" },
    { id: "skip", name: "SKIP LOCKED", effect: "Outbox relays ×2" },
    { id: "idem", name: "Idempotent consumer", effect: "Everything ×1.5" },
    { id: "redeliver", name: "At least once", effect: "Pub/Sub topics ×2" },
    { id: "replica", name: "Second replica", effect: "Microservices ×2" },
    { id: "accepted", name: "Status: accepted", effect: "Decision records ×2" },
    { id: "replay", name: "Replay", effect: "Dead-letter queues ×2" }
  ];

  function find(list, id) {
    for (var i = 0; i < list.length; i++) if (list[i].id === id) return list[i];
    return { id: id, key: "?", name: id, blurb: "", effect: "" };
  }

  function make(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined) n.textContent = text;
    return n;
  }

  var reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  var navDigits = document.querySelector('[data-game="nav-digits"]');
  var toast = null;
  var toastTimer = null;

  // notify shows a toast of text and nodes and bumps the header badge.
  function notify(parts) {
    if (!toast) {
      toast = make("div", "toast");
      toast.setAttribute("role", "status");
      document.body.appendChild(toast);
    }
    toast.textContent = "";
    parts.forEach(function (p) { toast.appendChild(typeof p === "string" ? document.createTextNode(p) : p); });
    toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { toast.hidden = true; }, 4000);
    var badge = navDigits && navDigits.closest(".nav-digits");
    if (badge) {
      badge.classList.remove("is-bumped");
      void badge.offsetWidth;
      badge.classList.add("is-bumped");
    }
  }

  // feed sends charts.js read() once a second: { digits, rate, operators:
  // [{ id, rate }] } as numbers, approximate and only drawn; null skips.
  function feed(read) {
    setInterval(function () {
      var s = read();
      if (s) document.dispatchEvent(new CustomEvent("oec:game", { detail: { digits: s.digits, rate: s.rate,
        operators: s.operators.map(function (o) { var m = find(OPERATORS, o.id); return { name: m.name, key: m.key, rate: o.rate }; }) } }));
    }, 1000);
  }

  // bought is the log line for a purchase.
  function bought(kind, id) {
    return kind === "operator" ? find(OPERATORS, id).name + " hired." : find(UPGRADES, id).name + " bought.";
  }

  // board draws a model on every page: the header badge always, the game
  // page's panel when root is there. handlers: press(), buy(kind, id).
  function board(handlers) {
    var root = document.querySelector('[data-game="root"]');
    var liveDigits = document.querySelectorAll('[data-game="digits"], [data-game="nav-digits"]');
    var liveRate = document.querySelectorAll('[data-game="rate"]');
    var el = function (name) { return root && root.querySelector('[data-game="' + name + '"]'); };
    var v = {
      total: el("total"), calcs: el("calcs"), presses: el("presses"), yield: el("press-yield"), log: el("log"),
      gens: el("generators"), ups: el("upgrades"), press: el("press"), note: el("rate-note")
    };
    var shapeKey = "";

    function buildShop(m) {
      v.gens.textContent = "";
      m.operators.forEach(function (o) {
        var meta = find(OPERATORS, o.id);
        var li = make("li", "gen" + (o.locked ? " is-locked" : ""));
        li.appendChild(make("span", "gen-key", o.locked ? "?" : meta.key)).setAttribute("aria-hidden", "true");
        var body = make("div", "gen-body");
        var name = make("p", "gen-name", o.locked ? "Not yet discovered" : meta.name);
        if (!o.locked) name.appendChild(make("span", "gen-owned")).setAttribute("data-owned", o.id);
        body.appendChild(name);
        var blurb = make("p", "gen-blurb");
        if (o.locked) {
          blurb.textContent = "Shows up near " + o.discoverAt + " digits produced.";
        } else {
          blurb.appendChild(make("span", "gen-rate")).setAttribute("data-rate", o.id);
          blurb.appendChild(document.createTextNode(" · " + meta.blurb));
        }
        body.appendChild(blurb);
        li.appendChild(body);
        if (!o.locked) {
          var buy = make("button", "buy");
          buy.type = "button";
          buy.setAttribute("data-buy", o.id);
          li.appendChild(buy);
        }
        v.gens.appendChild(li);
      });

      v.ups.textContent = "";
      var available = m.upgrades.filter(function (u) { return u.state === "available"; });
      available.forEach(function (u) {
        var meta = find(UPGRADES, u.id);
        var li = make("li");
        var b = make("button", "upgrade");
        b.type = "button";
        b.setAttribute("data-upgrade", u.id);
        b.appendChild(make("span", "upgrade-name", meta.name));
        b.appendChild(make("span", "upgrade-effect", meta.effect));
        b.appendChild(make("span", "upgrade-cost", u.price + " digits"));
        b.setAttribute("aria-label", meta.name + ": " + meta.effect + ", for " + u.price + " digits");
        li.appendChild(b);
        v.ups.appendChild(li);
      });
      if (!available.length) {
        var bought = m.upgrades.filter(function (u) { return u.state === "owned"; }).length;
        v.ups.appendChild(make("li", "upgrade-none",
          bought ? bought + " of " + m.upgrades.length + " bought. More unlock as you grow." : "Upgrades unlock as you play. Try pressing = a few times."));
      }
    }

    function set(node, text) { if (node && node.textContent !== text) node.textContent = text; }

    function render(m) {
      liveDigits.forEach(function (n) { set(n, m.digits); });
      liveRate.forEach(function (n) { set(n, m.rate); });
      set(v.note, m.note || ""); // " · idle: half rate" and so on, when the mode has one
      if (!root) return;
      // Of all the operators, show those up to the first locked one, the teaser.
      var cut = m.operators.findIndex(function (o) { return o.locked; });
      if (cut >= 0) m.operators = m.operators.slice(0, cut + 1);
      // Rebuild only when what is listed changes; otherwise patch the text.
      var shape = m.operators.map(function (o) { return o.id + (o.locked ? "?" : ""); }).join() + "|" +
        m.upgrades.map(function (u) { return u.state.charAt(0) + (u.state === "available" ? u.price : ""); }).join();
      if (shape !== shapeKey) { shapeKey = shape; buildShop(m); }
      set(v.total, m.total);
      set(v.calcs, m.calcs);
      set(v.presses, m.presses);
      set(v.yield, m.pressYield);
      m.operators.forEach(function (o) {
        if (o.locked) return;
        var meta = find(OPERATORS, o.id);
        var b = v.gens.querySelector('[data-buy="' + o.id + '"]');
        set(b, "Buy · " + o.price);
        b.setAttribute("aria-label", "Buy " + meta.name + " for " + o.price + " digits");
        b.disabled = !o.affordable;
        set(v.gens.querySelector('[data-owned="' + o.id + '"]'), "×" + o.owned);
        set(v.gens.querySelector('[data-rate="' + o.id + '"]'), "+" + o.rate + "/s each");
      });
      m.upgrades.forEach(function (u) {
        var b = v.ups.querySelector('[data-upgrade="' + u.id + '"]');
        if (b) b.disabled = !u.affordable;
      });
    }

    if (root) {
      v.press.addEventListener("click", function () { handlers.press(); });
      root.addEventListener("click", function (evt) {
        var buy = evt.target.closest("[data-buy]");
        var up = evt.target.closest("[data-upgrade]");
        if (buy) handlers.buy("operator", buy.getAttribute("data-buy"));
        else if (up) handlers.buy("upgrade", up.getAttribute("data-upgrade"));
      });
    }

    return {
      root: root,
      el: el,
      render: render,
      // redraw forces a rebuild of the shop on the next render.
      redraw: function () { shapeKey = ""; },
      log: function (text) { if (v.log) v.log.textContent = text; },
      float: function (text) {
        if (reduceMotion.matches || !root) return;
        var f = make("span", "float", text);
        f.setAttribute("aria-hidden", "true");
        v.press.parentNode.appendChild(f);
        var gone = function () { if (f.parentNode) f.parentNode.removeChild(f); };
        f.addEventListener("animationend", gone);
        setTimeout(gone, 1500);
      }
    };
  }

  return {
    make: make,
    notify: notify,
    feed: feed,
    bought: bought,
    board: board,
    // serverMode: a logged-in player's game lives on the game service.
    serverMode: document.body.getAttribute("data-game-mode") === "server",
    // places: the runtime setting game.mantissa_places, for the browser game.
    places: Number(document.body.getAttribute("data-game-places") || 3)
  };
})();
