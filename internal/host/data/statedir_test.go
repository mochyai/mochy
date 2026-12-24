package data

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/kernel"
)

func open(t *testing.T, env map[string]string) *Dir {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	d.getenv = func(k string) string { return env[k] }
	return d
}

func TestInstallIDStable(t *testing.T) {
	d := open(t, nil)
	a, err := d.InstallID()
	if err != nil || len(a) != 32 {
		t.Fatalf("InstallID = %q, %v", a, err)
	}
	b, err := d.InstallID()
	if err != nil || b != a {
		t.Fatalf("second InstallID = %q, %v; want %q", b, err, a)
	}
	again, _ := Open(d.path)
	if c, _ := again.InstallID(); c != a {
		t.Fatalf("reopened InstallID = %q, want %q", c, a)
	}
	assertPrivateFile(t, d, installFile)
}

func TestRootKey(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		stored  string
		want    string
		wantErr error
	}{
		{name: "none", wantErr: app.ErrNoRootKey},
		{name: "stored", stored: "file-key", want: "file-key"},
		{name: "env wins", env: map[string]string{RootKeyEnv: "env-key"}, stored: "file-key", want: "env-key"},
		{name: "env only", env: map[string]string{RootKeyEnv: "env-key"}, want: "env-key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := open(t, c.env)
			if c.stored != "" {
				if err := d.Create(kernel.NewSecret(c.stored)); err != nil {
					t.Fatal(err)
				}
			}
			k, err := d.Load()
			if !errors.Is(err, c.wantErr) || k.Reveal() != c.want {
				t.Fatalf("Load = %q, %v; want %q, %v", k.Reveal(), err, c.want, c.wantErr)
			}
		})
	}
}

func TestCreateKeepsExisting(t *testing.T) {
	d := open(t, nil)
	if err := d.Create(kernel.NewSecret("first")); err != nil {
		t.Fatal(err)
	}
	if err := d.Create(kernel.NewSecret("second")); !errors.Is(err, app.ErrExists) {
		t.Fatalf("second Create = %v, want ErrExists", err)
	}
	if k, _ := d.Load(); k.Reveal() != "first" {
		t.Fatalf("Load = %q, want first", k.Reveal())
	}
	assertPrivateFile(t, d, rootKeyFile)
	if left, _ := filepath.Glob(filepath.Join(d.path, ".*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestConcurrentCreateSingleWinner(t *testing.T) {
	const contenders = 32
	for trial := range 10 {
		d := open(t, nil)
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, contenders)
		for i := range contenders {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				errs[i] = d.Create(kernel.NewSecret(fmt.Sprintf("key-%d", i)))
			}(i)
		}
		close(start)
		wg.Wait()

		winner := -1
		for i, err := range errs {
			switch {
			case err == nil:
				if winner != -1 {
					t.Fatalf("trial %d: multiple winners (%d and %d)", trial, winner, i)
				}
				winner = i
			case !errors.Is(err, app.ErrExists):
				t.Fatalf("trial %d contender %d: unexpected error %v", trial, i, err)
			}
		}
		if winner == -1 {
			t.Fatalf("trial %d: no winner", trial)
		}
		got, err := d.Load()
		if err != nil || got.Reveal() != fmt.Sprintf("key-%d", winner) {
			t.Fatalf("trial %d: Load = %q, %v; want key-%d", trial, got.Reveal(), err, winner)
		}
		assertPrivateFile(t, d, rootKeyFile)
		if left, _ := filepath.Glob(filepath.Join(d.path, ".*")); len(left) != 0 {
			t.Fatalf("trial %d: temp files left: %v", trial, left)
		}
	}
}

func TestConcurrentInstallIDSingleWinner(t *testing.T) {
	const contenders = 32
	d := open(t, nil)
	start := make(chan struct{})
	var wg sync.WaitGroup
	ids := make([]string, contenders)
	errs := make([]error, contenders)
	for i := range contenders {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ids[i], errs[i] = d.InstallID()
		}(i)
	}
	close(start)
	wg.Wait()

	want, err := d.InstallID()
	if err != nil || len(want) != 32 {
		t.Fatalf("InstallID = %q, %v", want, err)
	}
	for i := range contenders {
		if errs[i] != nil || ids[i] != want {
			t.Fatalf("contender %d = %q, %v; want %q", i, ids[i], errs[i], want)
		}
	}
}
