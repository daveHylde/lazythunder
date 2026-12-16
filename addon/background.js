/**
 * lazythunder add-on: serves lazythunder over native messaging (see PROTOCOL.md).
 *
 * Message formatting, MIME part extraction, paged collection, thread reconstruction
 * and the compose flow are adapted from thunderbird-cli's add-on
 * (https://github.com/vitalio-sh/thunderbird-cli, MIT, (c) Vitalii Ionov).
 */

const HOST = "lazythunder";
const RECONNECT_MS = 5000;
const CHANGED_DEBOUNCE_MS = 1000;
const IPC_CONCURRENCY = 8; // per-message messenger.* calls in flight across all requests
const BASE64_CHUNK = 0x8000;
const DEFAULT_LIMIT = 25;

const uploads = new Map(); // upload id → byte chunks staged by upload until a submit takes them
const api = typeof messenger !== "undefined" ? messenger : (typeof browser !== "undefined" ? browser : null);

// ─── Native messaging ───────────────────────────────────────────────

let port = null;

function connect() {
  const p = api.runtime.connectNative(HOST);
  port = p;
  p.onMessage.addListener(async (req) => {
    const res = await handle(req);
    if (port === p && res) p.postMessage(res);
  });
  p.onDisconnect.addListener(() => {
    console.log("[lazythunder] disconnected:", p.error?.message || "host exited");
    if (port === p) port = null;
    setTimeout(connect, RECONNECT_MS);
  });
}

function emit(event, data) {
  if (port) port.postMessage({ event, data });
}

/** One request → one response envelope ({id, ok, data} or {id, ok:false, error, code}). */
async function handle(req) {
  if (!req || typeof req !== "object" || req.id === undefined) return null;
  try {
    const fn = OPS[req.op];
    if (!Object.hasOwn(OPS, req.op)) throw codeErr("UNKNOWN_OP", `unknown op: ${req.op}`);
    const params = req.params ?? {};
    if (typeof params !== "object" || Array.isArray(params)) throw invalid("params must be an object");
    const data = await fn(params);
    return { id: req.id, ok: true, data: data ?? null };
  } catch (e) {
    const error = e?.message || String(e);
    const code = e?.code || (/not found|invalid message id|no message/i.test(error) ? "NOT_FOUND" : "THUNDERBIRD_ERROR");
    return { id: req.id, ok: false, error, code };
  }
}

// ─── Ops ────────────────────────────────────────────────────────────

