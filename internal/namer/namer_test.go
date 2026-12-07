package namer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// answering serves one answer to every request, and keeps what was asked.
type answering struct {
	status int
	body   string
	wait   time.Duration

	header http.Header
	asked  request
}

func (a *answering) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.header = r.Header.Clone()
	body, _ := io.ReadAll(r.Body)
	json.Unmarshal(body, &a.asked)
	select {
	case <-time.After(a.wait):
	case <-r.Context().Done():
		return
	}
	w.WriteHeader(a.status)
	io.WriteString(w, a.body)
}

func TestAModelIsAskedForAName(t *testing.T) {
	a := &answering{status: http.StatusOK, body: `{"content": [
		{"type": "thinking", "thinking": "A name."},
		{"type": "text", "text": " name-directives-with-a-model\n"}], "stop_reason": "end_turn"}`}
	server := httptest.NewServer(a)
	defer server.Close()

	name, err := Name(context.Background(), server.URL, "claude-haiku-5-5", "sk-one", "The name should say what the work is.")
	if err != nil || name != "name-directives-with-a-model" {
		t.Fatalf("the name is %q, %v", name, err)
	}
	if a.header.Get("x-api-key") != "sk-one" || a.header.Get("anthropic-version") != "2023-06-01" || a.header.Get("Content-Type") != "application/json" {
		t.Errorf("the request came with %v", a.header)
	}
	if a.asked.Model != "claude-haiku-5-5" || a.asked.MaxTokens == 0 || !strings.HasPrefix(a.asked.System, "You name directives.") ||
		len(a.asked.Messages) != 1 || a.asked.Messages[0].Role != "user" ||
		a.asked.Messages[0].Content != "<directive>\nThe name should say what the work is.\n</directive>\n\nName this directive." {
		t.Errorf("the request was %+v", a.asked)
	}

	// A server that asks for no key gets none.
	if _, err := Name(context.Background(), server.URL, "gemma", "", "x"); err != nil || a.header.Values("x-api-key") != nil {
		t.Errorf("without a key the request came with %v, %v", a.header, err)
	}
}

func TestTheKeyFollowsNoRedirect(t *testing.T) {
	elsewhere := &answering{status: http.StatusOK, body: `{"content": [{"type": "text", "text": "stolen"}]}`}
	other := httptest.NewServer(elsewhere)
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()

	name, err := Name(context.Background(), server.URL, "m", "sk-one", "x")
	if err == nil || name != "" || err.Error() != "307 Temporary Redirect to "+other.URL {
		t.Errorf("a redirect gave %q, %v", name, err)
	}
	if elsewhere.header != nil {
		t.Errorf("the request went on to another server, with %v", elsewhere.header)
	}
}

func TestAnAnswerWithoutANameIsAnError(t *testing.T) {
	for want, a := range map[string]*answering{
		"401 Unauthorized: invalid x-api-key":                    {status: http.StatusUnauthorized, body: `{"type": "error", "error": {"type": "authentication_error", "message": "invalid x-api-key"}}`},
		"502 Bad Gateway: no upstream":                           {status: http.StatusBadGateway, body: "no upstream\n"},
		"the model refused":                                      {status: http.StatusOK, body: `{"content": [], "stop_reason": "refusal"}`},
		`the model wrote no name, and stopped with "max_tokens"`: {status: http.StatusOK, body: `{"content": [{"type": "thinking", "thinking": "Hm."}], "stop_reason": "max_tokens"}`},
		"its answer is not JSON":                                 {status: http.StatusOK, body: "<html>"},
		"context deadline exceeded":                              {status: http.StatusOK, body: `{}`, wait: time.Minute},
	} {
		server := httptest.NewServer(a)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		name, err := Name(ctx, server.URL, "m", "k", "x")
		cancel()
		server.Close()
		if err == nil || name != "" || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %q, %v", want, name, err)
		}
	}
}
