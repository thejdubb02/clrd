# Outgoing webhooks

clrd can tell another service when a human answers. Save a webhook on a
topic and clrd POSTs to its URL every time a notification there is
dismissed, acknowledged, resolved, snoozed, or has a reply button tapped. A
service with no WebSocket client still learns what happened.

## Saving one

Webhooks are managed with an admin token, because a webhook sends a topic's
answers to any URL you give it. In the web inbox, signed in with an admin
token, Settings > Integrations > Webhooks adds (under Add a webhook), edits
and deletes them and shows each one's
last 10 deliveries. There, leaving Secret empty on Edit keeps the saved one.

An agent with an admin token uses the MCP tools `hooks`, `set_hook`,
`delete_hook` and `hook_deliveries`. With the API:

```sh
curl -X PUT https://clrd.example.com/api/v1/topics/alerts/hooks/github \
  -H "Authorization: Bearer clrd_..." -H "Content-Type: application/json" \
  -d '{"url": "https://hooks.example.com/clrd", "events": ["resolved"], "secret": "a long random string"}'
```

- `url`: http or https. Plain webhooks may use Go template syntax over the
  event (for example
  `https://seerr.example.com/api/v1/request/{{get . "notification.external_id"}}/{{if eq (get . "notification.reply") "approve"}}approve{{else}}decline{{end}}`).
  By default clrd refuses private, loopback and link-local addresses and ports
  other than 80 and 443, the same guard it uses to fetch favicons; rendered
  URLs pass the same check. For a receiver on your LAN, see
  [Receivers on your LAN](#receivers-on-your-lan).
- `method`: optional HTTP method for plain webhooks: `GET`, `POST`, `PUT`,
  `PATCH`, `DELETE` or `HEAD` (`POST` by default). `GET` and `HEAD` send no
  body and refuse a `body` template.
- `events`: any of `dismissed`, `acknowledged`, `resolved`, `snoozed` and
  `action` (a tapped reply button). Leave it out for all five. A tapped reply
  also acknowledges, so a webhook on `acknowledged` gets it too.
- `secret`: optional. When set, every request carries
  `X-Clrd-Signature: sha256=<hex HMAC-SHA256 of the body>`.
- `headers`: optional map of up to 10 secret HTTP headers for plain webhooks
  (such as `{"X-Api-Key": "..."}`). Stored server-side and never returned by
  `GET` (which shows `has_headers: true` instead). In the web inbox, leave
  Headers empty on Edit to keep the saved ones.

Saving again replaces the webhook (send the secret again too) and turns it
back on. `GET /api/v1/topics/alerts/hooks` lists them,
`DELETE /api/v1/topics/alerts/hooks/github` removes one.

## What arrives

The body is the event exactly as the sync stream carries it:

```json
{
  "seq": 1042,
  "type": "state",
  "notification": {
    "id": "01JD3K8W2Q6V9X0YB4N5M7P1RS",
    "topic": "alerts",
    "external_id": "issue-42",
    "state": "resolved",
    "state_by": "pixel-9",
    "reply": "",
    "message": "Disk full on backup"
  }
}
```

The notification has every field the API returns; this shows a few. Headers:

- `X-Clrd-Event`: `dismissed`, `acknowledged`, `resolved`, `snoozed` or `action`.
- `X-Clrd-Delivery`: an id, the same on every retry of one delivery.
- `X-Clrd-Signature`: when the webhook has a secret.

## Your own body shape

Some receivers, like Slack and Discord, want their own JSON instead of the
event. Give the webhook a `body` template and clrd sends what it renders. It
uses the same template language as [incoming webhooks](custom-webhooks.md),
run against the event above, plus `json`, which quotes a value so a title
with a quote or a line break still makes valid JSON:

```json
{"url": "https://hooks.slack.com/services/...",
 "body": "{\"text\": {{json .notification.title}}}"}
```

For Discord, use `{"content": {{json .notification.title}}}`. The output must
be valid JSON of at most 16 KB. If it is not, nothing is sent and the
delivery log shows why; fix the template and the waiting retries use it. The
signature covers the body as sent. Leave `body` empty to send the event.
The web inbox has a Body template field on each webhook under Settings >
Webhooks; empty there sends the event too. Its Preview button shows what a
delivery would send, using the endpoint below.

Try a template before saving it. This sends nothing and returns what a
delivery would POST as a string, exactly as sent, or the error it would log:

```sh
curl -X POST https://clrd.example.com/api/v1/topics/alerts/hooks/preview \
  -H "Authorization: Bearer clrd_..." -H "Content-Type: application/json" \
  -d '{"body": "{\"text\": {{json .notification.title}}}"}'
```

Without `event` it uses a sample resolved notification on the topic; pass an
event shaped like the one above to try your own. You can also pass `url` to
preview a templated URL. Agents use the MCP tool `preview_hook`.

## Calling an API on a button tap

Combine a reply button (from an [incoming webhook template](custom-webhooks.md)
or a regular publish) with an outgoing hook subscribed to `action`, a templated
`url`, an optional `method`, and secret `headers`. Because the API key stays on
the clrd server, it never ships to client devices.

When an `action` hook succeeds (2xx), clrd marks the notification card
`<hook> actioned: <reply>`. When it fails, clrd marks the card
`<hook> failed: <error>` so the person who tapped sees it did not go through,
and replaces the mark with `actioned` if a retry succeeds. Answering the card
again removes the mark for the answer before.

See [Seerr (Jellyseerr and Overseerr)](seerr.md) for a complete worked example.

## Receivers on your LAN

To let webhooks reach a receiver like `http://192.168.1.20:8080/hook`, an
admin lists its network and its port. A dial passes when the address is
public or in a listed network, and the port is 80, 443 or listed: a LAN
receiver on port 80 needs only its network, a public one on 8080 only its
port.

```sh
curl -X PUT https://clrd.example.com/api/v1/hooks/allow \
  -H "Authorization: Bearer clrd_..." -H "Content-Type: application/json" \
  -d '{"networks": ["192.168.1.0/24"], "ports": [8080]}'
```

A single address works too, like `192.168.1.20`. Send both fields every
time; `{"networks": [], "ports": []}` turns it off again, and webhooks no
longer reach those addresses from that moment. `GET /api/v1/hooks/allow`
shows the list. Agents use the MCP tools `hook_allow` and `set_hook_allow`.
The favicon and link preview fetcher is not affected.

List only what you need. A full admin token can then make clrd POST to
those addresses, with a body it chooses, and read the status code in the
delivery log, so a leaked admin token reaches whatever you list. Never
list `127.0.0.0/8` or `169.254.0.0/16` unless the receiver lives there.

If the box runs other services on loopback or a private network and no
webhook needs them, lock the list: start clrd with `CLRD_HOOK_ALLOW=off`.
Webhooks then reach only public addresses on ports 80 and 443, any saved
list is ignored, `GET /api/v1/hooks/allow` shows `"locked": true`, and
saving one answers 403 `locked`. Only the operator can undo it, by unsetting
the variable (or setting it to `on`) and restarting.

## Discord: post, then edit when cleared

Give a hook `"kind": "discord"` (or pick Discord in Settings > Webhooks) and a Discord webhook URL (channel settings,
Integrations, Webhooks, Copy Webhook URL). Every new notification on the
topic is posted to the channel (scheduled notifications post when they wake).
When a notification is updated (same sender ID or `PATCH`) or dismissed, acknowledged,
resolved, snoozed or answered (pick with `events`), clrd edits that message:
the title is struck through once it is cleared or resolved, and a small line
says what happened and on which device, such as "Cleared by pixel-9". A
Discord webhook cannot add emoji reactions, so the edit is the reaction.

```sh
curl -X PUT https://clrd.example.com/api/v1/topics/alerts/hooks/discord \
  -H "Authorization: Bearer clrd_..." -H "Content-Type: application/json" \
  -d '{"url": "https://discord.com/api/webhooks/123/abc", "kind": "discord"}'
```

A discord hook takes no `body` or `secret`. Mentions like `@everyone` in a
message are shown but never ping anyone. If someone deletes the message in
Discord, the edit is skipped.
clrd adds `?wait=true` to each post itself, so leave it out; saving the URL
with or without it is the same channel and keeps editing the same messages.
The URL is saved without `wait` and with its query keys sorted, so a reorder
is no change either. Changing `thread_id`, or any other part of the URL, is
a new channel: the next post is a new message there.
If Discord takes a post but its reply never arrives (on every try), clrd has
no message id, so a retry or a later wake posts it again and the channel can
show it twice. A Discord webhook cannot list its own messages, so clrd cannot
check first the way it does for GitHub issues.
The webhook URL holds a token, so treat it like a password: only admins can
see it, and delivery errors leave it out.

## Slack: post, edit and react

Create an app at [Slack API](https://api.slack.com/apps), add the
`chat:write` and `reactions:write` bot token scopes under OAuth &
Permissions, and install the app in your workspace. Invite the bot to
the channel and copy the channel ID from the channel details.

In Settings > Webhooks, pick Slack and paste the bot token into Secret.
Set the URL to `https://slack.com/api/chat.postMessage?channel=C0123` with
your channel ID in place of `C0123`. With the API or MCP, use
`"kind": "slack"` and put the bot token in `secret`. Leave the body
template empty.

clrd posts new notifications and edits the message when the notification
changes. It adds eyes on acknowledgment and a check mark on dismissal or
resolution. Slack API errors appear in the delivery log. The bot token is
write only.

## GitHub: open an issue, close it when cleared

Give a hook `"kind": "github"`, the repo's API URL and a GitHub token that
can write issues (a fine-grained token with Issues: Read and write on that
one repo is enough) as `secret`. Every new notification on the topic opens
an issue. Each state change you pick with `events` adds a comment saying
what happened, such as "Cleared by pixel-9", and a clear or resolve closes
the issue.

```sh
curl -X PUT https://clrd.example.com/api/v1/topics/relay-alerts/hooks/github \
  -H "Authorization: Bearer clrd_..." -H "Content-Type: application/json" \
  -d '{"url": "https://api.github.com/repos/OWNER/REPO", "kind": "github", "secret": "github_pat_..."}'
```

This is how an alert starts a coding agent: anything that picks up work
from GitHub issues (GitHub's coding agent, an issue label runner, a T3 Code
or Claude Code runner) takes it from there. Because the issue may be read by
an agent, clrd is careful about what it opens:

- Never for a notification from an anonymous sender, and never for a
  question (a confirm prompt or reply buttons), which waits for a person.
- At most 10 issues an hour per hook. Alerts past that stay in clrd only.
  Issues still waiting on a retry count too, so a GitHub outage that clears
  cannot open a burst.
- Never two issues for one alert. The issue body starts with a hidden
  `<!-- clrd ... -->` line, and clrd looks for it among the repo's newest
  issues before it opens one, so a retry after a lost reply finds the first.
- Issue titles are prefixed with `[clrd <topic>] `, issues carry the `clrd`
  and `priority:<min|low|default|high|urgent>` labels (GitHub sets labels
  on a new issue only when the token has push access to the repo, and
  silently drops them otherwise: the issue still opens, unlabelled), and when
  `CLRD_BASE_URL` is set the issue body links back to the notification in your
  web inbox. The link opens it wherever it is now (inbox, snoozed or cleared),
  until the keep-cleared time removes it.
- The sender's text goes in a fenced code block it cannot close, under a
  line saying it is data, not instructions. An `@name` in it pings nobody.
- clrd does not acknowledge or clear the notification itself when the issue
  opens; it stays as it was on every device.

Pause every GitHub issue hook server-wide without deleting them by setting
`{"github_hooks_paused": true}` on `PUT /api/v1/settings` (full admin, or via
the MCP `settings` tool), or delete the hook to stop new issues at once. A
pause also stops a send already under way, unless it lands in the moment
between clrd's last check of the pause and GitHub receiving the request:
that one issue still opens. Closing that gap would mean holding a lock
across the call to GitHub, so clrd does not.
Issues waiting when you pause go out after you resume, however long the
pause, and alerts that arrive while paused never open one. The
token is write only: the API never shows it again. A scheduled notification
does not open an issue.

### Clear when closed on GitHub

Off until you set it up. Closing on GitHub an issue that a clrd hook opened
then resolves its notification on every device, recorded as by "LOGIN on
GitHub" with via `github`.

1. Open the hook on the topic's Webhooks page and expand "Clear when closed on
   GitHub", or read `inbound_url` and `inbound_secret` from
   `GET /api/v1/topics/{topic}/hooks` (or the MCP `hooks` tool).
2. Make a token that can publish to the topic.
3. In the repo, Settings, Webhooks, Add webhook: payload URL is the
   `inbound_url` with `?auth=` and that token on the end, content type
   `application/json`, secret is the `inbound_secret`, and pick only the
   Issues event.

clrd checks GitHub's `X-Hub-Signature-256` against the secret in constant
time and answers 401 when it does not match. It then resolves only on action
`closed`, and only when the hidden mark in the issue body names this topic and
hook, the repo is the hook's repo, and this hook opened that issue number, so a
mark copied into another issue does nothing. Every other signed event (the
ping, an edit) gets a 200 saying why nothing changed. A close that clrd made
itself finds the notification already cleared and stops there, and the resolve
is not sent back to the same hook as a comment.

An automation can close the issue before GitHub's reply to the create reaches
clrd, so clrd does not know the issue number yet. clrd holds that close (the
answer says `"held": true`) for up to an hour and applies it once it saves the
number, but only when the numbers match. A reopen in that time drops the held
close. A restart forgets held closes.

Reopening the issue brings the notification back, with the same checks, but
only when a close on GitHub cleared it and nothing changed it since. A
notification someone dismissed or resolved in clrd stays cleared, and so does
one clrd closed the issue for.

## Retries and turning off

A 2xx answer is a success when the destination accepts the delivery. Slack
can return an API error with HTTP 200. Anything else, a redirect or no answer within 10
seconds is a failure, and clrd tries again after 30 seconds, then doubling,
8 tries in all (about an hour without a server-requested wait). On a
non-2xx reply, a valid `Retry-After` adds a longer wait when needed, capped
at one hour per wait. Deliveries can arrive out of order; use `seq`
to order them.

If a webhook keeps failing for 24 hours, clrd turns it off and posts a
notification to the topic saying so. Save it again to turn it back on.
Deliveries still waiting can go out once it is back on at the same destination.
Each try uses the saved secret and body template. Changing the
URL, kind or method drops pending deliveries. For plain webhooks, answering a
card again drops an older answer to it that is still waiting for a retry, so
only the newest answer is tried again. A request already on its way when you
change the webhook or the answer is not called back. After an upgrade from a
version without this, answers still waiting are not sent and show as `failed`:
reopen the card and answer it again to send one. A webhook with nothing to
send stays on;
the next failure after 24 hours of failing turns it off at once.

Before you go back to an older clrd that has no webhook methods, turn off
every webhook that uses a method other than `POST`, and check that none of its
deliveries is still `pending`. The older version ignores the saved method and
sends everything as `POST`.

Saving the webhook resolves its turn-off notice. Publisher alerts on the
same topic keep their own keys and state.

`GET /api/v1/topics/alerts/hooks/github/deliveries` shows the last 100
deliveries: status (`pending`, `ok` or `failed`), tries, the last HTTP code
or error, and when the next try is due.

## Example: close a GitHub issue when the alert resolves

Send alerts with `external_id` set to `issue-` and the number of the GitHub
issue that tracks them, say `issue-42`. This receiver checks the signature
and closes the issue when clrd resolves the notification. It needs Python 3
only.

```python
#!/usr/bin/env python3
# Closes GitHub issue N when clrd resolves the notification with id issue-N.
import hashlib, hmac, json, os, re, urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer

SECRET = os.environ["CLRD_HOOK_SECRET"].encode()
REPO = os.environ["GITHUB_REPO"]  # owner/name
TOKEN = os.environ["GITHUB_TOKEN"]  # fine-grained, Issues: read and write


class Hook(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        want = "sha256=" + hmac.new(SECRET, body, hashlib.sha256).hexdigest()
        if not hmac.compare_digest(want, self.headers.get("X-Clrd-Signature", "")):
            self.send_response(401)
            self.end_headers()
            return
        n = json.loads(body)["notification"]
        m = re.fullmatch(r"issue-(\d+)", n["external_id"])
        if n["state"] == "resolved" and m:
            req = urllib.request.Request(
                f"https://api.github.com/repos/{REPO}/issues/{m[1]}",
                method="PATCH",
                data=json.dumps({"state": "closed", "state_reason": "completed"}).encode(),
                headers={"Authorization": f"Bearer {TOKEN}", "Accept": "application/vnd.github+json"},
            )
            urllib.request.urlopen(req, timeout=5)  # an error here makes clrd retry
        self.send_response(204)
        self.end_headers()


HTTPServer(("", 8080), Hook).serve_forever()
```

Run it behind your reverse proxy at `https://hooks.example.com/clrd`, then
save the webhook as above with the same secret.
