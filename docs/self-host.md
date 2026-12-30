# Self-hosting clrd

clrd is one binary with one SQLite file. Run it anywhere that can keep a
port open, put HTTPS in front of it, and point your phones and scripts at it.

## Run it

With Docker Compose (the `docker-compose.yml` in the repo root):

```sh
git clone https://github.com/thejdubb02/clrd && cd clrd
# set CLRD_BASE_URL in docker-compose.yml to your public https URL
docker compose up -d
docker compose logs clrd    # shows the one-time setup link
```

Or plain Docker:

```sh
docker build -t clrd .
docker run -d --name clrd -p 127.0.0.1:8080:8080 -v clrd-data:/data \
  -e CLRD_BASE_URL=https://clrd.example.com clrd
```

Both bind the port to localhost (Docker 28 or newer keeps that port away
from other machines on the same network). A proxy on the same host can
forward to localhost. If your proxy runs on another host, publish the port
on a private interface, restrict it to that proxy, and protect the link
between them. HTTPS at the proxy protects the client-to-proxy connection.

Or the binary (Go 1.24+, no C compiler needed):

```sh
go run ./server/cmd/pack
CGO_ENABLED=0 go build -tags packed -trimpath -ldflags="-s -w" -o clrd ./server/cmd/clrd
./clrd
```

`pack` stores the docs and web files gzipped, which makes the binary smaller.
A plain `go build` without it and without `-tags packed` works too.

No settings are needed. The first log line says where the database went.

## First run

With no admin token in the database, clrd logs a one-time link:

```
level=INFO msg="no admin token yet: open this link once to create one (or run `clrd token create`)" url=https://clrd.example.com/setup?code=...
```

Open it, name the device, and keep the token it shows: it is shown once.
The link stops working as soon as any admin token exists. Anyone who can read
the server log before you finish setup can use that link, so finish setup
right after the first start.

On a headless box you can skip the link and make the token from the CLI
instead (same database, so run it where the server runs):

```sh
docker compose exec clrd clrd token create --name me --scope admin --approve allowed
```

`--approve allowed` lets this token, and the phones and browsers you link
with it, answer approval requests such as an agent's Allow or Deny prompt.
Without it the token is denied, like every new token except the one the
setup link makes.

## Tokens

Every phone, browser and script gets its own token, so a lost phone is one
revoke and every dismissal shows which device did it.

```sh
clrd token create --name pixel-9 --scope read,publish
clrd token create --name backup-job --scope publish --topics backups
clrd token create --name contractor --scope read --expires 30d
clrd token list
```

Scopes: `read` (see and act on notifications), `publish` (send), `admin`
(manage tokens). `--topics` limits a token to those topics. `--expires`
(`30d`, `12h`, or an RFC 3339 time) makes it stop working then, open
streams included; leave it out for a token that never expires. At startup and
then hourly, clrd removes expired tokens, their watches and their linked devices.
Revoke with `DELETE /api/v1/tokens/{id}` (ids are in `GET /api/v1/tokens`);
open streams for that token close at once. `PUT /api/v1/tokens/{id}` with
`{"name":"..."}` renames one, and
`POST /api/v1/tokens/{id}/rotate` gives it a new secret under the same id.

`POST /api/v1/tokens` with an admin token makes one over the API. Instead of
`topics` it takes per-topic `grants`, first match wins, for example
`{"name":"cam","scopes":["read","publish"],"grants":[{"topic":"home-*","scopes":["publish"]},{"topic":"alerts","scopes":["read"]}]}`.

### Users: one person, many devices

Optional. A user is one person who owns several tokens, so you set their
topics once and every phone, browser and computer they use follows. With an
admin token:

```sh
# make a user who may read and publish on family and home-*
curl -H "Authorization: Bearer $ADMIN" -d '{"name":"Ann","grants":[{"topic":"family","scopes":["read","publish"]},{"topic":"home-*","scopes":["read"]}]}' https://clrd.example.com/api/v1/users
# give her a new phone token, or attach one she already has
curl -H "Authorization: Bearer $ADMIN" -d '{"name":"ann-phone","scopes":["read","publish"],"user":"<user id>"}' https://clrd.example.com/api/v1/tokens
curl -X PUT -H "Authorization: Bearer $ADMIN" -d '{"user":"<user id>"}' https://clrd.example.com/api/v1/tokens/<token id>/user
```

