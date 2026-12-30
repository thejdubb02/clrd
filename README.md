<img src="assets/logo.svg" alt="" width="72">

# clrd

**Self-hosted notifications. Dismiss once, gone everywhere.**

Send an alert with one HTTP request. Clear it in the Android app or web inbox,
and clrd clears it on your other linked devices by default. Devices that were
offline catch up when they reconnect. The sender can also resolve the alert
when the problem is fixed.

Small on purpose. The server is one 16.3 MB binary (measured 2026-12-02;
ntfy 2.38.1: 77.5 MB) and the Android app is a 2.1 MB APK (clrd F-Droid
build on 2026-11-26; ntfy 1.25.2: 9.3 MB measured 2026-11-20). CI fails any
change that grows either past its [size budget](.github/size-budget).

<picture>
  <source media="(max-width: 600px) and (prefers-color-scheme: dark)" srcset=".github/images/inbox-phone-dark.png">
  <img src=".github/images/inbox-light.png" alt="clrd web inbox with a backup failure, a disk warning, an acknowledged alert and an approval request" width="900">
</picture>

[Quick start](#quick-start) · [Android install](android/README.md#install-from-the-clrd-f-droid-repo) · [Compare alternatives](#how-clrd-compares) · [Docs](#docs)

## Quick start

Try clrd locally with Go 1.24 or newer. Run this from a fresh checkout:

```sh
git clone https://github.com/thejdubb02/clrd.git
cd clrd
CGO_ENABLED=0 go build -o clrd ./server/cmd/clrd
CLRD_DB=./clrd-demo.db CLRD_LISTEN=127.0.0.1:8080 \
  CLRD_BASE_URL=http://127.0.0.1:8080 ./clrd
```

Open the one-time setup link printed in the terminal to create your admin
sign-in. Keep the server running. From a second terminal in the same directory,
create a publish-only token for the demo topic and send a test notification:

```sh
CLRD_TOKEN=$(CLRD_DB=./clrd-demo.db ./clrd token create --name demo --scope publish --topics demo)
curl --fail-with-body http://127.0.0.1:8080/api/v1/notifications \
  -H "Authorization: Bearer $CLRD_TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"topic":"demo","title":"Backup finished","message":"The demo backup is ready."}'
```

Open the [local inbox](http://127.0.0.1:8080/app) to see the alert. For a server
your phone can reach, follow the [self-hosting guide](docs/self-host.md) to
build with Docker Compose and put it behind HTTPS. The signed Android app is
available from [clrd's own F-Droid repo](android/README.md#install-from-the-clrd-f-droid-repo).

## What it does

- **One Go binary with SQLite.** The server includes the web inbox and API.
  [Install the web inbox](docs/web-app.md) on a phone or computer. Android
  works without Google Play Services.
- **Shared alert state.** Acknowledge, snooze, clear, resolve or mark an alert
  seen or handled. Use [live cards](docs/integrations/live-cards.md) to update
  an existing alert or record a recovery and [watches](docs/watches.md) to
  check an HTTP endpoint or a JSON value. Select several cards for bulk actions.
- **Control what interrupts you.** Repeat alerts until acted on, silence a
  topic or tag, pin important cards or enable full-screen urgent alerts for
  selected Android topics. Clearing in the inbox syncs by default. Swiping
  away an Android tray notification hides it locally by default.
- **Full Android inbox.** Search cards, clear the matches with Undo, snooze to
  tonight, tomorrow or a custom time, silence a topic, use your web color rules
  and themes, and choose which devices a sent note alerts. An Admin screens
  switch (off by default) opens the server's web settings pages inside the app.
- **Catch silent failures.** Give a topic a check-in interval and clrd raises
  an urgent alert when a backup or cron job stops reporting in.
- **See who sends.** The Senders page lists every service that sends, and lets
  you pause, mute, cap or reroute one.
- **No token typing.** Link a phone by scanning a QR code and matching a
  4-digit number, or sign in a browser by scanning its code and approving it
  on your phone.
- **Approve agent commands from your phone.** The
  [Claude Code plugin](docs/integrations/claude-code.md) and Codex setup can
  ask you before running a command.
- **Keep the tools you already use.** clrd accepts many ntfy clients,
  Gotify senders and scripts that can point their Pushover requests at clrd.
  Import existing [ntfy](docs/migrate-from-ntfy.md) or
  [Gotify](docs/migrate-from-gotify.md) data.
- **Send from scripts, monitors and agents.** Use REST, the [SDKs](sdk/),
  [webhook templates](docs/integrations/README.md), or
  [MCP](docs/integrations/mcp.md). Agents can request a reply that you can
  answer from your inbox.

<p>
  <img src="android/screenshots/inbox-light.png" alt="clrd Android inbox with a backup failure and an approval request" width="225">
  <img src=".github/images/settings-search-light.png" alt="clrd web settings filtered to match sound" width="570">
</p>

[Dark web inbox on a phone](.github/images/inbox-phone-dark.png) · [Android screenshots](android/README.md#screenshots)

The examples use demo data. See the [web capture script](web/e2e/screens.mjs)
and [Android capture tests](android/app/src/test/java/me/itsjustin/clrd/ScreensTest.kt).

## How clrd compares

Checked against official documentation on 2026-12-29. clrd is for alerts whose
state should follow you across devices. Its Android app and installable web inbox
share that state. iPhone and iPad use the web inbox. The clrd server processes
message contents, so it does not provide end-to-end message encryption.

| Tool | Where it may be the better fit |
| --- | --- |
| [ntfy](https://docs.ntfy.sh/config/#ios-instant-notifications) | Native iOS app and documented instant iOS delivery for self-hosted servers through an upstream push server. ntfy also supports [email notifications](https://docs.ntfy.sh/config/#e-mail-notifications). |
| [Gotify](https://gotify.net/docs/oidc) | Self-hosted push with built-in OpenID Connect sign-in. Gotify also offers a [server plugin API](https://gotify.net/docs/plugin) for extending the server. |
| [Pushover](https://pushover.net/api#e2ee) | Hosted delivery with native iPhone and iPad apps, and optional end-to-end encryption for supported message fields on iOS and Android. |
| [Apprise](https://github.com/caronc/apprise#supported-notifications) | One gateway that fans out to email, SMS and chat services such as Discord and Slack. Apprise can also deliver to clrd using [ntfy or Gotify URLs](docs/integrations/apprise.md). |
| [Pushbullet](https://docs.pushbullet.com/v15/#end-to-end-encryption) | Android notification mirroring, SMS and shared clipboard, with optional end-to-end encryption for those features. |
| [Bark](https://github.com/Finb/Bark/blob/master/docs/en-us/tutorial.md) | Native iPhone and Apple Watch delivery, with a [self-hostable server](https://github.com/Finb/Bark/blob/master/docs/en-us/deploy.md). |
| [Pushcut](https://www.pushcut.io/support/notifications) | iOS automation with webhook-triggered notifications that can run Apple Shortcuts or HomeKit scenes. |
| [Novu](https://docs.novu.co/platform/inbox) | An embeddable inbox for product notifications and [workflows](https://docs.novu.co/platform/workflow/add-and-configure-steps) with digests and delivery across multiple channels. |

## Docs

- [Self-hosting, HTTPS, backups and server settings](docs/self-host.md)
- [Web inbox and Web Push](docs/web-app.md)
- [Alert formatting](docs/formatting.md), [card images](docs/card-images.md), [color rules](docs/color-rules.md)
- [Watches](docs/watches.md), [repeats](docs/repeat.md), [silences](docs/silences.md)
- [Migrate from ntfy](docs/migrate-from-ntfy.md) or [Gotify](docs/migrate-from-gotify.md)
- [Integration guides](docs/integrations/README.md) and [API and sync spec](docs/SPEC.md)
- [Android app](android/README.md), [web development](web/README.md), [desktop source builds](desktop/README.md)

## Project status

clrd is pre-1.0. The [v0.2.0 release](https://github.com/thejdubb02/clrd/releases/tag/v0.2.0)
is a source tag. Build the server and the experimental Linux and Windows apps
from source. The [changelog](CHANGELOG.md) tracks shipped changes.

Contributions are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) and use
[SECURITY.md](SECURITY.md) to report vulnerabilities privately. clrd is
[Apache-2.0](LICENSE). Geist and Geist Mono are under the
[SIL Open Font License](assets/fonts/OFL.txt). You can also
[leave a tip](https://donate.stripe.com/9B614mcl7fm72b0fyQco001).
