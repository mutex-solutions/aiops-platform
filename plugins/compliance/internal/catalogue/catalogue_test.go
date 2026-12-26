// SPDX-License-Identifier: Apache-2.0

package catalogue

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
)

// released is the digest of the catalogue of each version. A score is compared with one of the same
// version alone, so a change of a control or of its rules is a new version, and a line here (ADR-018
// decision 9).
var released = map[int]string{
	1: "dadc0b2d237d77995e98db7590f5580b6230b35526d9c04fbad0b632469196e1",
	2: "05ebca60d12da93ef2366cfe6c3eb17ee5f97c2dbba9a1c981779393b8dadda3",
}

func shipped(t *testing.T) *Catalogue {
	t.Helper()
	c, err := Shipped()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The catalogue that ships passes its own build, each control has evidence from both families of
// payloads, and no claim is made with it (ADR-018 decisions 10 and 13).
func TestTheShippedCatalogue(t *testing.T) {
	c := shipped(t)
	sum := sha256.Sum256(controls)
	if got := hex.EncodeToString(sum[:]); got != released[c.Version] {
		t.Errorf("version %d has the digest %s and not %s: give a changed catalogue a new version, and never a control another number", c.Version, got, released[c.Version])
	}
	if len(c.Controls) < 10 {
		t.Errorf("it has %d controls", len(c.Controls))
	}
	for _, x := range c.Controls {
		var scanners []string
		for _, r := range x.Rules {
			s, _, _ := strings.Cut(r, ":")
			scanners = append(scanners, s)
		}
		slices.Sort(scanners)
		if got := slices.Compact(scanners); !slices.Equal(got, []string{"kubescape", "kyverno"}) {
			t.Errorf("%s has evidence from %v, want both families", x.ID, got)
		}
		shown := x.Shown()
		if strings.Contains(strings.Join(x.Sources, " "), "ATT&CK") != (shown.Notice == Notice) {
			t.Errorf("%s has the sources %v and the notice %q", x.ID, x.Sources, shown.Notice)
		}
	}
	if claim := regexp.MustCompile(`(?i)\bcompl(y|iant|iance)\b|\bcertif(y|ied|ication)\b`); claim.Match(controls) || claim.MatchString(compliance.NameOf(1)) {
		t.Error("a text of the catalogue, or the name of the score, claims to comply with something")
	}
}

// The build is the provenance filter: it takes no control from a rule that refers to a restricted
// source or that nobody read, no source that is not on the list, and no text that names a restricted
// one (ADR-018 decision 11; 08-profiles-roadmap-adrs.md section 5.1, L17).
func TestTheBuildRefuses(t *testing.T) {
	const table = `{"scanners":[{"scanner":"s","source":"u","commit":"c","read":"2026-12-24","rules":[
		{"id":"open","references":["Pod Security Standards"],"clean":true},{"id":"held","references":[],"restricted":true,"clean":false},{"id":"named","references":["CIS 5.2.1"],"clean":false}]}]}`
	const good = `{"version":1,"controls":[{"id":"workload-01","title":"t","statement":"s","why":"w","fix":"f","sources":["NIST SP 800-53 AC-6","ATT&CK T1611"],"mode":"all","rules":["s:open"]}]}`
	if _, err := Build([]byte(good), []byte(table)); err != nil {
		t.Fatalf("a good catalogue: %v", err)
	}
	for what, x := range map[string]struct{ old, new, want string }{
		"a rule that refers to a restricted source": {"s:open", "s:held", "refers to a restricted source"},
		"a rule whose reference names one":          {"s:open", "s:named", "refers to a restricted source"},
		"a rule that nobody read":                   {"s:open", "s:other", "nobody read"},
		"a source that is not on the list":          {"NIST SP 800-53 AC-6", "SOC 2 CC6.1", "names a restricted source"},
		"another source":                            {"NIST SP 800-53 AC-6", "a book", "no open one"},
		"the title of a source with its number":     {"NIST SP 800-53 AC-6", "NIST SP 800-53 AC-6 Least Privilege", "no open one"},
		"a text with a restricted name":             {`"why":"w"`, `"why":"as PCI DSS asks"`, "names a restricted source"},
		"a text that is missing":                    {`"fix":"f"`, `"fix":""`, "lacks a text"},
		"an id of another form":                     {"workload-01", "AC-6", "no id of a control"},
		"no rule":                                   {`["s:open"]`, `[]`, "no rule"},
		"no mode":                                   {`"mode":"all"`, `"mode":"most"`, "no mode"},
		"a version that is not there":               {`"mode"`, `"retired":2,"mode"`, "retired"},
		"a field that nobody reads":                 {`"mode"`, `"framework":"x","mode"`, "unknown field"},
	} {
		if _, err := Build([]byte(strings.Replace(good, x.old, x.new, 1)), []byte(table)); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v, want an error that says %q", what, err, x.want)
		}
	}
	twice := strings.Replace(good, `]}]}`, `]},{"id":"workload-02","title":"t","statement":"s","why":"w","fix":"f","sources":["NIST SP 800-53 AC-6"],"mode":"any","rules":["s:open"]}]}`, 1)
	if _, err := Build([]byte(twice), []byte(table)); err == nil || !strings.Contains(err.Error(), "evidence for") {
		t.Errorf("one rule for two controls: %v", err)
	}
	for what, x := range map[string][2]string{
		"a restricted rule":                          {`"references":["CIS 5.2.1"],"clean":false`, `"references":["CIS 5.2.1"],"clean":true`},
		"a rule that a file of a framework may name": {`"references":["Pod Security Standards"],`, `"references":["Pod Security Standards"],"listed":true,`},
	} {
		if _, err := Build([]byte(good), []byte(strings.Replace(table, x[0], x[1], 1))); err == nil || !strings.Contains(err.Error(), "marked clean") {
			t.Errorf("%s that is marked clean: %v", what, err)
		}
	}
}

