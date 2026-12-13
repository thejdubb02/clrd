# Run the published curl and MCP examples against a deterministic JSON source.
mkdir "$WORK/source"
printf '{"data":{"amount":"99900"}}\n' >"$WORK/source/price"
printf '{"ok":true}\n' >"$WORK/source/healthz"
spawn python3 -m http.server -b 127.0.0.1 -d "$WORK/source" "$WATCH_SOURCE_PORT" >"$WORK/source.log" 2>&1
export CLRD_URL=$CLRD
export WATCH_PRICE_URL=http://127.0.0.1:$WATCH_SOURCE_PORT/price
export WATCH_HEALTH_URL=http://127.0.0.1:$WATCH_SOURCE_PORT/healthz
wait_http "$WATCH_HEALTH_URL"

api_example=$(doc_block "$ROOT/docs/watches.md" '/api/v1/watches')
mcp_example=$(doc_block "$ROOT/docs/watches.md" '"method": "tools/call"')
price=$(sh -ec "$api_example")
health_result=$(sh -ec "$mcp_example")
check "$price" '.topic == "market" and .threshold == 100000 and .field_path == "data.amount" and .interval == "1m"' "curl watch example"
health=$(jq -e '.result | select(.isError != true) | .content[0].text | fromjson' <<<"$health_result")
check "$health" '.topic == "infra" and .rule == "status_not_200" and .end == "never"' "MCP watch example"
watch_id=$(jq -er .id <<<"$price")
health_id=$(jq -er .id <<<"$health")

for _ in $(seq 75); do
  # next_at advancing marks a committed first sample.
  next=$(api /api/v1/watches | jq -er --arg id "$watch_id" '.watches[] | select(.id == $id) | .next_at')
  [ "$next" = "$(jq -r .next_at <<<"$price")" ] || break
  sleep 1
done
[ "$next" != "$(jq -r .next_at <<<"$price")" ] || fail "first price check never ran"
check "$(api '/api/v1/notifications?topic=market')" '.notifications | length == 0' "first price only sets a baseline"

printf '{"data":{"amount":"101000"}}\n' >"$WORK/new-price"
mv "$WORK/new-price" "$WORK/source/price"
card=
for _ in $(seq 80); do
  card=$(api '/api/v1/notifications?topic=market' | jq -c '.notifications[0] // empty')
  [ -z "$card" ] || break
  sleep 1
done
[ -n "$card" ] || fail "price crossing never fired"
check "$card" '.title == "BTC crossed USD 100000" and .message == "BTC is USD 101000." and .checked_at != null' "price crossed"

api "/api/v1/watches/$watch_id" -X DELETE
api "/api/v1/watches/$health_id" -X DELETE
check "$(api /api/v1/watches)" '.watches == []' "both watches deleted"
check "$(api '/api/v1/notifications?topic=market')" '.notifications | length == 1' "deleting a watch keeps its card"
ok "documented curl and MCP calls"