Change her topics later with `PUT /api/v1/users/{id}` and `{"grants":[...]}`:
every device she has, including browsers already signed in, follows at once.
To share a topic with someone else, give their user a grant on it (read,
publish or both). A token's own scopes stay its limit, a user grant never
gives admin, and an admin token keeps full admin. `{"grants":null}` means
the user limits nothing and each device keeps its own access. Tokens with no
user work exactly as before. The same tools are in MCP: `users`,
`create_user`, `set_user_grants`, `set_token_user`, `delete_user`.

### Users and tokens in a config file

Optional. Set `CLRD_CONFIG` to a JSON file and every start makes the users
and tokens in it match the file, so a server can be rebuilt from config:

```json
{
  "users": [{"name": "Ann", "grants": [{"topic": "family", "scopes": ["read", "publish"]}]}],
  "tokens": [
    {"name": "admin", "secret": "$CLRD_ADMIN_SECRET", "scopes": ["admin"], "approve": "allowed"},
    {"name": "ann-phone", "secret": "$ANN_PHONE_SECRET", "scopes": ["read", "publish"], "user": "Ann"}
  ]
}
```

A token is its secret: the value a device sends, `clrd_` and at least 15
more characters (`echo clrd_$(openssl rand -hex 20)` makes one). `"$NAME"` reads it from the
environment variable `NAME`, so the file itself holds no secret. Each token
takes the same fields as `POST /api/v1/tokens`, plus `approve` and `user`
(a user name from the file). A token already made on the API is taken over
when the file names its secret. Tokens and users the file made and no
longer lists are removed at the next start, with every browser signed in
with them; ones made on the API are left alone. A user the file drops is
kept, with a warning in the log, when it was made on the API or a token made
there still uses it. The file wins over API edits
to its rows at every start. A file with a mistake (an unknown field, a short
secret, a user it does not list) stops the server with the reason, and
changes nothing. With an admin token in the file, no setup link is printed.

## Settings

In the web inbox, open **Settings > Display > Appearance** to choose a color
theme. Default keeps the original look. High contrast uses stronger outlines,
and Midnight uses a black background in dark mode. Custom opens six color
pickers with a preview. Save theme shares the choice across your signed-in
browsers. Theme on this browser can override that choice. The Light or dark
setting stays on this browser, and Custom uses the shade of its own background.

Under **Share custom colors**, choose **Export custom colors** to select a
code you can copy. To import one, paste it in **Theme code** and choose
**Preview imported colors**. The preview applies in this tab. Choose **Save
theme** to share it with your signed-in browsers, or **Cancel preview** to
return to your saved colors.

