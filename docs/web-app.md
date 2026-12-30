# Install the web inbox

Open `/app` on your clrd server over HTTPS and sign in.

- **Chrome and Edge:** choose Install in the address bar or browser menu.
- **iPhone and iPad (16.4 or later):** open the inbox in Safari, use Share,
  then Add to Home Screen. Open clrd from the new icon to turn on browser
  notifications. [WebKit's platform notes](https://webkit.org/blog/13878/)
- **Safari on macOS Sonoma or later:** choose File, then Add to Dock.
  [Apple's instructions](https://support.apple.com/104996)

In clrd, go to Settings, Browser notifications, and choose Turn on
notifications. Allow notifications when the browser asks. Installation and
notification permission are separate. The inbox still works in a browser tab.
Web Push uses HTTPS or localhost and the browser's own push service. clrd
creates and stores its VAPID keys automatically. You need no provider account
or Firebase configuration.

When you lose the connection, an installed worker shows "Lost the live
connection" on navigation. Reconnect and choose Reload. The worker keeps no
offline copy of private inbox content.

Clear an item in the inbox to sync the change. Closing a system notification
only hides it on that device. An open inbox removes browser alerts cleared or
resolved on another device when the change applies to this browser. If all
inbox windows are closed, their system alerts are checked when you open the
inbox again. clrd sends background pushes for new alerts, repeats and snoozes
ending, so a clear never triggers a new system notification.

## Select several notifications

Choose **Select** above the list, then tap the notifications you want, or
**Select all** for the list you are looking at. A closed topic stack counts as
every notification in it. The bar at the bottom then copies, acknowledges,
snoozes, marks or clears them together, and on the Cleared page it restores
them. **Copy** gives one block of text with each title, message and link. After
**Clear**, **Undo** brings them all back. **Done** or Escape leaves selecting.

In the Android app, press and hold a card to start, or choose **Select** in its
menu, then tap the others. Back leaves selecting.

## Swipe and cleared items

On a touch screen, swipe a card part way to show its buttons, then tap one.
Two switches under **Settings**, **Inbox** change how this browser behaves.
Both are off by default and match the ones in the Android app:

- **Full swipe acts**: a swipe all the way across runs the first button on
  that side, the one nearest the edge. A clear can still be undone.
- **Remove cleared items**: the Cleared page stays empty in this browser. The
  server keeps its copy, and other devices still show it.

## Pinned notifications

Publish with `"pinned": true` in the [native API](./SPEC.md) or MCP `send`.
The web inbox keeps pinned cards above other notifications, even with topic
stacking on. Clearing a card or using Clear all removes its pin on every
device when the clearing device has **Clears everywhere** enabled. Resolving
the card through the API also removes the shared pin. Clearing a topic stack
leaves its pinned cards in the inbox.

Android shows a pinned notification as ongoing. Android 14 and later let
you swipe it away while the phone is unlocked. That swipe only hides it
from that phone's shade, so it stays pinned in the web inbox and on other
devices. Android 13 and earlier, and the lock screen, protect ongoing
notifications from swipes.

## Set up a subscription through REST or MCP

Use the same read-scoped device token for each call. Get the server's VAPID
public key with `GET /api/v1/push` or `push()` on MCP. After the user grants
permission, pass that key as `applicationServerKey` to
`PushManager.subscribe` with `userVisibleOnly: true`. Send the resulting
subscription JSON (`endpoint` and `keys`) to `PUT /api/v1/push` or MCP
`set_push(endpoint, keys)`. Keep that JSON private.

`DELETE /api/v1/push` or MCP `delete_push()` stops delivery from the server.
To remove the browser's copy too, call `unsubscribe()` on the subscription or
turn notifications off in clrd Settings.

## Show title only per topic

To keep message bodies out of browser notifications and system trays for
sensitive topics, open Settings, Notifications, Show title only and turn on the
switch for each topic. The switch is off by default per topic. When enabled for
a topic:

- Browser notifications (including Web Push) show only the title and topic,
  never the message body.
- An untitled notification falls back to the topic name, never to the body.
- Web Push omits the message body on the server so it never travels through the
  browser push service. Oversized titles are trimmed to a safe prefix.
- Opening the notification in the web inbox still shows the full message as
  usual.

Agents and scripts can set the same option with `PUT /api/v1/settings` or the
MCP `settings` tool:

```bash
curl -X PUT -H "Authorization: Bearer $TOKEN" \
  -d '{"topic_title_only":{"secrets":true}}' \
  https://clrd.example.com/api/v1/settings
```

Set a topic to `false` or `null` to turn it off again.
