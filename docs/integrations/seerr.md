# Seerr (Jellyseerr and Overseerr)

`?template=seerr` turns Jellyseerr and Overseerr request webhooks into clrd
cards with a poster image, a link to TMDB, and **Approve** / **Deny** buttons on
pending approval requests. Pair it with one outgoing webhook so tapping Approve
or Deny on your phone or in the web inbox calls Seerr's API directly from the
clrd server, keeping your Seerr API key off every client device.

## 1. Send requests from Seerr to clrd

In Jellyseerr or Overseerr:

1. Open **Settings**, **Notifications**, **Webhook**, and enable it.
2. **Webhook URL**: `https://clrd.example.com/media?template=seerr&auth=<base64 of "Bearer clrd_...">`
   (or put Basic auth in the URL: `https://clrd:clrd_...@clrd.example.com/media?template=seerr`).
   Use a token scoped to `publish` on `media`.
3. Leave the default JSON payload as it is.
4. Tick the events you want (including **Request Pending Approval** and
   **Request Available**), then save.

| clrd | Seerr |
|---|---|
| `title` | `event` and `subject`, e.g. `Request Pending Approval: Dune: Part Two (2024)` |
| `message` | `Requested by <username>: <message>` |
| `click` | `url` if present, else the TMDB movie or TV link from `media.tmdbId` |
| `image` | `image` (poster URL) |
| `external_id` | `request.request_id` |
| `actions` | **Approve** (`approve`) and **Deny** (`decline`) on `MEDIA_PENDING` / `Request Pending Approval` only |

## 2. Call Seerr back when you tap Approve or Deny

Add one outgoing webhook on the `media` topic with your Seerr base URL and API
key (found in Seerr under **Settings**, **General**). Because the header is
stored server-side, clrd never returns it from `GET` or sends it to subscribers.

With the REST API (admin token):

```sh
curl -X PUT https://clrd.example.com/api/v1/topics/media/hooks/seerr \
  -H "Authorization: Bearer clrd_..." -H "Content-Type: application/json" \
  -d '{
    "url": "https://seerr.example.com/api/v1/request/{{get . \"notification.external_id\"}}/{{if eq (get . \"notification.reply\") \"approve\"}}approve{{else}}decline{{end}}",
    "method": "POST",
    "events": ["action"],
    "headers": {"X-Api-Key": "YOUR_SEERR_API_KEY"}
  }'
```

Or with the MCP `set_hook` tool:

```json
{
  "topic": "media",
  "name": "seerr",
  "url": "https://seerr.example.com/api/v1/request/{{get . \"notification.external_id\"}}/{{if eq (get . \"notification.reply\") \"approve\"}}approve{{else}}decline{{end}}",
  "method": "POST",
  "events": ["action"],
  "headers": {"X-Api-Key": "YOUR_SEERR_API_KEY"}
}
```

If Seerr runs on a private network or a port other than 80 and 443 (such as
port 5055), allow that network and port once with
[`PUT /api/v1/hooks/allow`](webhooks-out.md#receivers-on-your-lan).

## What happens when you tap

1. Tapping **Approve** or **Deny** on Android, the web inbox, or a watch
   records your answer and queues the `action` webhook.
2. clrd renders the URL (`.../api/v1/request/42/approve` or `/decline`) and
   sends `POST` with your `X-Api-Key` header.
3. On a 2xx reply from Seerr, clrd marks the card `seerr actioned: approve` (or
   `decline`). On an error, clrd marks the card `seerr failed: ...` so you see
   immediately that it did not go through, and retries in the background.
