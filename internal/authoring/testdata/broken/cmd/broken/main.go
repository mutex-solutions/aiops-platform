// SPDX-License-Identifier: Apache-2.0

// Command broken is the process of the fixture acme/broken: its main names an identifier
// that no file declares, so go build of it fails, as a main with an error of its author
// does. go vet and go build of ./... skip testdata.
package main

var _ = undefinedThing

func main() {}
