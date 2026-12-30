# clrd for Android

The Android client for clrd. It keeps one connection open to your clrd server, shows each open notification in the system tray, and clears it from the tray the moment it is dismissed or resolved anywhere else.

Package: `me.itsjustin.clrd`. Kotlin, Jetpack Compose, minSdk 26 (Android 8.0), targetSdk 35.

Android cards show #tags below the message. Priority dots use signal for 5, ink for 4 and line otherwise. Urgent appears on active priority 5 cards. Pinned appears independently. State labels include the device or snooze time when available. Mark opens the mark dialog. Clear is filled and the other primary actions are outlined.

Search filters the current Android tab and topic by title, message or tag, ignoring case. Clear all acts on the matching Inbox cards, including folded stacks. Undo restores that batch.

Long press Snooze or use the selection menu to choose Tonight (20:00 while still ahead), Tomorrow (09:00) or a custom local date and time. Open Silences from the card menu or Settings to mute a topic for 1, 8 or 24 hours and see or end active silences.

Android caches color rules and theme settings per account. It applies section 2.1 rules before sender colors and section 10 device theme overrides before the owner theme. Editors remain web only.

Android Send accepts up to 20 linked device IDs. Selecting none omits devices and alerts all eligible devices. Device targeting only changes alerts, never access.

## Build

Needs JDK 17 and an Android SDK with platform 35 and build-tools 35.

```bash
export ANDROID_HOME=/path/to/android-sdk
./gradlew assembleDebug testDebugUnitTest   # debug APK + unit tests
./gradlew verifyRoborazziDebug              # unit tests + JVM screenshot checks
./gradlew recordRoborazziDebug --tests "me.itsjustin.clrd.ScreensTest" # refresh android/screenshots/
./gradlew assembleRelease                   # unsigned release APK
```

APKs land in `app/build/outputs/apk/`.

## Install from the clrd F-Droid repo

The project publishes signed builds from `main` to its own F-Droid repo. To get the app and its updates:

1. In the F-Droid app, open Settings, then Repositories, and tap +.
2. Enter `https://raw.githubusercontent.com/thejdubb02/clrd/fdroid/fdroid/repo`.
3. Search for clrd and install it.

These builds are signed with the project's own key, not a debug key and not F-Droid's key. Android will not update an app across signing keys, so uninstall any debug build (or a build from elsewhere) before installing from this repo. Published builds carry the short git commit in their version name (for example `0.1.0-85ba447`) and use the commit count as their version code; a local `./gradlew assembleRelease` with no extra flags does neither.

## Screenshots

<p>
  <img src="screenshots/inbox-light.png" alt="Inbox with demo alerts in light mode" width="220">
  <img src="screenshots/card-open-dark.png" alt="An open approval request in dark mode" width="220">
  <img src="screenshots/select-light.png" alt="Two alerts selected for bulk actions" width="220">
</p>

[Dark inbox](screenshots/inbox-dark.png) · [Light card view](screenshots/card-open-light.png) · [Light settings](screenshots/settings-light.png) · [Dark settings](screenshots/settings-dark.png)

The screenshot tests render the current Compose UI with demo alerts on the
JVM. They run without an emulator.

## How it works

- `SyncService` is a foreground service holding a WebSocket to `/api/v1/ws?since=<last seq>` (docs/SPEC.md section 3). It reconnects with jittered exponential backoff (1 s up to 60 s) and right away when the network comes back.
- Events replayed after a reconnect are merged per notification until the server sends `ready`, so a phone that was offline does not buzz for alerts that were already cleared elsewhere.
- Rows live in a Room database with the last applied seq, written in the same transaction.
- Every inbox action (Ack, Snooze, Clear, inbox swipe) is saved to a local queue first, applied on screen at once, then sent. Queued actions retry once the app confirms it is connected to the same server database. A replacement database drops actions addressed to the previous one.
- Each open notification is one system notification with `tag` = notification id. Swiping it away hides it on this phone by default. **Swipe clears everywhere** can sync a swipe on a single unpinned alert. A shared dismiss or resolve normally cancels the shade entry. A retained recovery updates the entry quietly.
- Channels by priority: p1 min, p2 low, p3 default, p4 and p5 high.
- Sound (Settings, docs/SPEC.md section 2.2): Android fixes a channel's sound when it is created, so each sound has its own set of channels (`p3-chime`, `p5-alert`). `default` keeps the plain `p1` to `p5`, so phones that never pick a sound see no change. Picking a sound creates its channels, deletes the others and reposts open notifications quietly. The six sound files are copied in from `assets/sounds` at build time. If the phone's own notification settings changed the sound or turned a channel down, Settings says so and links there.

