// Floats against exact decimals: the browser's double beside the
// calculate service's answer, with the digits that differ marked.
(function () {
  "use strict";

  var box = document.querySelector("[data-floats]");
  if (!box) return;
  var form = box.querySelector("form");
  var out = function (name) { return box.querySelector('[data-floats="' + name + '"]'); };
  var OPS = {
    "+": function (a, b) { return a + b; },
    "-": function (a, b) { return a - b; },
    "*": function (a, b) { return a * b; },
    "/": function (a, b) { return a / b; }
  };

  // number reads a plain decimal, so "0x10" or "1e999" is not taken as one.
  function number(s) {
    s = s.trim();
    return /^-?(\d+\.?\d*|\.\d+)$/.test(s) ? Number(s) : NaN;
  }

  // show writes text into node, marking what follows the common prefix with same.
  function show(node, text, same) {
    var n = same === undefined ? text.length : 0;
    while (n < text.length && text[n] === same[n]) n++;
    node.textContent = text.slice(0, n);
    if (n < text.length) {
      var m = document.createElement("mark");
      m.textContent = text.slice(n);
      node.appendChild(m);
    }
  }

  function compare(ask) {
    var a = number(form.elements.a.value);
    var b = number(form.elements.b.value);
    var op = form.elements.op.value;
    var verdict = out("verdict");
    if (isNaN(a) || isNaN(b)) {
      verdict.textContent = "Use plain decimal numbers, such as 0.1 or -2.5.";
      return;
    }
    var float = String(OPS[op](a, b));
    show(out("float"), float);
    out("exact").textContent = "–";
    if (!ask) { verdict.textContent = "Press Compare to ask the service."; return; }
    verdict.textContent = "Asking the calculate service…";
    var expression = form.elements.a.value.trim() + " " + op + " " + form.elements.b.value.trim();
    fetch("/v1/calculations", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ expression: expression })
    }).then(function (r) { return r.json(); }).then(function (c) {
      if (!c.result) {
        out("exact").textContent = "error";
        verdict.textContent = "The service says: " + (c.detail || "it could not answer") + ".";
        return;
      }
      out("exact").textContent = c.result;
      document.dispatchEvent(new CustomEvent("oec:calculated", { detail: { result: c.result, exact: c.exact } }));
      show(out("float"), float, c.result);
      if (float === c.result) {
        verdict.textContent = "Both agree this time: " + c.result + ". Doubles are exact for some sums.";
      } else {
        var off = Math.abs(Number(float) - Number(c.result));
        verdict.textContent = "The double is off by about " + off.toPrecision(2) + ". The marked digits are the binary rounding showing through.";
      }
    }, function () {
      verdict.textContent = "The calculate service did not answer. Try again.";
    });
  }

  form.addEventListener("submit", function (evt) {
    evt.preventDefault();
    compare(true);
  });

  box.addEventListener("click", function (evt) {
    var chip = evt.target.closest("[data-floats-sum]");
    if (!chip) return;
    var parts = chip.getAttribute("data-floats-sum").split(" ");
    form.elements.a.value = parts[0];
    form.elements.op.value = parts[1];
    form.elements.b.value = parts[2];
    compare(true);
  });

  compare(false);
})();
