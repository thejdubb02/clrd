# Live cards

Set `CLRD` to your server URL and `CLRD_TOKEN` to a token with publish access
to `infra`. These three calls open a card, check it again quietly, then
leave a recovery note in the inbox.

```sh
CLRD=${CLRD:-https://clrd.example.com}
: "${CLRD_TOKEN:?Set CLRD_TOKEN to a token with publish access to infra}"
publish_card() {
  curl -fsS "$CLRD/api/v1/notifications" \
    -H "Authorization: Bearer $CLRD_TOKEN" \
    -H 'Content-Type: application/json' --data "$1"
}

publish_card '{"topic":"infra","external_id":"api","message":"API is down","stale_after":"10m","keep_resolved":true}'
publish_card '{"topic":"infra","external_id":"api","message":"API is down"}'
publish_card '{"topic":"infra","external_id":"api","status":"resolved"}'
```

With an [MCP client connected to clrd](mcp.md), call `send` with these three
sets of arguments, in order. The shell example below makes those same MCP
calls directly using a token with publish access to `infra-mcp`.

```sh
CLRD=${CLRD:-https://clrd.example.com}
: "${CLRD_TOKEN:?Set CLRD_TOKEN to a token with publish access to infra-mcp}"
mcp_send() {
  curl -fsS "$CLRD/mcp" \
    -H "Authorization: Bearer $CLRD_TOKEN" \
    -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    --data "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"send\",\"arguments\":$1}}"
}

mcp_send '{"topic":"infra-mcp","id":"api","message":"API is down","stale_after":"10m","keep_resolved":true}'
mcp_send '{"topic":"infra-mcp","id":"api","message":"API is down"}'
mcp_send '{"topic":"infra-mcp","id":"api","status":"resolved"}'
```

## Field reference

Send JSON to `POST /api/v1/notifications`, or call MCP `send`. The stable
sender key is called `external_id` over HTTP and `id` in MCP `send`.
Use the same topic and key for each check. A key can be up to 256 bytes,
and cannot be `.` or `..`. Both require a key when resolving through publish.

| Field | Type and limits | Default and behavior |
| --- | --- | --- |
| `checked_at` | RFC3339 string with a timezone, such as `2026-12-13T14:32:00Z`. At or before the server's current time, stored to millisecond precision. | Server time for keyed publishes and edits to tracked cards. Optional on an unkeyed card. An older timestamp on an update does not move the last check backward. On a retained resolve, this is the recovery time, or server time if omitted. |
| `stale_after` | Duration string from `1m` to `720h`, in whole seconds. Examples are `90s` and `10m`. | Off on new cards. Omission on an update keeps the current threshold. Use `""` to turn it off. The client shows “No update for 12 min” once the threshold is reached and the card is still open. |
| `keep_resolved` | Boolean. | Omission on a new card follows the topic default at resolve time. Omission on an update keeps any saved override. Explicit `false` overrides a topic set to `true`. A value on a resolve takes precedence for that resolve. |
| `status` | String, `"resolved"` to report recovery. | Omit to open or update the card. Resolving requires an open incident with that topic and key. It returns 404 if there is none, including after a successful resolve. |
| Topic `keep_resolved` | Boolean on `PUT /api/v1/topics/{topic}` or MCP `set_topic`. Needs publish scope on the topic. | `false`. Set `true` to keep recovery notes for monitors that already send explicit resolves, including Gatus, Uptime Kuma, Alertmanager and Grafana. For example, call `set_topic` with `{"topic":"infra","keep_resolved":true}`. |

An unchanged monitor re-send records the new check without ringing again
or restarting a repeat schedule. Supplying a relative expiry still
renews it on publish. For a reply prompt, use a live-card field when re-sending it as a
check, or omit those fields to reissue the question deliberately.
Keep sending the full content for upserts.
To update only the check time, send `{"checked_at":"2026-12-13T14:32:00Z"}`
to `PATCH /api/v1/notifications/{id}` using the server ID from the first
response, or call MCP `update` with that same server ID and field.
`PATCH` and MCP `update` also accept `message`, `stale_after` and
`keep_resolved` to change only the fields supplied.

A retained recovery has `state: "resolved"` and `recovered_at`. Clients
show its recovery time and elapsed time since the alert was first published.
It belongs to the open list and the inbox count until cleared. A later
incident with that key creates a new card. Undo restores the recovery
note. Read access to the topic is needed to get the full card back.
Automatic expiry from `expires`
still clears the card. Live-only messages (`live: true`) have no stored
card and cannot take live-card fields.

| Response field | Type | When present |
| --- | --- | --- |
| `checked_at` | RFC3339 timestamp | Once the card has a recorded check. |
| `stale_after` | Duration string | While a threshold is configured. |
| `stale_at` | RFC3339 timestamp | On an unresolved card with both a check and a threshold. Readers can evaluate this locally without polling. |
| `keep_resolved` | Boolean | If an override was saved on the card. |
| `recovered_at` | RFC3339 timestamp | On a retained recovery and in its history after a clear. |
| Event `check_only` | Boolean | `true` on an `updated` event that only refreshes live-card fields. Existing content, alert state and reply buttons stay as they were. |
