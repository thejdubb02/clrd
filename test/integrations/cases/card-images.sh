# Replay both code blocks from the guide against a local image origin.
CLRD_IMAGE_URL=$CLRD/assets/icon-512.png
export CLRD_IMAGE_URL
native=$(snippet ../card-images.md '"$CLRD/api/v1/notifications"' | bash -e)
rpc=$(snippet ../card-images.md '"$CLRD/mcp"' | bash -e)
check "$rpc" '.result.isError != true and (.result.content | length == 1)' 'MCP send succeeded'
mcp=$(jq -cer '.result.content[0].text | fromjson' <<<"$rpc")

for card in "$native" "$mcp"; do
  check "$card" '.title == "Download finished" and .message == "Ready to watch" and
    .attachment.type == "image/png" and (.attachment.url | startswith("/api/v1/files/"))' 'picture stored with notification'
  file=$(jq -er '.attachment.url' <<<"$card")
  id=$(jq -er '.id' <<<"$card")
  api "$file" -D "$WORK/image.headers" -o "$WORK/image.png"
  grep -qi '^content-type: image/png' "$WORK/image.headers" || fail 'download was not image/png'
  grep -qi '^content-disposition: inline' "$WORK/image.headers" || fail 'download was not inline'
  api "/app/n/$id" >"$WORK/card.html"
  grep -Fq "src=\"$file\"" "$WORK/card.html" || fail 'web card did not use the local picture'
  grep -Fq "src=\"$CLRD_IMAGE_URL\"" "$WORK/card.html" && fail 'web card loaded the origin URL'
done
api /llms.txt | grep -Fq '`image`' || fail 'llms.txt did not list image'
ok 'docs curl and MCP examples attach a picture displayed by the web inbox'