// The scanner writes the name that the framework of its scan gives to a rule. The files of three
// frameworks of which nothing may ship list these rules at the commit of the table, with a name of
// their own or with the numbers of their criteria behind it (licence record section 14).
func TestNoTextOfARuleThatAFrameworkNames(t *testing.T) {
	c := shipped(t)
	for _, id := range strings.Fields("C-0013 C-0016 C-0017 C-0035 C-0038 C-0041 C-0044 C-0046 C-0048 C-0057 C-0078 C-0260 C-0262 C-0263") {
		if got := c.Text("kubescape", id, "a title that is not ours"); got != "" {
			t.Errorf("%s shows %q", id, got)
		}
	}
	// By its number alone a criterion is known in any text.
	for text, want := range map[string]bool{"a synthetic title (CC6.1 ,CC6.2)": true, "a synthetic title (ISM-1246)": true, "0xCC61": false, "prism-1 of the lab": false} {
		if got := c.Text("kubescape", "C-0074", text) == ""; got != want {
			t.Errorf("the text %q is held back: %v, want %v", text, got, want)
		}
	}
}

// The names that a scanner gives to its own copies of a rule are those of the rule.
func TestTheRulesOfAController(t *testing.T) {
	c := shipped(t)
	for id, want := range map[string]string{
		"disallow-host-path/host-path":                 "workload-04",
		"disallow-host-path/autogen-host-path":         "workload-04",
		"disallow-host-path/autogen-cronjob-host-path": "workload-04",
		"disallow-host-path/autogen-other":             "",
		"another/autogen-host-path":                    "",
		"disallow-host-path/host-paths":                "",
		"restrict-sa-automount-sa-token/autogen-cronjob-validate-sa-automountServiceAccountToken": "access-03",
	} {
		if got := c.Of("kyverno", id); got != want {
			t.Errorf("the rule %s gives evidence for %q, want %q", id, got, want)
		}
	}
	for at := range c.rules {
		if _, name, ok := strings.Cut(at, "/"); ok && len("autogen-cronjob-"+name) > 63 {
			t.Errorf("the name that is made of %s is cut, and is not found", at)
		}
	}
	if got := c.Of("another", "disallow-host-path/host-path"); got != "" {
		t.Errorf("the rule of another scanner gives evidence for %q", got)
	}
}

