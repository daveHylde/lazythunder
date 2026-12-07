package tb

import (
	"net/mail"
	"strings"
	"testing"
)

func header(t *testing.T, raw string) mail.Header {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(raw + "\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	return m.Header
}

func TestReplyRecipients(t *testing.T) {
	own := []string{"Me@x.no"}
	for _, tc := range []struct {
		name, raw string
		all       bool
		to, cc    string
	}{
		{"reply to sender", "From: =?UTF-8?Q?P=C3=A5l?= <pal@y.no>\nTo: me@x.no, Bo <bo@z.no>", false, "Pål <pal@y.no>", ""},
		{"reply-to wins", "From: list@y.no\nReply-To: \"Doe, Jane\" <jane@y.no>\nTo: me@x.no", false, `"Doe, Jane" <jane@y.no>`, ""},
		{"reply all drops me and dupes", "From: Pål <pal@y.no>\nTo: me@x.no, Bo <bo@z.no>\nCc: pal@y.no, ca@z.no", true, "Pål <pal@y.no>, Bo <bo@z.no>", "ca@z.no"},
		{"reply all follows Mail-Followup-To", "From: pal@y.no\nTo: me@x.no\nCc: ca@z.no\nMail-Followup-To: dev@list.no", true, "dev@list.no", ""},
		{"own message goes to its recipients", "From: Me <me@x.no>\nTo: Bo <bo@z.no>\nCc: ca@z.no", false, "Bo <bo@z.no>", ""},
		{"own message reply all", "From: me@x.no\nTo: Bo <bo@z.no>\nCc: ca@z.no", true, "Bo <bo@z.no>", "ca@z.no"},
		{"unparsable sender leaves it to Thunderbird", "From: <<broken\nTo: Bo <bo@z.no>", false, "", ""},
		{"only cc left moves to To", "From: me@x.no\nCc: ca@z.no", true, "ca@z.no", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to, cc := ReplyRecipients(header(t, tc.raw), tc.all, own)
			if to != tc.to || cc != tc.cc {
				t.Fatalf("got to=%q cc=%q, want to=%q cc=%q", to, cc, tc.to, tc.cc)
			}
		})
	}
}
