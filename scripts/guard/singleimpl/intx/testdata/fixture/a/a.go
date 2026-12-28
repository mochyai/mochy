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

type state struct {
	Count int
}

type svc struct {
	db    DB
	count int
	cache map[string]int
}

func (s *svc) cases(ctx context.Context) {
	var got []int
	var n int
	seen := map[string]bool{}
	resetMap := map[string]bool{}
	var parentErr []error
	fixedSlots := make([]error, 2)
	var buf []int
	var p *int
	ch := make(chan int, 1)
	doneCh := make(chan struct{})
	var leaked []int
	var st state
	_ = s.db.InTx(ctx, func(ctx context.Context, tx Tx) error {
		clear(resetMap)
		clear(parentErr)
		clear(fixedSlots)
		buf = buf[:0]
		st = state{Count: 0}
		st.Count = 1                       // struct field key in leading reset is not an outer var: not reported
		resetMap["ok"] = true              // map cleared first: not reported
		fixedSlots[0] = nil                // indexed write on cleared slice: not reported
		buf = append(buf, 1)               // slice reset first: not reported
		parentErr = append(parentErr, nil) // reported: clear(slice) keeps length, append still grows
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
		ch <- 1                            // reported: channel send leaks across retries
		close(doneCh)                      // reported: closing outer channel leaks across retries
		local := 0
		local++ // declared inside: not reported
		localCh := make(chan int, 1)
		localCh <- 1   // declared inside: not reported
		close(localCh) // declared inside: not reported
		var later []int
		later = append(later, local) // declared inside: not reported
		_ = later                    // blank: not reported
		tx.OnCommit(func() {
			n++
			ch <- 2
			close(doneCh)
		}) // after commit: not reported
		for _, v := range []int{1} {
			func() { n = v }() // reported, nested literal
		}
		return nil
	})
	_ = inTx(func() error {
		leaked = []int{n} // reported: leading composite lit reads outer var, so not a fresh reset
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
	_, _, _, _, _, _ = got, n, seen, p, leaked, st
}

func other(fn func() error) { _ = fn() }