func TestRestricted(t *testing.T) {
	c := shipped(t)
	for text, want := range map[string]bool{"CIS 5.2.1": true, "see cisecurity.org": true, "SOC 2 CC6": true, "soc2": true, "ISO/IEC 27001": true, "ISO27001": true, "PCI DSS 4": true, "pci_dss": true, "NSA hardening": true,
		"a precise host path": false, "the social service": false, "isolated": false, "the row iso": false, "iso/iec 27001": true, "iso-27001": true, "iso 9001": true, "port 80 of cisco": false, "": false} {
		if got := c.Restricted(text); got != want {
			t.Errorf("Restricted(%q) = %v, want %v", text, got, want)
		}
	}
}

// refusedPath is a file or a directory that has the name of a framework file of a scanner (licence
// record section 7.4).
var refusedPath = regexp.MustCompile(`(?i)^(cis-.*|.*-cis-.*|soc-?2(\..*|-.*)?|iso-?27001.*|pci[-_].*|ism(\..*)?)$`)

// No content directory and no fixture of the repository holds a file of a benchmark, or a text that
// names one (ADR-018 decision 14; 05-c3-pillars.md section 7).
func TestNoContentNamesABenchmark(t *testing.T) {
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("the root of the repository is not where the test looks: %v", err)
	}
	// Content is what ships as it is, and a fixture is what a test reads. The texts of licences and
	// the code are neither.
	content := regexp.MustCompile(`(^|/)(testdata|fixtures|cassettes|personas|rules|runbooks|playbooks|dashboards|content)/|^(dist/(bundles|profiles)|deploy|agent|lab|examples|contrib)/|^plugins/compliance/internal/catalogue/.*\.json$`)
	seen, names, date := 0, regexp.MustCompile(restricted), []byte("iso8601") // a norm of dates, by which a package is named in an SBOM
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() && (name == ".git" || name == "node_modules" || name == "docs" || name == "THIRD_PARTY_LICENSES" || strings.HasPrefix(name, ".") && path != root) {
			return filepath.SkipDir
		}
		at, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if at = filepath.ToSlash(at); !content.MatchString(at + map[bool]string{true: "/"}[d.IsDir()]) {
			return nil
		}
		if refusedPath.MatchString(name) {
			t.Errorf("%s has the name of a framework file of a scanner", at)
		}
		if !d.Type().IsRegular() || strings.HasSuffix(name, ".go") || strings.HasPrefix(name, "LICENSE") || strings.HasPrefix(name, "NOTICE") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		seen++
		if bytes.IndexByte(raw[:min(len(raw), 8000)], 0) >= 0 {
			return nil // no text
		}
		if found := names.Find(bytes.ReplaceAll(raw, date, nil)); found != nil {
			t.Errorf("%s names %q", at, found)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if seen < 50 {
		t.Errorf("%d files were read, which is not the content of the repository", seen)
	}
}

// MITRE lets a copy be made that reproduces its designation and its licence: NOTICE has the file as it was read,
// whose digest the register holds.
func TestTheNoticeHoldsTheLicenceOfTheTechniques(t *testing.T) {
	const root = "../../../../"
	notice, err := os.ReadFile(root + "NOTICE")
	if err != nil {
		t.Fatal(err)
	}
	register, err := os.ReadFile(root + "tools/upstream-components.yaml")
	if err != nil {
		t.Fatal(err)
	}
	line := "\n" + strings.Repeat("-", 70) + "\n"
	_, text, _ := strings.Cut(string(notice), "\nMITRE ATT&CK v20.2\n")
	_, text, _ = strings.Cut(text, line)
	text, _, _ = strings.Cut(text, line)
	sum := sha256.Sum256([]byte(text + "\n"))
	if !strings.Contains(string(register), "/v20.2/LICENSE.txt, SHA-256 "+hex.EncodeToString(sum[:])) {
		t.Errorf("NOTICE does not hold LICENSE.txt of attack-stix-data v20.2 word for word, but %q", text)
	}
}
