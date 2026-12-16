package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/daveHylde/lazythunder/internal/tb"
)

func TestDraftRoundTrip(t *testing.T) {
	in := tb.Draft{Kind: tb.NewMail, From: "a@x.no", To: "b@y.no", Bcc: "Kari <k@z.no>", Subject: "Hei: igjen", Body: "Linje 1\n# not a comment in body\n"}
	out, err := parseDraft(tb.Draft{Kind: tb.NewMail}, renderDraft(in, "context line"))
	if err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("got %+v want %+v", out, in)
	}
}

func TestDraftReplyShowsFrom(t *testing.T) {
	d := tb.Draft{Kind: tb.Reply, ReplyTo: 7, From: "me@x.no", Body: "Hei"}
	out, err := parseDraft(tb.Draft{Kind: tb.Reply, ReplyTo: 7}, renderDraft(d, ""))
	if err != nil || out.From != "me@x.no" || out.Body != "Hei\n" {
		t.Fatalf("got %+v, %v", out, err)
	}
}

func TestDraftReplyIgnoresHeadersAndNeedsBody(t *testing.T) {
	d := tb.Draft{Kind: tb.Reply, ReplyTo: 7}
	if _, err := parseDraft(d, renderDraft(d, "")); err == nil {
		t.Fatal("empty body accepted")
	}
	out, err := parseDraft(d, renderDraft(d, "")+"Takk!\n")
	if err != nil || out.Body != "Takk!\n" || out.ReplyTo != 7 {
		t.Fatalf("got %+v, %v", out, err)
	}
}

func TestDraftAttach(t *testing.T) {
	img := filepath.Join(t.TempDir(), "a.png")
	os.WriteFile(img, []byte("x"), 0o600)
	d := tb.Draft{Kind: tb.Reply, ReplyTo: 7, Attach: img, Body: "Se vedlegg\n"}
	out, err := parseDraft(tb.Draft{Kind: tb.Reply, ReplyTo: 7}, renderDraft(d, ""))
	if err != nil || out != d {
		t.Fatalf("got %+v, %v", out, err)
	}
	d.Attach += ", " + img + ".gone"
	if _, err := parseDraft(d, renderDraft(d, "")); err == nil || !strings.Contains(err.Error(), ".gone") {
		t.Fatalf("missing attachment: %v", err)
	}
}

func TestDraftMissingTo(t *testing.T) {
	d := tb.Draft{Kind: tb.Forward, ReplyTo: 1, Body: "fyi"}
	if _, err := parseDraft(d, renderDraft(d, "")); err == nil {
		t.Fatal("forward without To accepted")
	}
}

func TestReplyIdentityFallsBackAcrossAccounts(t *testing.T) {
	m := Model{accounts: map[string]tb.Account{
		"a1": {ID: "a1", Identities: []tb.Identity{{Email: "me@work.no"}}},
		"a2": {ID: "a2", Identities: []tb.Identity{{Email: "me@home.no"}}},
	}, view: listView{accountID: "a1"}}
	addr := func(to ...string) tb.Message {
		return tb.Message{Folder: tb.FolderRef{AccountID: "a1"}, Recipients: to}
	}
	if got := m.replyIdentity(addr("Bo <bo@x.no>")); got != "me@work.no" {
		t.Errorf("own account first: got %q", got)
	}
	if got := m.replyIdentity(addr("Me Home <me@home.no>")); got != "me@home.no" {
		t.Errorf("addressed to another account: got %q", got)
	}
}
