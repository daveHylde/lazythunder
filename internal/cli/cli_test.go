package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daveHylde/lazythunder/internal/tb"
)

type fake struct {
	ensureErr error
	query     string
	opts      tb.SearchOpts
	page      tb.Page
	atts      map[int][]tb.Attachment
	attErr    map[int]error
	full      tb.FullMessage
	readID    int
	dl        []string
}

func (f *fake) Ensure(context.Context, func(string)) error { return f.ensureErr }
func (f *fake) Search(_ context.Context, q string, o tb.SearchOpts) (tb.Page, error) {
	f.query, f.opts = q, o
	return f.page, nil
}
func (f *fake) Attachments(_ context.Context, id int) ([]tb.Attachment, error) {
	return f.atts[id], f.attErr[id]
}
func (f *fake) Read(_ context.Context, id int) (tb.FullMessage, error) {
	f.readID = id
	return f.full, nil
}
func (f *fake) Download(_ context.Context, id int, part, path string) error {
	f.dl = []string{part, path}
	return os.WriteFile(path, []byte("%PDF-1.4"), 0o600)
}

func run(t *testing.T, f *fake, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e bytes.Buffer
	code = Run(context.Background(), f, args, &o, &e)
	return code, o.String(), e.String()
}

func msg(id int, day int, subject string) tb.Message {
	return tb.Message{
		ID: id, Date: time.Date(2026, 8, day, 10, 0, 0, 0, time.UTC), Author: "Link <notifications@link.com>",
		Subject: subject, Folder: tb.FolderRef{AccountID: "account3", Path: "/INBOX/Kvitteringer"},
		Recipients: []string{"david@jobbi.no"}, HeaderMessageID: "m" + subject,
	}
}

func TestIs(t *testing.T) {
	for _, c := range []string{"search", "fulltext", "read", "download"} {
		if !Is(c) {
			t.Errorf("Is(%q) = false", c)
		}
	}
	if Is("daemon") || Is("") {
		t.Error("Is matched a non-CLI command")
	}
}

func TestSearchFlags(t *testing.T) {
	f := &fake{}
	code, _, stderr := run(t, f, "search", "--from", "link.com", "--subject", "receipt", "--folder", "account3://INBOX/Kvitteringer",
		"--since", "2026-08-01", "--until", "2026-08-12", "--limit", "7")
	if code != 0 {
		t.Fatalf("code %d: %s", code, stderr)
	}
	until, _ := time.ParseInLocation("2006-01-02", "2026-08-13", time.Local)
	want := tb.SearchOpts{From: "link.com", Subject: "receipt", Folder: "account3://INBOX/Kvitteringer",
		Since: "2026-08-01", Until: until.Format(time.RFC3339), Limit: 7}
	if f.opts != want || f.query != "" {
		t.Errorf("opts %+v query %q, want %+v (until a plain date includes that day)", f.opts, f.query, want)
	}
}

func TestSearchDefaultsAndUsageErrors(t *testing.T) {
	f := &fake{}
	if code, _, _ := run(t, f, "search"); code != 0 || f.opts.Limit != 50 || f.opts.Until != "" {
		t.Errorf("code %d opts %+v, want limit 50 and no until", code, f.opts)
	}
	for _, args := range [][]string{
		{"search", "--bogus"},
		{"search", "extra"},
		{"search", "--limit", "x"},
		{"search", "--since", "not a date"},
		{"fulltext"},
		{"read"},
		{"read", "abc"},
		{"read", "1", "2"},
		{"download", "1", "1.2"},
		{"download", "1", "--out", "x"},
	} {
		if code, stdout, stderr := run(t, &fake{}, args...); code != 2 || stdout != "" || stderr == "" {
			t.Errorf("%v: code %d stdout %q stderr %q, want usage error", args, code, stdout, stderr)
		}
	}
}

func TestSearchOutput(t *testing.T) {
	f := &fake{
		page: tb.Page{Messages: []tb.Message{msg(1, 11, "a"), msg(2, 17, "b"), msg(3, 12, "c")}},
		atts: map[int][]tb.Attachment{
			1: {{Name: "Receipt-1.pdf", ContentType: "application/pdf", PartName: "1.3"}},
			2: {{Name: "logo.png", ContentType: "image/png", PartName: "1.2", ContentID: "logo"}},
		},
	}
	code, stdout, stderr := run(t, f, "search", "--from", "link.com")
	if code != 0 || stderr != "" {
		t.Fatalf("code %d stderr %q", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines: %s", len(lines), stdout)
	}
	var got []map[string]any
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not JSON: %s", l)
		}
		got = append(got, m)
	}
	// newest first; an embedded cid image is not an attachment
	for i, want := range []struct {
		id  float64
		has bool
	}{{2, false}, {3, false}, {1, true}} {
		if got[i]["id"] != want.id || got[i]["hasAttachments"] != want.has {
			t.Errorf("line %d: %v, want id %v hasAttachments %v", i, got[i], want.id, want.has)
		}
	}
	first := got[2]
	if first["folder"] != "account3://INBOX/Kvitteringer" || first["from"] != "Link <notifications@link.com>" ||
		first["subject"] != "a" || first["messageId"] != "ma" || first["date"] != "2026-08-11T10:00:00Z" {
		t.Errorf("shape: %v", first)
	}
	if to, ok := first["to"].([]any); !ok || len(to) != 1 || to[0] != "david@jobbi.no" {
		t.Errorf("to: %v", first["to"])
	}
	if cc, ok := first["cc"].([]any); !ok || len(cc) != 0 {
		t.Errorf("cc should be an empty array, got %v", first["cc"])
	}
}

