package archtest

import "testing"

// registrationPoints are the interfaces a lower context declares for a
// higher one to implement (05-layout 2.2): the lower context
// tells, the higher one listens, host collects. Each entry says why the
// call goes up. A new one needs the same kind of reason; an interface that
// only dodges an import cycle is not one.
var registrationPoints = map[string]string{
	"model/app.Notices":             "a call tells its caller of each retry and channel switch; the run loop listens to report them, model knows nothing of run",
	"run/app/loop.EpochContributor": "the run loop asks higher-layer contributors for static epoch fragments when opening an epoch; run knows nothing of memory",
}

func TestUpwardOnlyAtRegistrationPoints(t *testing.T) {
	t.Parallel()
	is, err := moduleImpls()
	if err != nil {
		t.Fatal(err)
	}
	found, seen := upward(is, registrationPoints)
	for _, k := range sortedKeys(registrationPoints) {
		if !seen[k] {
			t.Errorf("registrationPoints: %s has no implementation above it any more; remove the entry", k)
		}
	}
	banFound(t, found)
}

func TestNoDataOnlyPorts(t *testing.T) {
	t.Parallel()
	banTyped(t, dataOnly)
}

// banTyped runs one typed rule over the module; every violation fails and
// there is no list of exceptions (AGENTS.md section 6).
func banTyped(t *testing.T, rule func([]impl) []string) {
	t.Helper()
	is, err := moduleImpls()
	if err != nil {
		t.Fatal(err)
	}
	banFound(t, rule(is))
}

func banFound(t *testing.T, found []string) {
	t.Helper()
	for _, f := range found {
		t.Error(f)
	}
}
