// theme.js: the palette and mode choices are stored and applied on load.
import { test } from "node:test";
import assert from "node:assert/strict";
import { element, loadPage, storage } from "./page.mjs";

// select is a <select> whose first option is the default.
function select(values) {
  return element({ value: values[0], options: values.map((value) => ({ value })) });
}

function themePage(entries = {}) {
  const localStorage = storage(entries);
  const palette = select(["paper", "blueprint"]);
  const mode = select(["system", "light", "dark"]);
  const picker = element({ hidden: true }, { 'select[name="palette"]': palette, 'select[name="mode"]': mode });
  const page = loadPage({ scripts: ["theme.js"], localStorage, selectors: { "[data-theme-picker]": picker } });
  const root = page.document.documentElement;
  const ready = () => page.document.dispatchEvent({ type: "DOMContentLoaded" });
  const choose = (control, value) => { control.value = value; control.dispatchEvent({ type: "change" }); };
  return { localStorage, palette, mode, picker, root, ready, choose };
}

test("stored choices are applied before the page is parsed", () => {
  const page = themePage({ "oec.palette": "blueprint", "oec.mode": "dark" });
  assert.equal(page.root.getAttribute("data-palette"), "blueprint");
  assert.equal(page.root.getAttribute("data-theme"), "dark");
});

test("an unknown stored value leaves the default", () => {
  const page = themePage({ "oec.mode": "purple" });
  assert.equal(page.root.getAttribute("data-theme"), null);
});

test("the picker shows the stored choice, and a change is applied and stored", () => {
  const page = themePage({ "oec.mode": "light" });
  page.ready();
  assert.equal(page.picker.hidden, false);
  assert.equal(page.mode.value, "light");
  assert.equal(page.palette.value, "paper");
  page.choose(page.palette, "blueprint");
  assert.equal(page.root.getAttribute("data-palette"), "blueprint");
  assert.equal(page.localStorage.getItem("oec.palette"), "blueprint");
});

test("choosing the default removes the attribute and the stored value", () => {
  const page = themePage({ "oec.mode": "dark" });
  page.ready();
  page.choose(page.mode, "system");
  assert.equal(page.root.getAttribute("data-theme"), null);
  assert.equal(page.localStorage.getItem("oec.mode"), null);
});
