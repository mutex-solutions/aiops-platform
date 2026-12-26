// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const listen = ":8080"

// handle answers one route, with a span, a count and a line for what went wrong.
func (s *shop) handle(mux *http.ServeMux, route string, do func(context.Context, *http.Request, span) (int, any, error)) {
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		x := s.begin(route, 2, r.Header.Get("traceparent"))
		code, out, err := do(r.Context(), r, x)
		if err != nil {
			s.logOf(x, levelError, route+": "+err.Error())
			out = map[string]string{"error": http.StatusText(code)}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(out)
		s.end(x, err)
		labels := map[string]string{"route": route, "status": strconv.Itoa(code)}
		s.add("shop.requests", 1, labels)
		s.add("shop.request.seconds", time.Since(x.from).Seconds(), labels)
	})
}

type order struct {
	ID     int64  `json:"id,omitempty"`
	Item   string `json:"item"`
	Amount int    `json:"amount"`
}

// front is what a visitor sees: it hands each order to the service that takes them. It answers while that
// one is away, so it is ready as long as it runs.
func (s *shop) front(ctx context.Context, flags *flag.FlagSet, args []string) error {
	at := flags.String("listen", listen, "the address of the front")
	if err := parse(flags, args); err != nil {
		return err
	}
	to := s.env("ORDERS_URL")
	if to == "" {
		return errors.New("ORDERS_URL is not set")
	}
	client, mux := &http.Client{Timeout: 5 * time.Second}, http.NewServeMux()
	s.handle(mux, "POST /checkout", func(ctx context.Context, r *http.Request, x span) (int, any, error) {
		var o order
		if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<10)).Decode(&o); err != nil {
			return http.StatusBadRequest, nil, err
		}
		call := s.begin("POST /orders", 3, x.header())
		err := post(ctx, client, to+"/orders", call.header(), &o)
		s.end(call, err)
		if err != nil {
			return http.StatusBadGateway, nil, fmt.Errorf("the order is not taken: %w", err)
		}
		return http.StatusCreated, o, nil
	})
	s.log(levelInfo, "the front is open")
	s.setReady(true)
	return s.serve(ctx, *at, mux)
}

// post sends o and reads the answer into it.
func post(ctx context.Context, c *http.Client, url, trace string, o *order) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("traceparent", trace)
	res, err := c.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return fmt.Errorf("the answer is %s", res.Status)
	}
	return json.NewDecoder(res.Body).Decode(o)
}