const OPS = {
  async health() {
    return { version: api.runtime.getManifest().version };
  },

  async accounts() {
    return (await api.accounts.list(false)).map((a) => ({
      id: a.id, name: a.name, type: a.type,
      identities: (a.identities || []).map((i) => ({
        id: i.id, email: i.email, name: i.name, signature: i.signature ?? "", signatureIsHTML: i.signatureIsPlainText === false,
      })),
    }));
  },

  async folders() {
    const flat = [];
    const walk = (f, depth) => {
      flat.push({ f, depth });
      for (const sub of f.subFolders || []) walk(sub, depth + 1);
    };
    for (const a of await api.accounts.list(true)) if (a.rootFolder) walk(a.rootFolder, 0);
    return mapLimited(flat, async ({ f, depth }) => {
      // Account roots are containers; Thunderbird rejects count requests for them.
      const info = f.isRoot || f.path === "/" ? {} : await api.folders.getFolderInfo(folderId(f));
      return {
        id: folderId(f), accountId: f.accountId, name: f.name, path: f.path,
        type: f.type || f.specialUse?.[0] || "",
        unreadMessageCount: info.unreadMessageCount || 0,
        totalMessageCount: info.totalMessageCount || 0,
        depth,
      };
    });
  },

  async search(p) {
    const limit = p.limit ?? DEFAULT_LIMIT;
    if (!Number.isSafeInteger(limit) || limit < 0) throw invalid("limit must be a nonnegative integer");
    const q = { messagesPerPage: Math.min(Math.max(limit + 1, 1), 1000) };
    let keep;
    if (p.from) {
      const from = str(p.from, "from");
      if (thunderbirdAuthor(from)) q.author = from;
      else {
        const needle = from.toLowerCase();
        keep = (m) => (m.author || "").toLowerCase().includes(needle);
        q.messagesPerPage = 1000;
      }
    }
    if (p.subject) q.subject = str(p.subject, "subject");
    if (p.folder) q.folderId = str(p.folder, "folder");
    if (p.since) q.fromDate = date(p.since, "since");
    if (p.until) q.toDate = date(p.until, "until");
    if (p.unread) q.unread = true;
    if (!p.includeJunk) q.junk = false;
    const { messages, hasMore } = await collect(api.messages.query(q), limit, keep && { keep, maxScanned: MAX_FILTER_SCAN });
    return { messages, total: messages.length, hasMore };
  },

  // Each lookup may name candidate folders: a query scoped to one folder costs
  // a scan of that folder (~40 ms for 28k messages), an unscoped one scans all.
  async byMessageId(p) {
    if (!Array.isArray(p.lookups)) throw invalid("lookups must be an array");
    const queries = p.lookups.flatMap((l) => {
      const q = { headerMessageId: stripAngle(str(l?.id, "lookups.id")) };
      const folders = Array.isArray(l.folders) && l.folders.length ? l.folders : [null];
      return folders.map((f) => (f ? { ...q, folderId: str(f, "lookups.folders") } : q));
    });
    const pages = await mapLimited(queries, async (q) => (await collect(api.messages.query(q), Infinity)).messages);
    return pages.flat();
  },

  async read(p) {
    const id = msgId(p.id);
    const [msg, full] = await Promise.all([api.messages.get(id), api.messages.getFull(id)]);
    if (!msg) throw codeErr("NOT_FOUND", `Message not found: ${id}`);
    return { ...formatMessage(msg), parts: extractParts(full) };
  },

  async headers(p) {
    return { raw: await rawHeaders(await api.messages.getRaw(msgId(p.id))) };
  },

  async thread(p) {
    const id = msgId(p.id);
    const msg = await api.messages.get(id);
    if (!msg) throw codeErr("NOT_FOUND", `Message not found: ${id}`);
    // getFull() does not reliably expose RFC 2822 headers; parse them from the raw source.
    let ids = new Set();
    try {
      ids = buildThreadIds(await rawHeaders(await api.messages.getRaw(id)));
    } catch { /* fall back to the header id and subject */ }
    if (msg.headerMessageId) ids.add(stripAngle(msg.headerMessageId));

    const seen = new Set();
    const thread = [];
    const add = (m) => { if (!seen.has(m.id)) { seen.add(m.id); thread.push(m); } };
    // Upstream: every message named in References / In-Reply-To.
    const pages = await mapLimited([...ids], async (hdr) =>
      (await collect(api.messages.query({ headerMessageId: hdr }), Infinity)).messages);
    pages.flat().forEach(add);
    // Downstream: replies that don't reference this one yet but share its normalized subject.
    // The subject query is a substring match, so keep exact matches only; junk excluded.
    const norm = normalizeSubject(msg.subject || "").toLowerCase();
    if (norm) {
      const r = await collect(api.messages.query({ subject: normalizeSubject(msg.subject), junk: false }), Infinity);
      for (const m of r.messages) if (normalizeSubject(m.subject || "").toLowerCase() === norm) add(m);
    }
    thread.sort((a, b) => new Date(a.date) - new Date(b.date));
    return { thread };
  },

  // The part walk read uses, so search's hasAttachments agrees with read's list.
  async attachments(p) {
    return extractParts(await api.messages.getFull(msgId(p.id))).attachments;
  },

  async download(p) {
    const file = await api.messages.getAttachmentFile(msgId(p.id), str(p.part, "part"));
    return { data: bytesToBase64(new Uint8Array(await file.arrayBuffer())) };
  },

  async mark(p) {
    const props = FLAGS[p.flag];
    if (!props) throw invalid(`flag must be one of ${Object.keys(FLAGS).join(", ")}`);
    await mapLimited(msgIds(p.ids), (id) => api.messages.update(id, props));
  },

  async markFolderRead(p) {
    const folder = str(p.folder, "folder");
    const info = await api.folders.getFolderInfo(folder);
    await api.folders.markAsRead(folder);
    return { marked: info.unreadMessageCount || 0 };
  },

  async move(p) {
    await api.messages.move(msgIds(p.ids), str(p.folder, "folder"));
  },

  async archive(p) {
    await api.messages.archive(msgIds(p.ids));
  },

  async delete(p) {
    await api.messages.delete(msgIds(p.ids), false);
  },

  async upload(p) {
    const id = str(p.id, "id");
    const parts = uploads.get(id) ?? [];
    parts.push(Uint8Array.from(atob(str(p.data, "data")), (c) => c.charCodeAt(0)));
    uploads.set(id, parts);
  },

  async submit(p) {
    const body = p.body ?? "";
    if (typeof body !== "string") throw invalid("body must be a string");
    const files = takeUploads(p.attachments);
    const identityId = p.from ? await resolveIdentity(str(p.from, "from"))
      : p.kind === "new" ? undefined : await receivingIdentity(msgId(p.replyTo)).catch(() => undefined); // Thunderbird picks
    const list = (v, name) => (v ? [str(v, name)] : undefined); // Thunderbird parses "a, b <c>" lists
    let tab;
    switch (p.kind) {
      case "new":
        tab = await api.compose.beginNew(null, prune({
          to: list(p.to, "to"), cc: list(p.cc, "cc"), bcc: list(p.bcc, "bcc"), subject: p.subject ?? "",
          isPlainText: true, plainTextBody: body, identityId,
        }));
        break;
      case "reply":
      case "replyAll": {
        const id = msgId(p.replyTo);
        // Open the native reply so Thunderbird builds the quotation, then prepend our text;
        // a body passed to beginReply would replace the quote.
        tab = await api.compose.beginReply(id, p.kind === "replyAll" ? "replyToAll" : "replyToSender", prune({ identityId }));
        // A given To replaces Thunderbird's recipients, Cc too (an empty one clears it).
        const recipients = prune({
          to: list(p.to, "to"), cc: p.to ? list(p.cc, "cc") ?? [] : undefined, bcc: list(p.bcc, "bcc"),
        });
        try {
          if (Object.keys(recipients).length) await api.compose.setComposeDetails(tab.id, recipients);
          await api.tabs.executeScript(tab.id, { code: DROP_SIGNATURE });
          await prependReply(tab.id, body);
        } catch (e) {
          await closeTab(tab.id);
          throw e;
        }
        break;
      }
      case "forward":
        tab = await api.compose.beginForward(msgId(p.replyTo), "forwardAsAttachment", prune({
          to: list(p.to, "to"), cc: list(p.cc, "cc"), bcc: list(p.bcc, "bcc"), isPlainText: true, plainTextBody: body, identityId,
        }));
        break;
      default:
        throw invalid("kind must be new, reply, replyAll or forward");
    }
    try {
      for (const file of files) await api.compose.addAttachment(tab.id, { file });
      if (p.send === true) await api.compose.sendMessage(tab.id, { mode: "sendNow" });
      else await api.compose.saveMessage(tab.id, { mode: "draft" });
    } finally {
      await closeTab(tab.id); // headless: nobody can close a leftover compose window
    }
  },

  // ─── Account management (experiments/accountsAdmin) ───

  async accountDetails() {
    return (await admin().details()).map(fromBackendAccount);
  },

  async findConfig(p) {
    return fromBackendConfig(await adminCall(() => admin().findConfig(str(p.email, "email"))));
  },

  async createAccount(p) {
    const params = {
      name: str(p.name, "name"), email: str(p.email, "email"), password: p.password ?? "",
      incoming: toBackendServer(p.incoming, "incoming", true), outgoing: toBackendServer(p.outgoing, "outgoing", true),
    };
    if (typeof params.password !== "string") throw invalid("password must be a string");
    return fromBackendAccount(await adminCall(() => admin().createAccount(params)));
  },

  async deleteAccount(p) {
    await adminCall(() => admin().deleteAccount(str(p.id, "id"), !!p.removeFiles));
  },

  async updateServer(p) {
    const params = { account: str(p.account, "account") };
    if (p.incoming) params.incoming = toBackendServer(p.incoming, "incoming", false);
    if (p.outgoing) params.outgoing = toBackendServer(p.outgoing, "outgoing", false);
    if (p.password !== undefined) {
      if (typeof p.password !== "string") throw invalid("password must be a string");
      params.password = p.password;
    }
    return fromBackendAccount(await adminCall(() => admin().updateServer(params)));
  },

  async createIdentity(p) {
    return adminCall(() => admin().createIdentity({ ...identityFields(p), account: str(p.account, "account"), email: str(p.email, "email") }));
  },

  async updateIdentity(p) {
    return adminCall(() => admin().updateIdentity({ ...identityFields(p), id: str(p.id, "id") }));
  },

  async deleteIdentity(p) {
    await adminCall(() => admin().deleteIdentity(str(p.id, "id")));
  },

  async setDefaultIdentity(p) {
    await adminCall(() => admin().setDefaultIdentity(str(p.account, "account"), str(p.identity, "identity")));
  },
};

