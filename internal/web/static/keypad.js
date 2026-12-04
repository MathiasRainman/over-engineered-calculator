// The calculator keypad: each key edits the expression field at its caret.
// The field stays the source of truth; typing works as before.
(function () {
  "use strict";

  var pad = document.querySelector("[data-keypad]");
  var input = document.getElementById("expression");
  if (!pad || !input) return;
  pad.hidden = false;

  pad.addEventListener("click", function (evt) {
    var key = evt.target.closest("[data-key]");
    if (!key) return;
    var text = key.getAttribute("data-key");
    var v = input.value;
    var from = input.selectionStart === null ? v.length : input.selectionStart;
    var to = input.selectionEnd === null ? v.length : input.selectionEnd;
    if (text === "clear") {
      v = ""; from = to = 0; text = "";
    } else if (text === "back") {
      if (from === to && from > 0) from--;
      text = "";
    }
    input.value = v.slice(0, from) + text + v.slice(to);
    var caret = from + text.length;
    input.setSelectionRange(caret, caret);
  });
})();
