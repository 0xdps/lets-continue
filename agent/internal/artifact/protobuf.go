package artifact

// A minimal protobuf wire reader. Cursor's conversationState and its step records are protobuf
// messages whose 32-byte fields are SHA-256 keys of other blobs. We do not know the schema, so we
// walk the wire format and treat every 32-byte field as a possible reference.

type field struct {
	num  int
	wire int
	data []byte
	val  uint64
}

func readVarint(b []byte, i int) (uint64, int, bool) {
	var r uint64
	var shift uint
	for i < len(b) && shift < 64 {
		c := b[i]
		i++
		r |= uint64(c&0x7f) << shift
		shift += 7
		if c&0x80 == 0 {
			return r, i, true
		}
	}
	return 0, i, false
}

// parseFields returns nil when b is not a well-formed protobuf message.
func parseFields(b []byte) []field {
	var out []field
	i := 0
	for i < len(b) {
		key, next, ok := readVarint(b, i)
		if !ok {
			return nil
		}
		i = next
		f := field{num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case 0:
			v, next, ok := readVarint(b, i)
			if !ok {
				return nil
			}
			f.val, i = v, next
		case 2:
			n, next, ok := readVarint(b, i)
			if !ok || n > uint64(len(b)-next) {
				return nil
			}
			f.data = b[next : next+int(n)]
			i = next + int(n)
		case 1:
			if i+8 > len(b) {
				return nil
			}
			i += 8
		case 5:
			if i+4 > len(b) {
				return nil
			}
			i += 4
		default:
			return nil
		}
		if f.num == 0 {
			return nil
		}
		out = append(out, f)
	}
	return out
}

// references returns every 32-byte length-delimited value in b, descending into nested messages.
func references(b []byte, depth int) [][]byte {
	if depth > 6 || len(b) < 3 || b[0] == '{' {
		return nil
	}
	var out [][]byte
	for _, f := range parseFields(b) {
		if f.wire != 2 {
			continue
		}
		if len(f.data) == 32 {
			out = append(out, f.data)
			continue
		}
		out = append(out, references(f.data, depth+1)...)
	}
	return out
}