const FLAGS = {
  read: { read: true }, unread: { read: false },
  flagged: { flagged: true }, unflagged: { flagged: false },
  junk: { junk: true }, "not-junk": { junk: false },
};

// ─── Events ─────────────────────────────────────────────────────────

const changedTimers = new Map(); // folder id → { pending }

/** Emit `changed` for a folder now, then at most once more per CHANGED_DEBOUNCE_MS window. */
function changed(folder) {
  const key = folder || "";
  const t = changedTimers.get(key);
  if (t) { t.pending = true; return; }
  emit("changed", { folder: key });
  const state = { pending: false };
  changedTimers.set(key, state);
  const tick = () => {
    if (!state.pending) { changedTimers.delete(key); return; }
    state.pending = false;
    emit("changed", { folder: key });
    setTimeout(tick, CHANGED_DEBOUNCE_MS);
  };
  setTimeout(tick, CHANGED_DEBOUNCE_MS);
}

function changedFor(list) {
  const folders = new Set((list?.messages || []).map((m) => (m.folder ? folderId(m.folder) : "")));
  if (folders.size === 0) folders.add("");
  folders.forEach(changed);
}

function listen() {
  api.messages.onNewMailReceived.addListener(async (folder, list) => {
    try {
      const { messages } = await collect(Promise.resolve(list), Infinity);
      emit("newMail", { folder: folderId(folder), messages });
    } catch (e) {
      console.error("[lazythunder] newMail:", e);
    }
  });
  api.messages.onUpdated.addListener((msg) => changed(msg?.folder ? folderId(msg.folder) : ""));
  api.messages.onMoved.addListener((from, to) => { changedFor(from); changedFor(to); });
  api.messages.onDeleted.addListener((list) => changedFor(list));
  api.folders.onFolderInfoChanged.addListener((folder) => changed(folder ? folderId(folder) : ""));
  for (const ns of [api.accounts, api.identities]) {
    for (const ev of ["onCreated", "onDeleted", "onUpdated"]) ns?.[ev]?.addListener(() => accountsChanged());
  }
}

