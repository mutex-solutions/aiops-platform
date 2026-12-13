// SPDX-License-Identifier: Apache-2.0

// The first word of the entrypoint of this directory is python, so this package is not
// the binary of a remote Go plugin and step 4 compiles nothing here (ADR-061 decision
// 51). It does not parse, so a compile would be reported.
package main

func main() {
	undefinedThing()
}
