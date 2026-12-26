// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	toolmcp "github.com/mutex-solutions/aiops-platform/plugins/tool-mcp"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
)

// Record writes what the scenario replays of an MCP server: its tool list and the answer to each call of
// scenario.yaml, asked at endpoint, with the credential token where it is not "". Where the pack has no
// turns of a model but those of an earlier recording it writes some by hand, which make those calls and then
// say that nothing was found. What an earlier recording has of a tool that is allowed no more is dropped. It
// returns the digest of the list, which the rows of the pack hold. No file has the credential.
func Record(ctx context.Context, dir, endpoint, token string, now time.Time) (string, error) {
	p := &pack{dir: dir}
	if err := p.readRows(); err != nil {
		return "", err
	}
	found, _ := fs.Glob(os.DirFS(dir), "fixtures/*/"+ScriptFile)
	if len(found) != 1 || !p.offers() {
		return "", fmt.Errorf("a recording needs a row of %s and one fixtures/<system>-<version>/%s, with calls that name each tool of allow", toolPlugin, ScriptFile)
	}
	at := filepath.Dir(filepath.Join(dir, filepath.FromSlash(found[0])))
	b, err := os.ReadFile(filepath.Join(at, ScriptFile))
	if err == nil {
		err = yaml.Unmarshal(b, &p.script)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", found[0], unpath(err))
	}
	c := &client{at: endpoint, token: token, http: &http.Client{Timeout: time.Minute}}
	var is struct {
		ServerInfo struct{ Name, Version string }
	}
	if err := c.call(ctx, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "aiopsctl", "version": Version}}, &is); err != nil {
		return "", err
	}
	if err := c.call(ctx, "notifications/initialized", nil, nil); err != nil {
		return "", err
	}
	var list [][]byte
	for cursor := ""; ; {
		var page struct {
			Tools      []json.RawMessage
			NextCursor string
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := c.call(ctx, "tools/list", params, &page); err != nil {
			return "", err
		}
		for _, t := range page.Tools {
			list = append(list, t)
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	whole := json.RawMessage(slices.Concat([]byte("["), bytes.Join(list, []byte(",")), []byte("]")))
	digest, err := toolmcp.Read(whole)
	if err != nil {
		return "", err
	}
	var l List
	if old, err := os.ReadFile(filepath.Join(at, ListFile)); err == nil {
		if err := json.Unmarshal(old, &l); err != nil {
			return "", fmt.Errorf("%s: %w", ListFile, err)
		}
	}
	if l.Names != nil { // the server has no open licence: its texts stay with it
		l = List{Names: slices.Sorted(maps.Keys(digest.Each))}
	} else {
		l.Tools = whole
		l.Attribution = cmp.Or(l.Attribution, fmt.Sprintf("The tool list of %s %s, as it answered on %s. Its texts are under the licence of that server, whose text the author of the pack puts beside this file as LICENSE.", is.ServerInfo.Name, is.ServerInfo.Version, now.UTC().Format(time.DateOnly)))
	}
	files := map[string]any{ListFile: l}
	var turns [][]llmproviders.ToolCall
	n, size := 0, 0
	for _, name := range allowedOf(p.rows) {
		var calls []Call
		for _, args := range p.script.Calls[toolmcp.NameOf(name)] {
			var answer json.RawMessage
			if err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &answer); err != nil {
				return "", fmt.Errorf("%s %s: %w", name, shown(args), err)
			}
			var said struct{ IsError bool }
			if err := json.Unmarshal(answer, &said); err != nil || said.IsError {
				return "", fmt.Errorf("%s %s is no successful call: %s", name, shown(args), answer)
			}
			calls = append(calls, Call{Arguments: args, Answer: answer})
			if n, size = n+1, size+len(answer); n == 1 || size > perTurn {
				turns, size = append(turns, nil), len(answer)
			}
			at := &turns[len(turns)-1]
			*at = append(*at, llmproviders.ToolCall{ID: fmt.Sprintf("call-%d", n), Name: toolmcp.NameOf(name), Arguments: shown(args)})
		}
		if calls == nil {
			return "", fmt.Errorf("%s: calls has none of the tool %s, which the pack offers", found[0], toolmcp.NameOf(name))
		}
		files[CallsDir+"/"+toolmcp.NameOf(name)+".json"] = calls
	}
	for name, v := range files {
		if err := write(filepath.Join(at, filepath.FromSlash(name)), v, token); err != nil {
			return "", err
		}
	}
	old, _ := filepath.Glob(filepath.Join(at, CallsDir, "*.json"))
	for _, f := range old {
		if files[CallsDir+"/"+filepath.Base(f)] == nil {
			if err := os.Remove(f); err != nil {
				return "", err
			}
		}
	}
	if own, err := ofAuthor(filepath.Join(at, CassetteFile)); err != nil {
		return "", err
	} else if !own {
		var b bytes.Buffer
		if err := errors.Join(byHand(turns).Write(&b), os.WriteFile(filepath.Join(at, CassetteFile), b.Bytes(), 0o644)); err != nil {
			return "", err
		}
	}
	return digest.Digest, nil
}

func allowedOf(rows []row) (out []string) {
	for _, r := range rows {
		out = append(out, allowed(r)...)
	}
	return out
}

func write(file string, v any, token string) error {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", " ")
	if err := e.Encode(v); err != nil {
		return err
	}
	text := b.String()
	if token != "" {
		text = secrets.Hide(text, token)
	}
	return errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(text), 0o644))
}

