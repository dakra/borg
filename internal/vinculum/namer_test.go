package vinculum

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
)

// naming is a model's API that answers every request alike.
type naming struct {
	mu     sync.Mutex
	status int
	body   string
	after  time.Duration
	asked  []string // of each request: its key and what it sent
}

func (n *naming) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sent, _ := io.ReadAll(r.Body)
	n.mu.Lock()
	n.asked = append(n.asked, r.Header.Get("x-api-key")+" "+string(sent))
	status, body, after := n.status, n.body, n.after
	n.mu.Unlock()
	select {
	case <-time.After(after):
	case <-r.Context().Done():
		return
	}
	w.WriteHeader(status)
	io.WriteString(w, body)
}

// answers sets what the API answers from now on, and after how long.
func (n *naming) answers(status int, body string, after time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.status, n.body, n.after = status, body, after
}

// last returns how many requests came, and the last of them.
func (n *naming) last() (int, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.asked) == 0 {
		return 0, ""
	}
	return len(n.asked), n.asked[len(n.asked)-1]
}

func TestADirectiveIsNamedByTheCubesNamer(t *testing.T) {
	c := newCube(t)
	n := &naming{}
	server := httptest.NewServer(n)
	defer server.Close()
	says := func(text string) {
		n.answers(http.StatusOK, fmt.Sprintf(`{"content": [{"type": "text", "text": %q}], "stop_reason": "end_turn"}`, text), 0)
	}
	c.subscriptions(fmt.Sprintf(`namer = "haiku"

[[api]]
name = "haiku"
url = %q
model = "claude-haiku-5-5"
key = "sk-one"

[[api]]
name = "work"
url = %q
model = "anthropic.claude-haiku-5-5"
key = "sk-work"
`, server.URL, server.URL))
	day := c.srv.now().Format("2006-01-02") + "-"

	// The model reads the words, and what it answers is made a name.
	says("Name directives, with a model!\n")
	started := c.new(api.NewRequest{Words: "The name should not be its first words."})
	if started.Directive != day+"name-directives-with-a-model" || started.Text != "" {
		t.Errorf("a directive without a name is %s, with the note %q", started.Directive, started.Text)
	}
	if count, asked := n.last(); count != 1 || !strings.HasPrefix(asked, "sk-one ") || !strings.Contains(asked, `"model":"claude-haiku-5-5"`) ||
		!strings.Contains(asked, "The name should not be its first words.") {
		t.Errorf("the namer was asked %d times, last %s", count, asked)
	}

	// A name that the Queen gives is the name.
	if started := c.new(api.NewRequest{Name: "mine", Words: "Something else."}); started.Directive != day+"mine" {
		t.Errorf("a directive with a name is %s", started.Directive)
	}
	if count, _ := n.last(); count != 1 {
		t.Errorf("for a directive with a name the namer was asked")
	}

	// A cube names another of the APIs, or none.
	c.uses("namer = \"work\"\n")
	says("for-work")
	if started := c.new(api.NewRequest{Words: "Something for work."}); started.Directive != day+"for-work" {
		t.Errorf("under the cube's own namer a directive is %s", started.Directive)
	}
	if count, asked := n.last(); count != 2 || !strings.HasPrefix(asked, "sk-work ") || !strings.Contains(asked, `"model":"anthropic.claude-haiku-5-5"`) {
		t.Errorf("the cube's own namer was asked %d times, last %s", count, asked)
	}
	c.uses("namer = \"\"\n")
	if started := c.new(api.NewRequest{Words: "Plain first words."}); started.Directive != day+"plain-first-words" || started.Text != "" {
		t.Errorf("in a cube without a namer a directive is %s, with the note %q", started.Directive, started.Text)
	}
	if count, _ := n.last(); count != 2 {
		t.Errorf("in a cube without a namer the namer was asked")
	}

	// A directive that is refused for something else asks no namer.
	c.uses("")
	for want, req := range map[string]api.NewRequest{
		"is not in the working tree of a git repository": {Words: "In a worktree.", Dir: c.work, Workspace: "worktree"},
		`unknown grant "fly"`:                            {Words: "With a grant.", Dir: c.work, Grants: []string{"fly"}},
		"give the directive a name or first words":       {Words: "…?!", Dir: c.work},
	} {
		if code, why := c.refused("block:queen", "/v1/new", req); code != http.StatusBadRequest || !strings.Contains(why, want) {
			t.Errorf("want a refusal with %q, got %d %q", want, code, why)
		}
	}
	if count, _ := n.last(); count != 2 {
		t.Errorf("for directives that were refused the namer was asked")
	}

	// A namer that gives no name, or none in time, leaves the directive
	// its first words, and the Queen is told why.
	const note = "It is named by its first words, as the namer haiku gave no name: "
	for words, tc := range map[string]struct {
		status   int
		body     string
		id, note string
	}{
		"Fix the login page.": {
			http.StatusUnauthorized, `{"type": "error", "error": {"type": "authentication_error", "message": "invalid x-api-key"}}`,
			"fix-the-login-page", "401 Unauthorized: invalid x-api-key",
		},
		"Tidy the tests.": {
			http.StatusOK, `{"content": [{"type": "text", "text": "…?!"}], "stop_reason": "end_turn"}`,
			"tidy-the-tests", `"…?!" holds no word`,
		},
	} {
		n.answers(tc.status, tc.body, 0)
		started := c.new(api.NewRequest{Words: words})
		if started.Directive != day+tc.id || started.Text != note+tc.note {
			t.Errorf("after %d %s the directive is %s, with the note %q", tc.status, tc.body, started.Directive, started.Text)
		}
	}
	c.srv.NamerWait = 50 * time.Millisecond
	n.answers(http.StatusOK, `{"content": [{"type": "text", "text": "too-late"}]}`, time.Minute)
	if started := c.new(api.NewRequest{Words: "Wait for nothing."}); started.Directive != day+"wait-for-nothing" ||
		!strings.HasPrefix(started.Text, note) || !strings.HasSuffix(started.Text, "context deadline exceeded") {
		t.Errorf("after a namer that takes too long the directive is %s, with the note %q", started.Directive, started.Text)
	}
}
