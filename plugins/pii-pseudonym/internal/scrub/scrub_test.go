// SPDX-License-Identifier: Apache-2.0

package scrub_test

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym/internal/scrub"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

var salt = []byte("0123456789abcdef0123456789abcdef")

func scrubber(t testing.TB, patterns ...scrub.Pattern) func(string) string {
	t.Helper()
	s, err := scrub.New(patterns)
	if err != nil {
		t.Fatal(err)
	}
	return func(text string) string {
		t.Helper()
		out, err := s.Scrub(t.Context(), salt, text)
		if err != nil {
			t.Fatalf("Scrub of %q: %v", text, err)
		}
		return out
	}
}

const pem = "-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAKj34GkxFhD90vcNLYLInFEX6Ppy1tPf9Cnzj4p4WGeKLs1Pt8Qu\nKUpRKfFLfRYC9AIKjbJTWit+CqvjWYzvQwECAwEAAQ==\n-----END RSA PRIVATE KEY-----"

// Each line is a text, with {} where the identifier stands, the kind that it gets, and
// spellings of it that have to share one pseudonym.
var known = []struct {
	text, kind string
	spelled    []string
}{
	{"to {}, now", "email", []string{"alice.ng+oncall@mail.example.com", "Alice.Ng+OnCall@MAIL.example.com", "alice.ng+oncall%40mail.example.com"}},
	{"?email={}&x=1", "email", []string{"alice@example.com", "alice%40example.com"}},
	{`{"to":"{}"}`, "email", []string{"o'brien_x@xn--bcher-kva.example", "O'BRIEN_X@xn--bcher-kva.example"}},
	{"mailto:{}.", "email", []string{"đặng.thu@ví-dụ.com.vn", "Đặng.Thu@ví-dụ.com.vn"}},
	{"from {} at 10:00", "email", []string{`"alice ng"@example.com`, `"Alice Ng"@Example.com`}},
	{"<{}>", "email", []string{"bob@[203.0.113.7]"}},
	{"page {} again", "phone", []string{"+84901234567", "+84 90 123 4567", "+84 (90) 123-45-67", "+84.90.123.4567", "+84\u00a090\u00a0123\u00a04567"}},
	{"tel:{};ext=1", "phone", []string{"+442079460958", "+44-20-7946-0958"}},
	{"call {}x12", "phone", []string{"(202) 555-0142", "202-555-0142", "202.555.0142"}},
	{"or {}", "phone", []string{"1 (202) 555-0142", "1-202-555-0142"}},
	{"SĐT: {}.", "phone", []string{"0901234567", "090 123 4567", "090-123-4567"}},
	{"tel. {}, Paris", "phone", []string{"01 23 45 67 89", "01.23.45.67.89"}},
	{"tel. {}, Berlin", "phone", []string{"030/12345678", "030 12345678"}},
	{"via {}", "phone", []string{"00442079460958", "0044 20 7946 0958"}},
	{"from {}:8080 refused", "ip", []string{"192.0.2.1", "192.000.002.001"}},
	{"route {}/24 gone", "ip", []string{"203.0.113.0"}},
	{"dial tcp [{}]:443: refused", "ip", []string{"2001:db8::1", "2001:DB8:0:0:0:0:0:1", "2001:0db8:0000:0000:0000:0000:0000:0001"}},
	{"src:{}: refused", "ip", []string{"2001:db8:4::a1"}},
	{"peer {}%eth0 left", "ip", []string{"fe80::1ff:fe23:4567:890a"}},
	{"peer {}", "ip", []string{"192.0.2.33", "::ffff:192.0.2.33", "::ffff:c000:221"}},
	{"Authorization: Bearer {}", "token", []string{"mF_9.B5f-4.1JqM"}},
	{"curl -H 'authorization: basic {}'", "token", []string{"YWxpY2U6c2VjcmV0"}},
	{"BEARER {}.", "token", []string{"abcdefgh12345678=="}},
	{"cookie {}; x", "token", []string{"eyJhbGciOiJFUzI1NiJ9.eyJzdWIiOiJhbGljZSJ9.c2lnbmF0dXJl"}},
	{"?access_token={}&x=1", "token", []string{"0f9c1b7e2d"}},
	{`"refreshToken": "{}"`, "token", []string{"0f9c1b7e2d"}},
	{"stored\n{}\nin the log", "key", []string{pem}},
	{`{"private_key":"{}"}`, "key", []string{strings.ReplaceAll(pem, "\n", `\n`)}},
	{"cut {}", "key", []string{pem[:120]}},
	{"X-Api-Key: {}", "key", []string{"9b1deb4d3b7d4bad"}},
	{"AWS_SECRET_ACCESS_KEY={}\n", "key", []string{"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}},
	{"dsn postgres://app:{}@db:5432/x", "key", []string{"s3cr3t-pass"}},
}

func TestTheKnownKinds(t *testing.T) { kindsOf(t, known) }

func kindsOf(t testing.TB, texts []struct {
	text, kind string
	spelled    []string
}) {
	do := scrubber(t)
	for _, c := range texts {
		before, after, _ := strings.Cut(c.text, "{}")
		first := ""
		for _, s := range c.spelled {
			got := do(before + s + after)
			p, ok := strings.CutPrefix(got, before)
			p, end := strings.CutSuffix(p, after)
			if !ok || !end || !regexp.MustCompile(`^`+c.kind+`-[a-z2-7]{16}$`).MatchString(p) {
				t.Errorf("%q gives %q; want one %s in the place of %q", before+s+after, got, c.kind, s)
				continue
			}
			if first == "" {
				first = p
			}
			if p != first {
				t.Errorf("%q has the pseudonym %s and %q has %s; want one", s, p, c.spelled[0], first)
			}
			if again := do(got); again != got {
				t.Errorf("a second scrub makes %q of %q", again, got)
			}
		}
	}
}

// written are more spellings and places of the known kinds: a subscriber number in one group, an
// area code in brackets, and the ways that JSON, a query and Go print a field.
var written = []struct {
	text, kind string
	spelled    []string
}{
	{"call {} now", "phone", []string{"+84901234567", "+84 901234567", "(+84) 901234567", "(+84)901234567", "+84-901234567"}},
	{"call {}", "phone", []string{"+12025550142", "+1 2025550142", "+1-2025550142", "(+1) 202-555-0142"}},
	{"call {}.", "phone", []string{"+442079460958", "+44 2079460958", "+44 20 79460958"}},
	{"call {}", "phone", []string{"+4930123456789", "+49 30 123456789"}},
	{"call {} (home)", "phone", []string{"00442079460958", "0044 2079460958", "(0044) 2079460958"}},
	{"tel. {}, London", "phone", []string{"020 7946 0958", "(020) 7946 0958", "(020)79460958"}},
	{"tel. {}, Hanoi", "phone", []string{"028 3823 1234", "(028) 3823 1234", "(028) 38231234", "(028) 3823-1234"}},
	{`{"body":"{\"api_key\":\"{}\"}"}`, "key", []string{"9b1deb4d3b7d4bad"}},
	{`{"body":"{\\\"access_token\\\": \\\"{}\\\"}"}`, "token", []string{"0f9c1b7e2d"}},
	{`{\"Authorization\":\"Basic {}\"}`, "token", []string{"YWxpY2U6c2VjcmV0"}},
	{"map[Accept:[*/*] Authorization:[Basic {}]]", "token", []string{"YWxpY2U6c2VjcmV0"}},
	{`"Authorization":["Basic {}"]`, "token", []string{"YWxpY2U6c2VjcmV0"}},
	{`{"text":"\"to\" {} now"}`, "email", []string{`\"alice ng\"@example.com`}},
	{"stored\n{}\n", "key", []string{strings.SplitN(pem, "\n", 2)[1]}},
	{"dsn postgres://app:{}@db:5432/x", "key", []string{"p@ssw0rd"}},
	{"dsn postgres://app:{}@db:5432/x", "key", []string{"p@ss@w0rd.example"}},
	{"dsn postgres:\\/\\/app:{}@db:5432\\/x", "key", []string{"s3cr3t-pass"}},
	{"IP {}.443 > ", "ip", []string{"192.0.2.1"}},
	{"IP {}.443 > ", "ip", []string{"2001:db8:4::a1"}},
	{"from {},", "email", []string{"alice@example.com", "alice\u200b@example.com", "alice\uff20example.com", "al\u00adice@exam\u200bple.com"}},
	{"SĐT\uff1a{}\uff0c", "phone", []string{"+84901234567", "\uff0b84901234567"}},
}

// surroundings stand directly against an identifier, before and after it, and are no part of it.
var surroundings = [][2]string{{`\n`, `\n`}, {`\t`, `\tup`}, {`\r\n`, `\r\n`}, {`\\n`, `\\n`}, {`\u003c`, `\u003e`}, {`\u000a`, `\u000a`}, {`{\"v\":\"`, `\"}`},
	{"\x1b[32m", "\x1b[0m"}, {"\x1b[1;31m", "\x1b[m"}, {`\u001b[32m`, `\u001b[0m`}, {"%22", "%22"}, {"q=%20", "%20"}, {"%2520", "%2520"}, {"来自", "的请求"}, {"联系", "。"}, {"サーバー", "へ"},
	{"ติดต่อ", "ครับ"}, {"주소", "에서"}, {"\u200b", "\u200b"},
	{`\b`, `\b`}, {`\f`, `\f`}, {`\\f`, `\\b`}, {"\x1b[38:5:32m", "\x1b[0m"}, {`\u001b[38:2::1:2:3m`, `\u001b[m`}, {"\x1b(B", "\x1b(B\x1b[m"}, {`\u001b(0`, `\u001b)B`}}

// words are the identifiers that the text around them alone tells from a longer word.
var words = []struct{ id, kind string }{{"alice@example.com", "email"}, {"0901234567", "phone"}, {"202-555-0142", "phone"}, {"+84901234567", "phone"},
	{"192.0.2.1", "ip"}, {"2001:db8:4::a1", "ip"}}

func TestTheWrittenForms(t *testing.T) {
	kindsOf(t, written)
}

func TestTheSurroundings(t *testing.T) {
	do := scrubber(t)
	for _, w := range words {
		bare := do(w.id)
		for _, s := range surroundings {
			text := s[0] + w.id + s[1]
			if got := do(text); got != s[0]+bare+s[1] || !strings.HasPrefix(bare, w.kind+"-") {
				t.Errorf("%q gives %q; want %q in the place of %q", text, got, bare, w.id)
			}
		}
	}
	if got, want := do("user\u200b192.0.2.1"), "user\u200b"+do("192.0.2.1"); got != want {
		t.Errorf("an address behind a hidden sign gives %q, want %q", got, want)
	}
	// The sign itself may be written as an escape.
	for _, text := range []string{"%2B84901234567", `\u002B84901234567`} {
		if got, want := do("phone="+text), "phone="+do("+84901234567"); got != want {
			t.Errorf("%q gives %q, want %q", text, got, want)
		}
	}
	if got, want := do(`{"to":"\u0111\u1eb7ng@example.com"}`), `{"to":"`+do("đặng@example.com")+`"}`; got != want {
		t.Errorf("an address in ASCII gives %q, want %q", got, want)
	}
}

// A pattern of the site finds what it matches as it is written, and behind an escape.
func TestAPatternBehindAnEscape(t *testing.T) {
	do := scrubber(t, scrub.Pattern{Kind: "badge", RE: `\bE\d{5}\b`}, scrub.Pattern{Kind: "login", RE: `CORP\\[a-z]+`})
	if got := do(`seen\nE12345`); got != `seen\n`+do("E12345") {
		t.Errorf("a badge behind an escape gives %q", got)
	}
	if got := do(`by CORP\nguyen`); !regexp.MustCompile(`^by login-[a-z2-7]{16}$`).MatchString(got) {
		t.Errorf("a login that looks like an escape gives %q", got)
	}
}

// Whoever writes a text cannot make one that the scrub refuses, nor one of which nothing is left.
func TestEveryTextSettles(t *testing.T) {
	const one = `email-[a-z2-7]{16}`
	nested := func(n int, opens, closes string) string {
		return strings.Repeat(opens, n) + "q" + strings.Repeat(closes, n)
	}
	for text, want := range map[string]string{
		"disk full a" + strings.Repeat("@[x]", 40) + " on node-3": `disk full ` + one + ` on node-3`,
		strings.Repeat("a@[x]@[y]@[z]@[u]@[v] ", 40):              `(` + one + ` ){40}`,
		"a" + strings.Repeat("@b.example", 5000):                  one + `(@` + one + `)*`,
	} {
		settles(t, text, want)
	}
	for _, n := range []int{33, 400} {
		settles(t, "see the runbook. msg="+nested(n, `\"`, `\"@[\]`)+" and the rest", `see the runbook\. `+one+` and the rest`)
		// With a space in each link it is the line that goes.
		settles(t, "disk full\nmsg="+nested(n, `\" `, ` \"@[\]`)+" and so on\non node-3", `disk full\n`+one+`\non node-3`)
	}
	for _, n := range []int{13, 400} {
		settles(t, "see the runbook\nA\n"+strings.Repeat("-----END PRIVATE KEY-----\n", n)+"the rest", `see the runbook\nkey-[a-z2-7]{16}\nthe rest`)
	}
}

func settles(t testing.TB, text, want string) {
	t.Helper()
	do := scrubber(t)
	if got := do(text); !regexp.MustCompile(`^`+want+`$`).MatchString(got) || do(got) != got {
		t.Errorf("%.60q... gives %.200q, want %s", text, got, want)
	}
}

// A person on call needs the names of hosts and services, versions, times, sizes and ids.
func TestWhatIsNoIdentifierStays(t *testing.T) {
	do := scrubber(t)
	for _, text := range []string{
		"checkout-7d9f8b6c5d-x2x4z on node-3.prod.example.com:9090 is NotReady",
		"image registry.example.com/shop/api:v1.24.3-rc.1@sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0ba79c1e8b5d6c7a8f9e0d",
		"golang.org/x/mod@v0.17.0 and v1.2.3.4 and 1.3.6.1.4.1.311",
		"2026-12-23T10:00:00.123456789+07:00 took 1700000000 ns, 1234567890 bytes",
		"01-02-2026, 01.02.2026, 23/12/2026 10:33:02",
		"0000 1000 0002 0003 0004 0005",
		"trace 4bf92f3577b34da6a3ce929d0e0e4736 span 00f067aa0ba902b7",
		"id 550e8400-e29b-41d4-a716-446655440000",
		"mac 00:1b:44:11:3a:b7 std::vector a :: b x::y ::",
		"https://grafana.example.com/d/abc?from=now-6h&to=now",
		"token: expired, secret: payments-db, bearer of news, authorization: denied",
		"https://oncall.example.com/ack?token=0f9c1b7e2d4a",
		"rate 200/s, 99.95%, port 5432, exit 137, -1, +7",
		"",
	} {
		if got := do(text); got != text {
			t.Errorf("%q\nbecomes %q", text, got)
		}
	}
}

// A number with a sign and a fraction is a measurement where no country can have it as a telephone
// number. One that a country can have is a telephone number: a registry writes +86.13812345678.
func TestASignedDecimalStays(t *testing.T) {
	do := scrubber(t)
	for _, text := range []string{"offset +2.34567890123", "rate +3.1415926535", "cpu +15.123456789012%", "delta +1 1734951234", "drift +1.23456789012 s", "gain +7.123456789,", "x=+100.12345678;",
		"skew +2.0123456789 s", "offset +8.01234567890", "took 0.0123456789 s", "took 10.0912345678 s", "took 0.0012345678 s"} {
		if got := do(text); got != text {
			t.Errorf("%q becomes %q", text, got)
		}
	}
	for _, text := range []string{"+84.901234567", "+1.2025550142", "+1 2025550142", "+7.9161234567", "+86.13812345678", "+49.15112345678", "+3.90.123.4567", "tel:+2.34567890123"} {
		if got := do(text); !regexp.MustCompile(`^(tel:)?phone-[a-z2-7]{16}$`).MatchString(got) {
			t.Errorf("the telephone number %q gives %q", text, got)
		}
	}
	if got, want := do("+1 0901234567"), "+1 "+do("0901234567"); got != want {
		t.Errorf("a telephone number behind a +1 gives %q, want %q", got, want)
	}
}

// Of two identifiers that overlap nothing is left, and one inside another is a part of it.
func TestOverlap(t *testing.T) {
	do := scrubber(t, scrub.Pattern{Kind: "case", RE: `C-\d+-alice`}, scrub.Pattern{Kind: "order", RE: `alice@example.com-\d+`})
	for text, want := range map[string]string{
		"see C-17-alice@example.com-23 ok": `^see [a-z]+-[a-z2-7]{16} ok$`,
		"see C-17-alice ok":                `^see case-[a-z2-7]{16} ok$`,
		"to alice@[2001:db8::1] ok":        `^to email-[a-z2-7]{16} ok$`,
	} {
		if got := do(text); !regexp.MustCompile(want).MatchString(got) {
			t.Errorf("%q gives %q, want %s", text, got, want)
		}
	}
	if a, b := do("alice@example.com@example.org"), do(do("alice@example.com@example.org")); a != b || strings.Contains(a, "@") {
		t.Errorf("an address made of a pseudonym and what stands beside it: %q, then %q", a, b)
	}
}

// A pattern of a known kind shares its pseudonyms.
func TestPatterns(t *testing.T) {
	do := scrubber(t, scrub.Pattern{Kind: "phone", RE: `\b9\d{8}\b`}, scrub.Pattern{Kind: "badge", RE: `(?i)\bE\d{5}\b`})
	if a, b := do("912345678"), do("tel:912-345-678"); "tel:"+a != b || !strings.HasPrefix(a, "phone-") {
		t.Errorf("a number of the pattern is %s, and as tel: %s", a, b)
	}
	if a, b := do("E12345"), do("E12346"); !strings.HasPrefix(a, "badge-") || a == b {
		t.Errorf("two badges are %s and %s", a, b)
	}
	for _, p := range []scrub.Pattern{{"badge", ""}, {"badge", `x*`}, {"badge", `\b`}, {"badge", `$`}, {"badge", `(x|)y?`}, {"badge", `(`},
		{"", "x"}, {"Badge", "x"}, {"a-b", "x"}, {"abcdefghijklmnopq", "x"}} {
		if s, err := scrub.New([]scrub.Pattern{p}); err == nil || s != nil {
			t.Errorf("the pattern %+v is taken", p)
		}
	}
	// A pattern that takes everything settles, and so does one that takes its own pseudonyms.
	if got := scrubber(t, scrub.Pattern{Kind: "all", RE: `(?s).+`})("a\nb"); !regexp.MustCompile(`^all-[a-z2-7]{16}$`).MatchString(got) {
		t.Errorf("a pattern that matches every text gives %q", got)
	}
	s, err := scrub.New([]scrub.Pattern{{Kind: "x", RE: `x-[a-z2-7]{16}.`}})
	if err != nil {
		t.Fatal(err)
	}
	for _, after := range []string{"!", " "} {
		if got, err := s.Scrub(t.Context(), salt, "x-"+strings.Repeat("a", 16)+strings.Repeat(after, 100)); err != nil || !regexp.MustCompile(`^x-[a-z2-7]{16}$`).MatchString(got) {
			t.Errorf("a pseudonym that the pattern takes with what stands behind it = %q, %v; want one pseudonym", got, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := s.Scrub(ctx, salt, "x"); got != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("Scrub under an ended context = %q, %v; want its error", got, err)
	}
}

// corpus are texts that stand before and after an identifier.
var corpus = [][2]string{{"", ""}, {"page ", " now"}, {"a@", "@b.example"}, {`{"v":"`, `"}`}, {"+1 202", "2026-12-23"}, {"email-aaaaaaaaaaaaaaaa", "-aaaaaaaaaaaaaaaa"},
	{"-----BEGIN PRIVATE KEY-----", "-----END PRIVATE KEY-----"}, {"\xff\"", "\"@example.com"}, {"2001:db8:", ":1"}, {"10.", ".1"}, {"Bearer ", "=="}, {"://a:", "@h"}}

func TestTheCorpusLeavesNoSeed(t *testing.T) {
	for _, c := range corpus {
		leavesNoSeed(t, c[0], c[1], surroundings)
	}
}

// FuzzScrubLeavesNoSeed: whatever stands around it, a seeded identifier that is a word of its own
// never leaves, and a second scrub changes nothing. A run takes two of the surroundings, by the
// length of what it is given: with all of them a long text needs more time than a run may take.
func FuzzScrubLeavesNoSeed(f *testing.F) {
	for _, c := range corpus {
		f.Add(c[0], c[1])
	}
	f.Fuzz(func(t *testing.T, before, after string) {
		at := (len(before) + len(after)) % (len(surroundings) - 1)
		leavesNoSeed(t, before, after, slices.Concat([][2]string{{" ", " "}, {"\n", "\n"}, {`"`, `"`}, {"<", ">"}}, surroundings[at:at+2]))
	})
}

func leavesNoSeed(t *testing.T, before, after string, gaps [][2]string) {
	s, err := scrub.New([]scrub.Pattern{{Kind: "badge", RE: `E12345`}})
	if err != nil {
		t.Fatal(err)
	}
	for id, in := range map[string]string{ // the identifier, and the text that it stands in
		"alice.ng+oncall@mail.example.com": "%s", "bob@example.org": "%s", "+84 90 123 4567": "%s", "+442079460958": "%s", "(202) 555-0142": "%s",
		"0901234567": "%s", "203.0.113.77": "%s", "2001:db8:4::a1": "%s", "mF_9.B5f-4.1JqM7x": "Bearer %s",
		"eyJhbGciOiJFUzI1NiJ9.eyJzdWIiOiJhbGljZSJ9.c2lnbmF0dXJl": "%s", pem: "%s", "9b1deb4d3b7d4bad": "api_key=%s", "E12345": "%s",
	} {
		for _, gap := range gaps {
			text := before + gap[0] + strings.Replace(in, "%s", id, 1) + gap[1] + after
			got, err := s.Scrub(t.Context(), salt, text)
			if err != nil {
				t.Fatalf("Scrub of %q: %v", text, err)
			}
			if strings.Contains(got, id) {
				t.Fatalf("%q leaves: %q gives %q", id, text, got)
			}
			if again, err := s.Scrub(t.Context(), salt, got); err != nil || again != got {
				t.Fatalf("a second scrub makes %q, %v of %q", again, err, got)
			}
		}
	}
}

// The scrub reaches what llm says of a request, with the kinds that only this one knows: a
// credential by the name of its member in a schema, and an address that has the form of a name.
func TestARequestOfAModel(t *testing.T) {
	s := scrubber(t)
	through := func(text string) (string, error) { return s(text), nil }
	request := withParams
	const plain = `{"type":"object","properties":{"node.name":{"type":"string"},"api_key":{"type":"string","description":"the id of a key"}},"$defs":{"v1.2":{}},"required":["node.name"]}`
	if got, err := request(plain).Scrubbed(through); err != nil || string(got.Tools[0].Params) != plain {
		t.Errorf("a schema with nothing in it = %+v, %v; want it as it is", got, err)
	}
	r := request(`{"default":{"api_key":"abcdefgh12345678","access_token":"zyxwvut98765"}}`)
	r.Answer = r.Tools[0].Params
	got, err := r.Scrubbed(through)
	if err != nil {
		t.Fatal(err)
	}
	for _, schema := range []json.RawMessage{got.Tools[0].Params, got.Answer} {
		if text := string(schema); strings.Contains(text, "abcdefgh") || strings.Contains(text, "zyxwvut") || !json.Valid(schema) {
			t.Errorf("a schema with two credentials = %s", text)
		}
	}
	for _, key := range []string{"192.0.2.3", "555-123-4567"} {
		if got, err := request(`{"properties":{"` + key + `":{}}}`).Scrubbed(through); !errors.Is(err, llmproviders.ErrRequest) {
			t.Errorf("the key %s of a schema = %+v, %v; want ErrRequest", key, got, err)
		}
	}
}

func withParams(params string) *llm.Request {
	return &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "x"}}, Tools: []llmproviders.ToolSpec{{Name: "logs", Params: json.RawMessage(params)}}}
}

// The quotes of a schema before an @ are no local part of an address, and hide no credential.
func TestASchemaWithADomain(t *testing.T) {
	s := scrubber(t)
	through := func(text string) (string, error) { return s(text), nil }
	for _, params := range []string{
		`{"properties":{"domain":{"type":"string","description":"@example.com or another one"}}}`,
		`{"properties":{"suffix":{"enum":["@example.com","@example.org"]}}}`,
		`{"properties":{"suffix":{"default":"@example.com"}}}`,
		`{"properties":{"suffix":{"enum":["none","@example.com"],"description":"as in x\"@example.com\""}}}`,
	} {
		if got, err := withParams(params).Scrubbed(through); err != nil || string(got.Tools[0].Params) != params {
			t.Errorf("the schema %s = %+v, %v; want it as it is", params, got, err)
		}
	}
	got, err := withParams(`{"default":{"access_token":["@example.com","zyxwvut98765"]},"examples":[{"secret_key":"abcdefgh12345678@x"}]}`).Scrubbed(through)
	if err != nil {
		t.Fatal(err)
	}
	if text := string(got.Tools[0].Params); strings.Contains(text, "abcdefgh") || strings.Contains(text, "zyxwvut") || !strings.Contains(text, `"@example.com"`) {
		t.Errorf("a schema with a domain and two credentials = %s", text)
	}
}
