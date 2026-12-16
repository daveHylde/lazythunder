// Run: node --test addon/background.test.js  (mocked messenger; no Thunderbird needed)
const test = require("node:test");
const assert = require("node:assert");

const calls = [];
const msg = (id, extra = {}) => ({
  id, date: new Date("2025-01-02T03:04:05Z"), author: "A <a@x>", subject: "Re: Hi", read: false,
  flagged: false, junk: false, folder: { accountId: "account1", path: "/INBOX", name: "Inbox", id: "account1://INBOX" },
  recipients: ["b@x"], ccList: [], headerMessageId: `m${id}@x`, ...extra,
});
const pages = { L1: { id: "L2", messages: [msg(3), msg(4)] }, L2: { id: "L3", messages: [msg(5)] } };
globalThis.messenger = {
  runtime: { getManifest: () => ({ version: "1.0.0" }) },
  messages: {
    query: async (q) => { calls.push(["query", q]); return { id: "L1", messages: [msg(1), msg(2)] }; },
    continueList: async (id) => pages[id],
    abortList: async (id) => calls.push(["abort", id]),
    get: async (id) => { if (id === 99) throw new Error("Message not found: 99"); return msg(id); },
    getRaw: async () => "Subject: Hi\r\nX-Y: \xc3\xa6\r\n\r\nbody",
    update: async (id, props) => calls.push(["update", id, props]),
    getFull: async () => ({ contentType: "multipart/mixed", parts: [
      { contentType: "text/html", body: "<p>receipt</p>", partName: "1.1" },
      { contentType: "image/png", partName: "1.2", size: 4, headers: { "content-id": ["<logo@x>"] } },
      { contentType: "application/pdf", partName: "1.3", size: 9,
        headers: { "content-disposition": ['inline; filename="Receipt-1.pdf"'] } },
    ] }),
    listAttachments: async () => [],
  },
  folders: {
    getFolderInfo: async () => ({ unreadMessageCount: 7 }),
    markAsRead: async (f) => calls.push(["markAsRead", f]),
  },
  accounts: { list: async () => [{ id: "account1", identities: [{ id: "id1", email: "Me@x" }] }] },
  compose: {
    beginNew: async (_, d) => { calls.push(["beginNew", d]); return { id: 42 }; },
    saveMessage: async (tab, o) => calls.push(["save", tab, o]),
  },
  tabs: { remove: async (tab) => calls.push(["remove", tab]) },
  accountsAdmin: {
    createAccount: async (p) => { calls.push(["createAccount", p]); return { id: "account9", incoming: { ...p.incoming, username: "u" }, outgoing: null, identities: [] }; },
    deleteAccount: async () => { throw new Error("NOT_FOUND: no account account7"); },
    findConfig: async () => ({ incoming: { type: "imap", hostname: "imap.x", port: 993, socketType: 3, auth: 10, username: "me@x" }, outgoing: { type: "smtp", hostname: "smtp.x", port: 587, socketType: 1, auth: 4, username: "me@x" }, source: "isp" }),
  },
};
const bg = require("./background.js");

test("search stops at limit+1, sets hasMore, aborts the list", async () => {
  calls.length = 0;
  const r = await bg.handle({ id: 1, op: "search", params: { from: "a", since: "2025-01-01T00:00:00Z", limit: 3 } });
  assert.equal(r.ok, true);
  assert.deepEqual(r.data.messages.map((m) => m.id), [1, 2, 3]);
  assert.equal(r.data.hasMore, true);
  assert.equal(r.data.total, 3);
  const q = calls[0][1];
  assert.equal(q.author, "a");
  assert.equal(q.junk, false);
  assert.equal(q.messagesPerPage, 4);
  assert.ok(q.fromDate instanceof Date);
  assert.deepEqual(calls[1], ["abort", "L2"]);
  assert.equal(r.data.messages[0].date, "2025-01-02T03:04:05.000Z");
  assert.deepEqual(r.data.messages[0].folder, { accountId: "account1", path: "/INBOX", name: "Inbox" });
});

test("search exhausting all pages has no hasMore and no abort", async () => {
  calls.length = 0;
  const r = await bg.handle({ id: 2, op: "search", params: { includeJunk: true, limit: 10 } });
  assert.equal(r.data.messages.length, 5);
  assert.equal(r.data.hasMore, false);
  assert.ok(!calls.some((c) => c[0] === "abort"));
  assert.equal(calls[0][1].junk, undefined);
});

