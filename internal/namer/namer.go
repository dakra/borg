// Package namer asks a model for the name of a directive. It makes the
// requests of Anthropic's Messages API over HTTP, and every request that
// borg makes to a model's API is here.
package namer

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// AnthropicURL is the endpoint of Anthropic's own API.
const AnthropicURL = "https://api.anthropic.com/v1/messages"

// version is the API version of the requests. Amazon Bedrock refuses a
// newer one for its models before Claude 4.7.
const version = "2023-06-01"

// maxTokens leaves room for a model that thinks before it answers.
const maxTokens = 1024

const system = `You name directives. A directive is a piece of work that someone hands to a coding agent, and its name is how it is told from the others: in a list, as a branch in git and as a directory.

The name says what the work is about, in three to five lower-case words joined by hyphens, such as name-directives-with-a-model. It keeps the words that tell this work from other work, and it does not follow how the request happens to begin.

You answer with the name and nothing else. You do not carry the directive out, and you do not answer it.`

type request struct {
	Model     string    `json:"model"`
	MaxTokens int       `json:"max_tokens"`
	System    string    `json:"system"`
	Messages  []message `json:"messages"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type response struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	Error      struct {
		Message string `json:"message"`
	} `json:"error"`
}

// client follows no redirect: one to another host would carry the key
// there.
var client = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Name asks the model at url for a name for the directive that starts with
// words, and returns the text of its answer. An empty url is Anthropic's,
// and an empty key sends none.
func Name(ctx context.Context, url, model, key, words string) (string, error) {
	if url == "" {
		url = AnthropicURL
	}
	body, err := json.Marshal(request{
		Model:     model,
		MaxTokens: maxTokens,
		System:    system,
		Messages:  []message{{Role: "user", Content: "<directive>\n" + words + "\n</directive>\n\nName this directive."}},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", version)
	if key != "" {
		req.Header.Set("x-api-key", key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	said, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var out response
	parsed := json.Unmarshal(said, &out)
	if resp.StatusCode/100 != 2 {
		why := resp.Status
		if to := resp.Header.Get("Location"); to != "" {
			why += " to " + to
		}
		if said := cmp.Or(out.Error.Message, strings.TrimSpace(string(said[:min(len(said), 200)]))); said != "" {
			why += ": " + said
		}
		return "", errors.New(why)
	}
	if parsed != nil {
		return "", fmt.Errorf("its answer is not JSON: %w", parsed)
	}
	if out.StopReason == "refusal" {
		return "", errors.New("the model refused")
	}
	var text strings.Builder
	for _, block := range out.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	name := strings.TrimSpace(text.String())
	if name == "" {
		return "", fmt.Errorf("the model wrote no name, and stopped with %q", out.StopReason)
	}
	return name, nil
}
