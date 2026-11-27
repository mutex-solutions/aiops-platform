package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// capsOf returns the arguments of each `kernelcheck lines` call of a file, with the
// shell's line ends removed and make's $$ read as $.
func capsOf(t testing.TB, file, call string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(regexp.QuoteMeta(call) + ` lines (.+)`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		s := strings.ReplaceAll(m[1], "$$", "$")
		for _, end := range []string{`\`, "|| exit 1;", "&&"} {
			s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), end))
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// make check and the test job of CI run the same line caps (the Makefile: "Keep the two
// in step"). During S2b the caps are those of ADR-063 decision 36: a package that S2b
// grows or adds has the provisional cap of its row of the table, and every package that
// the table does not name keeps the cap fixed at the S2a exit (ADR-060 decision 35).
// The mark of a test that is expected to fail is a package that S2b adds, with a
// provisional cap that the table does not hold. The table gives three caps to packages
// whose directory no accepted decision names, the kernel side of the protocol, the proxy
// plugin with its internal package and the adapter generator, 1,500 lines each: the line
// of each arrives with its first commit.
func TestLineCapsInStep(t *testing.T) {
	expectfail.Run(t, "the Makefile and ci.yml hold the caps fixed at the S2a exit, and not the provisional caps of ADR-063 decision 36", func(t testing.TB) {
		mk := capsOf(t, "../../Makefile", "$(KC)")
		ci := capsOf(t, "../../.github/workflows/ci.yml", "go run ./tools/kernelcheck")
		if !slices.Equal(mk, ci) {
			t.Errorf("the line caps differ:\nMakefile: %q\nci.yml:   %q", mk, ci)
		}
		for _, want := range []string{"sdk/kernel 8200", "loader 1300", "plugins/operations 200 internal",
			"cmd/aiopsctl:internal/aiopsctl 300", "internal/vet 1300", "sdk/def/$d/v0 100 fake conformance"} {
			if !slices.Contains(mk, want) {
				t.Errorf("no cap %q in the Makefile and ci.yml", want)
			}
		}
		provisional := []string{
			"boot 11800 provisional", "sdk/plugin 1800 provisional", "internal/plugingen 1400 provisional",
			"internal/builder 4400 provisional", "plugins/operations/internal/operations 6200 provisional",
			"sdk/def/operations/v0 1100 provisional fake conformance", "sdk/def/operations/v0/fake 1500 provisional",
			"sdk/def/operations/v0/conformance 1600 provisional", "plugins/command-plugin 800 provisional",
			"internal/authoring 1500 provisional", "internal/packsuite 800 provisional", "templates 300 provisional",
			"sdk/def/$d/v0/fake 300 provisional", "sdk/def/$d/v0/conformance 700 provisional",
			// The packages that S2b adds, each under its cap from its first commit.
			"internal/remotesuite 800 provisional", "sdk/remotehost 2000 provisional",
			"sdk/def/sidecars/v0 800 provisional fake conformance", "sdk/def/sidecars/v0/fake 800 provisional",
			"sdk/def/sidecars/v0/conformance 800 provisional", "plugins/sidecars-static 1000 provisional",
			"sdk/testkit/expectfail 100 provisional",
		}
		slices.Sort(provisional)
		if got := slices.DeleteFunc(slices.Clone(mk), func(c string) bool { return !strings.Contains(c, "provisional") }); !slices.Equal(got, provisional) {
			t.Errorf("the provisional caps are\n%q, want\n%q", got, provisional)
		}
		// A cap whose directory is not in the tree holds nothing, so only the packages that
		// S2b adds may have one: a package that moves does not leave its cap behind.
		added := []string{"internal/remotesuite", "sdk/remotehost", "sdk/def/sidecars/v0", "sdk/def/sidecars/v0/fake",
			"sdk/def/sidecars/v0/conformance", "plugins/sidecars-static"}
		for _, c := range mk {
			for _, dir := range filepath.SplitList(strings.Fields(c)[0]) {
				if _, err := os.Stat(filepath.Join("../..", dir)); err != nil && !strings.Contains(dir, "$") && !slices.Contains(added, dir) {
					t.Errorf("the cap %q names a directory that is not in the tree: %v", c, err)
				}
			}
		}
		// The launcher of internal/aiopsctl came out of cmd/aiopsctl, whose row of ADR-060
		// decision 35 is the only one: the two share its budget, and neither has a cap of its
		// own.
		for _, c := range slices.Concat(mk, ci) {
			if strings.HasPrefix(c, "cmd/aiopsctl ") || strings.HasPrefix(c, "internal/aiopsctl ") {
				t.Errorf("a cap of its own: %q", c)
			}
		}
	})
}
