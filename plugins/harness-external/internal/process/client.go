// SPDX-License-Identifier: Apache-2.0

// Package process drives the process of harness-external. This file has its HTTP interface, as far as the
// adapter uses it, run.go the runs. Both were written from the source of the release Version.
package process

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

const (
	// Version is the pinned release of the upstream. Another one is another reading of ADR-003.
	Version = "0.46.0"
	// RunHeader names the run of a request, for the process to hand on to tools-mcp-facade.
	RunHeader = "X-Aiops-Run"
	// FacadeToolset is the name of tools-mcp-facade in the settings of the process.
	FacadeToolset = "aiops-tools"

	base     = "http://harness-sidecar" // the transport dials what sidecars names
	maxInfo  = 4 << 20
	maxEvent = 32 << 20
)

// EntryOf is the name of the entry of the model list for a tenant and a tier. The process serves a request
// that names an entry it does not have with another one, so a name says whose key it holds.
func EntryOf(tenant string, t llm.Tier) string { return "aiops-" + tenant + "-" + string(t) }

type info struct {
	Version  string    `json:"version"`
	Models   []string  `json:"models"`
	Toolsets []toolset `json:"toolsets"`
}

type toolset struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Status  string `json:"status"`
	Tools   int    `json:"tool_count"`
}

// Ready asks the process what it is, and returns what differs from what the row was set up for: another
// release, a toolset that is enabled or failed where none may be, or another list than the recorded one, and
// a model list with an entry that is not the one of the tenant. tenant is "" where nobody knows it yet.
func Ready(ctx context.Context, h *Harness, tenant string) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/info?detail=full", nil)
	if err != nil {
		return err
	}
	got, err := h.HTTP.Do(r)
	if err != nil {
		return fmt.Errorf("the process does not answer: %w", err)
	}
	defer func() { _ = got.Body.Close() }()
	var is info
	b, err := io.ReadAll(io.LimitReader(got.Body, maxInfo))
	if err != nil || got.StatusCode != http.StatusOK || json.Unmarshal(b, &is) != nil {
		return fmt.Errorf("the process does not say what it is: status %d", got.StatusCode)
	}
	if is.Version != Version || len(is.Toolsets) == 0 {
		return fmt.Errorf("the process is the release %.40q, with %d toolsets; the row drives %s and needs their list", is.Version, len(is.Toolsets), Version)
	}
	want := map[string]int{}
	for name, tools := range h.Native {
		want[name] = len(tools)
	}
	if h.Facade {
		want[FacadeToolset] = -1
	}
	var differs []string
	for _, t := range is.Toolsets {
		n, ok := want[t.Name]
		on := t.Enabled || t.Status == "enabled" || t.Status == "failed"
		switch {
		case !on: // one that is wanted stays in want
			continue
		case !ok:
			differs = append(differs, fmt.Sprintf("%.60q is %.20s and may not be", t.Name, t.Status))
		case t.Status != "enabled":
			differs = append(differs, fmt.Sprintf("%q is %.20s", t.Name, t.Status))
		case n >= 0 && n != t.Tools:
			differs = append(differs, fmt.Sprintf("%q has %d tools, recorded are %d", t.Name, t.Tools, n))
		}
		delete(want, t.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		differs = append(differs, fmt.Sprintf("%q is not enabled", name))
	}
	if tenant != "" {
		if entry := EntryOf(tenant, h.Tier); !slices.Contains(is.Models, entry) || h.Tenant != "" && len(is.Models) != 1 {
			differs = append(differs, fmt.Sprintf("its model list has %d entries and has to have the one entry %s", len(is.Models), entry))
		}
	}
	if len(differs) > 0 {
		return fmt.Errorf("the settings of the process are not those of the row: %s", strings.Join(differs, "; "))
	}
	return nil
}

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Mode        string          `json:"mode"`
}

type toolResult struct {
	ID     string `json:"tool_call_id"`
	Name   string `json:"tool_name"`
	Result string `json:"result"`
}

// request is one request for a chat. Those of a run in which the process waits for a result are several.
type request struct {
	Ask     string          `json:"ask"`
	Stream  bool            `json:"stream"`
	Model   string          `json:"model"`
	System  string          `json:"additional_system_prompt,omitempty"`
	History json.RawMessage `json:"conversation_history,omitempty"`
	Tools   []tool          `json:"frontend_tools,omitempty"`
	Results []toolResult    `json:"frontend_tool_results,omitempty"`
}

