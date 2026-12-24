// SPDX-License-Identifier: Apache-2.0

package fleettemplates

import (
	"regexp"
	"slices"
	"strconv"
)

// Valid reports whether t is one of the three tiers.
func (t Tier) Valid() bool { return t == TierA || t == TierB || t == TierC }

// The release of a kernel: its version, the build that the family of TierB counts, and the mark
// of that family, el8 and later.
var (
	release = regexp.MustCompile(`^(\d{1,9})\.(\d{1,9})(?:\.(\d{1,9}))?(?:-(\d{1,9}))?`)
	family  = regexp.MustCompile(`\.el([89]|[1-9]\d)([^0-9a-z]|$)`)
)

// TierOf reads the tier of a host from its attributes (04-c3-agent-fleet-gateway.md section 2.4):
// A for a kernel of 5.10 or later on amd64 or arm64 with cgroup v2, B for the family whose kernel
// 4.18.0-348 carries the backports, or a later one of it, and C for every other host. A and B need
// linux and host.btf. A sensor never decides it, since it only warns on a kernel it does not know.
func TierOf(attrs map[string]string) Tier {
	m := release.FindStringSubmatch(attrs["host.kernel"])
	if attrs["collector.os"] != "linux" || attrs["host.btf"] != "true" || m == nil {
		return TierC
	}
	version := make([]int, 4)
	for i := range version {
		version[i], _ = strconv.Atoi(m[i+1]) // 0 for a part that is not there
	}
	arch := slices.Contains([]string{"amd64", "arm64"}, attrs["host.arch"])
	switch {
	case arch && attrs["host.cgroup"] == "v2" && slices.Compare(version, []int{5, 10}) >= 0:
		return TierA
	case family.MatchString(attrs["host.kernel"]) && slices.Compare(version, []int{4, 18, 0, 348}) >= 0:
		return TierB
	}
	return TierC
}
