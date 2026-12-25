// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"syscall"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Relay is how a relay is reached.
type Relay struct {
	Host string
	Port int    // 0 for that of TLS
	TLS  string // starttls, implicit or none
	// Login is what is shown to the relay, nil for nothing.
	Login smtp.Auth
}

// Port is the port that a value of Relay.TLS has by convention, 0 for no such value.
func Port(mode string) int {
	switch mode {
	case "starttls":
		return 587
	case "implicit":
		return 465
	case "none":
		return 25
	}
	return 0
}

// Mail is a mail with its envelope. Helo is the name that the sender has for itself.
type Mail struct {
	Helo, From string
	To         []string
	Text       []byte
}

// Refusal is the answer of a relay to one address: At is its place in Mail.To.
type Refusal struct{ At, Code int }

// ForNow reports whether the relay may take the address later.
func (r Refusal) ForNow() bool { return r.Code/100 != 5 }

// Deliver hands m to r and returns the addresses that r refuses, while the others have the mail.
// With an error nobody has it, and where r refuses every address they are all returned and it is
// notifiers.ErrAddress. A relay may end the talk at an address, with 421. The others then have a
// talk without it, and where nobody has it then, that is a failure of the relay.
//
// ponytail: one connection for each mail. Keep it for the next one when a run shows that a relay
// limits the connections.
func Deliver(ctx context.Context, d dialer.Dialer, r Relay, m Mail) (refused []Refusal, err error) {
	raw, err := d.DialContext(ctx, "tcp", net.JoinHostPort(r.Host, strconv.Itoa(cmp.Or(r.Port, Port(r.TLS)))))
	if err != nil {
		return nil, failure("connection", err)
	}
	defer raw.Close()
	line := &bounded{raw, ctx}
	conn, secure := net.Conn(line), &tls.Config{ServerName: r.Host}
	if r.TLS == "implicit" {
		conn = tls.Client(conn, secure)
	}
	c, err := smtp.NewClient(conn, r.Host)
	if err != nil {
		return nil, failure("greeting", err)
	}
	if err := c.Hello(m.Helo); err != nil {
		return nil, failure("EHLO", err)
	}
	if r.TLS == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return nil, errors.New("the relay offers no STARTTLS, and tls asks for it: nothing is sent in the clear")
		}
		if err := c.StartTLS(secure); err != nil {
			return nil, failure("STARTTLS", err)
		}
	}
	if r.Login != nil {
		if err := c.Auth(r.Login); err != nil {
			return nil, failure("login", err)
		}
	}
	if err := c.Mail(m.From); err != nil {
		return nil, failure("sender", err)
	}
	for at, to := range m.To {
		var reply *textproto.Error
		switch err := c.Rcpt(to); {
		case errors.As(err, &reply) && reply.Code == 421:
			if len(m.To) == 1 {
				return []Refusal{{0, reply.Code}}, failure("recipient", err)
			}
			m.To = slices.Delete(slices.Clone(m.To), at, at+1)
			refused, rest := Deliver(ctx, d, r, m)
			if errors.Is(rest, notifiers.ErrAddress) { // nobody has it, and the relay is not well
				rest = failure("recipient", err)
			}
			for i := range refused {
				if refused[i].At >= at {
					refused[i].At++
				}
			}
			return append(refused, Refusal{at, reply.Code}), rest
		case errors.As(err, &reply):
			refused = append(refused, Refusal{at, reply.Code})
			if len(refused) == len(m.To) {
				return refused, fmt.Errorf("%w: %w", notifiers.ErrAddress, failure("recipient", err))
			}
		case err != nil:
			return nil, failure("recipient", err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return nil, failure("message", err)
	}
	_, err = w.Write(m.Text)
	if err = cmp.Or(err, w.Close()); err != nil {
		return nil, failure("message", err)
	}
	// The relay has the mail, whatever it answers now.
	bye, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	line.ctx = bye
	_ = c.Quit()
	return refused, nil
}

// bounded is a connection whose reads and writes end with ctx, which net/smtp does not know. It
// looks at ctx every step, so nothing has to run beside a call.
type bounded struct {
	net.Conn
	ctx context.Context
}

const step = 50 * time.Millisecond

func (b *bounded) Read(p []byte) (int, error) {
	for {
		n, err := b.try(b.SetReadDeadline, b.Conn.Read, p)
		if n > 0 || err != nil || len(p) == 0 {
			return n, err
		}
	}
}

func (b *bounded) Write(p []byte) (n int, err error) {
	for n < len(p) && err == nil {
		var more int
		more, err = b.try(b.SetWriteDeadline, b.Conn.Write, p[n:])
		n += more
	}
	return n, err
}

// try makes one call that takes a step at most. The end of the step is no error.
func (b *bounded) try(until func(time.Time) error, call func([]byte) (int, error), p []byte) (int, error) {
	if err := cmp.Or(b.ctx.Err(), until(time.Now().Add(step))); err != nil {
		return 0, err
	}
	n, err := call(p)
	var late net.Error
	if errors.As(err, &late) && late.Timeout() {
		err = nil
	}
	return n, err
}

// failure says which step the relay refused, or why it did not answer. The text of a reply may
// hold the address of a person or the name of the login, so its code alone is kept.
func failure(step string, err error) error {
	var (
		reply   *textproto.Error
		name    *net.DNSError
		cert    *tls.CertificateVerificationError
		sys     syscall.Errno
		expires interface{ Timeout() bool }
	)
	why := errors.New("the connection failed")
	switch {
	case errors.Is(err, dialer.ErrRefused):
		why = dialer.ErrRefused
	case errors.Is(err, kernel.ErrInactive):
		why = kernel.ErrInactive
	case errors.As(err, &reply):
		why = fmt.Errorf("the relay answers %d", reply.Code)
	case errors.As(err, &name):
		why = errors.New("the name of the relay does not resolve")
	case errors.As(err, &cert):
		why = errors.New("the certificate of the relay does not check out")
	case errors.As(err, &sys):
		why = sys
	case errors.As(err, &expires) && expires.Timeout():
		why = errors.New("the relay gives no answer in time")
	}
	return fmt.Errorf("%s: %w", step, why)
}