## Choices worth knowing

- **Foreground service type `specialUse`.** `dataSync` is capped at 6 hours a day on Android 15 and cannot start at boot, and clrd needs to be connected all the time. The F-Droid build is not subject to Play policy; a Play build would need to justify this type.
- **Plain http is allowed** so home servers on a LAN work. Settings warns when the URL is `http://`, since the token is then sent unencrypted.
- **Admin screens are the server's own web pages.** Settings, Integrations, **Admin screens** (off by default) opens them in the phone's WebView, for what the app has no screen of its own for: watches, webhooks, templates, color rules, stats. The app signs the page in with a session, never the token, and the page gets no bridge into the app. Only addresses of that server, under its own path, load there; other links open in the browser. Closing the screen, turning the switch off, switching servers, or changing or removing the server or its token ends the session, and all but closing the screen also clear the pages' cache and storage (if Android's WebView is turned off then, before the next page loads). When the server cannot be reached at that moment, the app keeps trying for a day at most while it runs; after removing a second or later server it does not try again. If the tries stop, Android ends the app first, or the server needs a client certificate that is gone by then, the session stays on the server until you open the screen again with the same token or unlink it in the server's list of devices. It uses the server's public address, not the local one, and offers the client certificate picked for that server. A server with a certificate Android does not trust does not load, and attachments do not download there: use the browser.
- **No backup of app data.** The server token stays on the phone: `allowBackup` is off and the data extraction rules exclude everything.
- **Adding servers keeps signed-out entries.** A server with a cleared token stays in the list when you add a different address.
- **Changing server or token starts clean after a successful connection test.** Cached rows, the replay position and any actions not yet sent are dropped, so nothing from one server reaches another.
- **No tracking.** No analytics, no crash reporting, no Google Play Services, no Firebase. The only network peer is the server you configure.
- **Linking an existing server uses its saved client certificate.** The link dialog and its check number survive rotation.
- **Agent invites belong to one server sign-in.** Drafts and generated links stay in memory and are only shown with that sign-in.
- **Token edits stay in memory.** Rotation discards unsaved token edits and reloads the saved sign-in.
- **Tray links open in the browser.** Clicking a notification with an invalid or oversized link opens the inbox.

### Full-screen alerts and pins

In Settings, open **Priority 5 alerts over the lock screen** and enable the topics you want to
wake the phone for. Only new priority 5 alerts use this option. Muted topics
and silenced alerts never open full screen. On Android 14 and newer, use
**Open Android full-screen settings** to grant access. Without access, urgent
alerts use the normal high-priority notification. The lock-screen alert
keeps the message contents private until you unlock and open the inbox.

A pinned alert stays in the shade until it is cleared or resolved, unless
you snooze it or mute its topic. On Android 14 and later, you can swipe an
ongoing alert away while the phone is unlocked. That swipe hides it on
this phone only, even with **Swipe clears everywhere** on. The next live
alert for it can show it again. On Android 13 and earlier, and on the lock
screen, Android protects ongoing entries from swipes.

## Reproducible builds

- Gradle wrapper 8.11.1 with a pinned `distributionSha256Sum`. The wrapper jar matches the official checksum for that version.
- All plugin and library versions are fixed in the build files (no `+` or dynamic versions).
- `dependenciesInfo` is turned off, so the APK carries no Google-encrypted dependency blob.
- Release builds are not minified, which removes R8 as a source of drift.
- No build timestamps or git hashes are written into the APK.
- Fonts (Geist, SIL Open Font License, see `licenses/Geist-OFL.txt`) are committed, not downloaded at build time.

Clean builds (`./gradlew clean assembleRelease`) on two separate Linux machines (JDK 17, SDK 35) produced byte-identical unsigned release APKs. An incremental build on top of an older one can differ, so always build release APKs from clean. F-Droid's own reproducibility check has not been run yet.

## Not done yet

- Never run on a real device or emulator. All behaviour above is covered by JVM unit tests against a fake server, not by on-device testing.
- Sender action buttons are stored but not shown in the tray yet.
- The tray shows at most the 40 newest open notifications after a full refresh.
- QR pairing, UnifiedPush and translations are later work.

### Bundled fonts

The Android Geist files keep all glyphs and layout tables. To save space in
the release APK, the December 2026 card update removed TrueType hinting and
PostScript glyph names using FontTools offline. No font tools are needed to
build the app. See [the font license](licenses/Geist-OFL.txt).
