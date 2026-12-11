# Postman collection

Try the API by hand, or run it as a check.

## Use it in Postman

1. Start the stack: `docker compose up --build -d`.
2. In Postman, choose Import and select both files in this folder:
   `calculator.postman_collection.json` and `local.postman_environment.json`.
3. Pick the environment "Local" at the top right.
4. Open any request and press Send.

You do not log in yourself. Before each request that needs a token, the
collection asks Keycloak for one for the demo user (`demo` / `demo`, a public
local credential) and keeps it in the environment until it is about to expire.
The health requests and the "without a token" errors send none.

The folders are Health, Calculations, Game, Settings and Errors. The collection covers the routes of `api/openapi.yaml` and
`api/configapi/openapi.yaml`, except buying an upgrade; the `deadletter`
service (`api/deadletterapi/openapi.yaml`) has no requests. "Create a
calculation" saves the new id, and "Get one calculation" reads it back. The
history is eventually consistent, so that request retries for a few seconds
until the calculation shows up.

## Run it headless with newman

```sh
npx --yes newman run postman/calculator.postman_collection.json \
  -e postman/local.postman_environment.json
```

If you go through a proxy, let local addresses bypass it:
`no_proxy=localhost,127.0.0.1`. To point at other addresses, change the
variables in the environment file or pass `--env-var baseUrl=...`.

## What a full run changes

A full run changes the demo user's data:

- "Clear calculations" deletes the demo user's whole history.
- The Game requests add a press, may buy an operator, and "Refactor" resets the
  demo user's run if the game is ready for it (otherwise it answers 409, which
  the test accepts). This changes the demo user's saved game.
- "Change a setting" sets `calculate.max_length` on the config service and
  "Restore the setting" puts the old value back. If a run stops between the two,
  send "Restore the setting" again, or unset the key with
  `{"settings": {"calculate.max_length": null}}`.

The folders run in an order that passes: Health, Calculations, Game, Settings,
then Errors. Run the collection again at any time; it does not depend on what an
earlier run left behind.
