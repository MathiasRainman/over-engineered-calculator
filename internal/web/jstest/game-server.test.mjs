// game-server.js: presses are batched and must not be lost when the page is
// closed or hidden (ADR 0008).
import { test } from "node:test";
import assert from "node:assert/strict";
import { fakeKit, loadPage, settle } from "./page.mjs";

const amount = (display) => ({ mantissa: "1", exponent: 0, display });

// gameState is the smallest state the page can show.
function gameState() {
  return {
    balance: amount("1"), rate_now: amount("0"), total_produced: amount("1"), press_yield: amount("1"),
    calculations: 0, presses: 0, presence: "active", operators: [], upgrades: [],
  };
}

// serverGame loads game-server.js with a server that answers every press
// batch with pressAnswer(request).
async function serverGame(pressAnswer = () => ({ status: 200, body: { game: gameState(), accepted: 1000 } })) {
  const kit = fakeKit({ serverMode: true });
  const game = loadPage({
    scripts: ["game-server.js"],
    kit,
    answer: (request) => (request.url === "/web/game/presses" ? pressAnswer(request) : { status: 200, body: gameState() }),
  });
  await settle();
  const press = (times) => { for (let count = 0; count < times; count++) kit.handlers.press(); };
  const batches = () => game.requests.filter((request) => request.url === "/web/game/presses");
  return { ...game, kit, press, batches };
}

function assertKeepaliveBatch(request, count) {
  assert.equal(request.method, "POST");
  assert.equal(request.url, "/web/game/presses");
  assert.equal(request.keepalive, true, "a batch sent on leaving must be keepalive");
  assert.equal(request.credentials, "same-origin");
  assert.equal(request.headers["Content-Type"], "application/json");
  assert.deepEqual(request.body, { count });
}

test("presses not yet sent go on pagehide, as keepalive", async () => {
  const game = await serverGame();
  game.press(3);
  game.leave();
  await settle();
  assert.equal(game.batches().length, 1);
  assertKeepaliveBatch(game.batches()[0], 3);
});

test("presses not yet sent go when the page is hidden, as keepalive", async () => {
  const game = await serverGame();
  game.press(2);
  game.hide();
  await settle();
  assert.equal(game.batches().length, 1);
  assertKeepaliveBatch(game.batches()[0], 2);
});

test("a regular flush sends without keepalive, and pagehide sends only what is new", async () => {
  const game = await serverGame();
  game.press(3);
  game.clock.tick(400);
  await settle();
  game.press(2);
  game.leave();
  await settle();
  const batches = game.batches();
  assert.equal(batches.length, 2);
  assert.equal(batches[0].keepalive, false);
  assert.deepEqual(batches[0].body, { count: 3 });
  assertKeepaliveBatch(batches[1], 2);
});

test("hiding and then closing the page sends the presses once", async () => {
  const game = await serverGame();
  game.press(4);
  game.hide();
  game.leave();
  await settle();
  assert.equal(game.batches().length, 1);
  assertKeepaliveBatch(game.batches()[0], 4);
});

test("nothing is sent when there are no presses", async () => {
  const game = await serverGame();
  game.clock.tick(400);
  game.hide();
  game.leave();
  await settle();
  assert.equal(game.batches().length, 0);
});

test("leaving sends new presses while an earlier batch is still in flight", async () => {
  let first = true;
  const game = await serverGame(() => {
    if (first) { first = false; return new Promise(() => {}); } // never answers
    return { status: 200, body: { game: gameState(), accepted: 1000 } };
  });
  game.press(3);
  game.clock.tick(400);
  await settle();
  game.press(1);
  game.leave();
  await settle();
  const batches = game.batches();
  assert.equal(batches.length, 2);
  assertKeepaliveBatch(batches[1], 1);
});

test("a keepalive batch that does not reach the server is put back and sent by the next flush", async () => {
  let fail = true;
  const game = await serverGame(() => {
    if (fail) { fail = false; throw new TypeError("Failed to fetch"); }
    return { status: 200, body: { game: gameState(), accepted: 1000 } };
  });
  game.press(3);
  game.hide();
  await settle();
  game.show();
  game.clock.tick(400);
  await settle();
  const batches = game.batches();
  assert.equal(batches.length, 2);
  assertKeepaliveBatch(batches[0], 3);
  assert.deepEqual(batches[1].body, { count: 3 });
  assert.ok(game.kit.logs.includes("A press did not reach the server."));
});

test("a keepalive batch answered with 5xx is put back and sent by the next flush", async () => {
  let fail = true;
  const game = await serverGame(() => {
    if (fail) { fail = false; return { status: 503, body: {} }; }
    return { status: 200, body: { game: gameState(), accepted: 1000 } };
  });
  game.press(2);
  game.hide();
  await settle();
  game.show();
  game.press(1);
  game.clock.tick(400);
  await settle();
  const batches = game.batches();
  assert.equal(batches.length, 2);
  assertKeepaliveBatch(batches[0], 2);
  assert.deepEqual(batches[1].body, { count: 3 });
});

test("a batch the server refuses with 4xx is dropped, not sent again", async () => {
  const game = await serverGame(() => ({ status: 401, body: {} }));
  game.press(2);
  game.leave();
  await settle();
  game.clock.tick(4000);
  await settle();
  assert.equal(game.batches().length, 1);
});
