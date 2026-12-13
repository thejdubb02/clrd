# Watches

Set `CLRD_URL` to your server and `CLRD_TOKEN` to a token that can publish to `market`. This creates a watch for Bitcoin crossing above USD 100,000. Coinbase's public spot price endpoint needs no key.

```sh
curl -fsS "${CLRD_URL:?set CLRD_URL}/api/v1/watches" \
  -H "Authorization: Bearer ${CLRD_TOKEN:?set CLRD_TOKEN}" \
  --json @- <<JSON
{
  "topic": "market",
  "url": "${WATCH_PRICE_URL:-https://api.coinbase.com/v2/prices/BTC-USD/spot}",
  "field_path": "data.amount",
  "interval": "1m",
  "rule": "above",
  "threshold": 100000,
  "title": "BTC crossed USD 100000",
  "message": "BTC is USD {value}.",
  "end": "cleared"
}
JSON
```

For MCP, connect to `$CLRD_URL/mcp` with the same Bearer token. Call
`create_watch` with the arguments shown below. This example uses a health
endpoint and needs publish scope on `infra`. Set `WATCH_HEALTH_URL` to your
health URL.

```sh
curl -fsS "${CLRD_URL:?set CLRD_URL}/mcp" \
  -H "Authorization: Bearer ${CLRD_TOKEN:?set CLRD_TOKEN}" \
  --json @- <<JSON
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "tools/call",
  "params": {
    "name": "create_watch",
    "arguments": {
      "topic": "infra",
      "url": "${WATCH_HEALTH_URL:?set WATCH_HEALTH_URL}",
      "interval": "1m",
      "rule": "status_not_200",
      "title": "API health",
      "message": "API check: {value}.",
      "end": "never"
    }
  }
}
JSON
```

## Field reference

| Field | Type | Default | Limits and behavior |
| --- | --- | --- | --- |
| `topic` | string | Required | 1 to 64 ASCII letters, digits, underscores or hyphens. Use a non-reserved topic that the token can publish to. |
| `url` | string | Required | Absolute HTTP or HTTPS GET URL, at most 2048 bytes, without a fragment or embedded username or password. See [source access](#source-access). |
| `field_path` | string | Required for numeric rules | 1 to 256 bytes. Dot path such as `bitcoin.usd`, or JSON Pointer such as `/Global Quote/05. price` for keys with dots. Array indices start at 0. The value must be a finite JSON number or numeric string. Omit for `status_not_200`. |
| `interval` | duration string | `5m` | `1m` to `24h`. The first check is due immediately. |
| `rule` | string | Required | `above`, `below`, `changes_by_percent`, or `status_not_200`. See [rules](#rules). |
| `threshold` | number | Required for numeric rules | Finite number. Greater than zero for `changes_by_percent` (`5` means 5%). Omit for `status_not_200`. |
| `title` | string | Required | Plain text, 1 to 200 characters. `{value}` inserts the current number or HTTP status. |
| `message` | string | Required | Plain text, 1 to 2000 characters. `{value}` works here too. clrd appends the value if neither template uses it. |
| `end` | string | `cleared` | `cleared` stops on a shared clear or resolve. `duration` stops on shared clear or at the deadline. `never` keeps checking after a shared clear and can fire on a later crossing. |
| `duration` | duration string | Required with `end: "duration"` | `1m` to `8760h` (365 days), from creation. Omit for the other end modes. |

POST returns 201 with the watch, including the defaults it used. GET returns
`{"watches":[...]}`. Each watch includes these fields in addition to its
specification.

| Field | Type | Default | Meaning |
| --- | --- | --- | --- |
| `id` | string | Assigned | ULID of the watch. Use it to delete the watch. |
| `next_at` | RFC 3339 string | Creation time | Scheduled next check or the deadline, in UTC. |
| `ends_at` | RFC 3339 string | Omitted | UTC deadline for `end: "duration"`. |
| `card_id` | string | Omitted | Notification ID of the open watch card after the rule fires. |
| `last_error` | string | Omitted | How to troubleshoot a failed check or deferred alert. Cleared on the next good check. |

## Rules

- `above` and `below` compare two successful checks. The first good sample
  establishes the baseline. For example, `99900 → 100001` crosses above
  `100000`. A value equal to the threshold is on the safe side.
- `changes_by_percent` compares consecutive successful checks. A move in
  either direction of at least the threshold fires. A previous value of zero
  establishes a baseline without a percent comparison.
- `status_not_200` reads the final HTTP status after redirects and ignores the
  body. A non-200 status can fire on the first check. Three consecutive missed
  checks ending in a network failure also count as an outage. The next HTTP
  200 adds a recovery time to the existing card.

An alert has one card. Later checks update that card and its `checked_at`
timestamp without alerting again. Numeric cards show the change since the
alert. Acknowledging a card keeps updates coming. A device-only clear leaves
the shared card and the watch running. The inboxes show a relative check time.
Native subscriptions receive quiet refreshes as `updated` events with
`via: "watch_check"`. ntfy subscriptions receive the alert and skip refreshes.

After three failed checks, an open card says “Source not answering.” once.
A good check removes that note. A numeric watch without an open card waits for
valid data and keeps its last successful baseline.

## List or stop a watch

Polling starts only when a publisher creates a watch. Each token can have
10 active watches. Only the creating token can list or delete its watches,
and still needs publish scope on their topics. Watches survive server
restarts and end when their token is revoked, expires, or loses publish access.
A browser watch belongs to that browser's signed-in session.

Use `GET /api/v1/watches` or MCP `list_watches` to get the ID. Use
`DELETE /api/v1/watches/{id}` or MCP `delete_watch` with `{"id":"<watch ID>"}`
to stop it. DELETE returns 204. Deleting a watch or reaching its time limit
leaves any card it already created in the inbox. In the web inbox, open
**Settings → Notifications → Watches** to create, list or delete watches.

## Worked sources

- **Crypto:** the [Coinbase spot price](https://docs.cdp.coinbase.com/coinbase-app/track-apis/prices#get-spot-price)
  in the first example returns `data.amount` as a numeric string in USD.
- **Stock:** use the [Alpha Vantage quote endpoint](https://www.alphavantage.co/documentation/#latestprice)
  with URL `https://www.alphavantage.co/query?function=GLOBAL_QUOTE&symbol=IBM&apikey=YOUR_KEY`,
  path `/Global Quote/05. price`, rule `changes_by_percent`, threshold `5`,
  interval `1h`, title `IBM price moved`, and message `IBM is USD {value}.`
  Substitute your own provider key. The basic quote updates at the end of
  each trading day, so use an interval that fits the provider's update and
  request limits.
- **Health:** set `WATCH_HEALTH_URL` to an endpoint such as
  `https://api.example.com/healthz` in the MCP example. A response like 503 opens
  the card; later checks show that it is still down or when it came back.

## Source access

Watches use HTTP GET with a five-second timeout and a 1 MiB JSON size limit.
Like link previews, each connection checks the actual IP after DNS, including
redirects. The default permits public IPs on ports 80 and 443. The server
operator can set `CLRD_WATCH_ALLOW` to a comma-separated list of exact
`IP:port` pairs for trusted health endpoints, for example
`192.168.1.10:8081,[fd00::10]:8081`. That list applies only to watches.
All publishers can use the listed endpoints, so list only services they
may contact. clrd stores the full source URL in its database. The creating token can read any provider key in the query string.