test("search --from a domain or address fragment matches a substring of the sender", async () => {
  const authors = { 1: "Stripe <invoice+statements@stripe.com>", 2: "GitHub <noreply@github.com>", 3: "Link <x@STRIPE.com>", 4: "Bob <b@x>", 5: "stripe.com fan <f@y>" };
  const orig = messenger.messages.query;
  messenger.messages.query = async (q) => {
    calls.push(["query", q]);
    return { id: "L1", messages: [1, 2].map((i) => msg(i, { author: authors[i] })) };
  };
  const origCont = messenger.messages.continueList;
  messenger.messages.continueList = async (id) => ({ L1: { id: "L2", messages: [3, 4].map((i) => msg(i, { author: authors[i] })) },
    L2: { id: null, messages: [msg(5, { author: authors[5] })] } })[id];
  try {
    for (const [from, ids] of [["stripe.com", [1, 3, 5]], ["@stripe.com", [1, 3]], ["github.com", [2]]]) {
      calls.length = 0;
      const r = await bg.handle({ id: 11, op: "search", params: { from, limit: 10 } });
      assert.equal(r.ok, true, r.error);
      assert.deepEqual(r.data.messages.map((m) => m.id), ids, from);
      assert.equal(calls[0][1].author, undefined, "a fragment Thunderbird would match as a whole address is filtered here");
    }
    calls.length = 0;
    const r = await bg.handle({ id: 12, op: "search", params: { from: "stripe.com", limit: 1 } });
    assert.deepEqual(r.data.messages.map((m) => m.id), [1]);
    assert.equal(r.data.hasMore, true);
    // names and whole addresses still go to Thunderbird's own author match
    for (const from of ["github", "noreply@github.com", "GitHub <noreply@github.com>"]) {
      calls.length = 0;
      await bg.handle({ id: 13, op: "search", params: { from, limit: 10 } });
      assert.equal(calls[0][1].author, from);
    }
  } finally {
    messenger.messages.query = orig;
    messenger.messages.continueList = origCont;
  }
});

test("attachments come from the same part walk as read, with content ids", async () => {
  const r = await bg.handle({ id: 14, op: "attachments", params: { id: 1 } });
  assert.equal(r.ok, true, r.error);
  assert.deepEqual(r.data, [
    { name: "unnamed", contentType: "image/png", partName: "1.2", size: 4, contentId: "<logo@x>" },
    { name: "Receipt-1.pdf", contentType: "application/pdf", partName: "1.3", size: 9, contentId: "" },
  ]);
});

test("errors carry codes", async () => {
  assert.equal((await bg.handle({ id: 3, op: "nope" })).code, "UNKNOWN_OP");
  assert.equal((await bg.handle({ id: 4, op: "read", params: { id: "x" } })).code, "INVALID_ARGS");
  assert.equal((await bg.handle({ id: 5, op: "thread", params: { id: 99 } })).code, "NOT_FOUND");
  assert.equal((await bg.handle({ id: 6, op: "mark", params: { ids: [1], flag: "bogus" } })).code, "INVALID_ARGS");
});

test("mark, markFolderRead, headers", async () => {
  calls.length = 0;
  assert.equal((await bg.handle({ id: 7, op: "mark", params: { ids: [1, 2], flag: "not-junk" } })).ok, true);
  assert.deepEqual(calls, [["update", 1, { junk: false }], ["update", 2, { junk: false }]]);
  const r = await bg.handle({ id: 8, op: "markFolderRead", params: { folder: "account1://INBOX" } });
  assert.deepEqual(r.data, { marked: 7 });
  const h = await bg.handle({ id: 9, op: "headers", params: { id: 1 } });
  assert.equal(h.data.raw, "Subject: Hi\r\nX-Y: æ");
});

test("submit draft resolves identity, saves, closes the tab", async () => {
  calls.length = 0;
  const r = await bg.handle({ id: 10, op: "submit", params: { kind: "new", from: "me@X", to: "b@x", subject: "s", body: "hi", send: false } });
  assert.equal(r.ok, true, r.error);
  assert.deepEqual(calls, [
    ["beginNew", { to: ["b@x"], subject: "s", isPlainText: true, plainTextBody: "hi", identityId: "id1" }],
    ["save", 42, { mode: "draft" }],
    ["remove", 42],
  ]);
});

