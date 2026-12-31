package remoteapp

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/remoteapi/devicelogin"
)

// The real server, a real job file and a device paired as a phone pairs: the phone reads the jobs, and nobody
// without a session does. The job's label is not loaded in launchd, so its state is off.
func TestServe_APairedPhoneReadsTheJobs(t *testing.T) {
	const label = "com.aimux-test.no-such-job"
	const host = "mac.tail1.ts.net"
	var out, errOut syncBuffer
	cfg := config.Config{}
	cfg.Jobs.Launchd.LabelPrefixes = []string{"com.aimux-test."}
	s, home := testServer(t, cfg, &out, &errOut)
	agents := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Label</key><string>` + label +
		`</string><key>ProgramArguments</key><array><string>` + home + `/job.sh</string></array></dict></plist>`
	if err := os.WriteFile(filepath.Join(agents, label+".plist"), []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run: %v", err)
		}
	}()
	addr := regexp.MustCompile(`http://(127\.0\.0\.1:\d+)/v1`)
	for end := time.Now().Add(20 * time.Second); !addr.MatchString(out.String()) && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	m := addr.FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("no startup line: %q (stderr %q)", out.String(), errOut.String())
	}
	call := func(method, path, body, token string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, "http://"+m[1]+path, strings.NewReader(body))
		req.Host = host
		req.Header.Set("Tailscale-User-Login", "me@example.com")
		req.Header.Set("X-Forwarded-For", "100.64.0.2")
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(bytes.TrimSpace(b))
	}

	if status, body := call("GET", "/v1/jobs", "", ""); status != 401 {
		t.Errorf("no session: %d %s, want 401", status, body)
	}
	code, hash := devicelogin.NewCode()
	if err := devicelogin.Open(filepath.Join(home, ".aimux")).SetPending("phone", hash, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	canon, _ := devicelogin.CanonicalCode(code)
	sum := sha256.Sum256(devicelogin.PairMessage(host, canon))
	sig, _ := ecdsa.SignASN1(rand.Reader, key, sum[:])
	pair, _ := json.Marshal(map[string]string{"code": code, "kind": devicelogin.KindSecureEnclave,
		"publicKey": base64.StdEncoding.EncodeToString(der), "signature": base64.StdEncoding.EncodeToString(sig)})
	_, body := call("POST", "/v1/auth/pair", string(pair), "")
	var session struct{ Token string }
	if err := json.Unmarshal([]byte(body), &session); err != nil || session.Token == "" {
		t.Fatalf("pair: %s", body)
	}

	_, body = call("GET", "/v1/health", "", session.Token)
	var health struct{ Capabilities []string }
	if _ = json.Unmarshal([]byte(body), &health); slices.Contains(health.Capabilities, "jobs") != (runtime.GOOS == "darwin") {
		t.Errorf("health on %s offers %v; want jobs on macOS only", runtime.GOOS, health.Capabilities)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	want := `{"jobs":[{"label":"` + label + `","name":"no-such-job","state":"off","running":false,`
	if status, body := call("GET", "/v1/jobs", "", session.Token); status != 200 || !strings.HasPrefix(body, want) || strings.Contains(body, home) {
		t.Errorf("jobs: %d %s\nwant %s... and no path of the Mac", status, body, want)
	}
	want = `{"error":"it has written no log that aimux can find","code":"not_found"}` // launchd names the log of a loaded job only
	if status, body := call("GET", "/v1/jobs/"+label+"/log", "", session.Token); status != 404 || body != want {
		t.Errorf("log: %d %s", status, body)
	}
}
