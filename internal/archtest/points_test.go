package archtest

import "testing"

// registrationPoints are the interfaces a lower context declares for a
// higher one to implement (AGENTS.md red line 4, docs/principles.md): the
// lower context tells, the higher one listens, host collects. Each entry says
// why the call goes up. A new one needs the same kind of reason; an interface
// that only dodges an import cycle is not one.
var registrationPoints = map[string]string{
	"model/app.Notices":             "a call tells its caller of each retry and channel switch; the run loop listens to report them, model knows nothing of run",
	"run/app/loop.EpochContributor": "the run loop asks higher-layer contributors for static epoch fragments when opening an epoch; run knows nothing of memory",
}

func TestUpwardOnlyAtRegistrationPoints(t *testing.T) {
	t.Parallel()
	sum, err := moduleTypedSummary()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range sortedKeys(registrationPoints) {
		if !sum.upwardSeen[k] {
			t.Errorf("registrationPoints: %s has no implementation above it any more; remove the entry", k)
		}
	}
	banFound(t, sum.upward)
}

func TestNoDataOnlyPorts(t *testing.T) {
	t.Parallel()
	sum, err := moduleTypedSummary()
	if err != nil {
		t.Fatal(err)
	}
	banFound(t, sum.dataOnly)
}

func banFound(t *testing.T, found []string) {
	t.Helper()
	for _, f := range found {
		t.Error(f)
	}
}