test("submit attaches uploaded files, then forgets them", async () => {
  const api = globalThis.messenger;
  api.compose.addAttachment = async (tab, a) => calls.push(["attach", tab, a.file.name, a.file.type, Buffer.from(await a.file.arrayBuffer()).toString()]);
  try {
    calls.length = 0;
    assert.equal((await bg.handle({ id: 30, op: "upload", params: { id: "u1", data: Buffer.from("hel").toString("base64") } })).ok, true);
    assert.equal((await bg.handle({ id: 31, op: "upload", params: { id: "u1", data: Buffer.from("lo").toString("base64") } })).ok, true);
    const params = { kind: "new", to: "b@x", subject: "s", body: "hi", attachments: [{ upload: "u1", name: "a.png", type: "image/png" }] };
    const r = await bg.handle({ id: 32, op: "submit", params });
    assert.equal(r.ok, true, r.error);
    assert.deepEqual(calls.slice(1), [["attach", 42, "a.png", "image/png", "hello"], ["save", 42, { mode: "draft" }], ["remove", 42]]);
    const again = await bg.handle({ id: 33, op: "submit", params });
    assert.equal(again.code, "INVALID_ARGS");
  } finally {
    delete api.compose.addAttachment;
  }
});

test("textToHTML keeps line breaks inside a paragraph (lists, signoffs) and escapes", () => {
  assert.equal(bg.textToHTML("Do one:\n\n- a <b>\n- b & c\n\nBye,\nMe\n"),
    "<p>Do one:</p><p>- a &lt;b&gt;<br>- b &amp; c</p><p>Bye,<br>Me</p>");
});

test("extractParts splits text, html, attachments", () => {
  const p = bg.extractParts({ contentType: "multipart/mixed", parts: [
    { contentType: "text/plain", body: "t", partName: "1.1" },
    { contentType: "text/html", body: "<b>h</b>", partName: "1.2" },
    { contentType: "application/pdf", name: "a.pdf", partName: "1.3", size: 9 },
  ] });
  assert.deepEqual(p, { text: "t", html: "<b>h</b>", attachments: [{ name: "a.pdf", contentType: "application/pdf", partName: "1.3", size: 9, contentId: "" }] });
});

test("extractParts lists inline and filename-only parts with their header name", () => {
  const p = bg.extractParts({ contentType: "multipart/mixed", parts: [
    { contentType: "text/html", body: "<b>h</b>", partName: "1.1" },
    // inline PDF, name only in Content-Disposition (RFC 2231 continuation too)
    { contentType: "application/pdf", partName: "1.2", size: 5,
      headers: { "content-disposition": ['inline; filename*0="Receipt-"; filename*1="1.pdf"'] } },
    // receipt sent as an inline text part with only filename=: not body text
    { contentType: "text/html", body: "<p>r</p>", partName: "1.3", size: 8,
      headers: { "content-disposition": ['inline; filename="receipt.html"'] } },
    // name only in Content-Type
    { contentType: "application/octet-stream", partName: "1.4", size: 3,
      headers: { "content-type": ['application/octet-stream; name="Invoice.pdf"'] } },
    { contentType: "application/pdf", partName: "1.5", size: 1 },
    { contentType: "application/pdf", partName: "1.6", size: 1,
      headers: { "content-disposition": ["inline; filename*=UTF-8''Kvittering%20%C3%A5.pdf"] } },
  ] });
  assert.equal(p.html, "<b>h</b>");
  assert.deepEqual(p.attachments.map((a) => [a.partName, a.name]), [
    ["1.2", "Receipt-1.pdf"], ["1.3", "receipt.html"], ["1.4", "Invoice.pdf"], ["1.5", "unnamed"], ["1.6", "Kvittering å.pdf"],
  ]);
});

test("extractParts keeps the first named text/html part as body; named text/plain stays an attachment", () => {
  const p = bg.extractParts({ contentType: "multipart/mixed", parts: [
    { contentType: "text/html", body: "<b>h</b>", partName: "1.1", name: "filenamehtml" },
    { contentType: "text/html", body: "<p>2</p>", partName: "1.2", name: "second.html" },
    { contentType: "text/plain", body: "n", partName: "1.3", headers: { "content-disposition": ['inline; filename="notes.txt"'] } },
    { contentType: "text/html", body: "x", partName: "1.4", headers: { "content-disposition": ['attachment; filename="a.html"'] } },
  ] });
  assert.equal(p.text, "");
  assert.equal(p.html, "<b>h</b>");
  assert.deepEqual(p.attachments.map((a) => [a.partName, a.name]), [["1.2", "second.html"], ["1.3", "notes.txt"], ["1.4", "a.html"]]);
});

test("collect gives up with hasMore after maxScanned messages", async () => {
  calls.length = 0;
  const r = await bg.collect(messenger.messages.query({}), 10, { keep: (m) => m.id === 5, maxScanned: 3 });
  assert.deepEqual(r, { messages: [], hasMore: true });
  assert.deepEqual(calls.at(-1), ["abort", "L2"]);
});

