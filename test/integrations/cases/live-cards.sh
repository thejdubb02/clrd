# shellcheck shell=bash
# Run both opening examples straight from the live cards guide.
curl_results=$(sh -e -c "$(snippet live-cards.md 'publish_card()')")
mcp_results=$(sh -e -c "$(snippet live-cards.md 'mcp_send()')")

for result in "$curl_results" "$(jq -c '
  if .result.isError or .error then error(tostring)
  else .result.content[0].text | fromjson
  end' <<<"$mcp_results")"; do
  jq -e -s 'length == 3 and
    (.[0].state == "active" and .[0].stale_after == "10m" and (.[0].checked_at | type) == "string") and
    (.[1].id == .[0].id and .[1].seq > .[0].seq and .[1].state == "active" and .[1].stale_after == "10m") and
    (.[2].id == .[0].id and .[2].state == "resolved" and (.[2].recovered_at | type) == "string")' <<<"$result" >/dev/null
done
ok "curl and MCP open, refresh and resolve the same card"
for topic in infra infra-mcp; do
  check "$(api "/api/v1/notifications?topic=$topic")"     '.notifications | length == 1 and .[0].state == "resolved"' "recovered card remains in $topic"
done
