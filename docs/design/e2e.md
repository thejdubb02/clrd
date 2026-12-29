# Optional end-to-end encryption (design)

Design options for optional per-topic end-to-end encryption in clrd, covering key setup, feature tradeoffs, threat model, primitives, and build order.

**Status:** Design only (no code or `docs/SPEC.md` changes). Requested on 2026-12-29 (#84) so Justin can decide whether to build it. Related upstream request: `binwiederhier/ntfy#69`.

## 1. Decision summary

clrd is self-hosted on hardware the owner controls ([docs/SPEC.md](../SPEC.md)), and Android syncs directly over WebSocket without Google Play Services. For a server you run on your own machine with TLS, full-disk encryption, and encrypted backups, end-to-end encryption (E2EE) is not required for everyday alerts and costs real features (server search, incoming webhook templates, server-side MCP reads, link previews, and no-JS web rendering).

E2EE is worth building only if you want a hard boundary against a compromised database or backup, host clrd on a VPS you do not fully trust, or send sensitive payloads (such as 2FA codes, private agent prompts, or health alerts) on selected topics.

If we build it, the recommended path is:

1. Define a single **AES-256-GCM** per-topic envelope format (Option 1) as the wire contract, opt-in per topic and off by default.
2. Ship manual/QR key setup first for Android, desktop, CLI/SDKs, and (with a plain trust warning) the web inbox.
3. Layer **server-assisted per-device P-256 key wrapping** (Option 2) on top of the same envelope so new devices receive keys during QR pairing and removing a device rotates the topic key automatically.

## 2. Opt-in per topic, off by default

Topic settings already live in the `topics` table (`server/store.go`) and are updated through `PUT /api/v1/topics/{topic}` (`server/server.go`), where security-sensitive flags such as `device_actions` require `ScopeAdmin` on that topic.

- **New topic flag:** `e2e` (boolean, default `false`), changeable only with `ScopeAdmin` on that topic.
- **Zero impact when off:** Topics with `e2e: false` behave identically to today. No keys are generated, no extra bytes go on the wire, and every existing integration works unchanged.
- **Fail-closed on publish:** When `e2e` is `true`, the server rejects plaintext publishes to that topic with `400 bad_request` (code `e2e_required`) so a misconfigured curl script or webhook cannot accidentally store secrets in cleartext.
- **Existing history:** Turning `e2e` on does not retroactively encrypt existing rows; the UI should warn if the topic already has plaintext notifications and offer to clear or keep them marked plaintext. Turning `e2e` off allows new plaintext publishes without decrypting old ciphertext rows.
- **Server-generated alerts:** Features where the server itself composes message text (missed check-in alarms in `server/store.go`, quiet sender alarms in `server/senders.go`, watches in `server/watchpoll.go`, confirm prompts in `server/approve.go`, and `/mcp/approve` in `server/mcp/approve.go`) cannot encrypt under a topic's symmetric key because the server never holds it. On an `e2e: true` topic, the server should reject enabling watches or check-ins (400), and quiet sender alarms should target a non-E2EE `alert_topic` (already supported by `server/senders.go`).

## 3. Threat model, stated plainly

### What E2EE protects against

- **Compromised storage or backups:** An attacker who steals the SQLite database (`notifications`, `events`) or disk snapshots cannot read notification titles, messages, attachments, or links on `e2e: true` topics.
- **Honest-but-curious server or network intermediary:** A VPS provider, reverse proxy, or CDN terminating TLS cannot read message contents on encrypted topics.
- **Push relays:** Web Push endpoints (Mozilla, Google, Apple) only see an opaque wakeup or double-encrypted payload, never plaintext.

### What E2EE does NOT protect against

- **A malicious or compromised server serving the web client (`web/`):** This is the largest limitation and must be stated plainly in the UI and docs. The `clrd` binary embeds and serves the web inbox HTML and JavaScript (`web/embed.go`, `web/static/inbox.js`, `web/static/sw.js`). An actively malicious server (or an attacker with root access to it) can serve modified JavaScript on the next page load that reads decrypted notifications from the DOM or calls `crypto.subtle.decrypt()` with keys stored in IndexedDB and sends the plaintext back. Subresource Integrity (SRI) does not fix this because the same server serves the HTML page.
  - **Contrast with native clients:** The Android APK (`android/`, built reproducibly for F-Droid and signed with the release key) and local CLI/SDKs do not run server-supplied code. The desktop app (`desktop/`) is split: its Rust `core/` (WebSocket sync, OS notifications/toasts, OS keychain) and the bundled `app/ui/` "This computer" link page are local, while the main desktop window opens the server's `/app` in the system web view (`desktop/app/src/main.rs`, `desktop/README.md`). That means the desktop inbox window has the same malicious-server limit as a browser; only Android, CLI/SDKs, and desktop's native `core/` (if decryption stays in `core/` and keys are never exposed to the `/app` web view) avoid running server-supplied code.
- **Metadata and traffic analysis:** The server still sees topic names, timestamps, priorities, state transitions, sender and device IDs, and message sizes (Section 4).
- **Compromised endpoints:** Malware or physical access on a phone, desktop, or agent host that holds a topic key exposes all messages readable by that key.
- **Malicious publishers (under symmetric keys):** In Options 1 and 2, any sender that holds the symmetric topic key can also read messages encrypted with that key, and any holder of the key can forge messages on that topic. Separating publish and read keys requires asymmetric sealing (Option 3).

## 4. Feature-by-feature impact and metadata

Every claim below is checked against the current codebase.

### What stops working or changes on an `e2e: true` topic

| Feature | Current server behavior (verified in code) | Behavior on an `e2e: true` topic |
|---|---|---|
| **Server-side search** | `List` runs SQL `title LIKE ? OR message LIKE ?` (`server/store.go`); web inbox passes `?q=` (`web/web.go`). | **Stops working on the server.** Ciphertext will not match `LIKE`. Android already searches locally in the app (`android/app/src/main/java/me/itsjustin/clrd/MainActivity.kt`) and continues to work over decrypted cards. The web inbox (and the desktop window, which loads `/app`) can filter loaded cards in JS, but cannot search older uncached history without fetching and decrypting it. |
| **No-JS web inbox** | Server renders cards in `web/web.go` and `web/templates/app.html` so main actions work without JS. | **Stops showing content without JS.** The server only has ciphertext, so no-JS views show a placeholder ("Encrypted notification"). Decryption in the browser requires JS (`crypto.subtle`). |
| **ntfy subscribe routes** | `GET /{topics}/json\|sse\|raw\|ws` runs `ntfyFilter.pass` on `title`, `message`, `priority`, `tags` and expands emoji via `ntfyText` (`server/ntfy.go`). | **`?title=` and `?message=` filters break.** Server-side emoji expansion breaks (clients must run it after decrypting). Standard ntfy apps and the ntfy CLI cannot read encrypted payloads and see raw envelope text or a placeholder. `?priority=` (and `?tags=` if left unencrypted) still work. |
| **Incoming templates, Gotify, Pushover** | `server/webhooks.go`, `server/ntfy_templates.go`, `server/gotify.go`, `server/pushover.go` parse plaintext payloads on the server into notifications. | **Stop working on `e2e: true` topics** (under Options 1 and 2). Third-party services (GitHub, Sentry, Stripe, Alertmanager, Grafana, Gotify, Pushover) send plaintext to the server, which lacks the key. Under Option 3, the server could seal incoming webhooks with a topic public key before writing to SQLite, but it would still see plaintext in RAM during ingestion. |
| **MCP server (`/mcp`)** | `server/mcp/mcp.go` runs in-process on the server and replays calls against the REST API. `list` and `get` return DB rows; `send` posts plaintext; `/mcp/approve` (`server/mcp/approve.go`) formats hook JSON into `title` and `message` on the server. | **Server-hosted MCP cannot read or compose encrypted text.** `list` and `get` return ciphertext; `send` fails unless the client sends a pre-encrypted envelope; `/mcp/approve` breaks unless the local hook encrypts before publishing. `wait_for_reply` still works for state changes and unencrypted `reply` action IDs (such as `allow`/`deny`), but not encrypted `reply_text`. Agents needing E2EE must use a local CLI/SDK or a local MCP proxy that holds the key. |
| **Link previews and favicons** | `GET /api/v1/preview` and `GET /api/v1/favicon` (`server/fetch.go`) fetch linked URLs from the server to protect the viewer's IP. | **Disabled by default on `e2e: true` topics.** Having the client extract a URL after decryption and ask the server to fetch it would leak the URL back to the server. |
| **Card images (`image` URL)** | `server/cardimage.go` downloads, decodes, resizes to 1024x1024, and stores the image as an attachment. | **Stops working.** The server cannot fetch a URL inside ciphertext. Publishers must encrypt the image locally and upload it as an encrypted attachment. |
| **Uploaded attachments** | `server/files.go` stores raw bytes, sniffs MIME type, and serves `image/*` inline. | **Changes to client-side encrypted blobs.** The sender encrypts the file with a fresh random 256-bit key, uploads opaque `application/octet-stream` bytes, and puts the file key, real filename, and MIME type inside the encrypted notification payload. Clients download and decrypt locally before showing or saving. |
| **Web Push** | `server/webpush.go` builds a JSON payload (`title`, `message`, `tags`, `click`, `icon`, capped at `pushMax = 3993` bytes) and `web/static/sw.js` displays it via `showNotification`. | **Shows a generic alert or requires key access in `sw.js`.** Showing decrypted text in a background push requires storing the topic key in IndexedDB so `sw.js` can decrypt (which also keeps keys accessible to origin JS). The safer default is a generic push ("New encrypted notification in `<topic>`") that reveals content only when the inbox opens. |
| **Format check** | `server/formatcheck.go` inspects `title`, `message`, and `format` for 5 lint rules over the newest 500 messages. | **Stops working.** Server should automatically skip `e2e: true` topics. |
| **Atom feeds** | `GET /{topic}/atom` (`server/feed.go`) builds Atom XML from `title`, `message`, `click`, and `attachment`. | **Stops working for standard feed readers.** Either return `403` on `e2e: true` topics or emit placeholder entries. |
| **Outgoing webhooks** | `server/hooksout.go` sends raw event JSON for generic hooks, and formatted embeds/issues for `discord`, `slack`, and `github` kinds. | Generic hooks still fire with ciphertext envelopes. **`discord`, `slack`, and `github` hooks break** because they read `title` and `message`; disallow creating them on `e2e: true` topics. |
| **Watches, check-ins, quiet alarms, confirm prompts** | `server/watchpoll.go`, `server/store.go`, `server/senders.go`, `server/approve.go` (`AskApprove`, `askConfirm`) construct notification text on the server. | **Cannot be encrypted by the server.** Disallow watches and check-ins on `e2e: true` topics, route quiet alarms to a plaintext `alert_topic`, and keep `ask` confirm prompts on a plaintext approval topic (or show opaque confirmation of notification ID + action ID). |
| **Color rules** | Evaluated client-side (`docs/SPEC.md` section 2.1, `server/testdata/colorrules.json`) on `topic`, `tag`, `priority`, and `title`. | **Keeps working on clients that decrypt.** Because matching runs on the client, `title` rules work after decryption on Android and the web inbox (including desktop's `/app` window, with JS). |
| **Silences** | `server/silence.go` matches `topic` and `tags` on the server at publish time. | Topic silences keep working. Tag silences work only if `tags` stay unencrypted metadata (a deliberate tradeoff; hiding tags inside ciphertext disables tag silences). |
| **Marks (`seen`/`actioned`)** | `server/marks.go` stores `mark`, optional `note` (max 200 chars), and `link`. | `seen`/`actioned` state keeps working. Optional `note` and `link` leak to the server unless encrypted with the topic key (recommended: encrypt `note` and `link` on `e2e: true` topics). |
| **Core sync and lifecycle** | State transitions, `seq` replay, offline catch-up, local clears, `pinned`, `snooze_until`, `expires_at`, `repeat`, `devices`, `subscriptions`, live cards (`checked_at`, `stale_after`, `keep_resolved`), sounds, and `stats` / CSV export (`server/stats.go` exports counts, topics, senders, and `external_id` flappers, never message text). | **Keep working unchanged.** |

### What metadata the server still sees

Even with E2EE enabled on a topic, the server must see the following fields to route, sync, rate-limit, and enforce permissions:

- **Routing and identity:** `topic` name, `id` (ULID), `seq`, `external_id` (unless the sender hashes/HMACs it locally before publishing), sender token ID, recipient token/device IDs, client IP addresses, and `devices` targeting list.
- **Timing and lifecycle:** `created_at`, `updated_at`, `checked_at`, `stale_at`, `snooze_until`, `expires_at`, `recovered_at`, `state`, `state_by`, `state_by_id`, `via`, `pinned`, `silenced`, and `repeat` schedule.
- **Delivery hints:** `priority` (1 to 5, needed for Android full-screen alerts, Web Push urgency, and ntfy priority) and `tags` if kept outside ciphertext for server-side silences (if moved inside ciphertext, the server does not see tags).
- **Sizes and key metadata:** Ciphertext byte length (approximate message length), encrypted attachment byte size, and encryption header fields (`e2e_v`, `kid` / key epoch).
- **Reply action IDs:** If `reply` action identifiers (such as `allow`/`deny`) stay outside the ciphertext so `/api/v1/notifications/{id}/reply` and `wait_for_reply` keep enforcing single-answer conflict checks (`server/store.go`, `server/approve.go`), the server sees which action ID was tapped, while button labels and `reply_text` can be encrypted.

## 5. Key setup across devices, lost keys, and removed devices

### Envelope structure (shared by Options 1 and 2)

Every encrypted notification carries a versioned envelope (for example, `e2e` JSON object on the notification, with `title` and `message` empty on the wire):

```json
{
  "v": 1,
  "alg": "A256GCM",
  "kid": "k01",
  "nonce": "<base64url 12 bytes>",
  "ct": "<base64url ciphertext + 16-byte GCM tag>"
}
```

- **Plaintext inside `ct`:** UTF-8 JSON containing the sensitive fields: `title`, `message`, `format`, `click`, `icon`, `color`, `tags` (if hidden), `actions` (labels, URLs, copy text, http/broadcast payloads), and `attachment` metadata (`name`, `type`, `file_key`, `file_nonce`).
- **Additional Authenticated Data (AAD):** Canonical binding of `clrd-e2e-v1\0<topic>\0<kid>` (and `external_id` if present). This stops a malicious server from moving ciphertext from one topic to another or replaying it under a different key ID.

### Key setup per surface

- **Android phone (`android/`):**
  - Today: links via QR scan (`server/link.go`, ZXing scanner in `android/app/build.gradle.kts`) and stores its API token in private `SharedPreferences` (`Account.kt`).
  - With E2EE: generates a device `P-256` keypair stored in `AndroidKeyStore` (hardware-backed on modern API 26+ devices) or wraps local topic keys with an `AndroidKeyStore` AES-256-GCM master key.
  - Onboarding: scans a local key QR code (Option 1) or receives wrapped topic keys automatically during the existing QR link flow (Option 2).
- **Desktop app (`desktop/`):**
  - Today: links via link code on the bundled `app/ui/` page (`desktop/core/src/link.rs`), stores its server URL, token, and session in the OS keychain (`Secret Service` on Linux, `Credential Manager` on Windows, `desktop/core/src/keychain.rs`), displays native OS notifications/toasts from `core/`, and opens the server's `/app` in the main window with no Tauri commands exposed to that window (`desktop/app/src/main.rs`).
  - With E2EE: `core/` stores its device private key and/or unwrapped topic keys in the OS keychain to decrypt native OS notifications/toasts locally (configured on the bundled `app/ui/` page). Because the main window loads `{base}/app`, viewing, searching, and sending encrypted cards inside the window follows the web-inbox design (and its server-trust limit), unless decryption stays strictly in `core/` and the `/app` web view never sees keys.
- **Web browser (`web/`):**
  - Today: pairs via QR (`server/pair.go`) or token sign-in.
  - With E2EE: imports keys into WebCrypto (`crypto.subtle`) and stores `CryptoKey` handles in IndexedDB with `extractable: false` (so raw key bytes cannot be exported by casual inspection, though as noted in Section 3, malicious server-served JS can still invoke `decrypt()`). Web Settings must display a plain warning that the browser client trusts the server's code.
- **Agents and scripts (`server/agents.go`, `sdk/`, CLI):**
  - Today: an admin creates a one-use agent invite (`server/agents.go`) or a scoped token (`clrd token create`).
  - Under Option 1: scripts and agents read the topic key from an environment variable or secret manager (such as Vaultwarden) at runtime and encrypt locally via the `clrd` CLI or SDK before calling `POST /api/v1/notifications`.
  - Under Option 2: an invited agent can also generate a `P-256` keypair on claim and publish its public key; an admin device wraps the topic key for that agent, so the agent can both publish and read without manual key copying.

### Key transfer without server visibility

1. **Direct QR / copy-paste (Option 1):** An existing device displays a QR code containing `clrd-key://v1?topic=<t>&kid=<id>&k=<base64url>` (never sent to the server). Good for phones and desktops; works offline.
2. **SAS-verified ECDH during linking and pairing (Option 2):** Phone and desktop linking (`server/link.go`, `linkCheck`) already shows a 4-digit confirmation code derived from the new device's secret, whereas browser pairing (`server/pair.go`) shows only the browser name (`GET /api/v1/pair/{code}` returns `name` and `created_at` with no match number). Extending both handshakes so the new device sends its `P-256` public key and both screens show a 6-digit Short Authentication String (SAS) derived from `SHA-256(approver_pub || new_pub || code)` upgrades `linkCheck` on the link path and adds a new SAS confirmation step on the browser pairing path, letting the approving device verify there is no server MITM before wrapping the topic keys to `new_pub`.

### Lost key

- **Hard truth:** If every device holding a topic's key is lost and no backup exists, the server cannot recover the key. Existing ciphertext on that topic is permanently unreadable.
- **Backup path:** Provide an explicit "Export recovery key" action on Android and desktop that outputs a single 256-bit key (Bech32 or base64url, optionally passphrase-wrapped with PBKDF2-HMAC-SHA256) meant for a password manager.
- **Recovery without backup:** An admin can rotate the topic to a new key epoch (`kid` = `N+1`). Old cards remain undecryptable (and can be cleared/pruned), while new notifications work immediately.

### Removed or revoked device

- Unlinking a device (`DELETE /api/v1/devices/{id}`) revokes its API token immediately, stopping future server delivery.
- **Key rotation on removal:** Revoking a token does not erase a symmetric key already on a lost or compromised device. Under Option 2, when an admin unlinks a device that held keys for one or more `e2e: true` topics, the admin's client generates a fresh topic key (`kid` = `N+1`), wraps it only for the remaining authorized devices, and uploads the new key epoch. Remaining devices automatically fetch epoch `N+1` on their next sync and keep old epoch keys only for reading historical cards. Under Option 1, the admin must rotate the key manually and redistribute it to every remaining device and script.

## 6. Standard primitives, size cost, and how ntfy handles this

### Primitives (no custom crypto, zero new deps where possible)

| Primitive | Choice | Go 1.24 (`server/`, `sdk/go`) | Web (`web/`, `sdk/js`) | Android (`minSdk = 26`) | Desktop (Rust, `desktop/`) | Python (`sdk/python`) |
|---|---|---|---|---|---|---|
| **AEAD** | `AES-256-GCM` (96-bit random nonce, 128-bit tag) | Stdlib `crypto/aes`, `crypto/cipher` (already linked by `server/webpush.go`) | `crypto.subtle` (`AES-GCM`) | `javax.crypto.Cipher` `"AES/GCM/NoPadding"` | OS crypto (`BCrypt` via `windows-sys`, `libcrypto` via `native-tls`) or `aes-gcm` crate | No stdlib AES-GCM; needs optional `clrd[e2e]` extra (`cryptography`) or `clrd` CLI |
| **KDF** | `HKDF-SHA256` (RFC 5869) | Stdlib `crypto/hkdf` (already linked by `server/webpush.go`) | `crypto.subtle` (`HKDF` + `SHA-256`) | ~25 lines over `javax.crypto.Mac` `"HmacSHA256"` | `hkdf` + `sha2` or OS crypto | `cryptography` in optional extra |
| **Key wrapping (Options 2 and 3)** | `ECDH` on `P-256` (`secp256r1`) + `HKDF-SHA256` + `AES-256-GCM` | Stdlib `crypto/ecdh` (already linked by `server/webpush.go`) | `crypto.subtle` (`ECDH`, `P-256`) | `java.security.KeyPairGenerator` / `KeyAgreement` `EC` `secp256r1` + `AndroidKeyStore` | `p256` crate or OS crypto | `cryptography` in optional extra |
| **Passphrase backup (optional)** | `PBKDF2-HMAC-SHA256` (600,000 iterations) | `golang.org/x/crypto/pbkdf2` (already in `go.mod`) or Go 1.24 stdlib `crypto/pbkdf2` | `crypto.subtle` (`PBKDF2`) | `javax.crypto.SecretKeyFactory` `"PBKDF2WithHmacSHA256"` | `pbkdf2` crate or OS crypto | `hashlib.pbkdf2_hmac` (stdlib) |

**Why P-256 instead of X25519?** Android's `minSdk = 26` (Android 8, `android/app/build.gradle.kts`) supports `P-256` natively in JCA and `AndroidKeyStore` with zero extra APK bytes, whereas `X25519` in Android JCA requires API 33 (Android 13). `P-256` is also universally supported in WebCrypto across all browsers and WebView2 and is already linked into the Go server for Web Push (`server/webpush.go`).

### Size cost against `.github/size-budget`

Current budgets in `.github/size-budget`:

- `server`: `16,450,000` bytes
- `apk`: `2,099,000` bytes
- `desktop` (Linux): `4,505,000` bytes (`desktop-deb`: `1,468,000` bytes)
- `desktop-windows`: `3,195,000` bytes (`desktop-windows-setup`: `1,401,000` bytes)

Estimated growth using platform/stdlib primitives:

- **Server binary:** +8 KB to +20 KB (DB columns, topic flag, envelope validation, and in Option 2, device public key and wrapped-key blob routes). Zero new Go dependencies: `crypto/aes`, `crypto/cipher`, `crypto/ecdh`, `crypto/hkdf`, and `crypto/sha256` are already compiled into the binary for Web Push.
- **Android APK:** +10 KB to +25 KB (Kotlin crypto helper over `javax.crypto` + `AndroidKeyStore`, key storage, and key setup UI). Zero new Gradle dependencies; QR scanning is already bundled via `zxing-android-embedded`.
- **Web bundle (embedded in server):** +3 KB to +6 KB uncompressed JS (~1.5 KB to ~2.5 KB gzipped under `-tags packed`).
- **Desktop binaries (Rust):** +15 KB to +40 KB using OS crypto bindings, or +30 KB to +65 KB if adding pure-Rust `aes-gcm` + `p256` crates.
- **Per-notification wire/DB overhead:** ~90 to 130 bytes for the JSON envelope, 12-byte nonce, and 16-byte GCM tag, plus ~33% base64 expansion on the encrypted payload. Typical notifications stay well under `maxBody` (1 MB in `server/server.go`) and `pushMax` (3,993 bytes in `server/webpush.go`).

### How ntfy handles this (`binwiederhier/ntfy#69`)

- Official `ntfy` still does not ship native E2EE; `binwiederhier/ntfy#69` remains an open tracking issue.
- Proposals in `ntfy#69` center on client-side JWE (`dir` / `A256GCM`) with keys derived from a user passphrase and topic URL via `PBKDF2-HMAC-SHA256`, aimed at keeping stateless `curl` and third-party scripts simple against the public `ntfy.sh` service and Firebase/APNs relays.
- **Why clrd should not copy passphrase-only derivation:**
  1. Random 256-bit keys cannot be brute-forced offline if the SQLite database leaks; user-chosen passphrases can.
  2. clrd already has authenticated devices, QR pairing, and an unlink workflow, so rotating a random key epoch when a device is removed is much cleaner than asking a user to invent and re-type a new passphrase everywhere.
  3. Scripts and agents in clrd already carry a random Bearer token in an env var or secret manager; carrying a random 256-bit topic key the same way adds no extra operational pattern.

## 7. Options compared

### Option 1: Pre-shared symmetric topic key (manual / QR distribution)

Each `e2e: true` topic has a random 256-bit key (`kid` + 32 bytes). The server stores only the `e2e` flag and opaque `AES-256-GCM` envelopes. Devices receive keys via local QR scan or paste; scripts and agents hold the key in their environment or Vaultwarden.

- **Pros:** Smallest server change (~8 KB); simplest cryptography (AEAD only, no asymmetric state); works immediately for CLI, SDKs, and scripts; easiest to audit.
- **Cons:** Every new device requires scanning or pasting each topic's key; removing a compromised device requires rotating the key and updating every remaining device and script by hand; any publisher holding the key can also read messages on that topic.

### Option 2: Symmetric topic key + server-assisted per-device P-256 key wrapping

Uses the exact same `AES-256-GCM` notification envelope as Option 1, plus a small server table storing each device's `P-256` public key and per-(topic, epoch, device) wrapped topic keys (`ECDH P-256 + HKDF-SHA256 + AES-256-GCM`). Approving a new device during QR pairing/linking verifies a 6-digit SAS and automatically wraps the user's topic keys for the new device. Unlinking a device triggers an admin device to generate epoch `N+1` and wrap it for the remaining devices only.

- **Pros:** Seamless UX across phone, desktop, web, and invited agents; real key rotation on device removal; zero new crypto dependencies on Go, Web, or Android; scripts can still publish with a single exported topic key.
- **Cons:** Larger implementation (~2x Option 1); requires SAS verification in pairing UI to prevent server MITM during key handoff; publishers with the symmetric key can still read the topic.

### Option 3: Asymmetric publish-only (sealed boxes) + per-device wrapping

Each `e2e: true` topic has a `P-256` keypair. Publishers only receive the topic's public key and seal each message with an ephemeral `P-256` ECDH key + `HKDF-SHA256` + `AES-256-GCM`. Readers receive the topic's private key wrapped per device (as in Option 2).

- **Pros:** Clean separation between publish and read privilege (a compromised script or webhook cannot read past or peer alerts); allows the server to optionally seal incoming webhooks/watches to the topic's public key before writing to SQLite (protecting at-rest DB/backups, though not protecting against an active server during ingestion).
- **Cons:** Every message carries an ephemeral public key (+33 to +65 bytes plus base64) and pays an ECDH operation on publish and read; more complex key management and test surface; still does not stop an active server from reading incoming webhooks in RAM.

## 8. Recommendation and build order

### Recommendation

1. **Decide first whether E2EE is needed at all** given clrd's self-hosted model and the feature tradeoffs in Section 4.
2. **If yes, build Option 1 first and layer Option 2 on top.** Because Option 2 reuses Option 1's exact `AES-256-GCM` notification envelope, nothing is thrown away: Option 1 proves the wire format, attachment encryption, and client UX with minimal risk, and Option 2 adds automatic device onboarding and rotation on unlink. Defer Option 3 (publish-only sealing) unless write-only publishers become a concrete requirement; it can be added later as envelope `"v": 2`.

### Phased build order

| Phase | Scope | Size | Estimated budget impact |
|---|---|---|---|
| **Phase 0: Contract and test vectors** | Add E2EE envelope spec to `docs/SPEC.md` and shared cross-language test vectors in `server/testdata/e2e.json` (same pattern as `colorrules.json`). | **S** | 0 bytes (test data only) |
| **Phase 1: Server flag, envelope, attachments, CLI/Go SDK** | Add `e2e` flag on `topics` (`PUT /api/v1/topics/{topic}`), reject plaintext publishes on `e2e` topics, skip format check/Atom/Discord/GitHub hooks/watches/check-ins, support opaque encrypted attachments, and add encrypt/decrypt to `clrd` CLI and `sdk/go`. | **M** | Server +8 to +12 KB |
| **Phase 2: Android and Desktop core (Option 1)** | Add `AES-256-GCM` + `HKDF-SHA256` crypto helpers, `AndroidKeyStore` / OS keychain key storage, local QR key import/export on Android and key import on desktop's bundled `app/ui/` page, full Android decrypted card rendering, local search, encrypted attachment viewer, and encrypted Send dialog, plus desktop `core/` decryption for native OS notifications/toasts. | **M** | APK +12 to +18 KB; Desktop +20 to +40 KB |
| **Phase 3: Web inbox and desktop window (Option 1)** | Add `crypto.subtle` decryption + IndexedDB non-extractable key storage in `web/static/inbox.js` (also used by desktop's `/app` window if keys are enabled there), plain trust warning banner ("web client is served by the server"), disable server link previews/favicons on `e2e` topics, generic Web Push placeholder in `web/static/sw.js`, and client-side search filter over loaded cards. | **M** | Server +3 to +5 KB (gzipped web assets) |
| **Phase 4: Per-device P-256 wrapping and rotation (Option 2)** | Device public key registration, SAS-verified key handoff upgrading `linkCheck` in `server/link.go` and adding SAS confirmation to `server/pair.go`, wrapped-key endpoints, automatic epoch `N+1` rotation on device unlink, and agent invite key wrapping. | **L** | Server +8 to +12 KB; APK +8 to +12 KB; Desktop +15 to +25 KB |
| **Phase 5: Recovery backup and JS/Python SDKs** | Export/import recovery key flow (Bech32/base64url, optional PBKDF2 passphrase wrap), `sdk/js` WebCrypto helper, and optional `clrd[e2e]` extra for `sdk/python`. | **S** | Minimal (SDKs and small UI) |
