package data

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// errValue rejects an argument outside the store Value types.
var errValue = errors.New("store: unsupported value")

// convertArgs maps Value arguments to driver values: time.Time becomes UTC
// microseconds (timestamptz on PG, an INTEGER on SQLite), named types are
// reduced to their kind, and NUL in text or JSON text becomes U+FFFD on both
// engines, so PG never sees it.
func convertArgs(e store.Engine, args []any) ([]any, error) {
	out := make([]any, len(args))
	for i, a := range args {
		v, err := convertArg(e, a)
		if err != nil {
			return nil, fmt.Errorf("argument %d: %w", i+1, err)
		}
		out[i] = v
	}
	return out, nil
}

func convertArg(e store.Engine, a any) (any, error) {
	switch v := a.(type) {
	case nil:
		return nil, nil
	case []byte:
		if v == nil {
			return nil, nil
		}
		return v, nil
	case string:
		return sanitizeText(v), nil
	case time.Time:
		return timeArg(e, v), nil
	case bool, int64:
		return v, nil
	}
	rv := reflect.ValueOf(a)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, nil
		}
		return convertArg(e, rv.Elem().Interface())
	}
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if rv.Uint() > math.MaxInt64 {
			return nil, fmt.Errorf("%w: %d overflows int64", errValue, rv.Uint())
		}
		return int64(rv.Uint()), nil
	case reflect.String:
		return convertArg(e, rv.String())
	case reflect.Bool:
		return rv.Bool(), nil
	}
	return nil, fmt.Errorf("%w: %T", errValue, a)
}

func timeArg(e store.Engine, t time.Time) any {
	t = t.UTC().Truncate(time.Microsecond)
	if e == store.EngineSQLite {
		return t.UnixMicro()
	}
	return t
}

// sanitizeText replaces NUL in text with U+FFFD, the way the old system did
// before every PG write: a raw NUL byte, and in JSON text (the server keeps JSON in
// text columns) each \u0000 escape. Other text, including a non-JSON string
// that only mentions the escape, is unchanged.
func sanitizeText(s string) string {
	if strings.IndexByte(s, 0) >= 0 {
		s = kernel.SanitizeText(s)
	}
	if strings.Contains(s, `\u0000`) && json.Valid([]byte(s)) {
		return string(kernel.SanitizeJSON([]byte(s)))
	}
	return s
}

// wrapDest routes time destinations through timeScan, so either engine's
// time column reads back as UTC.
func wrapDest(dest []any) []any {
	var out []any
	for i, d := range dest {
		switch d.(type) {
		case *time.Time, **time.Time:
			if out == nil {
				out = slices.Clone(dest)
			}
			out[i] = timeScan{d}
		}
	}
	if out == nil {
		return dest
	}
	return out
}

type timeScan struct{ dest any }

func (s timeScan) Scan(src any) error {
	var t time.Time
	switch v := src.(type) {
	case nil:
		if p, ok := s.dest.(**time.Time); ok {
			*p = nil
			return nil
		}
		return fmt.Errorf("%w: NULL into time.Time", errValue)
	case time.Time:
		t = v.UTC()
	case int64:
		t = time.UnixMicro(v).UTC()
	default:
		return fmt.Errorf("%w: %T into time.Time", errValue, src)
	}
	switch p := s.dest.(type) {
	case *time.Time:
		*p = t
	case **time.Time:
		*p = &t
	}
	return nil
}

// rebindPG rewrites ? placeholders to $n outside quotes and comments.
func rebindPG(q string) string {
	var b strings.Builder
	b.Grow(len(q) + 8)
	n := 0
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch {
		case c == '\'' || c == '"':
			j := strings.IndexByte(q[i+1:], c)
			if j < 0 {
				b.WriteString(q[i:])
				return b.String()
			}
			b.WriteString(q[i : i+j+2])
			i += j + 1
		case c == '-' && i+1 < len(q) && q[i+1] == '-':
			j := strings.IndexByte(q[i:], '\n')
			if j < 0 {
				b.WriteString(q[i:])
				return b.String()
			}
			b.WriteString(q[i : i+j])
			i += j - 1
		case c == '?':
			n++
			fmt.Fprintf(&b, "$%d", n)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
