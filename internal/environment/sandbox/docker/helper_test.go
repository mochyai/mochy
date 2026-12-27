package docker

// Ported from the old runner's internal/infra/sandbox/docker:
// output_utf8_test.go, task_timeout_test.go, terminal_test.go and
// env_test.go::TestEnv_ReadFile_Symlink.

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

func TestLimitedWriterUTF8Boundaries(t *testing.T) {
	source := "ab中文😀�tail"
	for limit := 0; limit <= len(source); limit++ {
		for _, chunk := range []int{1, 2, 3, 8, len(source)} {
			w := posix.NewLimitedWriter(limit)
			for offset := 0; offset < len(source); offset += chunk {
				part := source[offset:min(offset+chunk, len(source))]
				n, err := w.Write([]byte(part))
				if err != nil || n != len(part) {
					t.Fatal("write contract broken")
				}
			}
			got := w.String()
			want := source
			if limit < len(source) {
				end := limit
				for end > 0 && !utf8.ValidString(source[:end]) {
					end--
				}
				want = source[:end] + "\n... [output truncated]"
			}
			if got != want || !utf8.ValidString(got) || w.String() != got {
				t.Fatalf("limit=%d chunk=%d got=%q want=%q", limit, chunk, got, want)
			}
		}
	}
}

func TestLimitedWriterDoesNotDropCompleteRune(t *testing.T) {
	w := posix.NewLimitedWriter(6)
	if _, err := w.Write([]byte("中文")); err != nil {
		t.Fatal(err)
	}
	if got := w.String(); got != "中文" {
		t.Fatal(got)
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if got := w.String(); !strings.HasPrefix(got, "中文\n") {
		t.Fatal(got)
	}
}

func TestWithTaskTimeout(t *testing.T) {
	const def = 60 * time.Second
	tests := []struct {
		name         string
		taskTimeout  time.Duration
		callerLimit  time.Duration // 0 = no caller deadline
		wantDeadline bool
		wantApprox   time.Duration
	}{
		{"no caller deadline gets default", def, 0, true, def},
		{"longer caller deadline is kept", def, 3 * time.Minute, true, 3 * time.Minute},
		{"shorter caller deadline is kept", def, 5 * time.Second, true, 5 * time.Second},
		{"zero default leaves ctx unbounded", 0, 0, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Provider{cfg: Config{TaskTimeout: tt.taskTimeout}}
			ctx := context.Background()
			if tt.callerLimit > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.callerLimit)
				defer cancel()
			}
			got, cancel := p.withTaskTimeout(ctx)
			defer cancel()
			dl, ok := got.Deadline()
			if ok != tt.wantDeadline {
				t.Fatalf("deadline present = %v, want %v", ok, tt.wantDeadline)
			}
			if !ok {
				return
			}
			if remaining := time.Until(dl); remaining > tt.wantApprox || remaining < tt.wantApprox-time.Second {
				t.Fatalf("remaining = %v, want ~%v", remaining, tt.wantApprox)
			}
		})
	}
}

// Neutral defaults and named profile ceilings.
func TestDefaults(t *testing.T) {
	c := Config{}.withDefaults()
	want := Defaults
	if c != want {
		t.Fatalf("defaults = %+v, want %+v", c, want)
	}
	if c.Image != "debian:bookworm-slim" || c.MemoryBytes != 2<<30 || c.NanoCPUs != 2_000_000_000 || c.ShmSize != 256<<20 || c.PidsLimit != 1024 || c.DisableInit {
		t.Fatalf("unexpected neutral defaults: %+v", c)
	}
	if res, err := c.resolveResources(execenv.Spec{Profile: ProfileHeavy}); err != nil || res != HeavyProfileSpec {
		t.Fatalf("heavy profile = %+v, %v", res, err)
	}
	if _, err := c.resolveResources(execenv.Spec{MemoryBytes: c.MaxResources.MemoryBytes + 1}); err == nil {
		t.Fatal("override above ceiling should fail")
	}
	if err := (Config{PullPolicy: "sometimes"}).Validate(); err == nil {
		t.Fatal("an unknown pull policy validated")
	}
	if err := (Config{WorkDir: "rel"}).Validate(); err == nil {
		t.Fatal("a relative work dir validated")
	}
}