let accountsTimer = null;
/** Emit accountsChanged at most once per CHANGED_DEBOUNCE_MS, trailing. */
function accountsChanged() {
  if (accountsTimer) return;
  accountsTimer = setTimeout(() => { accountsTimer = null; emit("accountsChanged", {}); }, CHANGED_DEBOUNCE_MS);
}

// ─── Account mapping ────────────────────────────────────────────────

// Thunderbird's nsMsgSocketType / nsMsgAuthMethod values.
// Every value has a name, so a server's settings survive a read-edit-write unchanged.
const SOCKET = { plain: 0, "starttls-optional": 1, starttls: 2, tls: 3 };
const SOCKET_NAMES = Object.fromEntries(Object.entries(SOCKET).map(([k, v]) => [v, k]));
const AUTH = {
  default: 0, none: 1, old: 2, "password-cleartext": 3, "password-encrypted": 4, gssapi: 5, ntlm: 6, external: 7,
  secure: 8, any: 9, oauth2: 10,
};
const AUTH_NAMES = Object.fromEntries(Object.entries(AUTH).map(([k, v]) => [v, k]));
const SERVER_TYPES = { incoming: ["imap", "pop3"], outgoing: ["smtp"] };

function admin() {
  if (!api.accountsAdmin) throw codeErr("THUNDERBIRD_ERROR", "account management API is not available");
  return api.accountsAdmin;
}

