// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// An empty message of OTLP has two bytes on the wire and a hundred or two in the process,
// so the frame that bounds an export does not bound what it costs to decode. The proxy
// therefore walks the bytes first and decodes a copy that holds the fields it reads, of
// the records in the bounds alone.

// fields is what the proxy reads of a message, by the number of the field.
type fields []field

type field struct {
	as role
	in fields // of a message, where only some of them are read
}

type role int

const (
	unread role = iota
	plain
	container // a message that holds records at some depth
	record    // a point, a span or a log record
	attribute // an entry of the attributes of a record
)

// otlp is what the proxy reads of a MetricsData, a TracesData and a LogsData.
func otlp() (metrics, spans, logs fields) {
	value := field{as: plain}
	text := field{plain, fields{1: value}} // of an AnyValue, whose other forms are read as none
	attributes := field{attribute, fields{1: value, 2: text}}
	number := field{record, fields{4: value, 6: value, 7: attributes}}
	histogram := field{record, fields{4: value, 5: value, 7: value, 9: attributes}}
	other := field{container, fields{1: {record, fields{}}}} // its points are counted
	in := func(records field) fields { return fields{1: {container, fields{2: {container, fields{2: records}}}}} }

	metrics = in(field{container, fields{1: value, 2: value, 5: {container, fields{1: number}}, 7: {container, fields{1: number, 2: value, 3: value}},
		9: {container, fields{1: histogram, 2: value}}, 10: other, 11: other}})
	spans = in(field{record, fields{1: value, 2: value, 4: value, 5: value, 7: value, 8: value, 9: attributes, 15: {plain, fields{2: value, 3: value}}}})
	logs = in(field{record, fields{2: value, 5: text, 6: attributes}})
	return metrics, spans, logs
}

// decode decodes into out what the proxy reads of data, and returns the drops so far: the
// records after the first ones that are in the bounds, and each message without the record
// that belongs in it, which counts as one. Data that does not decode is one drop, and out
// stays empty.
func (r *row) decode(data []byte, all fields, out proto.Message) drops {
	c := cutter{d: drops{}, left: r.bounds.RecordsPerExport, keys: r.bounds.AttributeKeys + ownLabels + 1, out: make([]byte, 0, len(data))}
	if !c.message(data, all) || proto.Unmarshal(c.out, out) != nil {
		proto.Reset(out)
		return drops{badForm: 1}
	}
	c.d[overRecords] = max(-c.left, 0)
	return c.d
}

type cutter struct {
	d          drops
	left       int // the records that are still read, below 0 those that are not
	met, taken int // the records so far, and those of them that out holds
	keys       int // how many attributes of a record are copied: one more than a bound admits
	out        []byte
}

// next meets a record, and says whether it is one of the first ones.
func (c *cutter) next() bool {
	c.met++
	c.left--
	return c.left >= 0
}

// message copies what is read of in, and says whether in is well formed.
func (c *cutter) message(in []byte, all fields) bool {
	attrs := 0
	for len(in) != 0 {
		num, typ, n := protowire.ConsumeTag(in)
		if n < 0 {
			return false
		}
		size := protowire.ConsumeFieldValue(num, typ, in[n:])
		if size < 0 {
			return false
		}
		whole, inner := in[:n+size], in[n:n+size]
		in = in[n+size:]
		if int(num) >= len(all) || all[num].as == unread {
			continue
		}
		f := &all[num]
		switch {
		case f.in == nil:
			c.out = append(c.out, whole...)
			continue
		case typ != protowire.BytesType: // not the type that the field has
			continue
		case f.as == record && !c.next():
			continue
		case f.as == record:
			c.taken++
		case f.as == attribute:
			if attrs++; attrs > c.keys {
				continue
			}
		}
		body, _ := protowire.ConsumeBytes(inner)
		start, met, taken := len(c.out), c.met, c.taken
		c.out = protowire.AppendTag(c.out, num, typ)
		// The length comes last. It has the bytes that the one of body needs, so that the copy
		// is never longer than in.
		at := len(c.out)
		c.out = append(c.out, make([]byte, protowire.SizeVarint(uint64(len(body))))...)
		from := len(c.out)
		if !c.message(body, f.in) {
			return false
		}
		if f.as == container && c.met == met && c.next() {
			c.d[badForm]++
		}
		if f.as == container && c.taken == taken {
			c.out = c.out[:start]
			continue
		}
		for length := len(c.out) - from; at < from; at, length = at+1, length>>7 {
			if c.out[at] = byte(length & 0x7f); at < from-1 {
				c.out[at] |= 0x80
			}
		}
	}
	return true
}
