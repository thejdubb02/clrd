- Access tokens can expire: `clrd token create --expires 30d`, `expires` on
  the API and the MCP `create_token` tool. At that moment the token stops
  working everywhere and its open streams close.