/** Runs an experiment call, turning its "CODE: message" errors into coded errors. */
async function adminCall(fn) {
  try {
    return await fn();
  } catch (e) {
    const m = /^([A-Z_]+): ([\s\S]*)$/.exec(e?.message || "");
    if (m) throw codeErr(m[1], m[2]);
    throw e;
  }
}

/** Protocol Server → backend fields. full requires every field (new account); else only given ones. */
function toBackendServer(s, side, full) {
  if (!s || typeof s !== "object") throw invalid(`${side} must be an object`);
  const out = {};
  if (s.type !== undefined || full) {
    if (!SERVER_TYPES[side].includes(s.type)) throw invalid(`${side}.type must be one of ${SERVER_TYPES[side].join(", ")}`);
    out.type = s.type;
  }
  if (s.hostname !== undefined || full) out.hostname = str(s.hostname, `${side}.hostname`);
  if (s.port !== undefined || full) {
    if (!Number.isInteger(s.port) || s.port < 1 || s.port > 65535) throw invalid(`${side}.port must be 1-65535`);
    out.port = s.port;
  }
  if (s.socketType !== undefined || full) {
    if (!Object.hasOwn(SOCKET, s.socketType)) throw invalid(`${side}.socketType must be one of ${Object.keys(SOCKET).join(", ")}`);
    out.socketType = SOCKET[s.socketType];
  }
  if (s.auth !== undefined || full) {
    if (!Object.hasOwn(AUTH, s.auth)) throw invalid(`${side}.auth must be one of ${Object.keys(AUTH).join(", ")}`);
    out.auth = AUTH[s.auth];
  }
  if (s.username !== undefined) {
    if (typeof s.username !== "string") throw invalid(`${side}.username must be a string`);
    out.username = s.username;
  }
  return out;
}

function fromBackendServer(s) {
  if (!s) return null;
  return {
    type: s.type, hostname: s.hostname, port: s.port,
    socketType: SOCKET_NAMES[s.socketType] ?? String(s.socketType), auth: AUTH_NAMES[s.auth] ?? String(s.auth),
    username: s.username || "",
  };
}

function fromBackendAccount(a) {
  return { ...a, incoming: fromBackendServer(a.incoming), outgoing: fromBackendServer(a.outgoing) };
}

function fromBackendConfig(c) {
  return { incoming: fromBackendServer(c.incoming), outgoing: fromBackendServer(c.outgoing), source: c.source };
}

function identityFields(p) {
  const out = {};
  for (const k of ["email", "name", "replyTo", "organization", "signature"]) {
    if (p[k] === undefined) continue;
    if (typeof p[k] !== "string") throw invalid(`${k} must be a string`);
    out[k] = p[k];
  }
  if (p.signatureIsHTML !== undefined) out.signatureIsHTML = !!p.signatureIsHTML;
  return out;
}

// ─── Helpers ────────────────────────────────────────────────────────

function folderId(f) {
  return f.id || `${f.accountId}:/${f.path}`;
}

function formatMessage(msg) {
  return {
    id: msg.id,
    date: msg.date && !isNaN(new Date(msg.date)) ? new Date(msg.date).toISOString() : null,
    author: msg.author || "",
    subject: msg.subject || "",
    read: !!msg.read,
    flagged: !!msg.flagged,
    junk: !!msg.junk,
    tags: msg.tags || [],
    folder: msg.folder ? { accountId: msg.folder.accountId, path: msg.folder.path, name: msg.folder.name } : null,
    recipients: msg.recipients || [],
    ccList: msg.ccList || [],
    headerMessageId: msg.headerMessageId || "",
  };
}

