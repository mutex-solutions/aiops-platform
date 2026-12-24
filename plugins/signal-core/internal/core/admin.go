// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// actor is who asked for the call, "" where nobody did.
func actor(ctx context.Context) string {
	by, _ := identities.FromContext(ctx)
	return by.Subject()
}

func (t tokenRow) token() signals.Token {
	return signals.Token{ID: t.ID, Name: t.Name, CreatedBy: t.CreatedBy, CreatedAt: t.CreatedAt}
}

// maxName bounds the name of a token.
const maxName = 200

// errName refuses the name of a token.
var errName = errors.New("signal-core: the name of a token is 1 to 200 bytes with no control character")

func (v registry) CreateToken(ctx context.Context, name string) (signals.Token, string, error) {
	if name == "" || len(name) > maxName || strings.ContainsFunc(name, unicode.IsControl) {
		return signals.Token{}, "", errName
	}
	text, hash := signals.NewToken(tenantOf(ctx))
	t := tokenRow{ID: hash[:16], Hash: hash, Name: name, CreatedBy: actor(ctx), CreatedAt: v.r.clk.Now()}
	if err := v.r.in(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, addToken, t); err != nil {
			return err
		}
		return v.r.said(ctx, tx, "ingest_token.created", t.ID, map[string]string{"name": name})
	}); err != nil {
		return signals.Token{}, "", err
	}
	return t.token(), text, nil
}

func (v registry) RevokeToken(ctx context.Context, id string) error {
	return v.r.in(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, dropToken, ofID{id}); err != nil {
			return known(err)
		}
		return v.r.said(ctx, tx, "ingest_token.deleted", id, nil)
	})
}

func (v registry) Tokens(ctx context.Context) (out []signals.Token, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		rows, err := sql.ExecList(ctx, tx, listTokens, none{})
		for _, t := range rows {
			out = append(out, t.token())
		}
		return err
	})
	return out, err
}

// said writes what tx did to the audit chain of its tenant.
func (r *row) said(ctx context.Context, tx sql.Tx, action, object string, detail map[string]string) error {
	return r.audit.AppendTx(tx, audit.Record{Actor: actor(ctx), Action: action, Object: object, Detail: detail})
}

// last reads the last version of a map, the empty one of version 0 where there is none.
func last(ctx context.Context, tx sql.Tx, of ofMap) (signals.Map, error) {
	m := signals.Map{Kind: signals.MapKind(of.Kind), Row: of.Row}
	rows, err := sql.ExecList(ctx, tx, lastMap, of)
	if err != nil || len(rows) == 0 {
		return m, err
	}
	if err := json.Unmarshal([]byte(rows[0].Doc), &m); err != nil {
		return m, fmt.Errorf("signal-core: version %d of the %s map does not read: %w", rows[0].Version, of.Kind, err)
	}
	m.Version, m.By, m.At = int(rows[0].Version), rows[0].CreatedBy, rows[0].CreatedAt
	return m, nil
}

func (v registry) Map(ctx context.Context, kind signals.MapKind, row string) (m signals.Map, err error) {
	if err := (signals.Map{Kind: kind, Row: row}).Check(); err != nil {
		return m, err
	}
	err = v.r.in(ctx, func(tx sql.Tx) error { m, err = last(ctx, tx, ofMap{string(kind), row}); return err })
	return m, err
}

func (v registry) PutMap(ctx context.Context, m signals.Map) (signals.Map, error) {
	if err := m.Check(); err != nil {
		return signals.Map{}, err
	}
	next := m
	next.Version, next.By, next.At = m.Version+1, actor(ctx), v.r.clk.Now()
	doc, err := json.Marshal(next)
	if err != nil {
		return signals.Map{}, err
	}
	overtaken := false
	err = v.r.in(ctx, func(tx sql.Tx) error {
		now, err := last(ctx, tx, ofMap{string(m.Kind), m.Row})
		if err != nil {
			return err
		}
		if now.Version != m.Version {
			return signals.ErrStale
		}
		// The key of a version is unique, so of two writers at once one fails here.
		if _, err := sql.Exec(ctx, tx, addMap, mapRow{string(m.Kind), m.Row, int32(next.Version), string(doc), next.By, next.At}); err != nil {
			overtaken = true
			return err
		}
		return v.r.said(ctx, tx, "signal_map.written", strings.TrimSuffix(string(m.Kind)+"/"+m.Row, "/"), map[string]string{"version": strconv.Itoa(next.Version)})
	})
	if err != nil && overtaken {
		if now, nerr := v.Map(ctx, m.Kind, m.Row); nerr == nil && now.Version != m.Version {
			err = signals.ErrStale
		}
	}
	if err != nil {
		return signals.Map{}, err
	}
	return next, nil
}

