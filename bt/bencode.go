package bt

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strconv"
)

var (
	ErrInvalidBencode = errors.New("bt: invalid bencode")
)

// Decode parses a bencoded byte slice into Go values:
// int64 for integers, string for byte strings, []any for lists, map[string]any for dicts.
func Decode(data []byte) (any, error) {
	val, _, err := decodeAt(data, 0, nil)
	if err != nil {
		return nil, err
	}
	return val, nil
}

// DecodePrefix parses a single bencoded value from data and returns it along with the number of bytes consumed.
func DecodePrefix(data []byte) (any, int, error) {
	return decodeAt(data, 0, nil)
}

// DecodeDictWithRawInfo decodes a top-level bencoded dictionary and captures the exact raw byte slice
// of the "info" value (if present) so the SHA-1 info_hash matches the original bytes verbatim.
func DecodeDictWithRawInfo(data []byte) (map[string]any, []byte, error) {
	var rawInfo []byte
	val, _, err := decodeAt(data, 0, &rawInfo)
	if err != nil {
		return nil, nil, err
	}
	d, ok := val.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("%w: expected top-level dictionary", ErrInvalidBencode)
	}
	return d, rawInfo, nil
}

func decodeAt(data []byte, pos int, captureInfo *[]byte) (any, int, error) {
	if pos >= len(data) {
		return nil, pos, fmt.Errorf("%w: unexpected EOF at %d", ErrInvalidBencode, pos)
	}
	switch data[pos] {
	case 'i':
		end := bytes.IndexByte(data[pos+1:], 'e')
		if end < 0 {
			return nil, pos, fmt.Errorf("%w: unterminated integer at %d", ErrInvalidBencode, pos)
		}
		numBytes := data[pos+1 : pos+1+end]
		if len(numBytes) == 0 {
			return nil, pos, fmt.Errorf("%w: empty integer at %d", ErrInvalidBencode, pos)
		}
		n, err := strconv.ParseInt(string(numBytes), 10, 64)
		if err != nil {
			return nil, pos, fmt.Errorf("%w: invalid integer %q: %v", ErrInvalidBencode, numBytes, err)
		}
		return n, pos + 1 + end + 1, nil

	case 'l':
		pos++
		var list []any
		for pos < len(data) && data[pos] != 'e' {
			item, next, err := decodeAt(data, pos, nil)
			if err != nil {
				return nil, next, err
			}
			list = append(list, item)
			pos = next
		}
		if pos >= len(data) || data[pos] != 'e' {
			return nil, pos, fmt.Errorf("%w: unterminated list", ErrInvalidBencode)
		}
		return list, pos + 1, nil

	case 'd':
		pos++
		dict := make(map[string]any)
		for pos < len(data) && data[pos] != 'e' {
			keyAny, next, err := decodeAt(data, pos, nil)
			if err != nil {
				return nil, next, err
			}
			key, ok := keyAny.(string)
			if !ok {
				return nil, next, fmt.Errorf("%w: dict key must be string", ErrInvalidBencode)
			}
			valStart := next
			val, valEnd, err := decodeAt(data, valStart, nil)
			if err != nil {
				return nil, valEnd, err
			}
			if captureInfo != nil && key == "info" {
				raw := make([]byte, valEnd-valStart)
				copy(raw, data[valStart:valEnd])
				*captureInfo = raw
			}
			dict[key] = val
			pos = valEnd
		}
		if pos >= len(data) || data[pos] != 'e' {
			return nil, pos, fmt.Errorf("%w: unterminated dict", ErrInvalidBencode)
		}
		return dict, pos + 1, nil

	default:
		if data[pos] < '0' || data[pos] > '9' {
			return nil, pos, fmt.Errorf("%w: unexpected byte %q at %d", ErrInvalidBencode, data[pos], pos)
		}
		colon := bytes.IndexByte(data[pos:], ':')
		if colon < 0 {
			return nil, pos, fmt.Errorf("%w: missing string colon at %d", ErrInvalidBencode, pos)
		}
		length, err := strconv.Atoi(string(data[pos : pos+colon]))
		if err != nil || length < 0 {
			return nil, pos, fmt.Errorf("%w: invalid string length at %d", ErrInvalidBencode, pos)
		}
		start := pos + colon + 1
		end := start + length
		if end > len(data) {
			return nil, pos, fmt.Errorf("%w: string overflows buffer at %d", ErrInvalidBencode, pos)
		}
		return string(data[start:end]), end, nil
	}
}

// Encode serializes a Go value (int, int64, string, []byte, []any, []string, map[string]any) to bencode.
func Encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodeTo(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeTo(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case int:
		buf.WriteByte('i')
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		buf.WriteByte('e')
	case int32:
		buf.WriteByte('i')
		buf.WriteString(strconv.FormatInt(int64(x), 10))
		buf.WriteByte('e')
	case int64:
		buf.WriteByte('i')
		buf.WriteString(strconv.FormatInt(x, 10))
		buf.WriteByte('e')
	case uint64:
		buf.WriteByte('i')
		buf.WriteString(strconv.FormatUint(x, 10))
		buf.WriteByte('e')
	case string:
		buf.WriteString(strconv.Itoa(len(x)))
		buf.WriteByte(':')
		buf.WriteString(x)
	case []byte:
		buf.WriteString(strconv.Itoa(len(x)))
		buf.WriteByte(':')
		buf.Write(x)
	case []string:
		buf.WriteByte('l')
		for _, item := range x {
			buf.WriteString(strconv.Itoa(len(item)))
			buf.WriteByte(':')
			buf.WriteString(item)
		}
		buf.WriteByte('e')
	case []any:
		buf.WriteByte('l')
		for _, item := range x {
			if err := encodeTo(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte('e')
	case map[string]any:
		buf.WriteByte('d')
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			buf.WriteString(strconv.Itoa(len(k)))
			buf.WriteByte(':')
			buf.WriteString(k)
			if err := encodeTo(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('e')
	default:
		return fmt.Errorf("bt: unsupported bencode type %T", v)
	}
	return nil
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asInt64(v any) (int64, bool) {
	if n, ok := v.(int64); ok {
		return n, true
	}
	return 0, false
}

func asDict(v any) map[string]any {
	if d, ok := v.(map[string]any); ok {
		return d
	}
	return nil
}

func asList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
}
