// The game page's charts: digits and digits per second over this visit,
// and production per operator. Fed by the "oec:game" event of game-kit.js.
(function () {
  "use strict";

  var box = document.querySelector("[data-charts]");
  if (!box) return;
  var SVG = "http://www.w3.org/2000/svg";
  var W = 320, H = 120, PAD = 4, KEEP = 300, EVERY = 2;
  var series = { digits: [], rate: [] };
  var tick = 0;

  function fmt(n) {
    if (n < 1000) return String(Math.round(n * 10) / 10);
    return n.toPrecision(4).replace(/e\+?/, "e");
  }

  function svg(tag, attrs) {
    var n = document.createElementNS(SVG, tag);
    for (var k in attrs) n.setAttribute(k, attrs[k]);
    return n;
  }

  // line draws one series as a polyline over a baseline, scaled from zero to its peak.
  function line(name, label) {
    var pts = series[name];
    var chart = box.querySelector('[data-chart="' + name + '"]');
    var note = box.querySelector('[data-chart-note="' + name + '"]');
    if (pts.length < 2) return;
    var peak = Math.max.apply(null, pts);
    var max = peak || 1;
    var step = (W - 2 * PAD) / (Math.min(Math.max(pts.length, 30), KEEP) - 1);
    var x0 = W - PAD - step * (pts.length - 1);
    var d = pts.map(function (v, i) {
      return (x0 + i * step).toFixed(1) + "," + (H - PAD - (v / max) * (H - 2 * PAD)).toFixed(1);
    }).join(" ");
    chart.textContent = "";
    chart.appendChild(svg("line", { class: "chart-axis", x1: 0, y1: H - PAD, x2: W, y2: H - PAD, "vector-effect": "non-scaling-stroke" }));
    chart.appendChild(svg("polyline", { class: "chart-line", points: d, "vector-effect": "non-scaling-stroke" }));
    var now = pts[pts.length - 1];
    var secs = (pts.length - 1) * EVERY;
    var text = label + ": " + fmt(now) + " now, peak " + fmt(peak) + ", over the last " + secs + " s.";
    chart.setAttribute("aria-label", text);
    note.textContent = text;
  }

  function bars(ops) {
    var list = box.querySelector('[data-chart="operators"]');
    var note = box.querySelector('[data-chart-note="operators"]');
    var busy = ops.filter(function (o) { return o.rate > 0; });
    list.textContent = "";
    note.hidden = busy.length > 0;
    var max = Math.max.apply(null, busy.map(function (o) { return o.rate; }));
    busy.forEach(function (o) {
      var li = document.createElement("li");
      var name = document.createElement("span");
      name.className = "bar-name";
      name.textContent = o.key + " " + o.name;
      var value = document.createElement("span");
      value.className = "bar-value";
      value.textContent = fmt(o.rate) + "/s";
      var track = svg("svg", { class: "bar-track", viewBox: "0 0 100 8", preserveAspectRatio: "none", "aria-hidden": "true" });
      track.appendChild(svg("rect", { class: "bar-fill", x: 0, y: 0, height: 8, width: Math.max(1, 100 * o.rate / max).toFixed(1) }));
      li.appendChild(name);
      li.appendChild(track);
      li.appendChild(value);
      list.appendChild(li);
    });
  }

  document.addEventListener("oec:game", function (evt) {
    var g = evt.detail;
    if (tick++ % EVERY === 0) {
      series.digits.push(g.digits);
      series.rate.push(g.rate);
      if (series.digits.length > KEEP) { series.digits.shift(); series.rate.shift(); }
      line("digits", "Digits banked");
      line("rate", "Digits per second");
    }
    bars(g.operators);
  });
})();