function extractParts(part, result = { text: "", html: "", attachments: [] }) {
  if (!part) return result;
  const ct = (part.contentType || "").toLowerCase();
  // A named or Content-Disposition: attachment part is an attachment even if it is text/*
  // (except the first text/html part, below).
  // Receipts (Stripe, Link) may name an inline part only by filename= or name=.
  const name = part.name || headerParam(part.headers?.["content-disposition"], "filename") ||
    headerParam(part.headers?.["content-type"], "name");
  const disposed = part.headers?.["content-disposition"]?.some((v) => /^attachment\b/i.test(v));
  const isAttachment = name || disposed;
  const att = () => ({ name: name || "unnamed", contentType: ct, partName: part.partName, size: part.size || 0,
    contentId: part.headers?.["content-id"]?.[0] || "" });
  // Yet the first text/html part is the body even when named (unless disposed as attachment):
  // some senders name the HTML body itself.
  if (ct === "text/html" && part.body && !disposed && !result.html) {
    result.html = part.body;
    return result;
  }
  if (isAttachment && part.partName) {
    result.attachments.push(att());
    return result;
  }
  if (ct === "text/plain" && part.body) result.text += part.body;
  else if (ct === "text/html" && part.body) result.html += part.body;
  else if (ct && !ct.startsWith("multipart/") && part.partName && ct !== "text/plain" && ct !== "text/html") {
    result.attachments.push(att());
  }
  for (const sub of part.parts || []) extractParts(sub, result);
  return result;
}

/**
 * A parameter of the first header value (e.g. filename of Content-Disposition):
 * RFC 2231 param*= (charset'lang'%XX) and param*0= continuations win over plain param=.
 */
