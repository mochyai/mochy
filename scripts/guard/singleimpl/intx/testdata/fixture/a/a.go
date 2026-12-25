// Package a plants each case of the intx check; the comment on a line says
// whether it is reported.
package a

import "context"

type Tx struct{}

func (Tx) OnCommit(func()) {}

type DB struct{}

func (DB) InTx(ctx context.Context, fn func(ctx context.Context, tx Tx) error) error {
	return fn(ctx, Tx{})
}

func inTx(fn func() error) error { return fn() }

func inTxWrapper(fn func() error) error { return fn() }

var calls int

type svc struct {
	db    DB
	count int
	cache map[string]int
}

func (s *svc) cases(ctx context.Context) {
	var got []int
	var n int
	seen := map[string]bool{}
	var parentErr []error
	var buf []int
	var p *int
	_ = s.db.InTx(ctx, func(ctx context.Context, tx Tx) error {
		clear(parentErr)
		buf = buf[:0]
		parentErr = append(parentErr, nil) // reset first: not reported
		buf = append(buf, 1)               // reset first: not reported
		got = append(got, 1)               // reported
		n++                                // reported
		seen["a"] = true                   // reported
		s.count += 1                       // reported
		s.cache["k"] = 2                   // reported
		calls = 3                          // reported
		*p = 4                             // reported
		delete(seen, "a")                  // reported
		copy(got, buf)                     // reported
		clear(seen)                        // reported, not a leading reset
		local := 0
		local++ // declared inside: not reported
		var later []int
		later = append(later, local) // declared inside: not reported
		_ = later                    // blank: not reported
		tx.OnCommit(func() { n++ })  // after commit: not reported
		for _, v := range []int{1} {
			func() { n = v }() // reported, nested literal
		}
		return nil
	})
	_ = inTx(func() error {
		n += 1 // reported, the lower-case wrapper
		return nil
	})
	_ = inTxWrapper(func() error {
		n += 2 // reported, prefixed wrapper
		return nil
	})
	other(func() error {
		n = 2 // not an InTx closure: not reported
		return nil
	})
	_, _, _, _ = got, n, seen, p
}

func other(fn func() error) { _ = fn() }
