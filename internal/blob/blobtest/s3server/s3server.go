// Package s3server starts a MinIO-compatible object store in docker for the
// blob/s3 contract and the server's S3 smoke test.
package s3server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// RequireS3Env, set to 1, turns a missing docker into a failure: a run that
// must prove blob/s3 against a real object store (CI) cannot report the
// skipped cases as passing. The counterpart of matrix.RequirePGEnv.
const RequireS3Env = "MOCHY_REQUIRE_S3"

// Image is the object store the cases run on. minio/minio left Docker Hub
// and quay.io (its community edition is archived); pgsty/silo is the
// community fork with the same S3 API, image layout and MINIO_* settings.
// The tag is the newest release at least two weeks old when it was pinned.
const Image = "pgsty/silo:RELEASE.2026-10-18T00-00-00Z"

// The root credentials of every container this package starts.
const (
	AccessKey = "mochytest"
	SecretKey = "mochytest-secret"
)

// Server is one running object store.
type Server struct {
	// Endpoint is its S3 endpoint on loopback, e.g. http://127.0.0.1:41234.
	Endpoint string
	name     string
	shared   bool
}

// Main runs a test binary's tests with Start sharing one tmpfs object store
// container (started lazily on first Start call) instead of launching a new
// container per test, and removes it when the tests end:
//
//	func TestMain(m *testing.M) { os.Exit(s3server.Main(m)) }
func Main(m *testing.M) int {
	shared.on = true
	code := m.Run()
	if err := shared.remove(); err != nil {
		fmt.Fprintf(os.Stderr, "s3server: remove shared container: %v\n", err)
		code = max(code, 1)
	}
	return code
}

var shared = &sharedServer{}

type sharedServer struct {
	on  bool
	mu  sync.Mutex
	srv *Server
}

func (sh *sharedServer) get(t *testing.T) *Server {
	t.Helper()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.srv != nil {
		return sh.srv
	}
	RequireDocker(t)
	s := startContainer(t, true)
	sh.srv = s
	return s
}

func (sh *sharedServer) remove() error {
	sh.mu.Lock()
	s := sh.srv
	sh.srv = nil
	sh.mu.Unlock()
	if s == nil {
		return nil
	}
	if out, err := exec.Command("docker", "rm", "-f", s.name).CombinedOutput(); err != nil {
		return fmt.Errorf("docker rm %s: %w %s", s.name, err, out)
	}
	return nil
}

// RequireDocker skips t when docker cannot run a container, or fails it
// when RequireS3Env is 1.
func RequireDocker(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput()
	if err == nil {
		return
	}
	if os.Getenv(RequireS3Env) == "1" {
		t.Fatalf("docker is not available and %s=1: %v %s", RequireS3Env, err, out)
	}
	t.Skipf("docker is not available, so there is no object store to run blob/s3 on: %v", err)
}

// Isolate sets the AWS credential and region variables to the stores' and
// points the shared AWS files at nothing, so the SDK's default chain finds
// these credentials and nothing of the machine's; a child process inherits
// them.
func Isolate(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"AWS_ACCESS_KEY_ID": AccessKey, "AWS_SECRET_ACCESS_KEY": SecretKey, "AWS_SESSION_TOKEN": "",
		"AWS_REGION": "us-east-1", "AWS_PROFILE": "", "AWS_CONFIG_FILE": os.DevNull,
		"AWS_SHARED_CREDENTIALS_FILE": os.DevNull,
	} {
		t.Setenv(k, v)
	}
}

// Start runs a fresh store on tmpfs, removed when t ends, and Isolates t.
// Under Main, Start reuses one shared container per test binary and cleans up
// each test's buckets on t.Cleanup instead of restarting the container.
func Start(t *testing.T) *Server {
	t.Helper()
	if shared.on {
		s := shared.get(t)
		Isolate(t)
		return s
	}
	RequireDocker(t)
	s := startContainer(t, false)
	Isolate(t)
	return s
}

func startContainer(t *testing.T, isShared bool) *Server {
	t.Helper()
	name := "mochy-s3-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	ready := false
	if isShared {
		defer func() {
			if !ready {
				if out, err := exec.Command("docker", "rm", "-f", name).CombinedOutput(); err != nil && !strings.Contains(string(out), "No such container") {
					t.Logf("docker rm %s: %v %s", name, err, out)
				}
			}
		}()
	}
	// Docker picks the host port: a port chosen here and freed before the
	// run can be taken by a parallel test in between.
	docker(t, 3*time.Minute, "run", "-d", "--name", name, "-p", "127.0.0.1::9000", "--tmpfs", "/data",
		"-e", "MINIO_ROOT_USER="+AccessKey, "-e", "MINIO_ROOT_PASSWORD="+SecretKey, Image, "server", "/data")
	if !isShared {
		t.Cleanup(func() {
			if out, err := exec.Command("docker", "rm", "-f", name).CombinedOutput(); err != nil {
				t.Errorf("docker rm %s: %v %s", name, err, out)
			}
		})
	}
	s := &Server{Endpoint: "http://" + hostPort(t, name, "9000/tcp"), name: name, shared: isShared}
	s.waitReady(t)
	docker(t, time.Minute, "exec", s.name, "mc", "alias", "set", "local", "http://127.0.0.1:9000", AccessKey, SecretKey)
	ready = true
	return s
}

// Bucket creates the bucket name, which must be new on this server. Under Main
// the bucket is removed on t.Cleanup so repeated runs (-count=N) stay isolated.
func (s *Server) Bucket(t *testing.T, name string) {
	t.Helper()
	docker(t, time.Minute, "exec", s.name, "mc", "mb", "local/"+name)
	if s.shared {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if out, err := exec.CommandContext(ctx, "docker", "exec", s.name, "mc", "rb", "--force", "local/"+name).CombinedOutput(); err != nil {
				t.Errorf("docker rm bucket %s: %v %s", name, err, out)
			}
		})
	}
}

// URL is the blob URL of bucket on s, under prefix when it is not empty.
func (s *Server) URL(bucket, prefix string) string {
	q := url.Values{"region": {"us-east-1"}, "endpoint": {s.Endpoint}, "use_path_style": {"true"}}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	return "s3://" + bucket + "?" + q.Encode()
}

func (s *Server) waitReady(t *testing.T) {
	t.Helper()
	c := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	deadline := time.Now().Add(60 * time.Second)
	for {
		resp, err := c.Get(s.Endpoint + "/minio/health/ready")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			out, _ := exec.Command("docker", "logs", s.name).CombinedOutput()
			t.Fatalf("object store at %s not ready: %v\n%s", s.Endpoint, err, out)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func docker(t *testing.T, limit time.Duration, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("docker %s: %v %s", strings.Join(args, " "), err, out)
	}
}

// hostPort is the loopback address docker published container port p of
// container name on.
func hostPort(t *testing.T, name, p string) string {
	t.Helper()
	out, err := exec.Command("docker", "port", name, p).Output()
	if err != nil {
		t.Fatalf("docker port %s %s: %v", name, p, err)
	}
	addr, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if addr == "" {
		t.Fatalf("docker port %s %s: no binding", name, p)
	}
	return addr
}