test("headerParam: RFC 2231 charsets and continuations, quoted values", () => {
  const h = (v, p = "filename") => bg.headerParam([v], p);
  // a Proshop invoice: Thunderbird gives this part no name
  assert.equal(h("application/octet-stream;\r\n\tname*=iso-8859-1''Vilk%E5r%20og%20betingelser.pdf", "name"), "Vilkår og betingelser.pdf");
  assert.equal(h(`attachment; filename="fb.pdf"; filename*=UTF-8''Kvittering%20%C3%A5.pdf`), "Kvittering å.pdf");
  assert.equal(h("attachment; filename*0*=UTF-8''%C3; filename*1*=%A5.pdf"), "å.pdf");
  assert.equal(h(`inline; filename*1="b.pdf"; filename*0="a"`), "ab.pdf");
  // filename*= and filename*0*= both present: one name, not two
  assert.equal(h("attachment; filename*=UTF-8''a%C3%A5.pdf; filename*0*=UTF-8''a%C3%A5.pdf"), "aå.pdf");
  // plain continuation pieces keep their text under a non-UTF-8 charset
  assert.equal(h("attachment; filename*0*=iso-8859-1''Vilk%E5r; filename*1=\" og å.pdf\""), "Vilkår og å.pdf");
  assert.equal(h(`application/pdf; x="a; name=evil"; name="good.pdf"`, "name"), "good.pdf");
  assert.equal(h(`inline; filename="a \\"q\\".pdf"`), 'a "q".pdf');
  assert.equal(h("attachment; filename=plain.pdf"), "plain.pdf");
  assert.equal(h("inline; filename=x.pdf", "name"), "");
  assert.equal(bg.headerParam(undefined, "name"), "");
});

test("thread ids from References / In-Reply-To / Message-ID", () => {
  const ids = bg.buildThreadIds("Message-ID: <c@x>\r\nReferences: <a@x>\r\n <b@x>\r\nIn-Reply-To: <b@x>\r\n\r\n");
  assert.deepEqual([...ids], ["a@x", "b@x", "c@x"]);
  assert.equal(bg.normalizeSubject("Re: WG: [list] Call"), "Call");
});

test("changed: leading emit, one trailing per window per folder", async () => {
  const sent = [];
  bg.setPort({ postMessage: (m) => sent.push(m) });
  for (let i = 0; i < 5; i++) bg.changed("f1");
  bg.changed("f2");
  assert.deepEqual(sent.map((m) => m.data.folder), ["f1", "f2"]);
  await new Promise((r) => setTimeout(r, 1100));
  assert.deepEqual(sent.map((m) => m.data.folder), ["f1", "f2", "f1"]);
  await new Promise((r) => setTimeout(r, 1100));
  assert.equal(sent.length, 3);
  assert.equal(sent[0].event, "changed");
});

test("account servers map protocol strings to Thunderbird enums and back", async () => {
  calls.length = 0;
  const server = (type, port) => ({ type, hostname: `${type}.x`, port, socketType: "tls", auth: "password-cleartext", username: "me" });
  const r = await bg.handle({ id: 1, op: "createAccount", params: { name: "Me", email: "me@x", password: "pw", incoming: server("imap", 993), outgoing: server("smtp", 465) } });
  assert.equal(r.ok, true, r.error);
  const sent = calls[0][1];
  assert.deepEqual([sent.incoming.socketType, sent.incoming.auth, sent.outgoing.type], [3, 3, "smtp"]);
  assert.deepEqual([r.data.incoming.socketType, r.data.incoming.auth, r.data.outgoing], ["tls", "password-cleartext", null]);

  const f = await bg.handle({ id: 2, op: "findConfig", params: { email: "me@x" } });
  assert.deepEqual([f.data.incoming.auth, f.data.outgoing.socketType, f.data.outgoing.auth], ["oauth2", "starttls-optional", "password-encrypted"]);
});

test("account ops validate input and keep the experiment's error code", async () => {
  const bad = await bg.handle({ id: 1, op: "createAccount", params: { name: "Me", email: "me@x", incoming: { type: "imap", hostname: "h", port: 70000, socketType: "tls", auth: "oauth2" }, outgoing: {} } });
  assert.equal(bad.code, "INVALID_ARGS");
  assert.match(bad.error, /incoming.port/);
  const partial = bg.toBackendServer({ port: 143 }, "incoming", false);
  assert.deepEqual(partial, { port: 143 });
  assert.throws(() => bg.toBackendServer({ type: "smtp" }, "incoming", false), /incoming.type/);
  const gone = await bg.handle({ id: 2, op: "deleteAccount", params: { id: "account7", removeFiles: true } });
  assert.deepEqual([gone.code, gone.error], ["NOT_FOUND", "no account account7"]);
});

