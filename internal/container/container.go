// SPDX-License-Identifier: Apache-2.0

// Package container is the part of the toolbox of aiopsctl that runs the container
// runtime (ADR-061 decision 47; ADR-047 decision 38): the programs docker, docker buildx
// and docker compose against the socket of the invocation, and where that socket is
// Podman's, podman too (G3-D10). Each program is run through one exec seam and none is
// linked. It is on the toolbox list of internal/vet, so no server binary links it and no
// server process builds an image, starts or stops a unit or changes a network.
package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// Cmd is one run of a program: Name with Args, in Dir, the working directory where "",
// with Env added to the environment of aiopsctl.
type Cmd struct {
	Dir, Name string
	Args, Env []string
}

// Exec runs c and returns its standard output; an error holds its standard error.
type Exec func(ctx context.Context, c Cmd) ([]byte, error)

// Runtime is the container runtime at hand, reached through Exec, os/exec where nil.
type Runtime struct {
	Exec Exec
}

// run runs c through the seam.
func (r Runtime) run(ctx context.Context, c Cmd) ([]byte, error) {
	if r.Exec != nil {
		return r.Exec(ctx, c)
	}
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Dir, cmd.Env = c.Dir, append(os.Environ(), c.Env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if msg := bytes.TrimSpace(stderr.Bytes()); err != nil && len(msg) > 0 {
		err = fmt.Errorf("%w: %s", err, msg)
	}
	return out, err
}

// Image builds the plugin image of the plugin directory q.Dir into the OCI image layout
// q.Out (ADR-047 decision 24). Not built yet.
func (Runtime) Image(context.Context, launch.ImageRequest) (launch.ImageLayout, error) {
	return launch.ImageLayout{}, errors.New("container: Image is not built yet")
}