function headerParam(values, param) {
  const v = values?.[0];
  if (!v) return "";
  const re = /\s*;\s*([^=\s;]+)\s*=\s*("(?:[^"\\]|\\.)*"|[^;]*)/y;
  re.lastIndex = v.indexOf(";");
  if (re.lastIndex < 0) return "";
  let plain = "";
  let whole = null; // param*= (RFC 2231 encoded, not continued)
  const pieces = []; // [index, value, percent-encoded]
  for (let m; (m = re.exec(v));) {
    const key = m[1].toLowerCase();
    let val = m[2].trim();
    if (val.startsWith('"')) val = val.slice(1, -1).replace(/\\(.)/g, "$1");
    if (key === param) plain = val;
    else if (key === param + "*") whole = val;
    else {
      const c = key.match(/^([^*]+)\*(\d+)(\*?)$/);
      if (c && c[1] === param) pieces.push([Number(c[2]), val, c[3] === "*"]);
    }
  }
  if (whole !== null) pieces.splice(0, pieces.length, [0, whole, true]);
  if (!pieces.length) return plain;
  pieces.sort((a, b) => a[0] - b[0]);
  let charset = "utf-8";
  let out = "";
  let bytes = []; // encoded pieces' bytes, decoded together: a character may span pieces
  const flush = () => {
    let dec;
    try { dec = new TextDecoder(charset); } catch { dec = new TextDecoder(); }
    out += dec.decode(new Uint8Array(bytes));
    bytes = [];
  };
  pieces.forEach(([, val, enc], i) => {
    if (!enc) { flush(); out += val; return; }
    if (i === 0) {
      const m = val.match(/^([^']*)'[^']*'(.*)$/);
      if (m) [charset, val] = [m[1] || charset, m[2]];
    }
    for (let j = 0; j < val.length; j++) {
      const hex = val[j] === "%" && /^[0-9a-f]{2}$/i.test(val.slice(j + 1, j + 3));
      if (hex) { bytes.push(parseInt(val.slice(j + 1, j + 3), 16)); j += 2; } else bytes.push(...new TextEncoder().encode(val[j]));
    }
  });
  flush();
  return out;
}

/**
 * Whether Thunderbird's author query does what --from means (a substring of
 * the sender): it matches a name partially but an address only whole, so a
 * domain or address fragment ("stripe.com", "@github.com") is filtered here.
 */
function thunderbirdAuthor(from) {
  return !/[.@]/.test(from) || /^[^\s@<>]+@[^\s@<>]+$/.test(from) || /<[^\s@<>]+@[^\s@<>]+>\s*$/.test(from);
}

// Headers a filtered search reads before giving up with hasMore, so a rare sender
// in a big mailbox returns before the client's call timeout.
const MAX_FILTER_SCAN = 50000;

/**
 * Walk a paged MessageList, keeping messages keep accepts (all by default);
 * stop at limit+1 matches (proving hasMore) or after maxScanned messages (hasMore
 * too: the rest is unknown) and abort the list.
 */
async function collect(firstPage, limit, { keep = () => true, maxScanned = Infinity } = {}) {
  let page = await firstPage;
  const messages = [];
  let scanned = 0;
  try {
    while (page) {
      for (const m of page.messages || []) {
        if (scanned++ >= maxScanned) return { messages, hasMore: true };
        if (!keep(m)) continue;
        if (messages.length >= limit) return { messages, hasMore: true };
        messages.push(formatMessage(m));
      }
      if (!page.id) break;
      page = await api.messages.continueList(page.id);
    }
    page = null;
    return { messages, hasMore: false };
  } finally {
    if (page?.id) await api.messages.abortList(page.id).catch(() => {});
  }
}

/** Header block of a raw message, without the separating blank line. */
function headerBlock(raw) {
  const end = raw.search(/\r?\n\r?\n/);
  return end === -1 ? raw : raw.slice(0, end);
}

/** Header block of getRaw's result (MV2: binary string; else File), decoded as UTF-8 for 8-bit headers. */
async function rawHeaders(raw) {
  if (typeof raw !== "string") return headerBlock(new TextDecoder().decode(await raw.arrayBuffer()));
  return new TextDecoder().decode(Uint8Array.from(headerBlock(raw), (c) => c.charCodeAt(0)));
}

function parseHeader(raw, name) {
  const unfolded = headerBlock(raw).replace(/\r?\n[ \t]+/g, " ");
  const m = unfolded.match(new RegExp(`^${name}:[ \\t]*(.+)`, "im"));
  return m ? m[1].trim() : "";
}

function stripAngle(s) {
  return s.trim().replace(/^<|>$/g, "").trim();
}

function parseReferences(value) {
  return (value.match(/<[^>]+>/g) || []).map(stripAngle);
}

/** "Re: WG: [list] Call for Participants" → "Call for Participants" */
function normalizeSubject(subject) {
  return subject.trim().replace(/^((Re|WG|AW|Fwd?|FW|Sv|Vs|Ref):\s*|\[[^\]]*\]\s*)*/gi, "").trim();
}

function buildThreadIds(raw) {
  return new Set([
    ...parseReferences(parseHeader(raw, "References")),
    ...parseReferences(parseHeader(raw, "In-Reply-To")),
    stripAngle(parseHeader(raw, "Message-ID")),
  ].filter(Boolean));
}

// Removes the identity's signature Thunderbird put into a reply: the top-level .moz-signature
// (where Thunderbird looks for it on an identity switch) and the <br> before it. Our body is
// the whole text, signature included, like the plainTextBody of new mail and forwards, which
// replaces Thunderbird's. Runs in the compose editor (needs the compose permission).
const DROP_SIGNATURE = `for (const sig of document.querySelectorAll("body > .moz-signature")) {
  if (sig.previousSibling?.nodeName === "BR") sig.previousSibling.remove();
  sig.remove();
}`;

async function prependReply(tabId, text) {
  const original = await api.compose.getComposeDetails(tabId);
  if (original.isPlainText) {
    await api.compose.setComposeDetails(tabId, { plainTextBody: text + "\n\n" + (original.plainTextBody || "") });
    return;
  }
  const doc = new DOMParser().parseFromString(original.body || "", "text/html");
  const intro = doc.createElement("div");
  intro.innerHTML = textToHTML(text);
  doc.body.prepend(intro);
  await api.compose.setComposeDetails(tabId, { body: doc.documentElement.outerHTML });
}

/** Plain text as HTML paragraphs: a blank line starts a <p>, every other line break stays a <br> (lists, signoffs). */
function textToHTML(text) {
  const esc = (s) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  return text.trim().split(/\n\s*\n/)
    .map((para) => "<p>" + para.split("\n").map((l) => esc(l.trimEnd())).join("<br>") + "</p>")
    .join("");
}

/** Files for a submit's attachments ([{upload, name, type}]), taken out of what upload staged. */
function takeUploads(list) {
  if (list === undefined) return [];
  if (!Array.isArray(list)) throw invalid("attachments must be an array");
  return list.map((a) => {
    const id = str(a?.upload, "attachments[].upload"), parts = uploads.get(id);
    if (!parts) throw invalid(`attachment ${a.name} was not uploaded`);
    uploads.delete(id);
    return new File(parts, str(a.name, "attachments[].name"), { type: a.type || "application/octet-stream" });
  });
}

async function closeTab(tabId) {
  try { await api.tabs.remove(tabId); } catch { /* already closed (e.g. after sendNow) */ }
}

/** Identity id for a sender address (case-insensitive); an identity id is accepted as is. */
async function resolveIdentity(value) {
  const all = (await api.accounts.list(false)).flatMap((a) => a.identities || []);
  if (!value.includes("@")) {
    if (all.some((i) => i.id === value)) return value;
    throw codeErr("NOT_FOUND", `Identity not found: ${value}`);
  }
  const want = value.trim().toLowerCase();
  const hits = all.filter((i) => (i.email || "").toLowerCase() === want);
  if (hits.length === 0) throw codeErr("NOT_FOUND", `No sender identity with address ${value}`);
  return hits[0].id;
}

/**
 * Identity a reply or forward of message id is sent from: the one in the message's own
 * account it was addressed to, else that account's default (listed first), else any
 * identity it was addressed to (messages in Local Folders).
 */
async function receivingIdentity(id) {
  const [msg, accounts] = await Promise.all([api.messages.get(id), api.accounts.list(false)]);
  const to = new Set([...(msg.recipients || []), ...(msg.ccList || []), ...(msg.bccList || [])].map(address));
  const addressed = (ids) => ids.find((i) => to.has(address(i.email || "")));
  const own = accounts.find((a) => a.id === msg.folder?.accountId)?.identities || [];
  return (addressed(own) || own[0] || addressed(accounts.flatMap((a) => a.identities || [])))?.id;
}

/** The bare, lower-cased address in "Name <a@x>" or "a@x". */
function address(s) {
  const m = /<([^>]*)>/.exec(s);
  return (m ? m[1] : s).trim().toLowerCase();
}

function prune(o) {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined));
}