test("replies and forwards go out from the identity the message was addressed to", async () => {
  const api = globalThis.messenger;
  const list = api.accounts.list;
  api.accounts.list = async () => [
    { id: "account2", identities: [{ id: "id3", email: "b@x" }] },
    { id: "account1", identities: [{ id: "id1", email: "me@x" }, { id: "id2", email: "B@x" }] },
  ];
  api.compose.beginForward = async (_, __, d) => { calls.push(["beginForward", d]); return { id: 43 }; };
  try {
    calls.length = 0;
    const r = await bg.handle({ id: 11, op: "submit", params: { kind: "forward", replyTo: 1, to: "c@x", body: "fyi" } });
    assert.equal(r.ok, true, r.error);
    assert.equal(calls[0][1].identityId, "id2"); // account1's b@x, not account2's

    const get = api.messages.get;
    api.messages.get = async (id) => ({ ...(await get(id)), recipients: ["list@y"] });
    calls.length = 0;
    await bg.handle({ id: 12, op: "submit", params: { kind: "forward", replyTo: 1, to: "c@x", body: "fyi" } });
    api.messages.get = get;
    assert.equal(calls[0][1].identityId, "id1"); // not addressed to us: the account's default
  } finally {
    api.accounts.list = list;
    delete api.compose.beginForward;
  }
});

test("accounts carry each identity's signature and whether it is HTML", async () => {
  const api = globalThis.messenger;
  const list = api.accounts.list;
  api.accounts.list = async () => [{ id: "account1", name: "A", type: "imap", identities: [
    { id: "id1", email: "me@x", name: "Me", signature: "Me\nAcme", signatureIsPlainText: true },
    { id: "id2", email: "b@x", name: "B", signature: "<b>B</b>", signatureIsPlainText: false },
  ] }];
  try {
    const r = await bg.handle({ id: 13, op: "accounts" });
    assert.deepEqual(r.data[0].identities, [
      { id: "id1", email: "me@x", name: "Me", signature: "Me\nAcme", signatureIsHTML: false },
      { id: "id2", email: "b@x", name: "B", signature: "<b>B</b>", signatureIsHTML: true },
    ]);
  } finally {
    api.accounts.list = list;
  }
});

test("a reply drops the signature Thunderbird put in, then puts the body above the quote", async () => {
  const api = globalThis.messenger;
  api.compose.beginReply = async (id, type) => { calls.push(["beginReply", id, type]); return { id: 44 }; };
  api.tabs.executeScript = async (tab, d) => { calls.push(["executeScript", tab, d]); };
  api.compose.getComposeDetails = async (tab) => { calls.push(["get", tab]); return { isPlainText: true, plainTextBody: "> hi" }; };
  api.compose.setComposeDetails = async (tab, d) => calls.push(["set", tab, d]);
  try {
    calls.length = 0;
    const r = await bg.handle({ id: 14, op: "submit", params: { kind: "reply", replyTo: 1, body: "Hello\n\nCheers,\nMe\nAcme" } });
    assert.equal(r.ok, true, r.error);
    assert.deepEqual(calls.map((c) => c[0]), ["beginReply", "executeScript", "get", "set", "save", "remove"]);
    assert.deepEqual(calls[3], ["set", 44, { plainTextBody: "Hello\n\nCheers,\nMe\nAcme\n\n> hi" }]);

    // The script removes the top-level .moz-signature (where Thunderbird keeps the identity's) and the <br> before it.
    const removed = [];
    const el = (name) => ({ nodeName: name, remove: () => removed.push(name) });
    const sig = { ...el("DIV"), previousSibling: el("BR") };
    let selector;
    new Function("document", calls[1][2].code)({ querySelectorAll: (s) => { selector = s; return [sig]; } });
    assert.equal(selector, "body > .moz-signature");
    assert.deepEqual(removed, ["BR", "DIV"]);

    // Edited recipients replace Thunderbird's before the body goes in; an empty Cc clears it.
    calls.length = 0;
    const r2 = await bg.handle({ id: 15, op: "submit", params: { kind: "replyAll", replyTo: 1, to: "a@x, B <b@x>", cc: "", bcc: "c@x", body: "Hi" } });
    assert.equal(r2.ok, true, r2.error);
    assert.deepEqual(calls[1], ["set", 44, { to: ["a@x, B <b@x>"], cc: [], bcc: ["c@x"] }]);
  } finally {
    delete api.compose.beginReply;
    delete api.tabs.executeScript;
    delete api.compose.getComposeDetails;
    delete api.compose.setComposeDetails;
  }
});