func TestUntilNamedDayIncluded(t *testing.T) {
	now := time.Now()
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.Local).Format(time.RFC3339)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).Format(time.RFC3339)
	for until, want := range map[string]string{"today": tomorrow, "Yesterday": today, "7d": "7d", "": ""} {
		f := &fake{}
		run(t, f, "search", "--until", until)
		if f.opts.Until != want {
			t.Errorf("--until %q gave %q, want %q", until, f.opts.Until, want)
		}
	}
}

func TestSearchAttachmentLookupFailureWarns(t *testing.T) {
	f := &fake{page: tb.Page{Messages: []tb.Message{msg(1, 1, "a"), msg(2, 2, "b")}},
		attErr: map[int]error{2: errors.New("Message not found: 2")}}
	code, stdout, stderr := run(t, f, "search")
	if code != 0 || strings.Count(stdout, "\n") != 2 || !strings.Contains(stderr, "Message not found: 2") {
		t.Errorf("code %d stdout %q stderr %q", code, stdout, stderr)
	}
	// unknown, not false: the failed one is null, the other still false
	if !strings.Contains(stdout, `"id":2,`) || !strings.Contains(stdout, `"hasAttachments":null`) ||
		!strings.Contains(stdout, `"hasAttachments":false`) {
		t.Errorf("stdout %q, want hasAttachments null for 2 and false for 1", stdout)
	}
}

func TestSearchMoreWarns(t *testing.T) {
	f := &fake{page: tb.Page{Messages: []tb.Message{msg(1, 1, "a")}, HasMore: true}}
	code, stdout, stderr := run(t, f, "search", "--limit", "1")
	if code != 0 || strings.Count(stdout, "\n") != 1 || !strings.Contains(stderr, "--limit") {
		t.Errorf("code %d stdout %q stderr %q", code, stdout, stderr)
	}
}

func TestFulltext(t *testing.T) {
	f := &fake{page: tb.Page{Messages: []tb.Message{msg(4, 1, "x")}}}
	code, stdout, _ := run(t, f, "fulltext", "Sference", "receipt", "--since", "30d")
	if code != 0 || f.query != "Sference receipt" || f.opts.Since != "30d" || f.opts.Limit != 50 {
		t.Errorf("code %d query %q opts %+v", code, f.query, f.opts)
	}
	if !json.Valid([]byte(strings.TrimSpace(stdout))) {
		t.Errorf("not JSON: %s", stdout)
	}
}

func TestRead(t *testing.T) {
	f := &fake{full: tb.FullMessage{Message: msg(9, 11, "Your Sference receipt")}}
	f.full.Parts.Text, f.full.Parts.HTML = "t", "<p>h</p>"
	f.full.Parts.Attachments = []tb.Attachment{{Name: "Receipt-2807-6540.pdf", ContentType: "application/pdf", PartName: "1.3", Size: 57357}}
	code, stdout, stderr := run(t, f, "read", "9")
	if code != 0 || f.readID != 9 {
		t.Fatalf("code %d id %d: %s", code, f.readID, stderr)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("not JSON: %s", stdout)
	}
	if got["id"] != 9.0 || got["subject"] != "Your Sference receipt" || got["text"] != "t" || got["html"] != "<p>h</p>" ||
		got["folder"] != "account3://INBOX/Kvitteringer" {
		t.Errorf("shape: %v", got)
	}
	atts, _ := got["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("attachments: %v", got["attachments"])
	}
	want := map[string]any{"part": "1.3", "name": "Receipt-2807-6540.pdf", "type": "application/pdf", "size": 57357.0}
	for k, v := range want {
		if atts[0].(map[string]any)[k] != v {
			t.Errorf("attachment %s = %v, want %v", k, atts[0].(map[string]any)[k], v)
		}
	}
}

func TestReadNoAttachmentsIsEmptyArray(t *testing.T) {
	f := &fake{full: tb.FullMessage{Message: msg(9, 11, "s")}}
	_, stdout, _ := run(t, f, "read", "9")
	if !strings.Contains(stdout, `"attachments":[]`) {
		t.Errorf("want empty attachments array: %s", stdout)
	}
}

func TestDownload(t *testing.T) {
	out := filepath.Join(t.TempDir(), "r.pdf")
	f := &fake{}
	code, stdout, stderr := run(t, f, "download", "9", "1.3", "--out", out)
	if code != 0 {
		t.Fatalf("code %d: %s", code, stderr)
	}
	if f.dl[0] != "1.3" || f.dl[1] != out {
		t.Errorf("download %v", f.dl)
	}
	var got struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got.Path != out || got.Size != 8 {
		t.Errorf("output %q (%v)", stdout, err)
	}
}

func TestUnreachable(t *testing.T) {
	f := &fake{ensureErr: errors.New("Thunderbird not reachable")}
	code, stdout, stderr := run(t, f, "read", "9")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "Thunderbird not reachable") {
		t.Errorf("code %d stdout %q stderr %q", code, stdout, stderr)
	}
}
