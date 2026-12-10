# clrd for JavaScript

No dependencies. ESM, types included. Node 18+, Deno, Bun. In a browser it only works on pages served by the clrd server itself: the API sends no CORS headers, so other origins are blocked.
Not on npm yet. Install from a checkout with `npm install ./clrd/sdk/js`; it will be published as `clrd-client` (the `clrd` name on npm belongs to an unrelated project).

```js
import { send, resolve, Client } from "clrd-client";

// CLRD_URL and CLRD_TOKEN from the environment
await send("infra", "Disk 91%", { id: "disk-build", priority: 4 });
await resolve("infra", "disk-build"); // clears it on every device

const c = new Client({ url: "https://clrd.example.com", token: "clrd_..." });
const n = await c.send("deploys", "Ship v2?");
await c.ack(n.id);
await c.snooze(n.id, "1h");
await c.mark(n.id, "actioned", { note: "filed #5" }); // others see it; it clears nothing
await c.list({ topic: "infra" });
```

HTTP errors throw `ClrdError` with `.status` and `.code`.
Requests, including reading the response, time out after 10 seconds. Set
`timeoutMs` on the client to use a different deadline.

Send options include an HTTP(S) `icon`, an external `attachment` with
`url` and optional `name`, and copy actions such as
`{ label: "Copy ID", copy: "build-42" }`. Reuse `id` on the same topic
to update an open notification. Set `reopen: true` to return an acknowledged
notification to active during an update.
Other typed send options include `format`, `color`, `snooze_until`
(an RFC3339 timestamp), `expires`, `repeat`, `repeat_times`, `live`, and `devices`.

Tests: `npm test`

Source: [github.com/thejdubb02/clrd](https://github.com/thejdubb02/clrd)
