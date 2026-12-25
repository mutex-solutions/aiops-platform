// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// events reads server-sent events and calls each with the data of one, until the data [DONE] or
// the end of r. The data of an event is only good until each returns. Comments and the other
// fields of an event are skipped.
func events(r io.Reader, each func(data []byte) error) error {
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, 0, 16<<10), maxEvent)
	var data []byte
	some := false // the event has data
	flush := func() (done bool, err error) {
		if !some {
			return false, nil
		}
		defer func() { data, some = data[:0], false }()
		if bytes.Equal(data, []byte("[DONE]")) {
			return true, nil
		}
		return false, each(data)
	}
	for lines.Scan() {
		line := bytes.TrimSuffix(lines.Bytes(), []byte("\r"))
		if len(line) == 0 {
			if done, err := flush(); done || err != nil {
				return err
			}
			continue
		}
		value, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		if some {
			data = append(data, '\n')
		}
		data, some = append(data, bytes.TrimPrefix(value, []byte(" "))...), true
		if len(data) > maxEvent {
			return fmt.Errorf("an event of the upstream is over %d bytes", maxEvent)
		}
	}
	if err := lines.Err(); errors.Is(err, bufio.ErrTooLong) {
		return fmt.Errorf("an event of the upstream is over %d bytes", maxEvent)
	} else if err != nil {
		return fmt.Errorf("the stream of the upstream broke off: %w", err)
	}
	_, err := flush() // a server that ends the last event with no empty line
	return err
}