// perTurn is how many bytes of answers one written turn asks for, unless one answer alone has more: a model
// gets all the answers of a turn at once, and what it takes is bounded (contextTokens of the site).
const perTurn = 48 << 10

// note is in the header of the turns that the recorder writes, and tells them from those of an author.
const note = "Written by aiopsctl out of scenario.yaml; no output of a model is in it."

// ofAuthor reports whether the pack has turns of a model that the recorder did not write.
func ofAuthor(file string) (bool, error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	c, err := llmproviders.ReadCassette(f)
	return err != nil || c.Header.Note != note, nil // one that does not read is the author's to mend
}

// byHand are the turns of a model that nobody ran: the calls, and an answer in the form that rca-contract
// asks for. They name no request, so they answer whatever the release asks, and a new text of a persona
// makes no recording old.
func byHand(calls [][]llmproviders.ToolCall) *llmproviders.Cassette {
	turn := func(m llmproviders.Message, finish llmproviders.Finish) llmproviders.Interaction {
		m.Role = llmproviders.Assistant
		return llmproviders.Interaction{Completion: &llmproviders.CompletionTake{Response: &llmproviders.CompletionResponse{Model: "recorded", Message: m, Finish: finish,
			Usage: &llmproviders.Usage{InputTokens: 1, OutputTokens: 1}}}}
	}
	answer := `{"summary":"The pack was read once with each of its tools.","cause":"It is not known: this answer was written by hand and concludes nothing.",` +
		`"rootCause":{"kind":"unknown","names":[]},"evidence":[{"result":"r1","shows":"The first tool of the pack answers."}],"suspectChangeId":"","actionsTaken":["one call of each tool"],"confidence":0,"followUps":[]}`
	out := &llmproviders.Cassette{Header: llmproviders.CassetteHeader{Cassette: 1, Kind: llmproviders.CassetteKind, Note: note}}
	for _, some := range calls {
		out.Interactions = append(out.Interactions, turn(llmproviders.Message{ToolCalls: some}, llmproviders.FinishToolCalls))
	}
	out.Interactions = append(out.Interactions, turn(llmproviders.Message{Text: answer}, llmproviders.FinishStop))
	return out
}

// client asks an MCP server over Streamable HTTP, one request after the other.
type client struct {
	at, token, session string
	http               *http.Client
	n                  int
}

func (c *client) call(ctx context.Context, method string, params, to any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	if to != nil {
		c.n++
		msg["id"] = c.n
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodPost, c.at, strings.NewReader(shown(msg)))
	if err != nil {
		return err
	}
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Accept", "application/json, text/event-stream")
	if c.token != "" {
		q.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.session != "" {
		q.Header.Set("Mcp-Session-Id", c.session)
	}
	res, err := c.http.Do(q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	c.session = cmp.Or(res.Header.Get("Mcp-Session-Id"), c.session)
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<10))
		return fmt.Errorf("%s is answered %s: %s", method, res.Status, bytes.TrimSpace(b))
	}
	if to == nil {
		return nil
	}
	// The answer is the body, or the event of a stream that has the id.
	var answers [][]byte
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		lines := bufio.NewScanner(res.Body)
		lines.Buffer(nil, 16<<20)
		for lines.Scan() {
			if data, ok := bytes.CutPrefix(lines.Bytes(), []byte("data:")); ok {
				answers = append(answers, bytes.Clone(data))
			}
		}
		err = lines.Err()
	} else {
		var b []byte
		b, err = io.ReadAll(res.Body)
		answers = [][]byte{b}
	}
	if err != nil {
		return err
	}
	for _, b := range answers {
		var a struct {
			ID     json.Number
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if json.Unmarshal(b, &a) != nil || a.ID.String() != fmt.Sprint(c.n) {
			continue
		}
		if a.Error != nil {
			return fmt.Errorf("%s: %s", method, a.Error.Message)
		}
		return json.Unmarshal(a.Result, to)
	}
	return fmt.Errorf("%s has no answer", method)
}