function bytesToBase64(bytes) {
  let s = "";
  for (let i = 0; i < bytes.length; i += BASE64_CHUNK) s += String.fromCharCode(...bytes.subarray(i, i + BASE64_CHUNK));
  return btoa(s);
}

function codeErr(code, message) {
  return Object.assign(new Error(message), { code });
}

function invalid(message) {
  return codeErr("INVALID_ARGS", message);
}

function str(v, name) {
  if (typeof v !== "string" || v === "") throw invalid(`${name} must be a non-empty string`);
  return v;
}

function msgId(v) {
  if (!Number.isSafeInteger(v) || v <= 0) throw invalid("message id must be a positive integer");
  return v;
}

function msgIds(v) {
  if (!Array.isArray(v) || v.length === 0) throw invalid("ids must be a non-empty array");
  return v.map(msgId);
}

function date(v, name) {
  const d = new Date(str(v, name));
  if (isNaN(d)) throw invalid(`${name} must be an RFC 3339 date`);
  return d;
}

// Global cap on concurrent messenger.* calls so bulk work can't flood Thunderbird.
let inFlight = 0;
const queue = [];
function mapLimited(items, fn) {
  return Promise.all(items.map((item) => new Promise((resolve, reject) => {
    queue.push({ run: () => fn(item), resolve, reject });
    drain();
  })));
}
function drain() {
  while (inFlight < IPC_CONCURRENCY && queue.length) {
    const { run, resolve, reject } = queue.shift();
    inFlight++;
    Promise.resolve().then(run).then(resolve, reject).finally(() => { inFlight--; drain(); });
  }
}

if (typeof module !== "undefined") {
  module.exports = { handle, changed, textToHTML, toBackendServer, fromBackendServer, formatMessage, extractParts, headerParam, collect, headerBlock, buildThreadIds, normalizeSubject, setPort: (p) => { port = p; } };
} else {
  listen();
  connect();
}
