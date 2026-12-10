- Fixed notification links, event polling during writes, ntfy delay validation,
  imported-token sign-in, IPv6 local commands, and MCP reply wait limits.
  Improved SDK error and timeout handling. Saved settings and sender drafts
  survive live updates, push setup can be retried, and overlapping clears
  and subscription saves no longer interrupt one another. Successful webhook
  deliveries are recorded during shutdown. A refused webhook keeps what was
  typed (except the secret), and the form shows only the fields its kind
  uses. F-Droid version names follow the latest release tag.
