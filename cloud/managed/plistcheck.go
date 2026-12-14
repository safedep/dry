package managed

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"unicode/utf16"

	"github.com/safedep/dry/cloud/internal/smallfile"
)

// The plist library gives a dictionary a key twice as the last value, while
// the YAML reader refuses it. The checks in this file refuse it in both
// forms of a property list, so a profile and a YAML file follow one rule.

var errBadPlist = &fault{reason: "is not a valid property list"}

// checkXMLPlistKeys refuses a dictionary of an XML property list that has a
// key twice.
func checkXMLPlistKeys(data []byte) error {
	type frame struct {
		path string
		keys map[string]bool // nil for an array
		key  string
		n    int
	}
	var stack []*frame
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errBadPlist
		}
		switch el := tok.(type) {
		case xml.StartElement:
			var top *frame
			if len(stack) > 0 {
				top = stack[len(stack)-1]
			}
			name := el.Name.Local
			if name == "plist" {
				continue
			}
			if name == "key" && top != nil && top.keys != nil {
				var k string
				if dec.DecodeElement(&k, &el) != nil {
					return errBadPlist
				}
				if top.keys[k] {
					return twice(0, join(top.path, k))
				}
				top.keys[k], top.key = true, k
				continue
			}
			var path string
			switch {
			case top == nil:
			case top.keys != nil:
				path = join(top.path, top.key)
			default:
				path = fmt.Sprintf("%s[%d]", top.path, top.n)
				top.n++
			}
			switch name {
			case "dict":
				stack = append(stack, &frame{path: path, keys: map[string]bool{}})
			case "array":
				stack = append(stack, &frame{path: path})
			default:
				if dec.Skip() != nil {
					return errBadPlist
				}
			}
		case xml.EndElement:
			if (el.Name.Local == "dict" || el.Name.Local == "array") && len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
}

// bplist reads the object table of a binary property list. The plist
// library gives each reference to an array or a dictionary its own copy, and
// it decodes each object of a string on its own, also when two objects
// overlap in the file. So a file of a few hundred bytes can expand to a tree
// of gigabytes. The walk measures the expanded tree before the library reads
// it.
type bplist struct {
	data     []byte
	offSize  uint64
	refSize  uint64
	objects  uint64
	offTable uint64
	costs    []cost
}

// cost is the size of an object as the library expands it: the count of
// values, and the payload bytes of each string and data object, with each
// key and each reference counted.
type cost struct {
	values int
	bytes  int
}

// maxPayload limits the payload bytes of the expanded tree. A YAML file of
// the size limit holds no more text, and a real profile holds a few
// kilobytes, also when the writer shares one string between many keys.
const maxPayload = smallfile.MaxSize

// checkBinaryPlist refuses a binary property list whose expanded tree is
// deeper than maxDepth, holds more than maxNodes values or more than
// maxPayload bytes of strings and data, and a dictionary with a key twice.
// A shared string or number is one value, as the library reads it.
func checkBinaryPlist(data []byte) error {
	if len(data) < 40 {
		return errBadPlist
	}
	t := uint64(len(data) - 32)
	b := &bplist{
		data:     data,
		offSize:  uint64(data[t+6]),
		refSize:  uint64(data[t+7]),
		objects:  binary.BigEndian.Uint64(data[t+8:]),
		offTable: binary.BigEndian.Uint64(data[t+24:]),
	}
	top := binary.BigEndian.Uint64(data[t+16:])
	if b.offSize < 1 || b.offSize > 8 || b.refSize < 1 || b.refSize > 8 ||
		b.offTable < 9 || b.offTable >= t || b.objects > (t-b.offTable)/b.offSize || top >= b.objects {
		return errBadPlist
	}
	b.costs = make([]cost, b.objects)
	_, err := b.walk(top, "", 0)
	return err
}

func (b *bplist) uint(at, size uint64) uint64 {
	var v uint64
	for _, c := range b.data[at : at+size] {
		v = v<<8 | uint64(c)
	}
	return v
}

// object returns the offset of object i in the file.
func (b *bplist) object(i uint64) (uint64, error) {
	if i >= b.objects {
		return 0, errBadPlist
	}
	off := b.uint(b.offTable+i*b.offSize, b.offSize)
	if off >= b.offTable {
		return 0, errBadPlist
	}
	return off, nil
}

