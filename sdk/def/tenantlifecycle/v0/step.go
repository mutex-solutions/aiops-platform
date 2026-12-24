// SPDX-License-Identifier: Apache-2.0

package tenantlifecycle

import (
	"context"
	"errors"
	"fmt"
	"strings"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Step is what a listener is asked for. The tenant is the one of the handle in the context of
// the call and no field, since the identity of a tenant is never an argument
// (07-c4-plugin-sdk.md section 4.5).
type Step struct {
	// Undo asks for the step to be taken back.
	Undo bool

	answer func(row string, err error)
}

// Listen registers fn as the step of c's plugin in the saga of hook, as an effect of c's
// fiber. The plugin lists hook.Use(kernel.DefaultStage) in its Hooks.
//
// The steps run one after the other, by plugin id, those of the rows under an installed
// artifact behind all others. An error or a panic of fn ends the attempt, and the steps
// behind it are not asked; the saga asks again, from the first one. An error that is ErrNotYet is no
// failure, and the saga waits for as long as it takes. After the last attempt
// each fn is asked with Undo, in the same order, also one that was never asked for its step,
// and an error keeps none from being asked. So fn is idempotent both ways, and its undo rests
// on nothing that another listener undoes.
//
// It panics where the On of a kernel.Event does, and with ErrInTree, which fail the fiber.
func Listen(c *kernel.Context, hook *kernel.Event[Step], fn func(context.Context, Step) error) {
	if c == nil || fn == nil {
		hook.On(c, kernel.DefaultStage, nil) // which refuses both
	}
	row, _ := composition.RowOf(c)
	if strings.HasPrefix(row, "@") {
		panic(fmt.Errorf("hook %s: row %s: %w", hook.Name(), row, ErrInTree))
	}
	hook.On(c, kernel.DefaultStage, func(ctx context.Context, s Step) (any, error) {
		err := call(ctx, s, fn)
		if s.answer != nil {
			s.answer(row, err)
		}
		if err == nil || s.Undo {
			return nil, nil
		}
		return err, nil // the kernel skips a listener that errors, and a value ends the chain
	})
}

func call(ctx context.Context, s Step, fn func(context.Context, Step) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &kernel.PanicError{Value: p}
		}
	}()
	return fn(ctx, Step{Undo: s.Undo})
}

// Dispatch asks the listeners that one of to reaches for one step, for the provider of Key and
// its fake. ctx carries the handle of the tenant. It is nil when each of them, and each of
// rows, the ids of the rows that declare the hook, answered with success. Its error names the
// row of each failure.
func Dispatch(ctx context.Context, d kernel.EventDispatcher[Step], to []kernel.Audience, rows []string, undo bool) error {
	var errs []error
	heard := map[string]bool{}
	step := Step{Undo: undo, answer: func(row string, err error) {
		heard[row] = true
		if err != nil {
			errs = append(errs, fmt.Errorf("row %q: %w", row, err))
		}
	}}
	for _, a := range to {
		stopped, err := d.Serial(ctx, a, step)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		if stopped != nil {
			if len(errs) == 0 {
				return fmt.Errorf("a listener that Listen did not register ended the chain with %v", stopped)
			}
			return errors.Join(errs...)
		}
	}
	for _, row := range rows {
		if !heard[row] {
			errs = append(errs, fmt.Errorf("row %q: %w", row, ErrNoAnswer))
		}
	}
	return errors.Join(errs...)
}