Automate the same choices with `PUT /api/v1/settings` or the MCP `settings`
tool. For example, send `{"theme":"high-contrast"}`. To use a custom theme,
send `theme: custom` and all six `theme_colors` from the
[theme contract](SPEC.md#color-themes-584). clrd checks text and state colors
for contrast before saving. Use `device_theme` in MCP for a device override.

In **Settings > Inbox > Keyboard shortcuts**, turn off **Single-character
shortcuts** to disable shortcuts like `C` and `/` across your signed-in
browsers. Ctrl or Cmd+K still opens the command palette. Agents can send
`{"single_key_shortcuts":false}` through the API or MCP `settings` tool.

### Server environment

| Variable | Default | Meaning |
|---|---|---|
| `CLRD_LISTEN` | `:8080` | Address to listen on. |
| `CLRD_DB` | `/data/clrd.db` if it exists, else `~/.local/share/clrd/clrd.db` (or under `$XDG_DATA_HOME`) | SQLite file. Its folder must be writable (WAL files live next to it). |
| `CLRD_BASE_URL` | unset: links use the address the browser opened clrd on | Public URL, used in the setup and phone pairing links. Set it to your https URL behind a proxy; a proxy that rewrites the host or drops the port then still works for clrd's own pages. A path in it (`https://example.com/clrd`) serves everything under that path. |
| `CLRD_RETENTION` | `720h` | How long dismissed and resolved rows, and the event log, are kept. This is the starting value: once someone sets "Keep cleared messages" in Settings (or `keep_cleared_days` over the API or MCP), that setting wins, and a topic can have its own value (in the Keep cleared column of Settings > Notifications > Topics, or `topic_keep_cleared_days`). Open messages stay by default. |
| `CLRD_NTFY_CACHE_TOPICS` | unset | Comma-separated exact topic names whose active and acknowledged notifications age out after `CLRD_RETENTION` since their last update. The hourly prune leaves snoozed and delayed messages alone until they wake. |
| `CLRD_NTFY_IMPLICIT_UPLOADS` | `off` | Set to `on` to accept unnamed large or binary ntfy publishes as attachments. File limits and authorization still apply. |
| `CLRD_NTFY_TEMPLATE_DIR` | unset | Existing directory of operator-managed ntfy `.yml` templates, read on publish. See [named templates](migrate-from-ntfy.md#named-templates). |
| `CLRD_ATTACHMENTS` | `attachments` next to the database | Folder for uploaded files. |
| `CLRD_PUBLIC_PAGES` | `on` | `off` hides the landing page and docs on a private server: `/` goes to the inbox, `/docs` is 404, and `robots.txt` asks every crawler to stay out. |
| `CLRD_ATTACHMENT_MAX_MB` | `15` | Largest file one notification can carry, in MB. |
| `CLRD_ATTACHMENT_TOTAL_MB` | `5000` | Space all stored files may use together, in MB. Uploads past it get 507. |
| `CLRD_RATE_TOKEN` | `60` | Publishes a minute one token may send, with a burst of the same size. Past it gets 429 with `Retry-After`. `0` turns it off. |
| `CLRD_RATE_TOPIC` | `60` | Publishes a minute one topic may take from all tokens together. `0` turns it off. |
| `CLRD_NTFY_REQUESTS_PER_MINUTE` | `0` (off) | ntfy API requests per minute per client address, with a burst of the same size. Over the limit, clients get 429 with `Retry-After`. |
| `CLRD_NTFY_MAX_SUBSCRIPTIONS` | `0` (off) | Maximum open ntfy subscriptions per client address. A finite poll uses no subscription slot. A rejected open subscription gets 429 without a retry time. |
| `CLRD_TRUSTED_PROXIES` | unset | Comma-separated CIDRs or addresses of your reverse proxies, for example `127.0.0.1,172.16.0.0/12`. Only these may set the client address with `X-Forwarded-For`, the link scheme with `X-Forwarded-Proto`, or sign in a user with `CLRD_PROXY_AUTH_HEADER`. Unset, any loopback or private-network peer may set `X-Forwarded-For` and `X-Forwarded-Proto`, but `CLRD_PROXY_AUTH_HEADER` is never trusted. |
| `CLRD_PROXY_AUTH_HEADER` | unset (off) | HTTP header name (for example `Remote-User`) that a login proxy sets to the signed-in clrd user's name, so the web inbox needs no second login. Requires `CLRD_TRUSTED_PROXIES`; requests from any unlisted address ignore the header. See [Sign in from a login proxy](#sign-in-from-a-login-proxy). |
| `CLRD_OIDC_ISSUER` | unset (off) | OpenID Connect issuer URL (`https`, or `http` only for loopback) for web inbox sign-in. Must be set with `CLRD_OIDC_CLIENT_ID` and `CLRD_OIDC_CLIENT_SECRET`. See [Sign in with OpenID Connect](#sign-in-with-openid-connect). |
| `CLRD_OIDC_CLIENT_ID` | unset (off) | OpenID Connect client ID. Must be set with `CLRD_OIDC_ISSUER` and `CLRD_OIDC_CLIENT_SECRET`. |
| `CLRD_OIDC_CLIENT_SECRET` | unset (off) | OpenID Connect client secret. Never logged or returned by `GET /api/v1/server`. |
| `CLRD_OIDC_CLAIM` | `preferred_username` | ID token claim matched by exact name against an existing `person` user in clrd (for example `preferred_username` or `email`). |
| `CLRD_IMAGE_ALLOW` | unset | Comma-separated IP:port pairs to allow for [card image fetches](card-images.md). By default only public destinations on ports 80 and 443 are allowed. An entry like `192.168.1.10:8096` allows that exact destination. |
| `CLRD_HOOK_ALLOW` | `on` | `off` locks the [webhook LAN allow list](integrations/webhooks-out.md#receivers-on-your-lan) empty: webhooks reach only public addresses on ports 80 and 443, whatever an admin saved, and no token can change it. Set it on a box that runs other services on loopback or a private network. |
| `CLRD_WATCH_ALLOW` | unset | Extra exact IP:port pairs that [watches](watches.md#source-access) may contact, comma-separated. Only public addresses on ports 80 and 443 are allowed by default. |
| `CLRD_METRICS` | `off` | `on` exposes Prometheus metrics at `GET /metrics` (requires an admin token with no topic limit). |
| `CLRD_CONFIG` | unset | A JSON file of users and tokens applied at every start. See [Users and tokens in a config file](#users-and-tokens-in-a-config-file). |

`GET /api/v1/server` with an admin token returns every one of these as in
effect, defaults filled in (except `CLRD_OIDC_CLIENT_SECRET`, which is never
returned), so an agent can check a setup. They change only by setting the
variable and restarting.

## More than one server on a phone

The Android app can talk to several clrd servers, say a home one and a work
one. Add one under Settings, Devices, Servers, Add server (its address and a
token, or scan its QR code), or open a pairing link for a server the phone does
not have yet. Each server keeps its own connection, settings and
notifications. The inbox shows one at a time: pick which with the server name
at the top, or tap that server in the Servers list. Tray entries name their
server once there is more than one, and a tap opens that server's inbox.
Remove a server from the same list; the server keeps its own copy, and the
phone stays in its device list until you unlink it there.

## Use a local address on Android

Under **Settings > Devices > Server**, enter a **Local server address** for
the selected server and tap **Save local address**. Both addresses must lead
to the same clrd database. For example, enter
`https://clrd.home.example.com` as the local address and keep your regular
address for use away from home.

On reconnect, clrd gives the local address a short reachability check and
uses the regular address if the local one fails. Sync resumes from the same
point on either address. The check uses reachability and needs no Wi-Fi name
or location permission. The phone needs to sync once through the regular
address to recognize the database. Clear the local field and save to turn it off.

An address without a scheme means HTTPS. Prefer HTTPS with a certificate the
phone trusts: it protects the device token if a different network has a
server at the same address. A plain `http://` address, such as
`http://192.168.1.10:8080`, works when you type the scheme, but the phone then
sends its token unencrypted to whatever answers at that address on every
network it joins. The phone offers its client certificate only to the regular
address, so a server that requires one is always reached there.

## HTTPS and the reverse proxy

Phones need HTTPS. The proxy must pass WebSocket upgrades and must not buffer
streams. clrd sends a keepalive every 30 seconds, so idle timeouts of a
minute or more are fine.

Using your own certificate authority? Install its CA certificate on the phone
(Settings, Security, Encryption and credentials, Install a certificate, CA
certificate). The Android app trusts CAs installed that way.

Server behind mutual TLS (a client certificate at the proxy)? Install the
certificate on the phone (same screen, VPN and app user certificate), then in
the app pick it under Settings, Devices, Client certificate. The key stays in
Android's key store, and clrd offers it only to the server address it was
picked for, and only once that server has proved its name, never to a site a
message links to. Change the server address and you pick it again. With
more than one server, each has its own: switch to the server, then pick. A
second server that accepts only certificate holders cannot be added yet,
since adding one makes a request before a certificate can be picked (#885).
Picking needs the phone's own dialog, so an agent cannot set it over the API.

Caddy (handles certificates and WebSockets on its own):

```
clrd.example.com {
	reverse_proxy localhost:8080
}
```

clrd limits wrong passwords per address. When the request comes from
loopback or a private network it takes the address from the last
`X-Forwarded-For` hop, which Caddy sends by default and the nginx block below
sets. If other machines on your private network can reach clrd directly, set
`CLRD_TRUSTED_PROXIES` to your proxy's address so they cannot fake theirs.

nginx (the `map` goes in the `http` block):

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    client_max_body_size 16m;
    proxy_buffering off;
    proxy_read_timeout 1h;
}
```

The nginx body limit above allows the default 15 MB attachment plus request
metadata. Raise it alongside `CLRD_ATTACHMENT_MAX_MB` if you allow larger files.

### Under a sub-path

To serve clrd at `https://example.com/clrd/` instead of its own host name, put
the path in `CLRD_BASE_URL` (`https://example.com/clrd`). Every page, link,
asset, API route and the WebSocket then live under `/clrd/`, and the sign-in
cookie is scoped to it. The proxy can pass the path through or strip it; both
work. The path cannot start with `/api`. In Caddy, match both the base address and its children with
`@clrd path /clrd /clrd/*`, then use `handle @clrd` with the same
`reverse_proxy` line. In nginx, use the same block as `location /clrd/`. In the Android app, enter the full
address with the path.

### Sign in from a login proxy

Optional and off by default. If you already run a forward-auth proxy (Authelia,
Authentik, Tinyauth, oauth2-proxy) in front of clrd, set both
`CLRD_PROXY_AUTH_HEADER` (for example `Remote-User`) and `CLRD_TRUSTED_PROXIES`
(the exact addresses or CIDRs of your reverse proxy). clrd ignores the header
unless the request comes directly from a listed proxy address, and refuses to
start if `CLRD_PROXY_AUTH_HEADER` is set without `CLRD_TRUSTED_PROXIES`.

The header value must match an existing clrd user's exact name (create users
with `POST /api/v1/users` or in `CLRD_CONFIG`). Unknown names and agent users
are ignored. The signed-in browser gets `read` and `publish` scoped to that
user's grants (never `admin`), so updating the user's grants takes effect on
the next request. Proxy-authenticated sessions are for the web inbox: they
cannot link a phone, approve browser pairings, or register Web Push
subscriptions. Requests that send an `Authorization` header (phones, scripts,
ntfy clients) keep using their own token, and ntfy routes never accept the
proxy header.

Use an ordered `route` block in your reverse proxy so `Remote-User` is stripped
before `forward_auth` and before any bypass branch for token-authenticated API
or ntfy clients. Never trust an entire Docker bridge subnet; list only the
exact reverse proxy address that performs authentication.

Authelia with Caddy on the same host (`clrd` bound to `127.0.0.1:8080` with
`CLRD_PROXY_AUTH_HEADER=Remote-User` and `CLRD_TRUSTED_PROXIES=127.0.0.1`):

```
clrd.example.com {
	route {
		request_header -Remote-User
		forward_auth authelia:9091 {
			uri /api/authz/forward-auth
			copy_headers Remote-User
		}
		reverse_proxy 127.0.0.1:8080
	}
}
```

Tinyauth with Caddy on a dedicated Docker backend network where only Caddy has
`172.28.0.2` and `clrd` does not publish port `8080` to the host (`clrd`
running with `CLRD_PROXY_AUTH_HEADER=Remote-User` and
`CLRD_TRUSTED_PROXIES=172.28.0.2`):

```
clrd.example.com {
	route {
		request_header -Remote-User
		forward_auth tinyauth:3000 {
			uri /api/auth/caddy
			copy_headers Remote-User
		}
		reverse_proxy clrd:8080
	}
}
```

### Sign in with OpenID Connect

Optional and off by default. Set `CLRD_OIDC_ISSUER`, `CLRD_OIDC_CLIENT_ID` and
`CLRD_OIDC_CLIENT_SECRET` to let people sign in to the web inbox through an
OpenID Connect provider such as Authelia, Authentik, Keycloak or Google. clrd
refuses to start if only some of these variables are set, or if the issuer URL
is not `https` (`http` is allowed only for loopback).

Register this redirect URI in your provider:

```
https://clrd.example.com/api/v1/oidc/callback
```

Include any sub-path from `CLRD_BASE_URL` if you run clrd under one (for
example `https://example.com/clrd/api/v1/oidc/callback`).

clrd uses the authorization code flow with PKCE (`S256`), `state` and `nonce`,
and verifies ID tokens with `RS256` or `ES256` keys from the provider's JWKS.
Outbound calls go only to the configured issuer and the endpoints it publishes.

By default, clrd reads the `preferred_username` claim from the ID token; set
`CLRD_OIDC_CLAIM` (for example `email` for Google) to pick another claim. The
claim value must match an existing `person` user's exact name (create users
with `POST /api/v1/users` or in `CLRD_CONFIG`). Agent users are rejected, and
clrd never creates users automatically.

An OIDC web session lasts at most 7 days and has the same limits as a
proxy-authenticated session: `read` and `publish` scoped to the user's grants
on every request, `approve` denied, never `admin`, and no phone linking,
browser pairing approval or Web Push registration. Token login and ntfy routes
keep working unchanged.

Example environment variables for Authelia, Authentik or Keycloak:

```sh
CLRD_BASE_URL=https://clrd.example.com
CLRD_OIDC_ISSUER=https://auth.example.com
CLRD_OIDC_CLIENT_ID=clrd
CLRD_OIDC_CLIENT_SECRET=your-client-secret
CLRD_OIDC_CLAIM=preferred_username
```

## Publish and subscribe from the command line

The server binary also works as a client. Set `CLRD_TOKEN` to a token with
publish or read access as needed. The commands use the local listen port by
default. For a remote server, set `CLRD_URL` to its HTTPS base URL, including
any sub-path.

```sh
clrd publish --title "Disk space" --priority high --tags infra,disk infra "Disk is 91% full"
clrd poll --since 1h infra,ops
clrd subscribe infra,ops
```

Publish prints the server's JSON reply. Poll prints stored events as
newline-delimited JSON and exits, with retained history as the default.
Subscribe streams new events until the connection closes or you stop it
with Ctrl+C. Use `--since` to start a stream with replay.

## Health

`GET /healthz` returns `{"ok":true,"seq":N}`. The Docker image runs
`clrd health` as its health check. Point your uptime monitor at `/healthz`.

## Backups

All state is the SQLite file plus the `attachments` folder next to it. Stop
clrd, copy `clrd.db` together with any `clrd.db-wal` and `clrd.db-shm` next to
it and the `attachments` folder, start clrd. Or, with the `sqlite3`
tool on the host, take a live copy:

```sh
sqlite3 /path/to/clrd.db ".backup /path/to/clrd-backup.db"
cp -r /path/to/attachments /path/to/attachments-backup
```

A file replaced between the two copies can be missing from the backup; stop
clrd first if you need an exact copy.

Phones and browsers keep their last sequence number. If you restore an older
backup, stop clrd first and restore over the old `clrd.db`, leaving the small
`clrd.db.epoch` file next to it in place. clrd then sees the database went back
in time and tells every client to drop its local copy and resync.

## Coming from ntfy

clrd speaks ntfy's publish and subscribe API, so existing scripts, the `ntfy`
CLI and webhook senders keep working. Change the server URL and use a clrd
token:

```sh
curl -u :$CLRD_TOKEN -H "Title: Backup failed" -d "nas-1: exit 2" https://clrd.example.com/backups
ntfy publish --token $CLRD_TOKEN https://clrd.example.com/backups "nas-1: exit 2"
ntfy subscribe --token $CLRD_TOKEN https://clrd.example.com/backups
```

Send `X-Id: <key>` (or publish to `/{topic}/{key}`) to update one
notification instead of stacking new ones, and `Status: resolved` with the
same key to clear it everywhere when the problem goes away. Send
[Alertmanager](integrations/alertmanager.md) webhooks with
`?template=alertmanager` and [Grafana](integrations/grafana.md) webhooks with
`?template=grafana`. Firing alerts appear and resolved alerts clear.

Send a file as the body of a `PUT` or `POST` with `X-Filename`, or link to a
file with `X-Attach`. When both are set, `X-Filename` names the link and the
body stays the message. The optional unnamed-upload setting is listed under
[Server environment](#server-environment). Use `X-Icon` for an icon URL.

Anonymous topics are off until an admin sets them, with
`PUT /api/v1/ntfy/anonymous` or the MCP tool `set_ntfy_anonymous`, or
`clrd import ntfy` brings over ntfy's `everyone` rules
([Switch from ntfy](migrate-from-ntfy.md)).

`Cache: no` sends a live-only message. The values `false` and `0` also
work. The message goes to open ntfy streams and is stored nowhere, so it
never shows in the inbox or a replay.
It cannot be delayed, repeated, carry a file or an `Id`.

`view` action buttons work everywhere. The server also accepts `copy` action
buttons on any topic and passes them to ntfy subscribers. In the web inbox,
Android inbox and Android notification shade, the button copies its value to
the clipboard and clears the notification after a successful copy if the
action sets `clear`. Android hides the value from the clipboard preview. Use
`copy, Copy code, 123456` in `X-Actions` or set `value` in the JSON action.
`http` and `broadcast` buttons are
stored and passed to ntfy apps once an admin turns them on for the topic
(`{"device_actions":true}` on `PUT /api/v1/topics/{topic}`, or the MCP tool
`set_topic`); until then they are dropped. The clrd Android app runs these
actions from its notification shade. The web inbox shows them under the card
as text.

Not supported yet: email and phone call forwarding.

## Upgrading

Pull, rebuild, restart. Take a backup first.

Your server shows its version, and what changed in each one, at
`/api/v1/version` and `/docs/changelog`. A Docker build has no git history
to read, so to show the exact commit too, pass it in:

```sh
CLRD_COMMIT=$(git rev-parse HEAD) docker compose build
docker build --build-arg CLRD_COMMIT=$(git rev-parse HEAD) -t clrd .
```

A plain `docker compose build` still works: the commit is left empty and the
build date is the time of the build (`CLRD_DATE` overrides it). A `go build`
inside the git checkout fills both in from the last commit on its own.

The full API is at `/openapi.json` on your server.
