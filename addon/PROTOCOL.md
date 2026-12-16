# lazythunder add-on protocol

Thunderbird runs the add-on in `addon/`. At startup it calls
`browser.runtime.connectNative("lazythunder")`, which makes Thunderbird spawn
`lazythunder hub` with stdio as a native-messaging pipe (4-byte little-endian
length + UTF-8 JSON, both ways). On disconnect the add-on reconnects every 5 s.

The hub serves `$XDG_RUNTIME_DIR/lazythunder/hub.sock` (fallback
`/tmp/lazythunder-$UID/hub.sock`) to lazythunder clients (TUI, daemon). On the
socket: newline-delimited JSON, same message shapes. The hub rewrites request
ids so many clients can share the one pipe, and copies every event to every
client.

## Messages

Request (client → add-on):  `{"id": 7, "op": "search", "params": {...}}`
Response (add-on → client): `{"id": 7, "ok": true, "data": ...}`
                            `{"id": 7, "ok": false, "error": "text", "code": "NOT_FOUND"}`
Event (add-on → clients):   `{"event": "newMail", "data": {...}}` (no id)

The hub answers `{"ok":false,"code":"EXTENSION_DISCONNECTED"}` when no add-on is
connected. Host → add-on messages are capped by
`webextensions.native-messaging.max-input-message-bytes` (install raises it to 64 MiB).

## Shapes

`Message`, `Folder`, `Account`, `Attachment`, `FullMessage`, `Page` are the
JSON shapes of the same-named types in `internal/tb/tb.go`. Dates are ISO 8601
strings. Folder ids are `accountId + ":/" + path` (e.g. `account1://INBOX`).
Message ids are Thunderbird MailExtension message ids (ints).

## Ops

| op | params | data |
|---|---|---|
| `health` | – | `{"version": "..."}` |
| `accounts` | – | `[Account]` with identities (`id`, `email`, `name`, `signature`, `signatureIsHTML`) |
| `folders` | – | `[Folder]`, every folder of every account, with unread/total counts and depth |
| `search` | `from`, `subject`, `folder` (id), `since`, `until` (RFC 3339), `unread`, `includeJunk`, `limit` | `Page`. Header filters only (no full text). `from` matches part of the sender: a name or whole address goes to Thunderbird, a domain or other address fragment (`stripe.com`) is matched here. Junk excluded unless `includeJunk`. `hasMore` when more than `limit` matched |
| `byMessageId` | `lookups: [{id: headerMessageId, folders?: [folder id]}]` | `[Message]`, every copy found; `folders` limits the search to those folders |
| `read` | `id` | `FullMessage` (`parts.text`, `parts.html`, `parts.attachments`). Attachments include every non-text part, inline ones too, and any part named by `filename=`/`name=` (RFC 2231 too) |
| `headers` | `id` | `{"raw": "<header block, CRLF or LF>"}` |
| `thread` | `id` | `{"thread": [Message]}` oldest first |
| `attachments` | `id` | `[Attachment]`: the same list as `read`, each with `contentId` (empty when none) |
| `download` | `id`, `part` | `{"data": "<base64>"}` |
| `mark` | `ids`, `flag`: read/unread/flagged/unflagged/junk/not-junk | – |
| `markFolderRead` | `folder` | `{"marked": n}`, all unread in the folder |
| `move` | `ids`, `folder` | – |
| `archive` | `ids` | – |
| `delete` | `ids` (to trash) | – |
| `submit` | `kind`: new/reply/replyAll/forward, `replyTo` (id), `from` (identity email; replies and forwards default to the identity in the message's account it was addressed to, else that account's default), `to`, `cc`, `bcc` (comma-separated address lists; on replies a given `to` replaces Thunderbird's To and Cc with `to`/`cc`), `subject`, `body` (plain text: the whole text, signature included; on an HTML reply blank lines split paragraphs and other line breaks stay; Thunderbird's identity signature is left out, a reply adds only the quote below it), `attachments` (optional `[{"upload", "name", "type"}]`: files staged by `upload`, taken by this submit), `send` (bool; false saves a draft) | – |
| `upload` | `id` (any string naming the file), `data` (base64 of the next chunk; each request stays under native messaging's 1 MB) | –; chunks are appended in order until a `submit` takes them |

## Account management

These ops use a privileged Experiment API (`addon/experiments/accountsAdmin/`), which
reuses Thunderbird's own account-setup modules (`resource:///modules/accountcreation/*`)
and `MailServices.accounts`. Identity ops use the standard `identities`/`accounts` APIs.

Shapes:
- `Server`: `{"type": "imap"|"pop3"|"smtp", "hostname", "port": int, "socketType": "plain"|"starttls-optional"|"starttls"|"tls", "auth": "default"|"none"|"old"|"password-cleartext"|"password-encrypted"|"gssapi"|"ntlm"|"external"|"secure"|"any"|"oauth2", "username"}`
- `IdentityFull`: `{"id", "accountId", "email", "name", "replyTo", "organization", "signature", "signatureIsHTML": bool, "default": bool}`
- `AccountDetails`: `{"id", "name", "type", "incoming": Server, "outgoing": Server|null, "identities": [IdentityFull]}` (outgoing is the default identity's SMTP server)

| op | params | data |
|---|---|---|
| `accountDetails` | – | `[AccountDetails]`, every mail account (not Local Folders) |
| `findConfig` | `email` | `{"incoming": Server, "outgoing": Server, "source": "isp"\|"autoconfig"\|"exchange"\|"guess"}`; `NOT_FOUND` when nothing was found. Can take up to 45 s |
| `createAccount` | `name` (real name), `email`, `password` (empty for oauth2), `incoming`: Server, `outgoing`: Server | `AccountDetails`. Verifies the login first (`LOGIN_FAILED` with Thunderbird's message on failure, `ALREADY_EXISTS` if the incoming server exists). With `auth: oauth2` and no Thunderbird window open, fails at once with `NEEDS_WINDOW` (the sign-in page needs one); the client opens the window and retries. May take minutes while the user signs in |
| `deleteAccount` | `id`, `removeFiles` (bool: also delete its local mail store) | – |
| `updateServer` | `account` (id), `incoming`: partial Server, `outgoing`: partial Server, `password` (optional; stored in Thunderbird's password manager for the incoming and, if it uses a password, the outgoing server) | `AccountDetails` |
| `createIdentity` | `account`, `email`, `name`, `replyTo`, `organization`, `signature`, `signatureIsHTML` | `IdentityFull` |
| `updateIdentity` | `id`, any of the IdentityFull fields above | `IdentityFull` |
| `deleteIdentity` | `id` (not the account's last identity) | – |
| `setDefaultIdentity` | `account`, `identity` | – |

## Events

| event | data |
|---|---|
| `newMail` | `{"folder": "<folder id>", "messages": [Message]}` |
| `changed` | `{"folder": "<folder id or empty>"}`: flags, moves, deletes, folder counts |
| `accountsChanged` | `{}`: an account or identity was created, deleted or updated |
