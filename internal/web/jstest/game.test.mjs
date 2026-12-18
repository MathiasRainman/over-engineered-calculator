// game.js: the browser game for visitors keeps its state in localStorage and
// must save presses when the page is closed or hidden.
import { test } from "node:test";
import assert from "node:assert/strict";
import { fakeKit, loadPage, storage } from "./page.mjs";

const storeKey = "oec.carry-the-one.v1";

function browserGame(localStorage = storage()) {
  const kit = fakeKit({ serverMode: false });
  const game = loadPage({ scripts: ["game.js"], kit, localStorage });
  const press = (times) => { for (let count = 0; count < times; count++) kit.handlers.press(); };
  const saved = () => JSON.parse(localStorage.getItem(storeKey) || "null");
  return { ...game, kit, press, saved };
}

test("presses are saved on pagehide", () => {
  const game = browserGame();
  game.press(3);
  assert.equal(game.saved(), null, "nothing is saved before leaving");
  game.leave();
  assert.equal(game.saved().presses, 3);
  assert.equal(game.saved().digits, 3);
});

test("presses are saved when the page is hidden", () => {
  const game = browserGame();
  game.press(2);
  game.hide();
  assert.equal(game.saved().presses, 2);
});

test("saved presses are there when the page opens again", () => {
  const localStorage = storage();
  const first = browserGame(localStorage);
  first.press(4);
  first.leave();
  const second = browserGame(localStorage);
  second.press(1);
  second.leave();
  assert.equal(second.saved().presses, 5);
});

test("with storage turned off, closing the page does not throw and the game runs on", () => {
  const game = browserGame(storage({}, true));
  game.press(2);
  assert.doesNotThrow(() => game.leave());
  assert.equal(game.kit.model.presses, "2");
});