// serveAdmin opens the routes of an operator, on the internal listener beside those of admin-api.
// Each asks for the permission that a write of a secret does: a token is one, and a map says which
// entity an alert is of.
func (r *row) serveAdmin(c *kernel.Context) error {
	v := registry{r}
	const at = "/v1/admin/signals/"
	for pattern, do := range map[string]func(*http.Request) (int, any, error){
		"GET " + at + "tokens": func(q *http.Request) (int, any, error) {
			list, err := v.Tokens(q.Context())
			return http.StatusOK, map[string]any{"tokens": append([]signals.Token{}, list...)}, err
		},
		"POST " + at + "tokens": func(q *http.Request) (int, any, error) {
			var in struct {
				Name string `json:"name"`
			}
			if err := decode(q, &in); err != nil {
				return 0, nil, err
			}
			t, text, err := v.CreateToken(q.Context(), in.Name)
			return http.StatusCreated, struct {
				signals.Token
				Text string `json:"token"`
			}{t, text}, err
		},
		"DELETE " + at + "tokens/{id}": func(q *http.Request) (int, any, error) {
			return http.StatusNoContent, nil, v.RevokeToken(q.Context(), q.PathValue("id"))
		},
		"GET " + at + "maps/{kind}": func(q *http.Request) (int, any, error) {
			m, err := v.Map(q.Context(), signals.MapKind(q.PathValue("kind")), q.URL.Query().Get("row"))
			return http.StatusOK, m, err
		},
		"PUT " + at + "maps/{kind}": func(q *http.Request) (int, any, error) {
			var in struct {
				Version int               `json:"version"`
				Labels  signals.LabelMap  `json:"labels"`
				Words   map[string]string `json:"words"`
			}
			if err := decode(q, &in); err != nil {
				return 0, nil, err
			}
			m, err := v.PutMap(q.Context(), signals.Map{Kind: signals.MapKind(q.PathValue("kind")), Row: q.URL.Query().Get("row"), Version: in.Version, Labels: in.Labels, Words: in.Words})
			return http.StatusOK, m, err
		},
	} {
		if err := r.routes.Handle(c, httpdef.Route{Listener: httpdef.Internal, Pattern: pattern, Permission: tenants.SecretsWrite, Handler: r.operator(do)}); err != nil && !errors.Is(err, httpdef.ErrListener) {
			return err
		}
	}
	return nil
}

// errBody refuses the body of a request of an operator.
var errBody = errors.New("the body is not the JSON object that the route takes")

func decode(q *http.Request, to any) error {
	d := json.NewDecoder(http.MaxBytesReader(nil, q.Body, 256<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(to); err != nil || d.More() {
		return errBody
	}
	return nil
}

func (r *row) operator(do func(*http.Request) (int, any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		code, out, err := do(q)
		says := ""
		if err != nil {
			says = err.Error()
		}
		switch {
		case err == nil:
		case errors.Is(err, errBody) || errors.Is(err, errName) || errors.Is(err, signals.ErrMap):
			code = http.StatusBadRequest
		case errors.Is(err, signals.ErrUnknown):
			code = http.StatusNotFound
		case errors.Is(err, signals.ErrStale):
			code = http.StatusConflict
		default:
			r.log.WarnContext(q.Context(), "a request of an operator failed", "route", q.Pattern, "error", err)
			code, says = http.StatusServiceUnavailable, "the store does not answer now"
			w.Header().Set("Retry-After", "5")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store") // the answer may hold a token
		w.WriteHeader(code)
		if err != nil {
			out = map[string]string{"error": says}
		}
		if out != nil {
			_ = json.NewEncoder(w).Encode(out)
		}
	})
}
