// SPDX-License-Identifier: Apache-2.0

// Package unit renders the unit files of a remote plugin under remote/units/<plugin id>/
// of a home (ADR-047 decisions 31 and 46; ADR-063 decision 25; G3-D19). Not built yet.
package unit

import "errors"

// Input is what a unit is rendered from: the plugin id, the image reference by digest
// and the words of entrypoint; the absolute path of remote/instances/<id>/ of the home;
// and the uid and gid of the site user.
type Input struct {
	ID, Image, Entrypoint string
	Instance              string
	UID, GID              int
}

// Name returns the unit name of the plugin id (ADR-047 decision 46). Not built yet.
func Name(string) string { return "" }

// Render returns the three files of the unit of in. Not built yet.
func Render(Input) (map[string][]byte, error) {
	return nil, errors.New("unit: the renderer is not built yet")
}
