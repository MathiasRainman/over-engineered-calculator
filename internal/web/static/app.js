// The page's small behaviours; the calculator works through htmx alone.
//   1. Example chips fill the form and submit it.
//   2. Copy buttons copy the full result.
//   3. A successful calculation dispatches "oec:calculated" for game.js.
//   4. History rows: mark one that stopped polling; time the last sum.
//   5. The "How one sum travels" stepper.
//   6. The "members only" locks: a joke, the key or chip works anyway.
(function () {
  "use strict";

  var reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)");

  // ---------------------------------------------------------------- 1. chips
  document.addEventListener("click", function (evt) {
    var chip = evt.target.closest("[data-example]");
    if (!chip) return;
    var form = document.querySelector("form.calc");
    if (!form) return;
    form.elements.expression.value = chip.getAttribute("data-example");
    var angle = chip.getAttribute("data-angle") || "radians";
    var radio = form.querySelector('input[name=angle_unit][value="' + angle + '"]');
    if (radio) radio.checked = true;
    form.elements.precision.value = chip.getAttribute("data-precision") || "";
    form.requestSubmit();
  });

  // ----------------------------------------------------------------- 2. copy
  document.addEventListener("click", function (evt) {
    var btn = evt.target.closest("[data-copy]");
    if (!btn) return;
    var source = document.getElementById(btn.getAttribute("data-copy"));
    if (!source) return;
    var text = source.textContent.trim();
    var done = function () {
      btn.setAttribute("data-copied", "");
      btn.textContent = "Copied";
      setTimeout(function () {
        btn.removeAttribute("data-copied");
        btn.textContent = "Copy";
      }, 1600);
    };
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(done, function () { selectText(source); });
    } else {
      selectText(source);
    }
  });

  function selectText(node) {
    var range = document.createRange();
    range.selectNodeContents(node);
    var sel = window.getSelection();
    sel.removeAllRanges();
    sel.addRange(range);
  }

  // ------------------------------------------------- 3. calculation signal
  var result = document.getElementById("result");
  if (result) {
    new MutationObserver(function () {
      var ok = result.querySelector('.readout[data-outcome="ok"]');
      if (!ok) return;
      var value = ok.querySelector(".readout-value");
      document.dispatchEvent(new CustomEvent("oec:calculated", {
        detail: {
          result: value ? value.textContent.trim() : "",
          exact: ok.getAttribute("data-exact") === "true"
        }
      }));
    }).observe(result, { childList: true });
  }

  // ------------------------------------------------------ 4. history rows
  var sentAt = 0;
  var last = null;
  document.addEventListener("htmx:beforeRequest", function (evt) {
    if (evt.target.matches("form.calc")) sentAt = performance.now();
  });
  document.addEventListener("htmx:afterRequest", function (evt) {
    var t = evt.target;
    if (t.matches("form.calc") && evt.detail.successful && sentAt) {
      var ok = result && result.querySelector('.readout[data-outcome="ok"]');
      if (ok) {
        last = { id: ok.getAttribute("data-id"), answered: performance.now(), ms: performance.now() - sentAt };
        showLast();
      }
    }
    if (t.matches(".tape-row") && evt.detail.xhr.status === 286) {
      t.setAttribute("data-state", "late");
      var tag = t.querySelector(".tape-status");
      if (tag) tag.textContent = "not seen yet";
    }
  });
  document.addEventListener("htmx:load", function (evt) {
    var row = evt.detail.elt;
    if (last && last.stored === undefined && row.matches('.tape-row[data-state="stored"]') && row.getAttribute("data-id") === last.id) {
      last.stored = performance.now() - last.answered;
      showLast();
    }
  });

  // ------------------------------------------------------------ 6. locks
  var upsell = document.querySelector("[data-upsell]");
  var jokes = {
    "sqrt": "sqrt is a members-only feature. It worked anyway. Signing up is free and changes nothing about that.",
    "pi": "pi is reserved for members. You used it regardless, and it is still yours.",
    "!": "Factorial is members only. It ran anyway. No card is needed, because nothing is being sold.",
    "sin": "sin is for members. It worked. An account would add a name in the corner and little else.",
    "root": "n-th roots are members only. Yours was calculated anyway. We are a little embarrassed.",
    "digits": "That many digits is a members-only perk. You received every one of them."
  };
  if (upsell) {
    document.addEventListener("click", function (evt) {
      var lock = evt.target.closest("[data-lock]");
      if (!lock || !jokes[lock.getAttribute("data-lock")]) return;
      var link = document.createElement("a");
      link.href = "/auth/login";
      link.textContent = "Sign up or log in";
      var close = document.createElement("button");
      close.type = "button";
      close.textContent = "Dismiss";
      upsell.replaceChildren(jokes[lock.getAttribute("data-lock")] + " ", link, " ", close);
    });
    upsell.addEventListener("click", function (evt) {
      if (evt.target.matches("button")) upsell.replaceChildren();
    });
  }

  // ------------------------------------------------------------- 5. route
  var route = document.querySelector(".route");
  var live = route && route.querySelector('[data-route="live"]');
  function showLast() {
    if (!live || !last) return;
    var s = "Your last sum (id …" + last.id.slice(-12) + "): answered in " + Math.round(last.ms) + " ms";
    s += last.stored === undefined ? "; waiting for history." :
      "; seen in history " + (last.stored / 1000).toFixed(1) + " s later (the page checks once a second).";
    live.textContent = s;
    live.hidden = false;
  }
  if (!route) return;

  var CLOCK = ["t = 0 ms", "t ≈ 2 ms · 201 sent", "t ≤ 500 ms", "t ≈ 500 ms", "t < 1 s · stored"];
  var stops = route.querySelectorAll(".stop");
  var clock = route.querySelector('[data-route="clock"]');
  var playBtn = route.querySelector('[data-route="play"]');
  var step = 1;
  var timer = null;
  var autoStarted = false;

  function show(n) {
    step = ((n - 1 + stops.length) % stops.length) + 1;
    route.setAttribute("data-step", String(step));
    stops.forEach(function (li, i) {
      var k = i + 1;
      if (k === step) li.setAttribute("aria-current", "step");
      else li.removeAttribute("aria-current");
      li.setAttribute("data-state", k < step ? "done" : k === step ? "current" : "todo");
    });
    if (clock) clock.textContent = CLOCK[step - 1];
  }

  function play() {
    if (timer) return;
    playBtn.setAttribute("aria-pressed", "true");
    playBtn.textContent = "Pause";
    // One pass: from the last stop it starts over, and it stops there.
    if (step === stops.length) show(1);
    timer = setInterval(function () {
      show(step + 1);
      if (step === stops.length) pause();
    }, 1700);
  }

  function pause() {
    clearInterval(timer);
    timer = null;
    playBtn.setAttribute("aria-pressed", "false");
    playBtn.textContent = "Play";
  }

  route.addEventListener("click", function (evt) {
    var t = evt.target.closest("[data-route], [data-route-go]");
    if (!t) return;
    var go = t.getAttribute("data-route-go");
    var action = t.getAttribute("data-route");
    if (go) { pause(); show(+go); }
    else if (action === "next") { pause(); show(step + 1); }
    else if (action === "play") { timer ? pause() : play(); }
  });

  show(1);

  // Start once when the diagram scrolls into view, unless motion is reduced.
  if ("IntersectionObserver" in window && !reduceMotion.matches) {
    new IntersectionObserver(function (entries, obs) {
      if (entries[0].isIntersecting && !autoStarted) {
        autoStarted = true;
        play();
        obs.disconnect();
      }
    }, { threshold: 0.5 }).observe(route);
  }
})();
