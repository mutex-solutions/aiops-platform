// SPDX-License-Identifier: Apache-2.0

package slackapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"github.com/slack-go/slack"
	"github.com/slack-go/slack/socketmode"
)

// Socket is a connection of Socket Mode (06-c3-chatops-oncall.md section 5.1). The app-level token opens it
// from here, so what comes over it is of Slack.
type Socket struct {
	HTTP        *http.Client
	Dial        func(ctx context.Context, network, address string) (net.Conn, error)
	Site, Token string
	// Take gets each envelope. It returns at once and calls ack once the envelope is durable, or not to be
	// kept: Slack sends one that is not acknowledged again.
	Take func(Envelope, func() error)
	// Go runs work of the row that has the connection.
	Go func(name string, work func(context.Context) error)
	// Says hears that the connection stands, with no error, or why it does not. slack-go tries again.
	Says func(error)
}

// Envelope is one thing that Slack sends, as it is sent.
type Envelope struct {
	Kind    Kind
	ID      string // of the envelope
	Payload json.RawMessage
}

// Kind says what the payload of an envelope is.
type Kind string

// The kinds.
const (
	Event       Kind = "events_api"
	Command     Kind = "slash_commands"
	Interaction Kind = "interactive"
)

const (
	maxFrame  = 4 << 20 // bytes of one frame from Slack
	handshake = 15 * time.Second
	writes    = 32 << 10 // Slack puts no frames together, and an answer has less than this
)

// Listen keeps the connection until ctx ends, and opens it again as often as Slack closes it. It returns an
// error where Slack does not take the token.
func (s Socket) Listen(ctx context.Context) error {
	base := New(s.HTTP, s.Site, "").raw
	c := socketmode.New(slack.New("", slack.OptionHTTPClient(s.HTTP), slack.OptionAPIURL(base), slack.OptionAppLevelToken(s.Token), silent()),
		socketmode.OptionDialer(&websocket.Dialer{NetDialContext: s.Dial, HandshakeTimeout: handshake, WriteBufferSize: writes}), socketmode.OptionReadLimit(maxFrame))
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan error, 1)
	s.Go("the connection to Slack", func(context.Context) error { ended <- c.RunContext(ctx); return nil })
	for {
		select {
		case err := <-ended:
			return cmp.Or(ctx.Err(), said(err), errors.New("slack: the connection has ended"))
		case e := <-c.Events:
			switch e.Type {
			case socketmode.EventTypeHello:
				s.Says(nil)
			case socketmode.EventTypeConnectionError:
				if failed, ok := e.Data.(*slack.ConnectionErrorEvent); ok {
					s.Says(said(failed.ErrorObj))
				}
			case socketmode.EventTypeErrorBadMessage:
				s.Says(errors.New("slack: an envelope is of a form that nobody knows, and is not taken"))
			case socketmode.EventTypeEventsAPI, socketmode.EventTypeSlashCommand, socketmode.EventTypeInteractive:
				if r := e.Request; r != nil {
					s.Take(Envelope{Kind(r.Type), r.EnvelopeID, r.Payload}, func() error { return c.AckCtx(ctx, r.EnvelopeID, nil) })
				}
			}
		}
	}
}