// pending is a call that the process waits for.
type pending struct {
	ID   string          `json:"tool_call_id"`
	Name string          `json:"tool_name"`
	Args json.RawMessage `json:"arguments"`
}

// event is one of the stream. Data has the fields of every kind of event that the adapter reads.
type event struct {
	name string
	data struct {
		Analysis  *string           `json:"analysis"`
		Content   *string           `json:"content"`
		History   json.RawMessage   `json:"conversation_history"`
		Pending   []pending         `json:"pending_frontend_tool_calls"`
		Approvals []json.RawMessage `json:"pending_approvals"`
		Metadata  struct {
			Usage *struct {
				Prompt     int64 `json:"prompt_tokens"`
				Completion int64 `json:"completion_tokens"`
				Cached     int64 `json:"cached_tokens"`
			} `json:"usage"`
			Finish string `json:"finish_reason"`
		} `json:"metadata"`
		// Of a tool.
		ID      string `json:"tool_call_id"`
		Tool    string `json:"tool_name"`
		Toolset string `json:"toolset_name"`
		Result  struct {
			Status string          `json:"status"`
			Data   string          `json:"data"`
			Error  string          `json:"error"`
			Params json.RawMessage `json:"params"`
		} `json:"result"`
		// Of an error.
		Code    int    `json:"error_code"`
		Message string `json:"description"`
	}
}

// chat makes one request and hands each event to on as it comes.
func (h *Harness) chat(ctx context.Context, run string, q *request, on func(*event) error) error {
	b, err := json.Marshal(q)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/chat", bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(RunHeader, run)
	got, err := h.HTTP.Do(r)
	if err != nil {
		return fmt.Errorf("the process does not answer: %w", err)
	}
	defer func() { _ = got.Body.Close() }()
	if got.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(got.Body, 64<<10))
		if got.StatusCode == http.StatusTooManyRequests {
			return overloaded()
		}
		return refusal(string(b), fmt.Errorf("the process refuses the request with status %d: %s", got.StatusCode, clip(string(b))))
	}
	in, name := bufio.NewScanner(got.Body), ""
	in.Buffer(nil, maxEvent)
	for in.Scan() {
		if v, ok := strings.CutPrefix(in.Text(), "event: "); ok {
			name = v
		} else if v, ok := strings.CutPrefix(in.Text(), "data: "); ok {
			e := &event{name: name}
			if err := json.Unmarshal([]byte(v), &e.data); err != nil {
				return fmt.Errorf("an event %.40q of the process does not read", name)
			}
			if name == "error" {
				if e.data.Code == 5204 {
					return overloaded()
				}
				return refusal(e.data.Message, fmt.Errorf("the process ended the run with the error %d: %s", e.data.Code, clip(e.data.Message)))
			}
			if err := on(e); err != nil {
				return err
			}
		}
	}
	if err := in.Err(); err != nil {
		return fmt.Errorf("the stream of the process broke: %w", err)
	}
	return nil
}

func overloaded() error {
	return &llmproviders.Overloaded{RetryAfter: 30 * time.Second, Reason: "the process of the harness gave up on a model that is overloaded"}
}

func clip(s string) string { return strings.ToValidUTF8(s[:min(len(s), 300)], "") }

// refusal is the refusal of the gateway that text repeats, or err. The process passes on what the gateway
// said to it, which is the text of the errors of llm, and nothing else of them.
func refusal(text string, err error) error {
	for _, name := range []string{llm.CapSteps, llm.CapInputTokens, llm.CapOutputTokens, llm.CapDeadline, llm.CapContext} {
		if head, _, _ := strings.Cut((&llm.Cap{Name: name, Limit: "\x00"}).Error(), "\x00"); strings.Contains(text, head) {
			return errors.Join(err, &llm.Cap{Name: name})
		}
	}
	if strings.Contains(text, "llm: the budget of the day") {
		return errors.Join(err, &llm.Budget{Unit: llm.Runs})
	}
	for _, is := range []error{llm.ErrPaused, llm.ErrSuspended} {
		if strings.Contains(text, is.Error()) {
			return errors.Join(err, is)
		}
	}
	if strings.Contains(text, llm.ErrNoRun.Error()) {
		return errors.Join(err, harnesses.ErrEnded)
	}
	return err
}