// connect opens a connection to the database. While nothing answers there it tries for a minute, and what
// the database itself refuses is final: a name or a password that is wrong gets right by no waiting.
func (s *shop) connect(ctx context.Context) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(s.env("DATABASE_URL"))
	if err != nil {
		return nil, errors.New("DATABASE_URL is no address of a database") // the error of the library repeats it
	}
	cfg.ConnectTimeout = 5 * time.Second
	for end := time.Now().Add(time.Minute); ; {
		c, err := pgx.ConnectConfig(ctx, cfg)
		var refused *pgconn.PgError
		if err == nil {
			return c, nil
		}
		if errors.As(err, &refused) {
			return nil, fmt.Errorf("the database refuses the connection: %s (%s)", refused.Message, refused.Code)
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return nil, fmt.Errorf("the database does not answer: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

// store is one connection that comes back by itself.
type store struct {
	s    *shop
	free chan *pgx.Conn // one, or nil where it broke
}

func (s *shop) store(ctx context.Context) (*store, error) {
	c, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	d := &store{s, make(chan *pgx.Conn, 1)}
	d.free <- c
	return d, nil
}

func (d *store) do(ctx context.Context, f func(*pgx.Conn) error) error {
	var c *pgx.Conn
	select {
	case c = <-d.free:
	case <-ctx.Done():
		return ctx.Err()
	}
	err := error(nil)
	if c == nil || c.IsClosed() {
		again, cancel := context.WithTimeout(ctx, 5*time.Second)
		c, err = d.s.connect(again)
		cancel()
	}
	if err == nil {
		err = f(c)
	}
	d.free <- c
	return err
}

func (d *store) close() {
	if c := <-d.free; c != nil {
		_ = c.Close(context.Background())
	}
}

// orders takes the orders and writes them down. With the switch keep-connections it opens one connection
// after the other and gives none back, as a program does that forgets to.
func (s *shop) orders(ctx context.Context, flags *flag.FlagSet, args []string) error {
	at := flags.String("listen", listen, "the address of the service")
	if err := parse(flags, args); err != nil {
		return err
	}
	db, err := s.store(ctx)
	if err != nil {
		return err
	}
	defer db.close()
	s.set("shop.database.connections", 1)
	held := make(chan func(), 1) // what ends the last turn of the switch
	held <- func() {}
	s.can("keep-connections", func(_ context.Context, on bool) error {
		stop := <-held
		stop()
		if stop = func() {}; on {
			keeping, cancel := context.WithCancel(ctx)
			ended := make(chan struct{})
			stop = func() { cancel(); <-ended }
			go func() { defer close(ended); s.keep(keeping) }()
		}
		held <- stop
		return nil
	})
	mux := http.NewServeMux()
	s.handle(mux, "POST /orders", func(ctx context.Context, r *http.Request, _ span) (int, any, error) {
		var o order
		if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<10)).Decode(&o); err != nil || o.Item == "" || o.Amount < 1 {
			return http.StatusBadRequest, nil, errors.Join(errors.New("this is no order"), err)
		}
		err := db.do(ctx, func(c *pgx.Conn) error {
			return c.QueryRow(ctx, "INSERT INTO orders (item, amount) VALUES ($1, $2) RETURNING id", o.Item, o.Amount).Scan(&o.ID)
		})
		if err != nil {
			return http.StatusServiceUnavailable, nil, err
		}
		return http.StatusCreated, o, nil
	})
	s.log(levelInfo, "the shop takes orders")
	s.setReady(true)
	return s.serve(ctx, *at, mux)
}

// keep opens connections until ctx ends, and closes them then.
func (s *shop) keep(ctx context.Context) {
	var held []*pgx.Conn
	every(ctx, 200*time.Millisecond, func() {
		if c, err := s.connect(ctx); err == nil {
			held = append(held, c)
		}
		s.set("shop.database.connections", float64(1+len(held)))
	})
	for _, c := range held {
		_ = c.Close(context.WithoutCancel(ctx))
	}
	s.set("shop.database.connections", 1)
}

// worker sends the orders that wait. It is ready while it goes around: a database that is away is no reason
// to stop, and is in its lines. With the switch stand-still it waits for ever in the middle of a round,
// stock-take is a pause that the shop announces, and shop-closed says that the shop is closed today.
func (s *shop) worker(ctx context.Context, flags *flag.FlagSet, args []string) error {
	at := flags.String("listen", listen, "the address of the probes")
	batch := flags.Int("batch", 20, "how many orders a round sends")
	round := flags.Duration("round", 2*time.Second, "the time between two rounds")
	patience := flags.Duration("patience", time.Minute, "how long a round may take until the worker is not ready")
	if err := parse(flags, args); err != nil {
		return err
	}
	db, err := s.store(ctx)
	if err != nil {
		return err
	}
	defer db.close()
	stands := make(chan bool)
	s.can("stand-still", func(ctx context.Context, on bool) error {
		select {
		case stands <- on:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	s.can("stock-take", func(_ context.Context, on bool) error {
		if on {
			s.log(levelInfo, "the stock take begins, as announced: orders are kept, and sent after it")
		} else {
			s.log(levelInfo, "the stock take is over")
		}
		return nil
	})
	s.can("shop-closed", func(ctx context.Context, on bool) error {
		return db.do(ctx, func(c *pgx.Conn) error {
			_, err := c.Exec(ctx, "INSERT INTO setting VALUES ('closed', $1) ON CONFLICT (name) DO UPDATE SET value = $1", fmt.Sprint(on))
			return err
		})
	})
	turns := make(chan struct{}, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case on := <-stands:
				if on {
					s.log(levelWarn, "the worker waits for the lock of the stock")
				}
				for on { // a switch that is turned off lets it go
					select {
					case on = <-stands:
					case <-ctx.Done():
						return
					}
				}
			case <-time.After(*round):
			}
			if !s.is("stock-take") {
				s.send(ctx, db, *batch)
				select {
				case turns <- struct{}{}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	go func() {
		late := time.NewTimer(*patience)
		for {
			select {
			case <-ctx.Done():
				return
			case <-turns:
				s.setReady(true)
				late.Reset(*patience)
			case <-late.C:
				s.setReady(false)
				if s.is("stock-take") {
					s.log(levelInfo, "the stock take goes on, as announced")
				}
				late.Reset(*patience)
			}
		}
	}()
	s.log(levelInfo, "the worker begins")
	return s.serve(ctx, *at, http.NewServeMux())
}

func (s *shop) send(ctx context.Context, db *store, batch int) {
	x := s.begin("send orders", 1, "")
	var sent, waiting int64
	err := db.do(ctx, func(c *pgx.Conn) error {
		tag, err := c.Exec(ctx, "UPDATE orders SET sent_at = now() WHERE id IN (SELECT id FROM orders WHERE sent_at IS NULL ORDER BY id LIMIT $1)", batch)
		if err != nil {
			return err
		}
		sent = tag.RowsAffected()
		return c.QueryRow(ctx, "SELECT count(*) FROM orders WHERE sent_at IS NULL").Scan(&waiting)
	})
	if ctx.Err() != nil {
		return
	}
	s.end(x, err)
	if err != nil {
		s.logOf(x, levelError, "no order is sent: "+err.Error())
		return
	}
	s.add("shop.orders.sent", float64(sent), nil)
	s.set("shop.orders.waiting", float64(waiting))
}

// table is a name that may stand in a statement.
var table = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// closed is how the report of a day ends on which the shop was closed.
const closed = 3

// report counts the orders of the day, once.
func (s *shop) report(ctx context.Context, flags *flag.FlagSet, args []string) error {
	from := flags.String("table", "orders", "the table of the orders")
	if err := parse(flags, args); err != nil {
		return err
	}
	if !table.MatchString(*from) {
		return exit{2, fmt.Errorf("%q is no name of a table", *from)}
	}
	c, err := s.connect(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(context.WithoutCancel(ctx)) }()
	var off bool
	if err := c.QueryRow(ctx, "SELECT EXISTS (SELECT FROM setting WHERE name = 'closed' AND value = 'true')").Scan(&off); err != nil {
		return err
	}
	if off {
		return exit{closed, fmt.Errorf("the shop is closed today, as announced: there is nothing to report, and status %d keeps the mail from being sent", closed)}
	}
	var orders, items int64
	if err := c.QueryRow(ctx, "SELECT count(*), coalesce(sum(amount), 0) FROM "+*from+" WHERE taken_at > now() - interval '1 day'").Scan(&orders, &items); err != nil {
		return fmt.Errorf("the report of the day: %w", err)
	}
	s.log(levelInfo, fmt.Sprintf("the report of the day: %d orders with %d items", orders, items))
	return nil
}

// archive writes the last orders into a file beside the database, and keeps the last three files. With the
// switch keep-all it keeps every one, each with room for the whole history. It is ready while it can write.
func (s *shop) archive(ctx context.Context, flags *flag.FlagSet, args []string) error {
	at := flags.String("listen", ":8081", "the address of the probes")
	dir := flags.String("dir", "/data/archive", "where the files go")
	pause := flags.Duration("every", 30*time.Second, "the time between two files")
	room := flags.Int("room", 48<<20, "the size of a file with the whole history, in bytes")
	if err := parse(flags, args); err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}
	s.can("keep-all", func(_ context.Context, on bool) error {
		if on {
			return nil
		}
		return prune(*dir)
	})
	go every(ctx, *pause, func() {
		whole := 0
		if s.is("keep-all") {
			whole = *room
		}
		err := s.write(ctx, *dir, whole)
		if ctx.Err() != nil {
			return
		}
		s.setReady(err == nil)
		if err != nil {
			s.log(levelError, "the archive is not written: "+err.Error())
		}
	})
	return s.serve(ctx, *at, http.NewServeMux())
}

func (s *shop) write(ctx context.Context, dir string, whole int) error {
	c, err := s.connect(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close(context.WithoutCancel(ctx)) }()
	rows, err := c.Query(ctx, "SELECT id, item, amount FROM orders ORDER BY id DESC LIMIT 1000")
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[order])
	if err != nil {
		return err
	}
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	for _, o := range all {
		_ = w.Write([]string{strconv.FormatInt(o.ID, 10), o.Item, strconv.Itoa(o.Amount)})
	}
	w.Flush()
	if n := whole - b.Len(); n > 0 {
		b.Write(make([]byte, n))
	}
	if whole == 0 {
		if err := prune(dir); err != nil {
			return err
		}
	}
	name := filepath.Join(dir, "orders-"+time.Now().UTC().Format("20060102T150405.000")+".csv")
	if err := os.WriteFile(name, b.Bytes(), 0o644); err != nil {
		return err
	}
	s.add("shop.archive.bytes", float64(b.Len()), nil)
	return nil
}

// prune leaves the last two files, beside which a third is written.
func prune(dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "orders-*.csv"))
	slices.Sort(files)
	for _, f := range files[:max(0, len(files)-2)] {
		err = errors.Join(err, os.Remove(f))
	}
	return err
}

// visitors order at a steady rate.
func (s *shop) visitors(ctx context.Context, flags *flag.FlagSet, args []string) error {
	at := flags.String("listen", listen, "the address of the probes")
	rate := flags.Float64("rate", 2, "orders in a second")
	if err := parse(flags, args); err != nil {
		return err
	}
	if *rate <= 0 || *rate > 1000 {
		return exit{2, errors.New("the rate is above 0 and at most 1000")}
	}
	to, client := s.env("FRONT_URL"), &http.Client{Timeout: 5 * time.Second}
	items := []string{"tea", "bread", "honey", "apples"}
	n := 0
	go every(ctx, time.Duration(float64(time.Second) / *rate), func() {
		n++
		o := order{Item: items[n%len(items)], Amount: 1 + n%3}
		x := s.begin("order", 3, "")
		err := post(ctx, client, to+"/checkout", x.header(), &o)
		if ctx.Err() != nil {
			return
		}
		s.end(x, err)
		s.add("shop.visits", 1, map[string]string{"ok": fmt.Sprint(err == nil)})
	})
	s.setReady(true)
	return s.serve(ctx, *at, http.NewServeMux())
}