// size reads the count of the object at off and returns it with the offset
// of its content. unit is the size of one counted item in bytes.
func (b *bplist) size(off, unit uint64) (count, start uint64, err error) {
	count, start = uint64(b.data[off]&0x0F), off+1
	if count == 0x0F {
		if start >= b.offTable || b.data[start]&0xF0 != 0x10 {
			return 0, 0, errBadPlist
		}
		n := uint64(1) << (b.data[start] & 0x0F)
		start++
		if n > 8 || start+n > b.offTable {
			return 0, 0, errBadPlist
		}
		count, start = b.uint(start, n), start+n
	}
	if count > (b.offTable-start)/unit {
		return 0, 0, errBadPlist
	}
	return count, start, nil
}

func (b *bplist) refs(start, count uint64) []uint64 {
	out := make([]uint64, count)
	for i := range out {
		out[i] = b.uint(start+uint64(i)*b.refSize, b.refSize)
	}
	return out
}

// payload returns the bytes of the content of a string or a data object at
// off, and 0 for any other object.
func (b *bplist) payload(off uint64) (int, error) {
	unit := uint64(1)
	switch b.data[off] & 0xF0 {
	case 0x40, 0x50:
	case 0x60:
		unit = 2
	default:
		return 0, nil
	}
	n, _, err := b.size(off, unit)
	return int(n * unit), err
}

// key returns the key at object i. The caller counts its payload first.
func (b *bplist) key(i uint64) (string, error) {
	off, err := b.object(i)
	if err != nil {
		return "", err
	}
	switch b.data[off] & 0xF0 {
	case 0x50:
		n, start, err := b.size(off, 1)
		if err != nil {
			return "", err
		}
		return string(b.data[start : start+n]), nil
	case 0x60:
		n, start, err := b.size(off, 2)
		if err != nil {
			return "", err
		}
		u := make([]uint16, n)
		for j := range u {
			u[j] = binary.BigEndian.Uint16(b.data[start+2*uint64(j):])
		}
		return string(utf16.Decode(u)), nil
	}
	return "", errBadPlist
}

// walk returns the cost of object i as the library expands it. The depth
// limit also stops a reference cycle.
func (b *bplist) walk(i uint64, path string, depth int) (cost, error) {
	if depth > maxDepth {
		return cost{}, tooLarge(0, path)
	}
	off, err := b.object(i)
	if err != nil {
		return cost{}, err
	}
	if b.costs[i].values > 0 {
		return b.costs[i], nil
	}
	total := cost{values: 1}
	add := func(c cost) error {
		total.values += c.values
		total.bytes += c.bytes
		if total.values > maxNodes || total.bytes > maxPayload {
			return tooLarge(0, path)
		}
		return nil
	}
	switch b.data[off] & 0xF0 {
	case 0xA0:
		n, start, err := b.size(off, b.refSize)
		if err != nil {
			return cost{}, err
		}
		for j, r := range b.refs(start, n) {
			c, err := b.walk(r, fmt.Sprintf("%s[%d]", path, j), depth+1)
			if err == nil {
				err = add(c)
			}
			if err != nil {
				return cost{}, err
			}
		}
	case 0xD0:
		n, start, err := b.size(off, 2*b.refSize)
		if err != nil {
			return cost{}, err
		}
		refs := b.refs(start, 2*n)
		seen := make(map[string]bool, n)
		for j := range n {
			// The key counts before the walk decodes it, so a key that many
			// dictionaries share cannot fill the memory here either.
			koff, err := b.object(refs[j])
			if err != nil {
				return cost{}, err
			}
			kbytes, err := b.payload(koff)
			if err == nil {
				err = add(cost{bytes: kbytes})
			}
			if err != nil {
				return cost{}, err
			}
			k, err := b.key(refs[j])
			if err != nil {
				return cost{}, err
			}
			if seen[k] {
				return cost{}, twice(0, join(path, k))
			}
			seen[k] = true
			c, err := b.walk(refs[n+j], join(path, k), depth+1)
			if err == nil {
				err = add(c)
			}
			if err != nil {
				return cost{}, err
			}
		}
	default:
		if total.bytes, err = b.payload(off); err != nil {
			return cost{}, err
		}
	}
	b.costs[i] = total
	return total, nil
}
