// Colours and mode. Loaded in <head> without defer so the stored choices
// are on <html> before the page paints: data-palette ("blueprint", or none
// for paper) and data-theme ("light" or "dark", or none to follow the
// system). Once the page is parsed it wires the picker in the footer.
(function () {
  "use strict";

  var root = document.documentElement;
  // Each choice: the <select> name, the attribute it sets, its storage key,
  // and the values that set the attribute. Any other value is the default.
  var choices = [
    { name: "palette", attribute: "data-palette", key: "oec.palette", values: ["blueprint"] },
    { name: "mode", attribute: "data-theme", key: "oec.mode", values: ["light", "dark"] }
  ];

  function load(key) {
    try { return localStorage.getItem(key) || ""; } catch (err) { return ""; }
  }

  function save(key, value) {
    try {
      if (value) localStorage.setItem(key, value);
      else localStorage.removeItem(key);
    } catch (err) {
      // Storage is off: the choice lasts until the page is left.
    }
  }

  // apply sets the choice's attribute, or removes it for the default.
  function apply(choice, value) {
    if (choice.values.indexOf(value) >= 0) root.setAttribute(choice.attribute, value);
    else root.removeAttribute(choice.attribute);
  }

  choices.forEach(function (choice) {
    var stored = load(choice.key);
    if (choice.values.indexOf(stored) >= 0) apply(choice, stored);
  });

  document.addEventListener("DOMContentLoaded", function () {
    var picker = document.querySelector("[data-theme-picker]");
    if (!picker) return;
    choices.forEach(function (choice) {
      var select = picker.querySelector('select[name="' + choice.name + '"]');
      select.value = root.getAttribute(choice.attribute) || select.options[0].value;
      select.addEventListener("change", function () {
        apply(choice, select.value);
        save(choice.key, choice.values.indexOf(select.value) >= 0 ? select.value : "");
      });
    });
    picker.hidden = false;
  });
})();
