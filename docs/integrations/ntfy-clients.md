# ntfy clients (CLI and apps)

clrd speaks ntfy's publish and subscribe protocol, so ntfy's own tools work:
`PUT|POST /{topic}`, `POST /` JSON, `GET /{topic}/json|sse|ws|raw` in ntfy's
message format, and Basic auth with a token as the password. Use `poll`
or `X-Poll` to read cached messages and close the stream, and `since` or
`X-Since` to select where replay starts. Query aliases include `po`, `si`,
`x-poll` and `x-since`.

On a plain publish, `X-Message` and the `x-message`, `message` or `m` query options
turn a literal `\n` into a line break. A message sent in the body keeps its
original text.

## ntfy CLI

```sh
ntfy publish --token clrd_... --title "Disk 91%" --priority high \
  clrd.example.com/infra "/var on build is 91% full"

ntfy subscribe --token clrd_... clrd.example.com/infra
```

## Publish options

For `POST /` with a JSON body, specify `topic` in JSON. You can mix JSON
fields with ntfy headers or query parameters, for example `Actions: view,
Open, https://example.com/report` and `?delay=30m`. For options accepted in
more than one place, populated JSON fields take precedence, followed by
headers and then query parameters. An empty JSON array clears out header
or query tags and actions, and `"markdown": false` keeps the message plain.
For a raw publish, `Content-Type: text/markdown` selects Markdown.

clrd tries to store a picture from an `Attach` header, `?attach=` query
parameter or JSON `attach`. If clrd cannot turn it into a picture, the
URL stays a plain attachment link. See [Card images](../card-images.md).

## ntfy Android / iOS app

Add a subscription with "Use another server" set to
`https://clrd.example.com`. For auth, add a user in Settings, Manage users:
any username, password = your `clrd_...` token (clrd accepts Basic `user:token`).

On Android, you can also [publish from the ntfy app](https://docs.ntfy.sh/subscribe/phone/#publishing-messages)
with a token that can publish to the topic. To clear a notification everywhere,
use Clear in the clrd app.

## ntfy web app and other web pages

Out of the box, the ntfy and Gotify routes refuse a page on another web site
(403), so a site you visit cannot post to or read your topics with your
browser. Phones, scripts and the ntfy CLI send no Origin header and are not
affected. To let a web app on another site in, such as ntfy's hosted app, an
admin adds its origin:

```sh
curl -X PUT -H "Authorization: Bearer clrd_..." \
  -d '{"origins":["https://ntfy.sh"]}' https://clrd.example.com/api/v1/ntfy/origins
```

`["*"]` lets every site in, as ntfy does. `GET` the same path shows the list.
The MCP tools are `ntfy_origins` and `set_ntfy_origins`.
Allowed origins can read the `Retry-After` response header on time-based
rate limits to decide when to retry.

## Request and stream limits

Each ntfy subscription can name up to 150 distinct topics. Repeat names
count once. Use another subscription for any remaining topics.

Operators can [set per-address limits](../self-host.md#server-environment)
for ntfy API requests and open subscriptions. Both are off by default.
Clients that hit the request rate get HTTP 429 and a `Retry-After` header.
If a new live subscription gets HTTP 429 without that header, a slot frees
when an existing stream disconnects. A poll uses the request budget only.

## Atom feed

Every topic also exposes a read-only Atom 1.0 feed at `GET /{topic}/atom` for
feed readers and dashboards:

```sh
clrd token create --name rss --scope read --topics infra
curl "https://clrd.example.com/infra/atom?token=clrd_..."
```

You can authenticate with `?token=clrd_...`, `?auth=...` (base64 Authorization
header), `Authorization: Bearer` or Basic auth, or anonymous read access if
enabled. Optional query parameter: `limit` (default 50, max 500). Pending
delayed messages appear once delivered.

## Auto-resolve

ntfy has no resolved state. Send with clrd's `X-Id` header, then resolve by key:

```sh
curl -H "Authorization: Bearer clrd_..." -H "X-Id: disk-build" -d "Disk 91%" https://clrd.example.com/infra
curl -fsS -X POST -H "Authorization: Bearer clrd_..." https://clrd.example.com/infra/disk-build/resolve
```

A resolve removes it from the clrd inbox and the clrd app. ntfy subscribers get
a `message_delete` for it (a `message_clear` for an ack or snooze); whether a
given ntfy app acts on those depends on the app version.
