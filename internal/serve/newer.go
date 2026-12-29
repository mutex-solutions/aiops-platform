// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/mod/semver"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
)

// TellNewer writes one line behind the output of a command of aiopsctl where the server of the
// home has heard of a newer version (ADR-069 decision 5). Only a person at a terminal gets it: with
// either stream in a pipe or a file, a script reads the command. It reads one small file and asks
// nobody, and what goes wrong is no matter of the command.
func TellNewer(out, errOut io.Writer, home string) {
	if home != "" && terminal(out) && terminal(errOut) {
		fmt.Fprint(errOut, newer(home))
	}
}

// terminal says whether w is a character device. /dev/null is one too, where the line harms nobody.
func terminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// newer is the line for the file that the row update-check left in the home, "" for none. Both
// versions have to read as versions, so nothing else of the file reaches the terminal.
func newer(home string) string {
	var state struct{ Version, Latest string }
	data, err := os.ReadFile(filepath.Join(runfile.Dir(home), "update-check.json"))
	if err != nil || json.Unmarshal(data, &state) != nil {
		return ""
	}
	runs, latest := "v"+state.Version, "v"+state.Latest
	if semver.Canonical(latest) != latest || semver.Prerelease(latest) != "" || !semver.IsValid(runs) || semver.Compare(latest, runs) <= 0 {
		return ""
	}
	return fmt.Sprintf("aiops %s is out, and this site runs %s: https://github.com/mutex-solutions/aiops-platform/releases/tag/%s\n", state.Latest, state.Version, latest)
}
