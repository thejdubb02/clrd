# Card images

Set `CLRD` to your server URL, without a trailing slash. Set `CLRD_TOKEN`
to a token with publish access to `media`. Both examples use curl and jq.
Set `CLRD_IMAGE_URL` to use your own image.

```sh
curl -fsS "$CLRD/api/v1/notifications" \
  -H "Authorization: Bearer $CLRD_TOKEN" \
  -H 'Content-Type: application/json' \
  --data "$(jq -nc --arg url "${CLRD_IMAGE_URL:-https://raw.githubusercontent.com/thejdubb02/clrd/main/assets/og.png}" \
    '{topic:"media",title:"Download finished",message:"Ready to watch",image:$url}')"
```

Call `send` from an MCP client connected to `$CLRD/mcp`, or send the MCP
request directly:

```sh
curl -fsS "$CLRD/mcp" \
  -H "Authorization: Bearer $CLRD_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  --data "$(jq -nc --arg url "${CLRD_IMAGE_URL:-https://raw.githubusercontent.com/thejdubb02/clrd/main/assets/og.png}" \
    '{jsonrpc:"2.0",id:1,method:"tools/call",params:{name:"send",arguments:{topic:"media",title:"Download finished",message:"Ready to watch",image:$url}}}')"
```

## Field reference

| Where | Field | Type | Default | Limits |
|---|---|---|---|---|
| Native publish, MCP `send` | `image` | string | empty (no picture) | Absolute HTTP(S) URL, up to 2048 bytes, with no embedded username or password. |
| Webhook template, MCP `set_template` | `image` | Go template string | empty (no picture), or the built-in mapping | Template and output each up to 16 KiB. Output must be empty or meet the URL rules above, for example `{{get . "poster"}}`. |
| ntfy publish | `Attach` header or `attach` JSON field | string | empty (no attachment) | Same URL rules for an inline picture. `X-Attach` and `?attach=` also work. URLs that cannot become pictures stay ordinary attachment links. |
| Pushover publish | `attachment` | multipart file | omitted | Upload the image bytes. clrd applies its attachment caps. |
| Pushover publish | `attachment_base64`, `attachment_type` | strings | empty | Base64 image bytes and their MIME type (for example `image/png`). clrd applies its attachment caps. |
| Server environment | `CLRD_IMAGE_ALLOW` | comma-separated IP:port pairs | empty (public addresses, ports 80 and 443) | Exact destination IP and port, such as `192.168.1.10:8096` or `[fd00::10]:8096`. Set only on the server and restart to apply. |

The server accepts PNG, JPEG and GIF from image URLs. It uses the first frame
of a GIF. Keep downloads at or below 5 MiB and 8,388,608 pixels, with each side at most 8192 pixels. The server
keeps the aspect ratio and fits the picture within 1024 × 1024 pixels without
enlarging it. Both the download and the stored image must also fit the
[server's attachment size limit](self-host.md). File uploads can still
include WebP.

The fetch has a 5 second timeout. clrd handles two image fetches at a time
and sends text alone if both slots are busy. Every redirect destination must
also meet the network rules. Each publisher can request URLs on the listed
destinations. The image host sees the server's connection. Readers load
the stored picture from clrd with their usual credentials. Download, decode
and storage failures leave the text notification intact. For a 400 about the
URL, supply a full `https://` or `http://` URL or omit `image`.

A successful send has `attachment.url` starting with `/api/v1/files/` and
`attachment.type` set to the stored image's MIME type. Each card can carry
one attachment. A multipart upload takes precedence. If you supply a native
`attachment.url` too, the image replaces that link only on success. An
ordinary native attachment link by itself does not trigger a fetch. Live
publishes and resolve requests skip the image fetch. The picture follows
attachment retention and is removed when the notification is pruned or its
attachment is replaced.

[Sonarr and Radarr](integrations/arr.md) use poster URLs in their cover lists.
[Jellyfin](integrations/jellyfin.md) sends a `poster` URL in its Generic
webhook body.