func TestAttachTerminalExecCleansUpFailedStart(t *testing.T) {
	attachErr := errors.New("attach failed")
	cleanupErr := errors.New("cleanup failed")
	cleanupCalled := false
	_, err := attachTerminalExec(context.Background(), "exec-id",
		func(context.Context, string, client.ExecAttachOptions) (client.ExecAttachResult, error) {
			return client.ExecAttachResult{}, attachErr
		},
		func() error {
			cleanupCalled = true
			return cleanupErr
		})
	if !errors.Is(err, attachErr) {
		t.Fatalf("attach error = %v", err)
	}
	if !errors.Is(err, cleanupErr) {
		t.Fatalf("cleanup error was lost: %v", err)
	}
	if !cleanupCalled {
		t.Fatal("failed terminal attach did not trigger process cleanup")
	}
}

func TestAttachTerminalExecDoesNotCleanUpSuccessfulAttach(t *testing.T) {
	cleanupCalled := false
	_, err := attachTerminalExec(context.Background(), "exec-id",
		func(context.Context, string, client.ExecAttachOptions) (client.ExecAttachResult, error) {
			return client.ExecAttachResult{}, nil
		},
		func() error {
			cleanupCalled = true
			return nil
		})
	if err != nil {
		t.Fatalf("attach terminal: %v", err)
	}
	if cleanupCalled {
		t.Fatal("successful terminal attach triggered cleanup")
	}
}

// fileDocker serves stat and copy-out from a map of paths; a path with a
// link names its target.
type fileDocker struct {
	api
	links  map[string]string
	files  map[string]string
	copied []string
}

func (f *fileDocker) ContainerStatPath(_ context.Context, _ string, o client.ContainerStatPathOptions) (client.ContainerStatPathResult, error) {
	p := o.Path
	if target, ok := f.links[p]; ok {
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: p, Mode: fs.ModeSymlink, LinkTarget: target}}, nil
	}
	if data, ok := f.files[p]; ok {
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: p, Mode: 0o644, Size: int64(len(data))}}, nil
	}
	return client.ContainerStatPathResult{}, notFoundErr{}
}

func (f *fileDocker) CopyFromContainer(_ context.Context, _ string, o client.CopyFromContainerOptions) (client.CopyFromContainerResult, error) {
	p := o.SourcePath
	f.copied = append(f.copied, p)
	data, ok := f.files[p]
	if !ok {
		return client.CopyFromContainerResult{}, notFoundErr{}
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	name := p[strings.LastIndex(p, "/")+1:]
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
		return client.CopyFromContainerResult{}, err
	}
	if _, err := tw.Write([]byte(data)); err != nil {
		return client.CopyFromContainerResult{}, err
	}
	if err := tw.Close(); err != nil {
		return client.CopyFromContainerResult{}, err
	}
	return client.CopyFromContainerResult{Content: io.NopCloser(&buf)}, nil
}

// Reading through a link copies the link's target out, whose name differs
// from the link's, and returns the target's content.
func TestEnv_ReadFile_Symlink(t *testing.T) {
	cli := &fileDocker{
		links: map[string]string{"/app/config": "/etc/myapp/config.yaml"},
		files: map[string]string{"/etc/myapp/config.yaml": "key: value", "/tmp/hello.txt": "content"},
	}
	p := newProvider(cli, Config{}, slog.New(slog.DiscardHandler))
	w := &world{p: p, id: "c1", ref: execenv.Ref{Provider: "docker", Handle: "c1"}}
	for _, tc := range []struct{ path, copied, want string }{
		{"/app/config", "/etc/myapp/config.yaml", "key: value"},
		{"/tmp/hello.txt", "/tmp/hello.txt", "content"},
	} {
		cli.copied = nil
		data, _, err := w.FS().Read(context.Background(), execenv.Target{Path: tc.path}, 0, 1<<20)
		if err != nil {
			t.Fatalf("Read %s: %v", tc.path, err)
		}
		if string(data) != tc.want || len(cli.copied) != 1 || cli.copied[0] != tc.copied {
			t.Fatalf("Read %s = %q via %v, want %q via %s", tc.path, data, cli.copied, tc.want, tc.copied)
		}
	}
}
