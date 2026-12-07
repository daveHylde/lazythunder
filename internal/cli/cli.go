// Package cli is lazythunder's non-interactive JSON interface for scripts and
// agents: search, fulltext, read and download over the hub socket.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/daveHylde/lazythunder/internal/tb"
)

// Mail is the part of tb.Client the CLI uses.
type Mail interface {
	Ensure(ctx context.Context, progress func(string)) error
	Search(ctx context.Context, query string, o tb.SearchOpts) (tb.Page, error)
	Attachments(ctx context.Context, id int) ([]tb.Attachment, error)
	Read(ctx context.Context, id int) (tb.FullMessage, error)
	Download(ctx context.Context, id int, part, path string) error
}

var usages = map[string]string{
	"search":   "lazythunder search [--from S] [--subject S] [--folder ID] [--since D] [--until D] [--limit N]",
	"fulltext": "lazythunder fulltext QUERY... [--from S] [--subject S] [--folder ID] [--since D] [--until D] [--limit N]",
	"read":     "lazythunder read ID",
	"download": "lazythunder download ID PART --out FILE",
}

// Usage lists the CLI commands, one per line.
func Usage() string {
	var b strings.Builder
	for _, c := range []string{"search", "fulltext", "read", "download"} {
		b.WriteString(usages[c] + "\n")
	}
	return b.String()
}

// Is reports whether cmd is a CLI command.
func Is(cmd string) bool { _, ok := usages[cmd]; return ok }

type usageError struct{ error }

// Run runs the command in args[0] and returns the exit code: 0 ok, 1 failed
// (message on stderr), 2 bad usage. Output on stdout is JSON only.
func Run(ctx context.Context, m Mail, args []string, stdout, stderr io.Writer) int {
	cmd := args[0]
	err := dispatch(ctx, m, cmd, args[1:], stdout, stderr)
	var ue usageError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprintln(stdout, "usage: "+usages[cmd])
		return 0
	case errors.As(err, &ue):
		fmt.Fprintf(stderr, "lazythunder %s: %v\nusage: %s\n", cmd, ue.error, usages[cmd])
		return 2
	default:
		fmt.Fprintf(stderr, "lazythunder %s: %v\n", cmd, err)
		return 1
	}
}

func dispatch(ctx context.Context, m Mail, cmd string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // Run prints the error and usage
	var o tb.SearchOpts
	var out string
	switch cmd {
	case "search", "fulltext":
		fs.StringVar(&o.From, "from", "", "sender contains")
		fs.StringVar(&o.Subject, "subject", "", "subject contains")
		fs.StringVar(&o.Folder, "folder", "", "folder id, e.g. account3://INBOX/Kvitteringer")
		fs.StringVar(&o.Since, "since", "", "from this date")
		fs.StringVar(&o.Until, "until", "", "up to this date (a YYYY-MM-DD date is included)")
		fs.IntVar(&o.Limit, "limit", 50, "most messages")
	case "download":
		fs.StringVar(&out, "out", "", "file to write")
	}
	pos, err := parse(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{err}
	}
	switch cmd {
	case "search", "fulltext":
		query := strings.Join(pos, " ")
		if cmd == "search" && len(pos) > 0 {
			return usageError{fmt.Errorf("unexpected argument %q (search filters headers; use fulltext for words)", pos[0])}
		}
		if cmd == "fulltext" && strings.TrimSpace(query) == "" {
			return usageError{errors.New("missing query")}
		}
		if o.Limit < 1 {
			return usageError{errors.New("--limit must be at least 1")}
		}
		for _, d := range []string{o.Since, o.Until} {
			if _, err := tb.ParseDate(d, time.Now()); err != nil {
				return usageError{err}
			}
		}
		o.Until = inclusive(o.Until, time.Now())
		return search(ctx, m, cmd, query, o, stdout, stderr)
	case "read":
		if len(pos) != 1 {
			return usageError{errors.New("want one message id")}
		}
		id, err := msgID(pos[0])
		if err != nil {
			return err
		}
		return read(ctx, m, id, stdout, stderr)
	default: // download
		if len(pos) != 2 || out == "" {
			return usageError{errors.New("want a message id, a part name and --out")}
		}
		id, err := msgID(pos[0])
		if err != nil {
			return err
		}
		return download(ctx, m, id, pos[1], out, stdout, stderr)
	}
}

// parse parses flags anywhere among the positional arguments (flag stops at
// the first one).
func parse(fs *flag.FlagSet, args []string) (pos []string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		pos, args = append(pos, rest[0]), rest[1:]
	}
}

func msgID(s string) (int, error) {
	id, err := strconv.Atoi(s)
	if err != nil || id < 0 {
		return 0, usageError{fmt.Errorf("bad message id %q", s)}
	}
	return id, nil
}

var plainDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// inclusive turns an --until day (a date, today, yesterday) into the next
// local midnight, so the day itself is searched; other forms pass through.
func inclusive(until string, now time.Time) string {
	s := strings.ToLower(strings.TrimSpace(until))
	if !plainDate.MatchString(s) && s != "today" && s != "yesterday" {
		return until
	}
	t, err := tb.ParseDate(s, now)
	if err != nil {
		return until
	}
	return t.AddDate(0, 0, 1).Format(time.RFC3339)
}

func connect(ctx context.Context, m Mail, stderr io.Writer) error {
	return m.Ensure(ctx, func(s string) { fmt.Fprintln(stderr, "lazythunder:", s) })
}

// Msg is one search result line.
type Msg struct {
	ID             int       `json:"id"`
	Date           time.Time `json:"date"`
	From           string    `json:"from"`
	To             []string  `json:"to"`
	Cc             []string  `json:"cc"`
	Subject        string    `json:"subject"`
	Folder         string    `json:"folder"`
	MessageID      string    `json:"messageId"`
	HasAttachments *bool     `json:"hasAttachments"` // nil (null): the lookup failed
}

func shape(m tb.Message) Msg {
	return Msg{ID: m.ID, Date: m.Date, From: m.Author, To: nonNil(m.Recipients), Cc: nonNil(m.CcList),
		Subject: m.Subject, Folder: m.Folder.ID(), MessageID: m.HeaderMessageID}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// hasAttachments ignores pictures embedded in the HTML by content id (logos).
func hasAttachments(as []tb.Attachment) bool {
	return slices.ContainsFunc(as, func(a tb.Attachment) bool {
		return a.ContentID == "" || !strings.HasPrefix(strings.ToLower(a.ContentType), "image/")
	})
}

func search(ctx context.Context, m Mail, cmd, query string, o tb.SearchOpts, stdout, stderr io.Writer) error {
	if err := connect(ctx, m, stderr); err != nil {
		return err
	}
	page, err := m.Search(ctx, query, o)
	if err != nil {
		return err
	}
	ms := slices.Clone(page.Messages)
	slices.SortStableFunc(ms, func(a, b tb.Message) int { return b.Date.Compare(a.Date) })
	out := make([]Msg, len(ms))
	errs := make([]error, len(ms))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, msg := range ms {
		out[i] = shape(msg)
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			as, err := m.Attachments(ctx, msg.ID)
			if errs[i] = err; err == nil {
				has := hasAttachments(as)
				out[i].HasAttachments = &has
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil { // e.g. moved since the search: still list it
			fmt.Fprintf(stderr, "lazythunder %s: attachments of %d: %v\n", cmd, out[i].ID, err)
		}
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	for _, r := range out {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	if page.HasMore {
		fmt.Fprintf(stderr, "lazythunder %s: more than %d matches, some left out: narrow the search or raise --limit\n", cmd, o.Limit)
	}
	return nil
}

// Part is one attachment of a read message.
type Part struct {
	Part string `json:"part"`
	Name string `json:"name"`
	Type string `json:"type"`
	Size int    `json:"size"`
}

// Full is a read message.
type Full struct {
	ID          int       `json:"id"`
	Date        time.Time `json:"date"`
	From        string    `json:"from"`
	To          []string  `json:"to"`
	Cc          []string  `json:"cc"`
	Subject     string    `json:"subject"`
	Folder      string    `json:"folder"`
	MessageID   string    `json:"messageId"`
	Text        string    `json:"text"`
	HTML        string    `json:"html"`
	Attachments []Part    `json:"attachments"`
}

func read(ctx context.Context, m Mail, id int, stdout, stderr io.Writer) error {
	if err := connect(ctx, m, stderr); err != nil {
		return err
	}
	fm, err := m.Read(ctx, id)
	if err != nil {
		return err
	}
	s := shape(fm.Message)
	f := Full{ID: s.ID, Date: s.Date, From: s.From, To: s.To, Cc: s.Cc, Subject: s.Subject, Folder: s.Folder,
		MessageID: s.MessageID, Text: fm.Parts.Text, HTML: fm.Parts.HTML, Attachments: []Part{}}
	for _, a := range fm.Parts.Attachments {
		f.Attachments = append(f.Attachments, Part{Part: a.PartName, Name: a.Name, Type: a.ContentType, Size: a.Size})
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(f)
}

func download(ctx context.Context, m Mail, id int, part, out string, stdout, stderr io.Writer) error {
	if err := connect(ctx, m, stderr); err != nil {
		return err
	}
	if err := m.Download(ctx, id, part, out); err != nil {
		return err
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
	}{abs, st.Size()})
}
