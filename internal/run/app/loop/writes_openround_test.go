package loop_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/runevent"
)

// OpenRound marks the round on the run's stream; the round's chunks commit
// numbered with it.
func TestOpenRoundNumbersTheRound(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		c := writes(d)
		if cur := c.OpenRound(w.Ref, 2, "a1"); cur != (kernel.Cursor{Gen: w.Ref.Lease.Gen}) {
			t.Fatalf("OpenRound before OpenStream = %+v, want the zero cursor", cur)
		}
		open(t, d, w)
		c.Emit(w.Ref, runevent.NewTextMessageContent("m", "one"))
		if cur := c.OpenRound(w.Ref, 2, "a1"); cur.Offset == 0 {
			t.Fatalf("OpenRound = %+v", cur)
		}
		w.StreamUpTo = c.Emit(w.Ref, runevent.NewTextMessageContent("m", "two"))
		if err := c.FlushStream(ctx, w); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, ch := range chunks(t, d, w) {
			got = append(got, string(ch.Kind)+":"+string(rune('0'+ch.Round))+":"+string(ch.After))
		}
		want := []string{"gen_start:1:", "data:1:", "round:2:a1", "data:2:"}
		if len(got) != len(want) {
			t.Fatalf("chunks %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("chunks %v, want %v", got, want)
			}
		}
	})
}
