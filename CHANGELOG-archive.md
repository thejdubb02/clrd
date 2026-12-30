# Changelog archive

Older versions, newest first, moved out of [CHANGELOG.md](CHANGELOG.md)
so the server binary carries only the recent ones.

## 0.3.0 - 2026-12-30

### Added

- Token expiry: the web Add a service page now accepts an optional expiry, in-flight stream writes stop at token expiry instead of waiting for the write timeout, and browser setup counts only unexpired admin tokens across the parent chain (#1040).
- Sign in to the web inbox from a trusted login proxy header (Authelia, Authentik, Tinyauth) by setting `CLRD_PROXY_AUTH_HEADER` and `CLRD_TRUSTED_PROXIES` (#1054).
- Pin notifications through the API or MCP to keep them at the top of the web inbox until cleared or resolved. On Android, enable full-screen priority 5 alerts for selected topics.
- Android: per-topic built-in monochrome status bar icons (`alert`, `bell`, `bolt`, `calendar`, `chat`, `check`, `code`, `home`, `mail`, `money`, `server`, `shield`), pickable in Settings and settable through `PUT /api/v1/topics/{topic}` and the `set_topic` MCP tool (#1056).
- Android can use an optional local address for the same server and fall back to its regular address without losing its place in sync.
- Read-only Atom 1.0 feed per topic at `GET /{topic}/atom`, supporting `?token=` URL authentication for feed readers and dashboards alongside standard header and `?auth=` credentials.
- Live cards show when a monitor last checked in, when it goes quiet, and an optional recovery note that stays until you clear it.
- Watches can check prices or health URLs, alert once, and keep their cards current without ringing again. Set them up in web Settings, over the API, or through MCP.
- Server, Web, MCP: Incoming webhook templates can now render reply action buttons (`actions`), outgoing webhooks support templated URLs, custom HTTP methods (`method`), and write-only secret headers (`headers` / `has_headers`) while marking cards `actioned` or `failed` on action hook results, and a built-in `seerr` template adds Approve/Deny buttons for Jellyseerr and Overseerr requests (#1096).
- Android: a new Admin screens switch in Settings, Integrations, off by
  default. Turn it on to open the server's own web pages inside the app, for
  watches, webhooks, templates, color rules and stats. The page is signed in
  with a session that ends when you leave it and never gets this phone's token.
  If the server cannot be reached then, the app keeps trying to end it.
- The web inbox has two switches the Android app already had, both off by
  default and kept in each browser: "Full swipe acts" runs the first button
  when you swipe a card all the way across on a touch screen, and "Remove
  cleared items" keeps the Cleared page empty there while the server keeps
  its copy.
- Android cards show tags, Urgent and Pinned badges, a Mark button and a green Clear button.
- Android displays saved card colors and themes. Use web Settings to edit them.
- Search Android notifications by title, message or tag. Clear all includes Undo.
- Choose which linked devices alert from the Android Send dialog. Other readers still get the card quietly.
- Android offers Tonight, Tomorrow, a custom snooze time and timed topic silences.
- Show cover art and posters on cards from an image URL. clrd fetches, resizes
  and stores the picture as an attachment. Works with API and MCP sends,
  ntfy Attach URLs, and the Sonarr, Radarr and Jellyfin webhook templates (#1083).
- Select several notifications in the web inbox, the desktop window and the
  Android app, then copy, acknowledge, snooze, mark, clear or restore them
  together. Copy gives one block of text with each title, message and link.
  Undo after a Clear puts back only what that device cleared, never one
  another device cleared first.
- Fixed notification links, event polling during writes, ntfy delay validation,
  imported-token sign-in, IPv6 local commands, and MCP reply wait limits.
  Improved SDK error and timeout handling. Saved settings and sender drafts
  survive live updates, push setup can be retried, and overlapping clears
  and subscription saves no longer interrupt one another. Successful webhook
  deliveries are recorded during shutdown. A refused webhook keeps what was
  typed (except the secret), and the form shows only the fields its kind
  uses. F-Droid version names follow the latest release tag.

### Changed

- Privacy page: lists your privacy rights, why each kind of data is kept, how a request is verified and how someone can ask on your behalf.
- Android: the inbox Send button is now off by default, so it no longer covers a card's Clear while the Undo toast shows. Turn it on in Settings, Inbox, Send button.
- clrd automatically removes expired access keys, their watches and their linked devices at startup and during hourly cleanup.
- The web Settings page is easier to scan. A side list (a row of links on a
  phone) opens one group at a time, and search still finds a setting in any
  group. Subscribe, cleared-message keep time, link previews and icon for each
  topic now sit in one Topics table. Each setting has one short line, with
  the detail under "Learn more". Swipe buttons, snooze times and cleared
  messages save as you change them and say "Saved.", and adding a webhook or
  template opens from a button. Old links to a setting still work.

### Fixed

- The lists for signing a browser or phone back in as an old device now show each device's browser and system and when it was last seen (or linked), so two devices with the same name no longer look identical.
- A GitHub hook no longer drops a close that arrives before clrd has saved the new issue's number: clrd holds it for up to an hour and resolves the notification once the number is saved.
- Android shows the full-screen alert for a priority 5 alert it missed while offline, when the alert is under five minutes old, and closes the alert screen as soon as the alert is acknowledged, cleared or resolved on another device. The server now refuses a tray swipe that would clear a pinned notification, so older app builds can no longer clear a pin by swiping it.
- Starting a different desktop link now returns an error while a link is waiting. On Android, late replies no longer replace a newer pairing dialog or restore a closed agent invite.
- Every docs page now has its own search description, taken from its opening text, instead of one shared line.
- Outgoing webhooks no longer retry a waiting delivery with a method you changed since. For plain webhooks, answering a card again (say Deny after Approve) drops the older answer still waiting for a retry and its mark on the card. After an upgrade from an earlier version, plain webhook answers still waiting for a retry are not sent, since a newer answer may have replaced them. They show as failed in the webhook's deliveries; to send one, reopen the card and answer it again.
- Switching an outgoing webhook with a custom HTTP method to Discord, Slack or GitHub in Settings now saves cleanly. The OpenAPI schema lists `failed` as a notification mark, saving a Discord webhook after a rollback no longer drops its message IDs or waiting edits, and a delivery outcome stays recorded even if writing the card mark fails.
- Android: clearing several cards in a row no longer drops a leaving card below the next one before it closes.
- Android keeps signed-out servers when adding another server, keeps visible notifications in the tray after swipes, reports lost Do Not Disturb bypass on shared sound channels, retries unreadable approval prompts, saves server edits only after a successful test, checks the server database before saving missed notifications, and sends queued Ack, Clear and Snooze taps only to the server database they were made against.
- Desktop sync can connect to plain HTTP servers at IPv6 literal addresses, backs off between repeated stream resets, and keeps a waiting device link and its check number while the server is slow.
- `/sitemap.xml` is valid XML again, so search engines can read it. Its first line was sent with an escaped `<`.

### Security

- The web pages send a Strict-Transport-Security header when the server is reached over HTTPS, so browsers stop trying plain HTTP. Plain HTTP installs are unchanged.
- Keep Android token drafts out of saved activity state, scope agent invites to their server sign-in, reuse the right client certificate when relinking, open only short web links from the tray, and require HTTPS downloads from HTTPS desktop update feeds.
- The Docker image now runs on the Debian 13 distroless base. The Debian 12 base still trusts the emSign ECC Root CA - G3, whose intermediate keys were exposed (CVE-2026-144304); the Debian 13 certificate store no longer includes it, so outbound TLS from the server no longer accepts certificates chained to it.

## 0.2.0 - 2026-12-04

### Added

- ntfy compatibility: opt in to treating unnamed large or binary publishes as file uploads with the existing attachment limits (#851).

- Web Settings has a Color rules section: add, order and delete rules, with Severity and By topic presets and a note when a color looks like clrd's clear green; docs page docs/color-rules.md. Inbox cards now show their rule colors on a running server, which did not serve the card colors stylesheet (#165).
- Slack outgoing hooks post notifications, edit them on state changes, and add acknowledgment and clear reactions (#166)
- Stats adds a server-time heatmap, prior-period trends, volume breakdowns, same-token clears, quiet alarms, and live connections on the Stats page and API (#120).
- Integrations: n8n and Node-RED nodes can send, clear, acknowledge, resolve and snooze clrd notifications, and start workflows on new notifications or state changes (#113). Available to build from source.
- Install the web inbox on a phone or computer, with an offline screen and opt-in browser notifications. Clear or resolve an alert on another device and the open inbox removes its browser notification. Browser subscriptions can also be managed through MCP (#164).
- SDKs: the source-only create-clrd installer connects local AI agents to clrd with individual invites, configures MCP and hooks, and can remove the connections (#154).
- ntfy publish: headers carrying RFC 2047 encoded words (for example `Title: =?UTF-8?B?...?=`, as ntfy clients send non-ASCII text) are decoded, the same as on ntfy (#842).

- Android: add more than one server and switch between them; each keeps its own settings, connection and notifications (#78).
- Android: each server can have its own client certificate for mutual TLS, picked in Settings while that server is shown (#78).
- Desktop: the tray's About menu always has What's new (the server's history, or the project's when this computer is not linked), says plainly when this app is older or newer than the server, and reads "What's new in" the version for the first start after an update until it is opened (#580).
- Android: JVM screenshot tests render the inbox, an open card and Settings in light and dark mode to `android/screenshots/` for the README and CI verification (#658).
- Web: choose Default, High contrast, Midnight or a custom color theme with a live preview and contrast checks. The server saves it for your signed-in browsers, with optional device overrides and API and MCP support (#584).

- Web: Add a service on the Senders page. Pick a service (GitHub, Grafana, Sentry and the other webhook templates, or curl, ntfy, Gotify, Pushover), name it and pick a topic; clrd makes a token that can only publish to that topic and shows it once with a ready-to-paste URL or command and the service's guide, then says connected when its first message arrives (#119).
- Server and web: a sender can have its own icon, set in the rules form on its page, over the API (`PUT /api/v1/senders/{id}` `{"icon":"https://..."}`) or from an agent (`set_sender`). Its notifications that bring no icon get it, before the topic's icon; it shows on the Senders list and page, and the change can be undone like the other rules (#119).
- Rename, rotate and revoke a sender's token from its page in the web inbox, over the API (`PUT /api/v1/tokens/{id}`, `POST /api/v1/tokens/{id}/rotate`) or from an agent (`rename_token`, `rotate_token`). A rotated token keeps its id, rules and history; the old secret and the browsers signed in with it stop at once (#119).
- Android: Settings, Display, Formatting and links has the four switches the web inbox has (Markdown, web addresses as links, site icons, link previews). With link previews on, an opened message shows a card with the page title, summary and image, fetched by your server, and each topic's preview choice from the web is followed (#107).
- Android: a "Swipe clears everywhere" setting, off by default. With it on, swiping one notification out of the shade clears it on every device; swiping a group away or Clear all on several still only hides them on the phone (#271).
- Android: Settings, Devices has a "Clears everywhere" switch for this phone. Turn it off and clearing a notification on the phone hides it there only. Only an allowed device can change it; a phone that is not allowed is told so beside the switch (#767).
- Android: Settings, Devices, Client certificate picks a certificate installed on the phone for a server behind mutual TLS. The key stays in Android's key store and is offered only to the clrd server address it was picked for, never to a site a message links to (#152).
- Server and web: each device has "Clears everywhere", on by default. Turn it off and clearing a notification on that device hides it there only, while your other devices keep it; Undo brings it back. Set it in Settings, Devices, or with `PUT /api/v1/devices/{id}/clears` (#767).
- Server and web: a browser that signs in again replaces its own row in Linked devices instead of adding a new one, keeping any lower approve setting the old row had. Each browser and phone row also shows what it is (for example "Firefox 120 on Linux"), a Rename button names it, and "Unlink devices unused for 7 days" tidies old rows in one click. Linked browsers unused for 30 days now unlink on their own (setting `unlink_idle_browsers_days`, 0 turns it off); on upgrade, browsers already unused that long unlink within the hour. The phone and desktop apps do not send their install id yet, so they still add a row when they link again (#765).
- Android: linking the same phone again replaces its row in Linked devices instead of adding a second one, and the row shows the model and Android version (for example "Pixel 8, Android 15") (#769).
- GitHub issue hooks: issue titles now carry a `[clrd <topic>]` prefix, priority maps to `clrd` and `priority:*` labels, the issue body links back to the notification when `CLRD_BASE_URL` is set, and full admins can pause all GitHub issue hooks server-wide with `github_hooks_paused` in `PUT /api/v1/settings` (#680).
- Discord webhooks: Settings > Webhooks now has a Kind selector (plain webhook, Discord or GitHub), scheduled notifications post to Discord when they wake, and updating a notification in place re-edits its Discord message (#673).
- Stats: `GET /api/v1/stats` and the web Stats page now show failed outgoing webhook and Web Push deliveries per topic, export the same numbers as CSV (`?format=csv`), and `CLRD_METRICS=on` exposes optional Prometheus metrics at `GET /metrics` for full admins (off by default) (#661).
- Desktop (Linux): the title bar and the This computer page follow the Appearance pick in the inbox (Dark, Light or System), not only the desktop's own setting. The pick is kept for the next start (#760).
- Web: the first open after the server moves to a new version shows a small, dismissible What's new note linking to Settings, About, with a per-browser switch in Settings to turn it off (#580).
- Web, SDKs and F-Droid: the sign-in page now carries the shared footer so the GitHub link is visible on phones, the Go and Python SDK READMEs link to the repo, and the F-Droid metadata sets the changelog URL (#586).
- Desktop: linking the same computer again replaces its row in Linked devices instead of adding a second one, and the row shows its system (for example "Fedora Linux 41" or "Windows 11") (#770).
- Server and web: a browser that signs in again replaces its own row in Linked devices instead of adding a new one, keeping any lower approve setting the old row had. Each browser and phone row also shows what it is (for example "Firefox 120 on Linux"), a Rename button names it, and "Unlink devices unused for 7 days" tidies old rows in one click. Linked browsers unused for 30 days now unlink on their own (setting `unlink_idle_browsers_days`, 0 turns it off); on upgrade, browsers already unused that long unlink within the hour (#765).
- SDKs: the JavaScript client and GitHub Action READMEs link to the source repository on GitHub (#586).
- Android: a link in a message shows only its words, with the site's icon beside it (fetched through your server, as on the web) or a plain link icon. A tap opens it; a long press shows the full address with Open and Copy. The site icons follow the `favicons` setting (#107).
- Desktop (Windows): an administrator can set "Update automatically" for every user of a computer with the registry number `AutoUpdate` under `HKLM\Software\Policies\clrd` (0 off, 1 on). The switch then shows that answer and is greyed out. Only in builds made with an update address (#725).
- Android: cards move as on the web. A card cleared, snoozed or resolved while you look (here or on another device) shows a green wash and why, holds, then slides away and the list closes the gap; Clear all goes top to bottom. A new message drops in and the newest gives a small wiggle. Nothing moves on first load, on catch-up, or with Remove animations on (#598).
- Server: a subscriptions change can carry `if_request_id`, so it applies only while the set's last change is still that request; otherwise it is refused with 409 and nothing changes, so an Undo never reverses another device's change (#716).
- Server: a subscriptions change can carry a `request_id`, and the subscriptions list says which request made the last change, so the web can offer Undo only for its own Unsubscribe (#702).
- Server: the answer to ack, snooze, dismiss, resolve or reopen says `"changed": false` when it changed nothing (the notification already had that state), so an app retrying an action does not mistake it for its own change (#693).
- Web: a Stats page for admins, with notifications per hour or day, priorities, top topics and senders, how fast each gets cleared, and repeat alerts, over 24 hours, 7, 30 or 90 days (#120).
- Web: Settings, Appearance picks System, Light or Dark for this browser. It applies at once on every page with no flash, and System still follows the device (#583).
- Android: Settings, Display, Appearance picks System, Light or Dark for this phone. It applies at once, status bar icons included, and System still follows the phone (#583).
- Web: Settings has an About section with the version this server runs and
  a What's new list of what changed in each version, read from the
  changelog built into the binary (#580).
- Android: a Topics page in Settings lists every topic with its open count
  and last message, and turns each one on or off for your account on every
  device, plus whether new topics start subscribed (#617). A card or a
  stack's menu unsubscribes from its topic with Undo, and the "agents" topic
  asks first since it carries approval prompts. Muted topics stay a separate,
  this phone only setting.
- Server: traffic stats for admins at `GET /api/v1/stats` and the MCP
  `stats` tool: volume per hour, top topics and senders, how long alerts
  stay open before someone clears them (median and p90), who clears them,
  and alerts that keep firing (#120).
- Site: the landing page shows a sample web inbox, drawn by the real card
  template with fixed demo data, so it always matches the inbox and needs
  no pictures or JavaScript (#592).
- Web: subscribe and unsubscribe to topics, per user (#617). A card's
  snooze menu has Unsubscribe from the topic, with Undo; Settings, Topics
  lists every topic with a switch and a switch for new topics. An
  unsubscribed topic leaves the inbox, counts and devices but still opens
  from its link, with a Subscribe button. Unsubscribing from agents warns
  first, since approval requests go there.

- Server: the topics and subscriptions lists mark each topic that has
  carried an approval request or another message waiting for an answer
  (`approvals`), so apps can warn before you unsubscribe from it (#623).
- Web: the foot of Settings links to the source code and to the issue tracker
  for reporting a problem, like the Android app (#586).
- Topic subscriptions on the server (#617): unsubscribe from a topic and
  it leaves your list, counts, live stream and Web Push on all your
  devices, without clearing anything or changing what anyone else sees.
  Everything stays subscribed until you choose otherwise. Set it through
  the API or an agent over MCP; the web and Android screens come next.
- Android: Read on an unsubscribed topic in the Topics page shows its open
  cards without subscribing (#624). Nothing is saved on the phone and nothing
  rings; Subscribe there turns the topic back on.
- Android: Settings is now in the same sections as the web (Notifications,
  Inbox, Devices, Integrations) with a search box at the top (#575). It
  matches a setting's name, its description or keywords such as "qr", and
  says so when nothing matches. Settings also links to the source code and
  to the issue tracker for reporting a problem (#586).
- Color rules on the server: color cards by topic, tag, priority or title text, as a bar, tint, solid fill or gradient, set through the settings API or an agent over MCP. Senders can give a message its own color. The web inbox draws them on its cards, picks dark or white text on a solid fill by contrast, and recolors live when the rules change without closing an open menu; the Android screen comes next.
- Web: a cleared card now slides away and the cards below close the gap, on
  every kind of clear, and Clear all goes top to bottom (#598). A card that
  arrives while you are looking slides in with one small wiggle; nothing
  plays on load, after a reconnect or for cards that came while the tab was
  in the background, and nothing moves with reduce motion on. The timings are
  in SPEC section 10.1 so every app matches.
- Desktop app for Linux, to build from source for now (there is no download yet): a tray icon and a window on your inbox. Link it with a link from Settings > Devices; its token stays in the system keychain and never reaches the page in the window (#162).
- Desktop (Linux): a script that packs your own build into a `.deb` for
  Debian and Ubuntu (#625). The package brings the tray library with it,
  adds clrd to the applications menu and starts it with your desktop
  session. There is still no download. Without the tray library the app no
  longer stops at start: it opens its window instead.
- Desktop (Linux, with the package installed): "Open in the clrd app" on the
  link page opens the app with the link filled in (#626). The app names the
  server and waits for you to press Link this computer; it never links from
  an address by itself, since any web page can send one.
- Desktop (Linux, build from source): the This computer page has a
  "Closing clears everywhere" switch (#627). It is off at first, so closing
  a notification on the computer only hides it there; turn it on and a close
  clears it on all your devices. The choice is kept across restarts.
- Desktop (Linux, build from source): the window follows the desktop's light
  or dark setting, at start and when you change it (#628). Before, it only
  followed the GTK theme, so a dark desktop could show a light inbox.
- Desktop (Windows, build from source): the installer registers `clrd://` addresses, so "Open in the clrd app" on the server's link page opens the installed app with the link filled in (#162). Nothing is linked until you press Link this computer. Not yet tried on a Windows computer.
- Desktop (Windows, build from source): the installed app starts when you sign in to Windows, as a tray icon with no window (#162). Turn it off in Windows Settings > Apps > Startup; removing clrd removes the entry. Run under Wine only, not on a Windows computer yet.
- Desktop (Windows, build from source): the installed app shows each open notification as a Windows toast, with a Clear button that clears it everywhere (#162). Closing one only hides it on that computer unless "Closing clears everywhere" is on, and one cleared on another device leaves the screen and the notification centre. Built for Windows only: not seen on a Windows computer yet.
- Desktop (Windows, build from source): only one clrd runs per sign-in (#627). Starting it again opens the window of the one already running instead of a second app with a second tray icon. Run under Wine only, not on a Windows computer yet.
- Desktop (Windows, build from source): a build given an update address and a public key updates itself (#719). It runs only an installer signed with that key for the very version on offer; anything else is dropped and the running version carries on. "Update automatically" on the This computer page is on at first and can be turned off; Check for updates works either way. A build with no address never asks anywhere.
- Desktop (Windows, build from source): the app can be built into an installer that needs no administrator rights, adds clrd to the Start menu and can be removed from Windows Settings (#719). It is built on Linux and has not been run on a Windows computer yet. There is still no download.

- Server: outgoing webhooks can post to Discord (#166). A hook with
  `"kind": "discord"` posts each new notification to a Discord webhook URL and
  edits that message when it is cleared, acknowledged, resolved, snoozed or
  answered, so the channel shows what happened without anyone clearing it
  twice. Set it up through the API or an agent over MCP. Delivery errors no
  longer show a webhook's URL.

- Server: outgoing webhooks can open GitHub issues (#168). A hook with
  `"kind": "github"` opens an issue in a repo for each new notification,
  comments when it is acknowledged, answered or snoozed, and closes it when
  it is cleared or resolved, so a coding agent that works from issues can
  pick up an alert. Never for anonymous senders or questions, and at most 10
  issues an hour per hook. Set it up through the API or an agent over MCP.
- Android: approving a browser sign-in from the app now offers "Sign in as" with your signed-out browsers, each shown with its browser, system and when it was last seen, so the browser takes back its old row instead of becoming a new device. "A new device" stays the default (#1012).
- Reconnect a signed-out browser or phone instead of adding a new row: when
  you approve a sign-in or link, pick the old device from the list. It keeps
  its name and settings, gets a fresh token, and its old token stops working.
  Agents can do the same through the API.
- Signing in again on the web with a typed-in token can take back this
  browser's old row in the device list, with its name and settings, instead
  of adding a new device. The list shows only after the token works and
  never picks a row for you.
- Web: an unknown address now shows a real "Page not found" page with a 404, the site serves `/llms.txt` for AI tools, and the landing page carries structured data for search engines (#1030).
- Reopening an issue on GitHub brings back the notification that closing it cleared. A notification someone dismissed or resolved in clrd stays cleared.
- Web: a privacy page at `/privacy`, linked from the site footer, that says what a clrd server stores, what it sends elsewhere, and how clrd.willhitestrategy.org is run (#1036).
- Android Settings has an About section: this app's version and the server's side by side, a plain line when one is newer, and What's new read from the server (or the copy built into the app when the server cannot be reached). After the app updates, a dismissible What's new note shows at the top of the inbox; it can be turned off in Settings (#580).
- Set a linked device's System, Light or Dark appearance through the API or MCP.
  The web inbox picks up changes live and remembers existing browser choices
  until an appearance is saved for that device.
- Web inbox: export your custom colors as a theme code or paste someone else's code to preview and save their colors (#584).
- Desktop: a "Clears everywhere" switch on the This computer page, on by default. Off, clearing a notification on this computer hides it here only and your other devices keep it, the same option the web and Android already have (#767).
- Agents can turn a device's "Clears everywhere" option on or off with the new MCP `device_clears` tool, and `this` now works as the device id for it in the API.
- ntfy copy actions: a `copy` action button (ntfy's `copy, Label, value`) copies its value from the web inbox and is sent back to ntfy subscribers (#840).
- ntfy publish: scheduled messages accept the forms ntfy's docs list, adding RFC 3339 times (`2026-12-01T10:00:00Z`), spoken durations (`2 days`) and times of day (`10am`, `tomorrow, 3pm`, `Tuesday 7am`), read in the sender's `X-Timezone` when given. Anything else is refused with a clear 400 (#841).
- ntfy compatibility: set `CLRD_NTFY_TEMPLATE_DIR` to migrate named `.yml` templates. Select a file by name on a JSON publish using the header or query parameter (#843).
- ntfy migration: opt in to age-based retention for active and acknowledged notifications on selected topics. Pending deliveries are kept until they wake (#844).
- Access tokens can expire: `clrd token create --expires 30d`, `expires` on
  the API and the MCP `create_token` tool. At that moment the token stops
  working everywhere and its open streams close.
- The clrd binary can publish notifications, poll retained events, or subscribe to a live JSON stream with `clrd publish`, `clrd poll`, and `clrd subscribe` (#847).
- ntfy compatibility: optionally limit requests and open subscriptions per client address (#848).
- GitHub issue hooks: closing on GitHub an issue that clrd opened can now clear its notification on every device. Off until set up: the hook shows a payload URL and secret for a signed GitHub repo webhook, also over the API and MCP (#849).
- Android: copy a sender's value with one tap from the inbox or notification shade. Android hides the text in its clipboard preview, and an action that asks to clear the notification does so after copying.
- Desktop (Linux): with a custom theme, the This computer page now uses the theme's own colors (#939).
- Web inbox: turn off letter and punctuation shortcuts in Settings or through the API and MCP. The choice follows your signed-in browsers, and Ctrl or Cmd+K still opens Commands (#963).
- Web: the landing page and README link to a tip page for anyone who wants to
  support the project.
- n8n and Node-RED can send icons, attachment links and copy actions, reopen keyed notifications on update, and trigger workflows on updates. The create-clrd guide shows the corresponding MCP send options.
- Go, Python, JavaScript and the GitHub Action expose more native notification options. MCP send supports delivery timing, tags, click links and preserving an acknowledged notification on update.

### Changed

- Server: the link in a GitHub issue opened by a hook now goes to `/app/n/<id>`, which opens that notification in the inbox, snoozed or cleared view, wherever it is now, instead of an inbox link that found nothing once it was cleared or snoozed (#814).
- Desktop: Unlink is one call to the server, `DELETE /api/v1/devices/this`, so it works whatever the computer's token may do (#643).
- Android: the phone unlinks itself with `DELETE /api/v1/devices/this`. A phone linked with a publish-only token, which cannot see Linked devices, now gets an "Unlink this phone" button in Settings, Devices (#643).
- Android: a stack's Clear all shows only in the inbox, as on the web. The Snoozed tab no longer offers to clear a whole stack of snoozed notifications at once (#108).
- Server: the release binary stores its docs, web files and API description gzipped, so it is about 500 KB smaller, and browsers get the web app's scripts, its stylesheet and the API description compressed (#690). Building from source: run `go run ./server/cmd/pack`, then build with `-tags packed`.
- Server and Android: five of the six built-in sounds are stored at the lowest sample rate that still holds every tone they play, so they sound the same and take 51 KB less in the server and the app (#690).
- Android: unsubscribing asks first for any topic the server marks as
  carrying approval requests, from the Topics page or a card's menu, not
  only for "agents" (#623). With an older server, "agents" still asks.
- Web: Unsubscribe warns on any topic that has had an approval request or
  question, not only `agents` (#623).

- Web: the Message format check in Settings is one card per topic with a
  count of its findings, a Dismiss menu on each finding and Copy fix prompt as
  the main button, instead of one block of text and buttons (#618). With more
  than three topics the cards start closed.
- Android: Light, Dark or System is now saved on the server for this phone, so a change made in the web inbox for this device shows on the phone, and a pick made on the phone offline is sent once it reconnects (#583).
- Server: the release binary stores its web page templates gzipped too, so it is about 136 KB smaller, and it gives back the memory used to read them at start, so it idles about 380 KB lighter (#929).
- ntfy subscriptions accept up to 150 distinct topics per request and count repeated names once (#937).
- Android: smaller download. The app's native library is now stored compressed, so the APK is 42 KB smaller.

### Fixed

- A GitHub hook send that fails while GitHub hooks are being paused still keeps GitHub's Retry-After, so it does not retry early after the resume (#881).
- Web Settings no longer reloads over unsaved edits when a setting changes on another device. An edit not saved yet in any Settings form (color rules, swipe buttons, keep cleared, webhooks, themes and more, not only snooze times) is kept, and each form says the setting changed elsewhere (#883).
- Changing an outgoing hook's URL drops deliveries still queued for the old address, so they never post to the new one (#871).
- create-clrd cancels cleanly, checks invite permissions before adding hooks, and explains when a rerun keeps existing settings (#864).

- Outgoing hooks honor a rate-limited receiver's Retry-After (up to an hour) instead of retrying sooner and burning an attempt (#859).
- Saving a Slack hook again keeps its posted message ids unless the channel changes, so later state changes still edit the original message (#870).
- Automation nodes report invalid credentials and inputs more clearly, and the Node-RED trigger slows its retries when polling fails (#862).
- Web: signing in again on the same browser keeps its theme override, and saving another setting keeps your unsaved palette draft (#867).
- Event polling with `subscribed=all` keeps its cursor through subscription edits, so automation triggers can deliver notifications queued between polls (#868).

- Server: a GitHub issue hook still finds the issue it already opened after the issue was edited on GitHub's website, so a retried delivery does not open a second one (#827).
- Server and web: a token from the server's config file can no longer be revoked from the sender page or the API (409), because the next restart made it again from the file and the revoke silently undid itself. Remove it from the file instead; the page now says so and hides Revoke (#832).
- Web: the sender page no longer offers Rename or Rotate secret for a token set in the config file, which the server always refuses; it says to change it there. Senders carry `config: true` for such tokens (#119).
- Web: a notification's own page shows "This notification is gone" once it is deleted or its topic is no longer yours, instead of keeping the card and retrying every few seconds (#826).
- Web: a notification's link (`/app/n/{id}`, as a GitHub issue links it) opens a page with that card alone, in any state, with a link back to its list, so it is there even past a list's newest 500 or when this device cleared it for itself alone (#822).
- Android: dark mode uses the same quiet grey and urgent orange as the web inbox (`#98A1AC` and `#F97316`), so the two match side by side (#583).
- Server: adding or removing `?wait=true` on a Discord webhook's URL no longer counts as a new channel, so the next wake edits the message instead of posting it again (#816).
- Android: a display or swipe setting changed on the web while the phone was saving its own change now keeps the web's newer value, a link preview never follows a redirect away from your server, and an open message shows its preview right after previews are turned on (#818).
- Server: a Discord webhook moved to a new URL now posts a scheduled or snoozed notification there when it wakes, instead of skipping it because the old URL had it, even when the move is saved while a post is going out. A wake also tries again a post that failed earlier (#795).
- Server: pausing GitHub issue hooks (`github_hooks_paused`) now also stops a send already under way, and issues waiting out a pause longer than `CLRD_RETENTION` are no longer dropped, so they all go out on resume (#796).
- Android: turning Markdown formatting on or off now redraws the notifications already in the shade at once, without a sound; and a link written as `<https://...>` shows without its brackets and stays a link even with automatic links off (#809).
- Server: deleting an outgoing webhook no longer erases its past delivery failures from Stats, and the Stats CSV export quotes a value that starts with `'`, so `-disk` and `'-disk` no longer read back the same (#794).
- Server: the Stats CSV export writes a carriage return in a text cell as `\r` and a backslash as `\\`, so an external id with a CR LF line break no longer reads back the same as one with a bare LF (#804).
- Server: with "Clears everywhere" off, MCP `wait_for_reply` now returns `dismissed` when the caller clears the notification for itself during the wait, as it already did after; a web push no longer reaches a device that hid the card while the push waited to send; and a big clear on one such device no longer makes your other devices' live streams drop and reconnect (#777).
- Server and web: "Unlink devices unused for 7 days" unlinks only the devices it counted, and it and the idle sweep check each device again as they unlink it, so one used, given web push or signed in under in the meantime stays. A browser signing in again no longer loses a lower approve setting saved at the same moment. `POST /api/v1/devices/tidy` takes an optional `devices` list (#773).
- Android: the formatting and web address link switches in Settings now apply on the phone too, in the inbox and the notifications, instead of only on the web inbox (#107).
- Android: in Settings, the Clears everywhere switch and the device menus stay off until a change has reached the server, so a quick second tap no longer sends it twice (#777).
- Android: when a cleared card leaves the list, the space under it now closes with it in one smooth move, as on the web, instead of snapping shut at the end (#726).
- Desktop (Linux): with GTK set to prefer dark and no desktop preference, picking Light and then System in Appearance turns the window dark again at once, instead of only after a restart (#783).
- Desktop (Linux): a clear that arrives just after the notification service restarted no longer closes another app's notification that took the old one's number (#601).
- Desktop (Linux): after the notification service restarts, an update to a clrd notification no longer replaces another app's notification that got the same number, and a button pressed on a notification from before the restart no longer acts on a different one (#791).
- Desktop (Linux): if the keyring quits while its unlock dialog is open, clrd stops waiting and says so instead of hanging. Keyrings that lock each entry on its own are now unlocked entry by entry, and only the keyring itself can end the wait for its dialog (#608).
- Android: a phone set up by pasting a token now follows the topics you unsubscribed from on the web. Before, it kept showing cards of those topics, so a clear on the web looked like it never reached the phone. After the update the phone drops them on its own; nothing to set up. Scripts using the same token still see every topic (#764).
- Web: Undo after an Unsubscribe sends `if_request_id`, so if another device changed topic subscriptions before the click, the server refuses it and the page shows "Changed on another device." instead of reversing their choice (#716).
- GitHub issue hooks: one alert never opens two issues. A retry after GitHub's answer was lost, or after a long alert whose answer was too big to read, now finds the issue already opened. The limit of 10 issues an hour also holds after an outage clears (#680).
- Web: a new card on a busy or slow device still slides in and wiggles, instead of skipping it when the page could not draw in time (#714).
- Desktop: the tray and app icon has a thin light ring, so it stays easy to see on a dark panel or taskbar as well as a light one (#628).
- Desktop (Linux): after the window has been made light for a desktop that asks for light, a GTK theme picked on the desktop later now shows at once instead of at the next start, on desktops that hand GTK their theme while running (#756).
- Desktop (Linux): a desktop that asks for light now gets a light window even when the GTK theme is a dark one by name, such as Adwaita-dark. The dark theme comes back when the desktop asks for dark or states no preference. A theme forced with the `GTK_THEME` variable still wins (#703).
- Android: the test that checks hostile Markdown renders fast no longer fails on a busy build machine, so a release build is not held up by it (#663).
- Android: a card that was snoozed and woke up, or was cleared and reopened, while the phone was offline now alerts when the phone catches up, as it did on the devices that were online. Your own Undo stays quiet (#645).
- Android: Clear on a card no longer wraps onto three lines on a common phone. Share and Copy now sit in the card's More menu, and on a narrow screen or with large text Ack and then Snooze move there too, so Clear always shows whole (#734).
- Desktop (Linux, build from source): flipping "Closing clears everywhere" no longer changes what happens to a notification you closed just before, while the app was still busy with an earlier clear. Each close follows the setting as it was when you closed it (#685).
- Desktop (build from source): a notification that was snoozed and woke up, or was dismissed and reopened, while the computer was offline now alerts when the app catches up, as it did on the devices that were online (#646).
- Android: Settings shows Snooze times and Linked devices only once the
  server accepts the token for reading, and hides Senders as soon as the
  token is rejected, instead of after the next refresh (#604).
- Android: a notification cleared on another device no longer comes back on
  the phone when a refused tap's late answer arrives after the phone caught
  up (#34).
- Android: the message that says how an approval tap ended (sent to confirm,
  denied, changed) shows once, even when the app restarted before the tap was
  sent again (#383).
- Android: a late repeat of a notification you just cleared, acknowledged or
  snoozed on the phone stays quiet even when the app restarted in between, and
  the phone forgets these marks once the notification is gone (#561).
- Android: in a right-to-left language, Settings names the swipe sides the
  way the gestures go there. A settings message from the old server that
  arrives just as you switch servers no longer brings back its swipe or
  snooze choices, and a failed swipe save no longer shows an older choice
  when another device changed it meanwhile (#568).
- Web: a subscriptions change from another device no longer drops a half-typed answer, and Undo shows only for an Unsubscribe that went through (#649).
- Web: a half-typed answer on a card whose topic was unsubscribed on another device comes back when the topic is subscribed again in the same tab (#687).
- Web: Unsubscribe from a card warns that approval requests will stop, even after the question that flagged its topic has left the inbox (#700).
- Web: Undo after an Unsubscribe shows only when this tab made the last change, so it never reverses another device's unsubscribe (#702).
- Web: a card reopened for later on another device that wakes while a Clear all is still waiting for its reply now comes back with its slide in and wiggle (#656).
- Docs: the self-host build command strips debug data, so the binary it
  makes is about 7.5 MB smaller, the same size as the release builds (#683).
- Web: a Settings search typed while the page is still loading now finds
  Link a phone once it appears (#591).
- Server: `color_rules: null` in a settings change is now refused with a
  400 like the swipe keys, instead of quietly changing nothing, and a rule
  field of the wrong type names the rule it is in (#615).
- Web: a snooze that ends while its card is still leaving now brings the card back with its slide in and wiggle.
- Web and Android: the sender's Alarm topic hint now says an empty topic
  means the first topic its last topic routes to, or that topic when it has
  no route, which is what the server does (#585).
- Server: a linked device can always unlink itself, even when it was linked
  from a publish-only token, with `DELETE /api/v1/devices/this` (#609).
- Android: on a TV remote or a hardware keyboard, the Settings search no longer opens the on-screen keyboard
  just by being focused, and Up or Down moves on from it. A tap, OK or Enter still opens the keyboard.
- Android: on a TV remote, a hardware keyboard or a switch, Right or Down on a card now steps into its buttons, so Clear, Ack and Snooze can be reached; Down from a button goes on to the next card.
- Android: after linking a phone, the header no longer says "Not set up" until the app is
  restarted, and the Send button shows on the Inbox at once.
- Android: unlinking this phone from its own Settings now signs it out here too. Its
  notifications leave the tray, sync stops, and Settings no longer says it was unlinked
  from another device.
- When an admin moves a token to another user while a browser is pairing back into its old row, the "reconnected" device event now reaches the new owner's devices instead of the old owner's.
- A phone or browser approved by a token that expired before it collected its sign-in now gets a clear 401 instead of a session that fails at once; an ntfy-compatible WebSocket closes at expiry with the reason `token revoked`; and a GitHub hook that retries after a lost reply no longer adopts an issue someone else opened or edited to carry clrd's mark.
- Desktop: the app's window signs in as the same device at every start, so a theme or Appearance (Light, Dark or System) picked in it is kept after a restart (#583).
- Desktop (Linux): with a custom theme, the title bar and the This computer page now follow the theme's own light or dark background instead of the Appearance setting (#584).
- Desktop (Windows): while no release has been published, Check for updates says clrd is up to date instead of showing an error (#719).
- Desktop (Windows): a silent uninstall with `/DELETEAPPDATA` now removes clrd's settings, web view files and registry key, as ticking "Delete the application data" already did; before, the flag was ignored and they stayed behind.
- Android Settings shows configured sender icons beside their names in Senders (#832).
- ntfy subscribe: `since=latest` now replays the newest message of each topic in a multi-topic subscribe, not only the newest one overall, and a replay keeps at most 10 MB per topic (the newest messages), saying so with ntfy's `X-Messages-Truncated: 1` header, as ntfy does (#845).
- ntfy JSON publishes read omitted options such as actions and delay from headers and query parameters. Raw publishes also honor `Content-Type: text/markdown` (#852).
- Android with more than one server: changing the sound on two servers at once keeps both sets of channels, one server's Do Not Disturb note and reply drafts stay its own, a slow send on one server no longer holds up the other, a tray button from before a token change does nothing, a server whose token was cleared stays in the server list, and Settings refuses an address another server already uses. (#860)
- Web push: a token that knows another browser's push address can no longer take over its notifications. Saving an address that belongs to another device now returns 409.
- A send that was already out when an outgoing hook moved to another URL or kind no longer counts toward the new address's failure streak, and no longer brings back an old post id after the hook moves away and back (#878).
- Android: after a client certificate is picked or removed, a connection that was busy at that moment (an image fetch, for example) is no longer used again, so the server stops seeing the old certificate at once.
- Outgoing hooks: a send waiting for a free slot no longer posts to the old URL after a save moves the hook, and turning a hook back on clears its "Webhook turned off" notice, even when the save races the turn-off (#892, #893).
- ntfy subscriptions read each topic from its own replay position, so an old message on a quiet topic no longer makes the server scan the log between topics.
- ntfy named templates accept a YAML document marker after leading comments or blank lines.
- Contributors can record a pending change in its own file, avoiding merge conflicts when several pull requests update the changelog.
- The server keeps webhook turn-off notices separate from publisher alerts, so re-enabling a webhook clears its own notice only.
- ntfy short-form actions: a quoted field that looks like `key=value`, such as `copy, Copy, "url=https://example.com"`, is now kept as the label, URL or copy value instead of being read as a key (#910).
- Allowed ntfy web apps can read `Retry-After` when clrd rate-limits a request (#915).
- Android with several servers: each server keeps its own Do Not Disturb notice, reply-box tracking and send queue while sync is off, a swipe waiting to clear acts only for the sign-in it came from, and two servers already sharing an address can still be saved.
- clrd recognizes more emoji tags and shortcodes, including the aliases documented by ntfy. Existing clrd aliases still work.
- ntfy subscriptions accept the poll and since headers and short aliases, so clients using them get the requested cached messages and polling closes the stream.
- ntfy subscribers can use the prefixed query aliases for message filters and scheduled replay, such as `x-title` and `x-scheduled`.
- Android with several servers: a Do Not Disturb notice left untagged by an older version goes away with its server, and a tray swipe or sender button tapped just before a new sign-in no longer acts for the new one.
- ntfy publishes recognize `false` and `0` alongside `no` for Cache, including the `x-cache` query alias, so those messages stay live-only.
- ntfy publishes turn escaped line breaks in message headers and query options into newlines. Messages sent in the body retain their literal text.
- Android with several servers: a Do Not Disturb notice left by an older version comes back tagged for each server that still lacks the pass, a sender HTTP button no longer fires after a new sign-in that lands while it connects, and a tray reply from before a new sign-in no longer posts a notification again.
- A backup restored after a crash now resets clients too: the server saves its epoch file every minute, not only on a clean stop (#954).
- ntfy publishes can name an external attachment with `Filename` while keeping the request body as the message.
- ntfy publishes honor `x-delay`, `x-at`, `x-in` and `x-timezone` in the URL, so requests using these aliases are scheduled as intended.
- Web inbox: screen readers can follow the active command or topic as you filter and move through command palette results.
- A full disk during an upload now answers 507 storage_full, which senders retry, instead of 400 with the server's folder path in it (#965).
- Honor `x-title`, `x-priority` and `x-tags` in ntfy publish URLs.
- Desktop: after the server resets the sync (a topic subscribed again, a long time offline, a restored server), the open notifications come back quietly instead of each one popping up with a sound (#971).
- Accept the remaining ntfy publish URL aliases for sequence IDs, actions,
  click URLs, icons, Markdown and templates, and count prefixed forms in
  the ignored-option report.
- Android: Undo on a card cleared while offline now puts it back in the notification shade at once, quietly, and it stays back when the Clear's late answer arrives before the Undo is sent. A reply typed after an offline Clear no longer brings the cleared card back into the list (#993).
- Android: a notification swiped out of the shade no longer comes back on the next sync. The hide is saved to disk at once, and a sync running at the same moment can no longer write over it.
- Android: a Clear, Ack or Snooze the server refuses because this device is not allowed to do it is now dropped, the card goes back to how the server has it, and the phone says so in plain words. Before, the refused action stayed stuck and held back every action queued after it (#996).
- Android: a "seen by" mark that arrives while the phone is offline stays on the card after it reconnects, even when the phone acted on that card offline. Before, the answer to the phone's own action could wipe the mark.
- Android: a server address or token saved in Settings while the phone cannot reach the server now starts sync for it anyway, so the phone connects and catches up as soon as the network is back. Before, the save stopped sync and nothing started it again until the app was reopened.
- Android: a card cleared or snoozed while the phone is offline stays out of the inbox when another device changes it before the phone reconnects (for example, someone marks it seen). Before, the newer change brought the card back until the queued clear reached the server.
- Android: unlinking this phone from its own Settings no longer flashes "Token rejected" or the signed-out note while the request is in flight (#1007).
- Android: when sync restarts while the old connection is still reloading the full list from the server, the old connection no longer saves that list over newer changes. Before, a clear made on another device could reappear on the phone until the next full reload.
- Web inbox and landing page: clearer keyboard focus, labeled command search, and reliable focus after closing a card menu or clearing a notification. The landing demo plays once and stays still when reduced motion is enabled.

## 0.1.0 - 2026-11-23

### Added

- Android: set a sender's quiet alarm in Settings, how long it may stay
  silent and which topic the alarm goes to, like the web (#119). Each field
  saves on its own, a refused value shows the server's reason, and an open
  alarm shows on the sender.
- Web: Settings is now one page in five sections (Notifications, Inbox,
  Display, Devices, Integrations) with a search box (#575). It matches a
  setting's name, its description or keywords such as "do not disturb",
  Enter goes to the first match, and each setting has its own link such as
  `/app/settings#sound`. Webhooks no longer show to a device that cannot
  manage them, and an admin finds a link to Senders there. Without
  JavaScript every section shows and the search box is hidden.
- Server: version history (#580). `GET /api/v1/version`, open to anyone,
  gives the version, the commit and date it was built from, and what changed
  in each version, for the web, Android and desktop apps to show. The same
  history is on the site at `/docs/changelog` and through MCP as `version()`.
  Only what the public repo already shows: nothing about your server.

- Android: choose the buttons each swipe on a card reveals, in Settings, up
  to 3 per side (#161). The choice is saved on your server, so every phone
  follows it; offline the app keeps the last one it saw. A token that may not
  change settings sees the choice read-only.
- Server: Web Push for browsers (#164, server side). A device can subscribe
  at `/api/v1/push`, and each notification that would ring it in the inbox
  is pushed, encrypted, even with the tab closed. VAPID keys are made on
  first start. No new dependency.
- Web: system notifications through Web Push (#164). Settings,
  Notifications turns them on for that browser; nothing asks for permission
  before you tap it. They show with clrd closed, a tap opens the inbox, and
  closing one clears nothing. Needs HTTPS. Checked in Chromium only so far.
- Web: on a touch screen, swipe a card part way to show its buttons, then
  tap one (#161). Nothing changes until you tap, a full swipe never clears,
  and swiping back hides them. Settings, Swipe picks the buttons for each
  side. Mouse and keyboard keep the buttons on the card.
- Server: settings `swipe_start` and `swipe_end` choose the buttons a swipe
  on a card reveals (#161). Defaults match today's app (Clear and Snooze to
  the left, Ack to the right); set them with the API or the MCP `settings`
  tool. The app and web inbox follow them in a later release.
- Server: an alarm when a sender goes quiet (#119, part 3). Set `expect`
  (like `25h`) on a sender, through the API or the MCP `set_sender` tool, and
  the server raises an urgent notification when that sender sends nothing for
  that long; its next message resolves it. Off unless set.
- Web: the quiet alarm on the sender Rules form (#119, part 3, #560). Set
  "Alarm if quiet for" (like `25h`) and an alarm topic on a sender's page; a
  value the server refuses shows its message next to that field. Off until set.
- Android: a "Remove cleared items" switch in Settings (#151). When on, a
  cleared item leaves the phone as soon as the server has the clear, instead
  of staying in the Cleared tab for up to 7 days. Off by default; the server keeps its copy either way.
- Android: sender rules in Settings (#545, #119 part 2). Open a sender to pause,
  mute, cap its priority or reroute its topics, and see and undo each change,
  as on the web.
- Web: sender rules on each sender's page (#119, part 2). An admin can pause, mute,
  cap the priority or reroute one sender, and see and undo each change. Nothing
  changes until a rule is set.
- Web: a Senders page for admins (#119, part 1). It lists every token, app
  and person that has sent here, with its kind, topics, count and last seen,
  and opens one sender with its details and last notifications. Works without
  JavaScript.
- Android: the same Senders list for admins (#545, #119), in Settings. Tap a
  sender for its details and last notifications. Hidden for any other token.

- Server and API: a list of senders (#119, part 1). Every service or token
  that publishes shows up on its first message, with its kind, webhook
  template, User-Agent and address, first and last seen, and a count per
  topic, at `GET /api/v1/senders` and the MCP tools `senders` and `sender`.
  Admin only, nothing to set up.
- Server and API: sender rules (#119, part 2). Pause a sender (its publishes
  are accepted and dropped), mute it, keep its priority in a range, or route
  its topics elsewhere, with `PUT /api/v1/senders/{id}` or the MCP tool
  `set_sender`. Every change is logged with who made it and can be undone
  (`sender_changes`, `undo_sender_change`). Off until set.

- Web: a question whose reply asks for text gets a text box on its card. The
  answer shows on the card once sent, and an Ask device confirm shows the
  text being confirmed (#153). Enter sends the answer and Shift+Enter starts a
  new line in it, and a new card arriving no longer takes focus off the box
  while you type (#517).
- Server and API: typed answers (#153). One reply action can set
  `"text": true`; answering it takes 1 to 1000 characters of plain text,
  kept as `reply_text` and returned by MCP `wait_for_reply` as `text`. Same
  Allowed, Ask and Denied rules as a tap.
  Nothing changes for senders that do not ask for text.
- Android: typed answers (#153). A reply action that asks for text opens a
  reply box on the card, and in the tray it is an inline reply field. The
  text is trimmed and must be 1 to 1000 characters; a refused answer says
  why and comes back in the box. An answered card shows the typed text as
  plain text. Swiping the notification still only hides it on that phone.
  Allowed, Ask and Denied rules as a tap. The Android app does not offer a
  text box yet. Nothing changes for senders that do not ask for
  text.

### Changed

- Android: a swipe on a card no longer clears it (#161). Swiping slides the
  card aside and shows round buttons (Clear and Snooze to the left, Ack to the
  right), and nothing happens until you tap one. Swipe back to close it. Long
  press the revealed Snooze for the other times. A new "Full swipe acts" switch
  in Settings, off by default, makes a swipe all the way across run the first
  button. A clear can still be undone.

### Security

- Templates: `print`, `println`, `html`, `js`, `urlquery` and an outgoing
  hook's `json` now fail when their arguments or result pass 16 KB, so a
  small template that doubles a variable can no longer build a huge string
  in memory before the 16 KB output cap applies (#492).
- Approvals: the phone now shows every field of a tool request, not only its
  command or description, one `key: value` line each, so Allow never approves
  a field you were not shown (a working directory, a scope, flags).
- Server: `CLRD_HOOK_ALLOW=off` lets the operator lock the webhook LAN allow
  list (#498). It then stays empty whatever was saved, `PUT
  /api/v1/hooks/allow` answers 403 `locked`, the MCP tool `set_hook_allow`
  fails with the same message, and `GET` shows `"locked": true`. No token can undo it, so a
  leaked admin token cannot point webhooks at services on the server's own
  network. Unset by default: nothing changes.
- Server: a page on clrd's own host now counts as clrd's own only when its
  scheme matches too, so an https page cannot act on a plain http endpoint
  (or the reverse) when clrd knows the request's scheme. Behind a proxy that
  rewrites the host or drops the port, a page from `CLRD_BASE_URL` now passes
  instead of getting 403 (#430).
- Server: the https form of an agent invite is now `<server>/agent#<code>`.
  The code sits after `#`, which is never sent, so it no longer lands in a
  proxy's access log. The page is the same for every invite and tells the
  agent to claim with the part after `#` (#463).

- Server: a grant now allows a topic only in the grant's own case. A grant for
  `home` used to also allow `HOME` and `Home`, which are different topics, so
  a token or agent invite could reach more than it named. A match in another
  case now never allows, so a deny on `secret` still blocks `SECRET`. An ntfy
  import whose rules differ in case from the topics it names now gives less
  access; rewrite those rules in the topic's own case (#458).
- Server: a user in the config file (`CLRD_CONFIG`) named like an agent no
  longer takes the agent over and hands it the file's grants. The start stops
  with a message to rename the user, and the file never removes an agent
  (#458).
- Server: the ntfy and Gotify routes no longer answer every web site. A page
  on another site gets 403 (requests, preflight and WebSocket) unless an admin
  adds its origin with `PUT /api/v1/ntfy/origins` or the `set_ntfy_origins`
  MCP tool (`*` restores ntfy's open behaviour). Phones, scripts and the ntfy
  CLI send no Origin and work as before, as do clrd's own pages. If you use a
  hosted web app such as `https://ntfy.sh/app` against this server, add its
  origin (#374).
- Claude Code plugin: the MCP connection now refuses a server URL that is not
  https (except localhost) with a clear message, so the token never goes out
  over plain http. Before, only the hooks checked (#363).
- Android: an approval (Allow, Deny) whose text is too long for the tray to
  show in full no longer has its answer buttons in the tray. A tap opens the
  app, and the opened card shows the whole text with the answer buttons.
  Before, the app had no answer buttons at all. (#366)
- Server: a new token made through the API or the MCP tool `create_token`
  now always starts denied for approval requests, whoever makes it. Raise it
  the same way as any device, from an allowed device or with an approve
  request. Asking for `allowed` or `ask` at creation is refused. (#187)

- Server: a third approve setting, ask. A tap from an ask device does not
  count until an allowed device confirms it: clrd posts a "Confirm" prompt on
  the same topic, and the answer lands only when another allowed device taps
  Confirm, never one from the sender's token tree. A phone linked from the same
  token as the asking browser can confirm it. (#187)

- Server: a device or agent can ask to be allowed to approve, through the
  API or the new MCP tool `request_approve`. The change lands only when an
  allowed device taps Confirm on the prompt clrd posts. (#187)

- Server: each token, phone and browser now has an "approve" setting,
  allowed or denied. Only an allowed device can tap a reply button, and no
  token can answer a request it sent, so an agent cannot approve its own
  permission prompts. Linked phones and browsers stay allowed on upgrade;
  plain tokens start denied (`clrd token create --approve allowed` to make an
  allowed one). A device can lower its own setting but never raise it. (#187)

### Fixed

- Server: a notification sent to chosen devices now lists as silenced on
  every other device too, so a phone or desktop rebuilding its inbox after a
  reset no longer alerts for one meant for another device (#588).
- Claude Code plugin: the approve hook removes its own record of a waiting
  phone prompt however it ends, so a later on-screen answer can no longer
  stop another request that reused its process id, and clearing the phone
  after an on-screen answer no longer needs `ps -o` (missing on Git Bash)
  (#420).
- Claude Code plugin: the MCP bridge reads a request's id at the top level
  only, so spaces or escapes around the id still get an answer, an `id` inside
  a notification's params no longer gets an error back, and a stuck request
  can no longer hold up other answers (#414).
- Server: in the format check by sender, messages with no known sender now
  group under `sender_id` `"unknown"`, so a finding there can be dismissed for
  that group alone instead of for every sender on the topic (#391).
- Server: a sender's detail still lists its older stored notifications when
  its newest ones were cleaned up (#530), and an anonymous sender with a change
  history is no longer dropped from the address list, so its changes can still
  be undone (#537).
- Server: revoking a token resolves its open quiet sender alarm instead of
  leaving it to be cleared by hand (#558).
- Server: a sender route that copies an upload to several topics no longer
  loses the later copies when the first copy is replaced right away (#536).
- Android: a late repeat no longer rings a notification again after Clear
  and Undo when this phone also sent it, cleared it and undid it (#550).
- Android: text typed in a reply box is kept as a draft when the box closes
  without Send or Cancel (the question was edited, back was pressed, or the
  phone turned),
  instead of being lost (#539).
- Android: the short "Sent" message after a send from the Send box shows
  again if the phone turns while it is on screen, instead of being lost (#532).
- Android: a repeat sent before you cleared a notification no longer rings
  it again after you tap Undo, when the repeat reaches the phone late (#504).
- Web: saving sender rules from a page opened before someone else changed them
  is now refused, so it can no longer undo the newer change. Reload and save
  again. The API takes the same check as an optional `base_seq`. (#543)
- Android: snooze and Undo (#508). A snooze tapped offline now ends at the
  time the phone showed, not an hour after it reconnects, so Snooze, Clear,
  Undo while offline lands the same on every device. Undo of a Clear no longer sends a second snooze that could
  overwrite an acknowledgment from another device. Any snooze time the server
  takes, such as `1.5h` or `500ms`, now shows its end at once.
- Android: typed answers (#516). A reply box left open while an earlier
  answer is refused because the question changed now closes, keeping its
  text for the next box. When the server refuses a typed answer, the tray
  says the text waits in the app, since a tray reply starts empty.
- Android: turning the phone while the Send box is sending no longer lets a
  second tap send the notification twice, and the result (sent, or the
  server's reason) still shows after the turn (#523).
- Server: a request whose declared length is over 1 MB gets 413 at once,
  before reading the body, instead of 408 when the upload is slow (#507).
- Server: shutdown now waits for background jobs (webhooks out, snooze
  wake, expiry, repeats, check-ins, prune) to stop before the database
  closes, so a job mid-write is no longer cut short (#486).
- Server: two admins saving the ntfy origins list at the same moment can no
  longer leave the server using a different list from the one saved (#497).
- Undo after Clear on a snoozed card now puts it back snoozed in one step, so
  other devices no longer show it active for a moment (#473). `reopen` takes
  an optional `until`. On Android a snooze also shows its time in the Snoozed
  list at once, not only after the server answers.
- Android: a repeat that reaches the phone just after you mark the same card
  now still rings, unless the card was acknowledged or cleared since.
- Server: a webhook turned off as shutdown begins still posts its notice, and a
  send that finishes after its webhook was deleted, recreated or turned off no
  longer clears the new webhook's failure record (#240).
- Web: a long press on Snooze on a busy or slow page now opens the snooze
  times instead of snoozing the card (#476).
- Server: a token revoked while its approval request or reply tap was in
  flight now gets 401 instead of 500 (#349).
- MCP: a whole number past 2^53 in a tool argument, like a payload id given to
  `preview_template`, now reaches the server with its exact digits (#355).
- Server: a reply tap on a question that was only marked or re-alerted after
  its older events were pruned is no longer refused with 409 (#452).
- Server: a publish still in flight when an admin turns a topic's
  `device_actions` off no longer keeps its `http` or `broadcast` action, stored
  or live (#447).
- Server: a live stream that was still starting when a person's grants
  changed now follows the new grants, and an MCP `wait_for_reply` that times
  out shows the notification only while the token can still read it (#428).
- ntfy: the short form of `X-Actions` reads `\"` inside a quoted value as a
  quote, and keeps spaces inside quotes, as ntfy does. Before, `body="a\",b"`
  split at the comma and `' a '` lost its spaces (#446).
- Server: a user in `CLRD_CONFIG` that was made on the API is no longer
  deleted when the file drops it, and a dropped user that a token made on
  the API still uses no longer stops the server from starting. Both are kept
  as they are, with a warning in the log (#440).
- Android: Undo after Clear puts a snoozed message back in Snoozed until its
  old time, instead of in the Inbox. Offline, an Ack queued before a stack's
  Clear no longer splits that Clear into one request per message (#425).
- Pushover: `attachment_base64` sent as a multipart form field takes a file
  up to the attachment cap. Before, a file over about 8 MiB sent that way
  was refused (#437).
- ntfy: a subscriber whose `since=` was pruned while it caught up no longer
  misses a live-only (`Cache: no`) message sent in that moment. The stream
  now starts over from the oldest message left without closing its live
  feed (#443).
- Android: the "May approve" menu no longer shows on a phone whose token is
  limited to some topics, where every change was refused. The server now
  marks each caller's own device row with `can_approve`, set as the web
  inbox's check (#433).
- A Pushover image sent as `attachment_base64` near the attachment cap is
  accepted. Before, base64 made the request a third bigger than the file, so
  it was refused as too large although the file itself fit (#404).
- An ntfy subscription with `?scheduled=1` no longer shows a delayed message
  sent just after the stream opened as if it were due now. Only messages that
  were already waiting when you subscribed are listed early; new delayed ones
  arrive when they fire (#432).
- `clrd import ntfy` refuses a database that already has notifications, as the
  Gotify import does. Before, importing into a server in use could let the
  next cleanup delete recent live events, so phones offline at the time
  missed them (#388).
- Claude Code plugin: the finished ping now carries Claude's last message, even past 4 KB. Before, it said only "Task finished." (#365)
- Claude Code plugin: a permission prompt answered on screen now leaves the phone too. Before, Allow on screen left the phone's prompt ringing for about 9.5 minutes. (#364)
- Web: scripts and stylesheets are served at URLs named by their content and
  cached for a year, and pages are revalidated, so after an upgrade a page never
  runs with an older cached script (#410).
- Web: a page refresh already on its way when another change lands is dropped, so a card cleared on another device no longer flashes back for a moment (and a closed stack no longer shows the old count and newest title). This was the flaky inbox browser test on main. (#402)
- Web: while a stack's Clear all waits for its reply, a page refresh already on its way no longer reshapes the stacks first, and a card another device clears inside a different closed stack updates that stack's count at once (#397).

- Server: an ntfy import replaces anonymous access set before it through the
  admin API, so no older anonymous token stays live beside the imported one
  (#375).
- Web: Clear all on stacks stays right when the server is slow to answer: a
  stack fades as one instead of shrinking card by card, a topic that arrives
  meanwhile is no longer shown as Cleared, and another stack's count updates
  at once while one fades. (#387)
- Webhook templates: saving an Edit with the secret left empty can no longer bring back an old secret that was rotated or removed at the same moment, and a field saved with a line break through the API keeps it when edited in Settings. (#376)
- Web: J and K now stop on a closed stack and Enter opens it. A notification
  another device clears inside a closed stack updates its count and newest
  title at once, and Clear all takes every stack with it. (#227)

- Settings: choosing Default for a topic's keep now counts what it would delete against the exact server keep, not whole days, and By topic lists a topic with its own keep even after its last notification is gone. `GET /api/v1/counts?keep_cleared_days=default&topic=T` (and the MCP `counts` tool) previews that. (#336)
- Android: a refused approval tap that has to be sent again shows its message
  once, not twice, and the Linked devices list in Settings updates as soon as a
  device connects, drops or has its approve setting changed.
- Web: on a phone, the Linked devices table in Settings fits the screen; the
  "May approve" menu now sits under its label.
- Android: changing the sound replaces the notification channels, which
  drops a Do Not Disturb pass you set for urgent ones (Android lets only you
  set it). Settings now tells you and offers one tap to turn it back on. (#346)
  When the sound is changed from the web inbox, the API or an agent, a
  notification on the phone says so too, and a tap on it opens the switch. (#380)

- Android: a refused approval tap now says why (this phone may not answer,
  the request came from this phone's own token, or the question changed)
  and is not retried. An answer from an ask phone says it was sent for
  confirmation and the Confirm prompt shows. Settings shows whether this
  phone can answer approval requests. (#330)
- Android: the Cleared tab follows the server keep setting, so a cleared item the server deleted (globally or for its topic) leaves the phone too, and the tab says when the server holds more cleared items than the phone shows (#261).

- Web: in a topic's empty inbox, the first tip's test command sends to that
  topic, so the test shows up where you are looking. The topic icon tip only
  shows once there is a topic to set an icon on (#258).
- Android: a notification sent with `repeat` rings again on the phone each
  time it repeats, even while it is still in the tray, until someone deals
  with it. Settings has a new button that opens Android's own screen for
  letting urgent (priority 5) notifications through Do Not Disturb. (#259)
- Android: the sound you pick is saved on the server for this phone, so an
  agent can read and change it over the API or MCP and the phone follows at
  once. A sound picked before this moves to the server on the next connect,
  and one the server refuses stays on the phone and wins (#289).
- Android: dark notification icons (GitHub's and others) no longer vanish in
  the dark theme. They sit on a small light tile there, as on the web inbox
  (#313).
- Android: a silenced topic or tag no longer rings the phone. The message
  still shows in the shade and the inbox, without sound or vibration (#328).

- Server: the format check's example message, which goes into the prompt you
  paste into your agent, now shows passwords, keys and tokens in it as
  `[hidden]` (#315).
- Server: changing a device's sound answers with the sound it saved, even
  when two changes land at once, and a browser unlinked mid-request can no
  longer change one. The MCP `sound` tool now refuses an empty name like the
  API does, instead of listing the names. (#299)
- Web: a message sent without a title now shows its first line as the
  headline, as plain text, and the rest as the formatted body, instead of the
  whole message squeezed into the headline (#303).
- Web: dark site icons (GitHub's and others) no longer vanish in dark mode.
  Link, topic and notification icons sit on a small light tile there, and a
  link icon that fails to load is hidden instead of leaving a gap (#309).
- Server: behind a TLS proxy with `CLRD_BASE_URL` unset, the app link on the
  pair and link pages now says `https://` instead of `http://`, taken from the
  proxy's `X-Forwarded-Proto` (#254).
- Server: a reply button on an old card can no longer answer a question that
  was updated since, even after the update has aged out of the event log
  (#280). The device gets a conflict and shows the current question.
- Server: the "seen in the last 10 minutes" device list no longer shows a
  reader token devices from other people's sign-ins. It now shows the same
  devices as the full linked devices list (#263).
- Server: ntfy publish URLs with `tpl=yes` now render their templated
  message, title and priority from the JSON body, as ntfy does. Before, a
  templated priority was refused with "invalid priority" and the alert was
  lost, and a templated message arrived as raw JSON (#272).
- F-Droid: updating the app no longer fails with a 404 when the phone's
  F-Droid app list is a few builds old. The clrd F-Droid repo now keeps the
  last 30 builds instead of 5 (#277).
- Web: the linked devices list in Settings fits a phone screen again (the
  Linked date column hides on narrow screens; Last seen stays).
- Android: swiping a notification out of the phone's notification shade (one,
  a stack, or Clear all) no longer clears it on every device. It only hides it
  on this phone, and it stays open in the inbox. Clear it in the app, on the
  web, or with the notification's Clear button. Before, one swipe on a bundle
  could clear every notification everywhere (#265).

### Added

- Web: the Send box can alert only chosen devices (#509). Open "Alert only
  these devices" and tick some; the rest still get it, without sound. Nothing
  ticked alerts every device, as before.
- Android: send a notification from the app (#150). The Send button on the
  inbox opens a box with topic, title, message and priority, like the web
  inbox's, and sends with the phone's own token. An error keeps the box open
  with the server's reason.
- Server: send a notification to chosen devices only (#82). Publish with
  `"devices": ["pixel-9"]` (names or ids from the devices list, or the MCP
  `send` tool's `devices`) and only those devices alert. Every other device
  still lists it and syncs it, without sound. An unknown name is an error, so
  a typo never silences everyone. Without `devices` nothing changes.
- Server: outgoing webhooks can reach a receiver on your LAN or on another
  port once an admin lists its network and port, through the API or the MCP
  `set_hook_allow` tool. Off by default: with nothing listed, webhooks still
  reach only public addresses on ports 80 and 443 (#237).
- Server: try an outgoing webhook body template before saving it. The API
  and the MCP `preview_hook` tool return the JSON a delivery would send, or
  its error, and send nothing (#241).
- Web: a Preview button under the webhook Body template field shows what a
  delivery would send, or why it would fail, without saving or sending (#495).
- Web: Settings > Webhooks has a Body template field, so a custom delivery
  body can be set, changed or cleared from the browser (#490).
- Server: an outgoing webhook can have its own body template, so Slack,
  Discord and other receivers get the JSON shape they want; agents set it
  through the API or the MCP `set_hook` tool (#239).
- Web inbox: mark a card seen or actioned, with an optional note and link, from its Mark menu, and remove your own mark there. A mark clears nothing.
- Android: mark a card seen or actioned, with an optional note and link, from the check button on the card, and remove your own mark there. A mark clears nothing and never rings. The server now names each connection's own mark author in its `ready` message (`mark_id`), so the phone knows which mark is its own.
- Marks: anyone who can read a topic, a person or an agent with its own token, can mark a notification seen, or actioned with a note and a link. A mark never clears or hides it; everyone on the topic sees who marked it on the card in the web inbox and the Android app, for example "stew actioned: filed relay#512". API `POST`/`DELETE /api/v1/notifications/{id}/mark`, MCP `mark`, and `mark`/`unmark` in the Go, JS and Python SDKs.
- Web: the inbox shows a message's `http` and `broadcast` buttons under the
  card as text (the label, plus the method and URL or the broadcast intent), so a
  reader knows what they do. The browser never runs them (#450).
- Android: ntfy-style `http` and `broadcast` buttons now run from the tray,
  on topics where an admin turned device actions on. A button that fails says
  so and leaves the notification; one with `clear` clears it everywhere once
  it worked. A broadcast with no intent uses ntfy's, so Tasker profiles made
  for ntfy keep working (#449).

- Web: an "Add agent" button in Settings. Give the agent a name and its topics, pick how long the invite lasts (15 minutes by default) and copy the one-use invite it shows. The agent then shows in Linked devices as an agent, where you can unlink it (#456).

- Android: an "Add agent" button under Linked devices makes an agent invite
  (name, topics, 5 min, 15 min or 1 hour) to copy or share; the agent then
  shows in the list as an agent with Unlink (#457).

- Server: agent invites. A signed-in person or an admin token makes one short single-use string (`clrd://agent?...` or an https link, 15 minutes by default) with a name and topics; the agent claims it once and gets its own user and token, held to those topics, with approvals denied, plus a guide to the publish, reply and MCP addresses. It shows in the device and user lists and unlinking it cuts it off at once. API `POST /api/v1/agents/invite`, MCP `create_agent_invite`, CLI `clrd agent invite`. The web and Android buttons are listed above (#454).

- Server: ntfy's `http` and `broadcast` action buttons. An admin turns them on per topic with `device_actions` (API and MCP `set_topic`, off by default); the server stores them and passes them to ntfy apps. clrd's own app and web inbox do not run them yet (#401).

- Server: live-only messages. ntfy's `Cache: no`, or `"live": true` on the API and MCP `send`, goes to the ntfy streams open now and is stored nowhere (#400).

- A file edit sent for approval shows on the phone with the change itself,
  not only the file path: removed and added lines for Edit and MultiEdit, the
  text for Write and NotebookEdit (#366).
- Users and tokens can be set in a config file (`CLRD_CONFIG`), applied at
  every start, so a server can be rebuilt from config (#155).
- Android: a stack card in the app has a Clear button that clears every
  notification in it at once, with Undo, as one bulk clear like the web's
  stack Clear (#360).

- Server: users, for one person with many devices. An admin makes a user,
  attaches tokens to it and sets its topics once; every phone and browser of
  that person follows, including ones already signed in, and a topic is
  shared by giving another user a grant on it. Off until you make one:
  tokens with no user work as before. API `/api/v1/users`, MCP
  `create_user`. (#143)
- Android: Settings, Linked devices lets an allowed phone set who may answer
  approval requests (Allowed, Ask or Denied) for each device, as the web
  Settings page does. It never offers to raise this phone or the token it
  hangs under, and asks before lowering those (#382).

- Web: the empty-inbox tips have a Pause button, so they stop rotating for anyone, including screen reader users who never hover or focus them; Play starts them again (#352).
- Web: a card's snooze menu offers "Silence <topic> for 1 hour", which mutes
  the whole topic in one tap, with or without JavaScript. It shows only where
  your device may silence that topic (#326).
- Server: Pushover senders work. `POST /1/messages.json` takes Pushover's
  form, multipart or JSON body with a clrd app key (made by an admin, or an
  agent over MCP, shaped like a Pushover token), priority -2 to 2 with
  emergency repeats, HTML, a click URL, expiry and an image attachment, and
  answers in Pushover's shape. See docs/integrations/pushover.md. (#116)

- Web: Settings shows the format check by topic and sender. Dismiss a finding for one sender or the whole topic, stop checking a topic, and undo either from the same page. Nothing is dismissed until you choose (#320).
- Server: an admin can turn anonymous ntfy access on, set its topics or turn it off through the API (`PUT /api/v1/ntfy/anonymous`) or the MCP tools `ntfy_anonymous` and `set_ntfy_anonymous`. It stays off until set (#375, #27).

- Server: ntfy's `?scheduled=1` lists delayed messages that have not fired
  yet, and the reply to a delayed ntfy publish is now the message at its
  delivery time instead of a clear (#27).
- Server: `clrd import gotify` copies a Gotify server in: each app becomes a
  topic whose token (Gotify 3's `gtfya.` keys and older ones) keeps sending,
  with its default priority, plus the message history. See
  docs/migrate-from-gotify.md. (#116)
- Server: the format check can group findings by the token that sent them
  (`by=sender`), dismiss a finding you accept (for one sender or the whole
  topic), and leave a topic out entirely. All off until set, and settable
  through the API and the MCP tools `format_check`, `format_dismiss` and
  `set_topic`. (#320) Only a full admin, or the token that sent the
  messages, sees the sender's name and the prompt that names it, as in Linked
  devices. (#406)

- Integrations: a Claude Code plugin, installed from this repo with
  `/plugin marketplace add thejdubb02/clrd`. One install and two questions
  (server URL and token) give Claude the clrd MCP server, a ping when a task
  finishes or waits on you, and permission prompts you allow or deny from
  your phone. No answer in time leaves the prompt on screen. (#156)
- Server: Gotify app keys. An admin (or an agent over MCP) makes a key
  shaped like Gotify's for one topic, so shoutrrr and Watchtower's
  `gotify://` URLs send to clrd. `POST /message` also takes the key as
  `Authorization: Bearer`, uses the app's default priority, and returns its
  `appid`. (#370, #371, #372)
- Server: Gotify senders work. `POST /message` takes Gotify's app token
  (`?token=` or `X-Gotify-Key`), JSON, form or multipart body, priority
  0 to 10 and the Markdown, click and image extras, and answers in Gotify's
  shape. The app token is a clrd token limited to one topic. Apprise and the
  gotify CLI are checked. (#116)

- Android: Stack by topic now also folds the app's list, as on the web.
  Two or more notifications of one topic show as one card with the count and
  the top one's title; tap it to show or hide them. Not when one topic is picked.
  (#231)
- Web: manage a topic's webhook templates in Settings. Add, edit and delete
  them, set or keep the secret, and try the unsaved fields on a sample post
  before saving. Needs a token that can publish on the topic.
- Server: try a webhook template before pointing a service at it.
  `POST /api/v1/topics/{topic}/templates/{name}/preview` (and the MCP tool
  `preview_template`) takes a sample payload and returns the notifications a
  real post would make, without publishing anything. (#332)
- Android: Settings lists the linked devices (name, kind, what each is linked from, last seen) with an Unlink button that asks first, and an activity log of links, sign-ins and unlinks. When this phone itself is unlinked or its token revoked, the app says so and opens the sign-in screen at once (#264).

- Web: Settings shows who may approve for each linked device (Allowed, Ask
  or Denied), and an allowed browser changes it there. A browser can lower
  its own setting, never raise it. A reply tap from an Ask browser says it
  was sent for confirmation, and a refused tap says why on the card. The
  device list in the API now carries `via_id`, so names that repeat cannot
  be mixed up (#329).
- Web: Settings lists outgoing webhooks with their recent delivery log, and
  an admin can add, edit and delete them there, with or without JavaScript
  (#238).
- Web: Settings gives each topic its own "keep cleared messages" period, and
  asks first when a change deletes messages, like the global setting (#323).
- Web: starting and ending a silence in Settings works without JavaScript, and a device that cannot change silences no longer sees Start silence or End now (#326).
- Web: Settings lists the running silences with the time left, starts one
  (topic, tag or both, for a set time or until a time, with a comment) and
  ends one early (#257).
- Web: a repeating alert shows on its card how many times it alerted and when
  the next one is due, until someone acts on it (#260).
- Web: Settings shows the format check under Message format: each topic with
  hard to read messages, the count per problem, and a button to copy the fix
  prompt. Nothing shows when there is nothing to fix (#308).
- Server: give one topic its own "keep cleared messages" days with `topic_keep_cleared_days`, over the API or MCP, and preview it per topic (#262).

- Server: a format check finds topics whose messages are hard to read
  (Markdown sent as plain text, unknown shortcodes, no title, very long
  messages, raw JSON) and gives a ready prompt to fix the sender, through
  `GET /api/v1/format-check` and the MCP tool `format_check` (#308).
- Server: emoji shortcodes like `:warning:` show as the emoji on the web, in
  the Android app and tray, and in every API and stream, and a tag that names
  an emoji goes in front of the title, as in ntfy. Unknown names, code and
  times like `10:30:15` stay as typed (#306).
- Server: the device list says which devices are connected right now and
  caught up, and the last event each was sent (`connected`, `caught_up`,
  `synced_seq`). Every open WebSocket gets the new list when another device
  connects, catches up or drops (#300).
- Web: the empty inbox is friendlier. A larger "Nothing waiting" with the
  clrd mark, an icon on every tip, a new tip about sounds, and tips that move
  on by themselves every few seconds. They hold still while you hover or
  focus them, while the tab is hidden, and when your system asks for reduced
  motion (#292).

- MCP: tools to set up every feature except the environment settings (which
  `server_env` reads), so an agent needs no web page or command line: dismiss, reopen and clear; silences; topic icon and check-in;
  incoming webhook templates; and, with an admin token, outgoing webhooks,
  tokens with per-topic grants, the server settings in effect and ignored ntfy
  options (#252).
- Server: each device can have its own notification sound (default, none,
  chime, ding, pop, bell, alert or soft), read and set through the API and the
  MCP `sound` tool; `GET /api/v1/sounds` lists the names (#282).
- Android: pick the notification sound in Settings, with a Play button to
  hear each one: the phone's default (still the default), none, or one of
  the six built-in clrd sounds. Only that phone changes. If the phone's own
  notification settings override the choice, Settings says so (#282).
- Web: a sound plays when a new notification arrives while the inbox is open,
  in a desktop browser or the installed app. Pick Chime, Ding, Pop, Bell,
  Alert, Soft or None in Settings and hear it first. Chime plays with no
  setup. Silenced notifications make no sound, and if the browser blocks
  sound until you click the page, the inbox says so instead of failing
  quietly (#282).
- Server: an admin can read every server setting in effect with
  `GET /api/v1/server`, and create a token with per-topic grants over the API
  (`grants` on `POST /api/v1/tokens`), so an agent can check and set up access
  without the command line (#253).
- Server: every state change now records how it was made (`via`: the Android
  inbox, a tray button, the web inbox, an agent, ntfy, or the
  server itself), on the event and as one log line per change, so "I never
  cleared that" can be answered from the log. The Android app and the web inbox
  send it (#267, #265).
- Server: `GET /api/v1/counts` and the MCP `counts` tool give the exact number
  of notifications in each state, plus inbox and cleared totals.
- Settings lists every linked device (not only the last 10 minutes) with how
  and when each was linked, unlinks a browser or phone from another device
  after a confirm, and shows a log of links, sign-ins and unlinks. An unlinked
  browser goes to sign-in at once with a plain message. The same is on the
  API (`GET /api/v1/devices?all=1`, `GET /api/v1/devices/log`,
  `DELETE /api/v1/devices/{id}`) and MCP (`devices`, `device_log`, `unlink`).
- Keep cleared messages for 1, 5, 7, 30 (default), 90 days, forever or a
  custom number of days: set it in web Settings, over the API
  (`keep_cleared_days`) or with the new MCP `settings` tool. Settings shows how
  many messages a shorter period would delete before you confirm.

- Docs: the README and landing page now open with the out-of-box path (one
  setting, the setup link, linking the phone by QR, send), point to the clrd F-Droid repo
  for the Android app, show Docker Compose as the way to run it, and list
  stacking by topic, snooze settings, topic icons, sub-path hosting and
  user-installed certificates. Landing page examples use `clrd.example.com`.
- Server: `clrd help` lists the commands and settings.

### Changed
- Android: Stack by topic is now off until you turn it on, in the tray and
  the app's list, as on the web. A phone where you chose a value keeps it
  (#465).
- Docs: plainer wording on the README and landing page. The badge row is
  gone, and the landing page no longer promises a five-minute switch from
  ntfy (#123).
- Docs: README, the landing page and the docs now match what `main` does.
  The approve setting is documented (new CLI tokens are denied, and the
  headless admin command passes `--approve allowed`), formatting covers
  emoji shortcodes,
  and the MCP tools for repeat, format check, silences, templates, template
  preview and outgoing webhooks are listed where each feature is described.
- Web: the sound picked in Settings is saved on the server for this browser, so an agent can set it over the API or MCP and an open Settings page follows. A sound picked before this moves to the server on the next visit; if the server refuses it, it stays in the browser (#297).
- Web: the sync indicator shows one dot per device, green when it is connected and red when it is not, and updates live as devices come and go. "In sync on N devices" counts only the connected ones, the indicator links to Linked devices, and Settings shows each device as Connected, Catching up or Offline (#295).

- Android: the release APK is shrunk with R8 and resource shrinking, from
  7.8 MB to 1.9 MB. CI now fails if the server binary or the APK grows past
  its size budget, and prints both sizes in the job summary.
- Web: the empty inbox sits centered in the main panel, and its tip reads as a
  quiet hint instead of a card (#302).
- SDKs and GitHub Action: no default server. The Go, JavaScript and Python
  clients used to fall back to `clrd.itsjustin.me`, which is not a clrd
  server; now a call with no URL and no `CLRD_URL` fails saying to set it, and
  the action's `url` input is required. Docs use `clrd.example.com` (#249).
- Server: runs with no settings as any user. The database defaults to
  `~/.local/share/clrd/clrd.db` (an existing `/data/clrd.db` is still used),
  the phone pairing link uses the address your browser opened clrd on when
  `CLRD_BASE_URL` is unset, and a missing token or topic error says what to
  do next. `clrd token create` no longer needs `--name`.

- Web: the empty inbox shows one tip at a time, with previous and next, a
  slow rotation that pauses on hover or focus, and copy-ready commands and AI
  agent prompts that use your own server address. A first run starts with
  sending a test.
- Server: alerts that repeat until someone acts. Publish with `"repeat": "5m"`
  (and optional `repeat_times`, default 10) and the server alerts again while
  the notification stays active; acknowledge, snooze, dismiss or resolve stops
  it on every device. Also on the MCP `send` tool. docs/repeat.md.
- Server: silences. Mute a topic, a tag, or a tag within a topic until a set
  time; notifications still arrive and sync but carry `silenced: true` so
  apps stay quiet, and ntfy apps get them at min priority. Set over the API:
  docs/silences.md.
- Server: outgoing webhooks. A topic can POST to your URL when a notification
  is dismissed, acknowledged, resolved, snoozed or replied to, signed with
  HMAC, retried with backoff and turned off with a notice after a day of
  failures. Setup: docs/integrations/webhooks-out.md.
- Run clrd under a sub-path: put the path in `CLRD_BASE_URL`
  (`https://example.com/clrd`) and the inbox, docs, API and live updates all
  work there behind your proxy.
- MCP: new tools `topics`, `get` and `update`, so an agent can see its topics,
  read one notification and edit a progress message in place. The REST API has
  the same edit as `PATCH /api/v1/notifications/{id}`. The MCP guide has setup
  for Cursor, VS Code, Windsurf, Zed, Codex CLI and Gemini CLI.
- Android: the app trusts certificate authorities you install in Android
  settings, so a server behind your own home-lab CA works over HTTPS.
- Android: notifications from the same topic stack together in the phone's
  notification shade. Turn it off in Settings with "Stack by topic".
- Web: a "Stack by topic" setting (off by default, kept per browser). With it
  on, two or more notifications from one topic show as one card with a count
  and the newest title; tap it to see them all, or clear them all at once.
- Android: items older than a day show the full date and time instead of
  "3d", and each topic chip shows how many items that topic has.
- Android: Snooze uses the snooze default from your server settings instead
  of always 1 hour, a long press on Snooze offers the other saved times, and
  Settings has a section to change the times and the default for every device.
- Web: the device list in Settings marks the browser you are using with
  "(this browser)".
- `CLRD_TRUSTED_PROXIES` setting: list your reverse proxies so only they can
  set the client address used by the wrong-password limit.
- Web: set a topic's icon in Settings, under Topic icons.
- Web: link previews. With previews on, a message's first link shows a card
  with the page's title, summary and image, fetched by your server. Settings
  has a switch for previews and a Default, On or Off choice for each topic.
- Web: links in messages show the site's icon, fetched by your server, and
  Settings has switches for Markdown formatting, links and site icons that
  apply to every device.
- Android: set the app up by scanning the Link a phone code on a signed-in
  browser. A new Scan QR code button in Settings asks before connecting to the
  scanned server, then waits for that browser to approve the phone. Both
  screens show the same 4-digit number so you approve the right phone.
- Android: approve a browser sign-in from the phone. Opening a `clrd://pair`
  link asks before signing that browser in, and refuses a link made for a
  different server than the one the app is set up with.
- Link a phone from Settings in the web inbox: show a QR code, scan it in the
  clrd app, and approve the phone by name once both screens show the same
  4-digit number. It gets this browser's access.
- Sign in a browser with your phone: the web sign-in page shows a QR code,
  you scan it with a phone that is already signed in and tap Approve, and the
  browser signs itself in with the phone's access. No token to copy or type.
- Web: messages show their Markdown formatting (bold, lists, code, quotes,
  links) and web addresses become links, following the server's
  `render_formatting` and `autolink` settings. Other HTML shows as typed and
  images in a message are never loaded.
- Approve agent actions from your phone: point Claude Code's or Codex's
  permission hook at `/mcp/approve` and each prompt arrives as a notification
  with Allow and Deny. No answer in time means deny.
- Web: Share and Copy on each card (Share only where the browser has a share
  sheet), and cards show the notification's icon and attachment: an uploaded
  image inline, any other file as a download link. An icon or file on another
  site loads from that site, which then sees the reader's IP address.
- MCP: the `send` tool takes `icon` (an image URL) and `attachment` (a link to
  a file by URL, with an optional name).
- MCP: the `send` tool takes `format` (`markdown` or `text`), so an agent can
  send plain text that is shown exactly as written.
- Android: web links in plain text messages can be tapped, just like in
  Markdown messages.
- Server: auto-clear. Publish with `"expires": "30m"` (or a time) and the
  notification resolves itself then, leaving every inbox and phone.
- Missed check-in alerts: give a topic an expected interval (for example
  `{"checkin":"25h"}` on `PUT /api/v1/topics/{topic}`) and clrd raises an
  urgent notification when no message arrives in time. The next message
  resolves it on every device.
- `CLRD_PUBLIC_PAGES=off` for a private server: the address opens the inbox
  instead of the landing page, the docs are gone, and search engines are told
  to stay away.
- ntfy compatibility: `GET /v1/account`, which the ntfy app and CLI use to check
  a login and scripts use to check a token still works.
- Web: a command palette on Ctrl+K (Cmd+K on a Mac) that lists every keyboard
  shortcut: J and K to move between notifications, C to clear, A to
  acknowledge, S to snooze, / to search, and G then I, S, C or comma to change
  page.
- Web: Snooze uses a default time from Settings. Long press it, right click
  it, or tap the arrow next to it for the other times. Settings has a Snooze
  section to pick up to 8 times and the default, shared by every device.
- Web: a Send button in the inbox opens a box to send a notification (topic,
  title, message, priority) to every device, for a quick link or note from the
  laptop to the phone.
- Web: the browser tab shows how many notifications are open, as "(3) Inbox",
  and keeps it current when another device clears one.
- Web: times read as "5 min. ago" and similar for the last day, then as a date
  and time ("Nov 18, 14:05", with the year when it is not this year). Hover a
  time to see the exact date.

- Android: messages show their formatting (bold, italic, underline, strike,
  code, lists, quotes, headings and tappable links) in the list, and bold and
  italic in the system notification. A message sent as plain text is shown
  exactly as sent.
- Web: a component guide at `/app/ui` showing every button, chip, field, menu
  and dialog in light and dark. It is the start of one look for every screen.
- Android: Share and Copy on each notification. Icons show in the tray and the
  list, picture attachments show as a preview, and other files get a Download
  button.
- Server: webhooks in. `POST /{topic}?template=<name>` now has built-in
  templates for GitHub, Sentry, Stripe, Jira, Healthchecks.io, Proxmox VE,
  Zabbix, Netdata, Jellyfin and the *arr apps, checks GitHub, Sentry, Stripe
  and Jira signatures, and takes a template you save for any other service's
  JSON (`/api/v1/topics/{topic}/templates`). See
  [docs/integrations/custom-webhooks.md](docs/integrations/custom-webhooks.md).
- Server: message formatting. Each notification is Markdown or plain text
  (`format`, or ntfy's `X-Markdown: no`); the default is Markdown, so ntfy apps
  now render clrd messages as Markdown unless sent with `X-Markdown: no`.
  Display settings (formatting, links, site icons, link previews, per-topic
  previews) are stored on the server and sync to every device. New site icon
  and link preview endpoints fetch pages for your devices, refuse private
  network addresses, and cache results. The web inbox and Android app do not
  use them yet. See docs/formatting.md.
- Docs: every integration guide now runs against a live clrd in CI, with the
  real tool where one can run (Gatus, Uptime Kuma, Alertmanager, Grafana,
  Apprise, the ntfy CLI, Claude Code and Claude Desktop). The integrations
  table says what each one checks. The Gatus guide now sets an alert
  description, so the notification is not blank, and the Apprise guide no
  longer claims priority, tags and click URL work (#130).
- Server: `clrd import ntfy` moves an ntfy server into clrd: users, bcrypt
  passwords (ntfy routes only), `tk_` tokens, per-topic access rules (read-only,
  write-only, deny, wildcards), anonymous access, message history and
  attachments. `--dry-run` lists what maps and what does not. Tokens can now be
  limited to certain topics with read, publish or both. Ignored ntfy publish
  options are counted at `/api/v1/ntfy/ignored`. Guide: docs/migrate-from-ntfy.md.
- Server: files on notifications. Upload a file with the publish (multipart, or
  ntfy's `X-Filename` / `PUT` with the file as the body) or link one by URL
  (`attachment`, or ntfy's `X-Attach`). Downloads need a token that can read the
  topic. Files are capped at 15 MB each and 5 GB in total, and go away with
  their notification. The web inbox does not show them yet.
- Android: the app notices a server that was reinstalled or moved to a fresh
  database and reloads its list, instead of showing notifications from the old one.
- Server: an icon on each notification (`icon`, or ntfy's `X-Icon`), and a
  default icon per topic so each service gets its own picture. The web inbox
  does not show it yet.
- Server: one Go binary with SQLite. Native publish API, notification states
  (dismiss, acknowledge, resolve, snooze) synced to every device over WebSocket
  and SSE, with catch-up from the last seen event after a reconnect.
- Server: ntfy-compatible publish and subscribe (JSON, SSE, WebSocket, filters,
  Basic auth), so most ntfy scripts and the ntfy app work unchanged.
- Server: resolve an alert by the sender's own ID, plus templates for
  Alertmanager and Grafana webhooks.
- Server: tokens with read, publish and admin scopes and optional topic lists;
  one-time setup link on first start; `/healthz` reports failing background jobs.
- Server: MCP endpoint so AI agents can send notifications, resolve them and
  wait for a reply.
- Web: landing page, docs served from `docs/`, and the inbox with Snoozed,
  Cleared and Settings. Live sync, Undo, dark mode, phone width, and the main
  actions work without JavaScript.
- Web: sign in with a token and name the browser; reply buttons on cards; a
  notice when live sync has been down for 3 minutes.
- Android: app with live sync, tray notifications that clear when cleared
  anywhere else, link and reply buttons in the tray, F-Droid metadata. No Google
  Play Services.
- Android: tap a notification in the inbox to read the whole message; the open
  text can be selected and copied.
- Android: pasting a link into the Server URL field replaces the prefilled
  `https://`, and a pasted setup or page link is cut down to the server address.
- Android: signed builds are published to the project's own F-Droid repo on
  every change, so the F-Droid app can install and update clrd. The address is
  in `android/README.md`.
- SDKs for Python, JavaScript and Go, and a GitHub Action.
- Integration guides for curl, GitHub Actions, MCP clients, Home Assistant,
  Gatus, Uptime Kuma, Alertmanager, Grafana, Apprise and ntfy clients.
- Docker image build and a Compose file for self-hosting.
- Server: `ready`, the events poll and the notification list carry an `epoch`
  naming the database, so a client can tell when the server was reinstalled or
  started on a new database and fetch fresh. The Android app does not act on it
  yet, and a restored backup keeps its old epoch.
- Web: an open inbox reloads when the server comes back on a different database
  (a new epoch), instead of carrying on from a position that no longer exists.
- Webhook templates honor `X-Markdown` and `?markdown=false`, so a webhook can
  ask for its message to be shown as plain text.

### Changed

- Building clrd from source now needs Go 1.24 or later.
- Web: every page (inbox, snoozed, cleared, settings, sign-in, setup, the
  home page and the docs) uses the new design, with dark mode that follows
  the system. Clearing a notification plays one short "cleared" motion, which
  is off when the system asks for reduced motion.

- Web: the final logo. The three lines now end on one circle around the
  green disc, so every gap is the same. The README and site header use it.

### Fixed

- Web: a browser signed in with a token that is not admin, such as one
  signed in by QR from a phone, no longer says "In sync on 0 devices". It
  lists its own devices: itself, the token or phone that signed it in, and
  that token's other sessions. It still never shows anyone else's. When the
  count is unknown the header says only "In sync". (#245)
- Web: the clrd icon now shows in Ferdium, other app wrappers, bookmarks and
  home screens. The server sends `/favicon.ico`, `/apple-touch-icon.png`, PNG
  icons at 32, 192 and 512 pixels and a small web manifest, and every page
  links them, also under a sub-path base URL (#243).
- Web: the Inbox, Snoozed and Cleared counts in the sidebar are exact; they
  stopped at 500 before.

- Android: switching to another server no longer keeps the old server's
  snooze times, and the snooze times box is no longer reset while you type in
  it when another device saves them.
- Web: Settings locks the snooze and display settings while a save is on its
  way, so an edit made in that moment is no longer lost when the page reloads.
- Android: a new alert no longer shows twice in the notification drawer, once
  bundled under the silent sync notice. The sync notice also shows the real
  connection state instead of staying on Connecting after the app is opened.
- Android: the topic chips above the inbox have a solid background and a
  gap below, so cards no longer show through them while scrolling.
- ntfy publish: a header such as `Prio: high` now wins over a query parameter
  such as `?priority=low`, the same order ntfy uses.
- A phone linked from the web inbox is no longer signed out when the same
  token signs in more than 20 browsers. Phones have their own limit of 20.
- A phone linked from a browser that was itself signed in by another browser
  now stays signed in when either browser signs out, like any linked phone.
- Restoring an older backup now makes every phone and browser drop its
  local copy and resync, instead of risking missed messages. clrd keeps a
  small `clrd.db.epoch` file next to the database for this.
- Linking a phone: approving it in the last moments of the 2 minute code no
  longer leaves the browser saying Connected while the phone never connects.
- Web: a snooze time just typed in Settings can be picked as the default
  before saving; a settings change from another device no longer drops snooze
  edits not yet saved; closing the Send box mid-send and starting a new note
  no longer clears that note when the first send finishes.
- Web: an icon that fails to load is hidden instead of shown broken; Copy
  works on a page served over plain http; external image attachments show
  inline when their name or link ends in an image type.
- The server no longer serves stale data or fails writes with "database is
  locked" after a request is cancelled mid-query, for example when the web
  inbox reloads while it is still loading.
- Web: the open Snooze menu stays on screen on a phone, and on a wide screen
  it no longer cuts off the custom time box.
- ntfy compatibility: a JSON publish to `/` now reads priority, title, tags,
  click URL and icon from headers when the JSON leaves them out, as ntfy does,
  so Apprise's `?priority=high` arrives.
- Android: the always-on "in sync" notice no longer puts a dot on the app icon.
- Web: the inbox no longer scrolls sideways on a phone (long titles, the
  closed Snooze menu and the action row pushed it wider than the screen), and
  code blocks and tables that scroll can be scrolled from the keyboard.
- Android: reopening a notification from the inbox, and the end of a long
  catch-up after being offline, no longer make the phone buzz; with sync off,
  a busy server's retry wait is respected; tray buttons on notifications from
  older app versions work again.

### Security

- Server: publishing is rate limited, 60 a minute per token and 60 a minute per
  topic by default, so a looping script cannot flood every device. Over the cap
  gets 429 with `Retry-After`. Set `CLRD_RATE_TOKEN` and `CLRD_RATE_TOPIC` to
  change them, or `0` to turn one off.
- ntfy compatibility: ten wrong passwords from one address now block password
  logins from it for a while (429 with `Retry-After`, one more try each
  minute). Tokens are never blocked. Behind a proxy, the client address comes
  from `X-Forwarded-For`; the nginx example in the self-host guide now sets it.
- Server: a token that can publish to a topic but not read it no longer gets
  another sender's message back when it acks, resolves or overwrites one by
  external id.
