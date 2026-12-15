//go:build nats_server

package natsconn_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/whoAngeel/worker/internal/messaging"
	"github.com/whoAngeel/worker/internal/natsconn"
)

const testJobID = "job-98b2-1"

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testServer struct {
	clientPort  int
	monitorPort int
	cfgPath     string
	caFile      string
	otherCAFile string
	coordPass   string
	workerPass  string
	logs        *lockedBuffer
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand.Read() error = %v", err)
	}
	return hex.EncodeToString(b)
}

func serialNumber(t *testing.T) *big.Int {
	t.Helper()
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatalf("rand.Int() error = %v", err)
	}
	return n
}

type testCA struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM []byte
}

func newTestCA(t *testing.T, commonName string) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serialNumber(t),
		Subject: pkix.Name{
			CommonName: commonName,
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate(CA) error = %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate(CA) error = %v", err)
	}
	return testCA{
		cert:    cert,
		key:     key,
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}
}

func writePEMFile(t *testing.T, path, blockType string, der []byte, mode os.FileMode) {
	t.Helper()
	data := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der})
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatalf("os.WriteFile(%q) error = %v", path, err)
	}
}

func issueServerCert(t *testing.T, dir string, ca testCA) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serialNumber(t),
		Subject: pkix.Name{
			CommonName: "localhost",
		},
		NotBefore:   time.Now().Add(-time.Hour),
		NotAfter:    time.Now().Add(24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("CreateCertificate(server) error = %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey() error = %v", err)
	}
	certFile = filepath.Join(dir, "server.crt")
	keyFile = filepath.Join(dir, "server.key")
	writePEMFile(t, certFile, "CERTIFICATE", der, 0o644)
	writePEMFile(t, keyFile, "EC PRIVATE KEY", keyDER, 0o600)
	return certFile, keyFile
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() error = %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("listener.Close() error = %v", err)
	}
	return port
}

// renderServerSecrets renders nats-secrets.conf in the format of
// deploy/nats/nats-secrets.conf.example.
func renderServerSecrets(coordPass, workerPass string) string {
	return fmt.Sprintf(
		"COORDINATOR_NATS_PASSWORD: %q\nWORKER_NATS_PASSWORD: %q\n",
		coordPass,
		workerPass,
	)
}

// numberLikePasswords returns passwords that nats-server would parse as
// numbers if they reached it unquoted (through environment substitution):
// digits followed by e and digits (a float in nats-server 2.11) and only
// digits (an integer). Both are possible outputs of openssl rand -hex.
func numberLikePasswords(t *testing.T) (coordPass, workerPass string) {
	t.Helper()
	coordPass = "6143493e84" + randomHex(t, 27)
	b := make([]byte, 64)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand.Read() error = %v", err)
	}
	for i := range b {
		b[i] = '0' + b[i]%10
	}
	return coordPass, string(b)
}

func renderServerConfig(
	t *testing.T,
	certFile, keyFile, storeDir string,
	clientPort, monitorPort int,
	coordPass, workerPass string,
) string {
	t.Helper()
	path := filepath.Join(repoRoot(t), "deploy", "nats", "nats-server.conf")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read reference NATS config %q: %v", path, err)
	}
	rendered := string(raw)
	replacements := []struct {
		oldValue string
		newValue string
	}{
		{"listen: 127.0.0.1:4222", fmt.Sprintf("listen: 127.0.0.1:%d", clientPort)},
		{"http: 127.0.0.1:8222", fmt.Sprintf("http: 127.0.0.1:%d", monitorPort)},
		{`cert_file: "/etc/trasgo/nats/server.crt"`, fmt.Sprintf("cert_file: %q", certFile)},
		{`key_file: "/etc/trasgo/nats/server.key"`, fmt.Sprintf("key_file: %q", keyFile)},
		{`store_dir: "/var/lib/nats/jetstream"`, fmt.Sprintf("store_dir: %q", storeDir)},
	}
	for _, replacement := range replacements {
		if !strings.Contains(rendered, replacement.oldValue) {
			t.Fatalf(
				"reference NATS config %q does not contain required line %q",
				path,
				replacement.oldValue,
			)
		}
		rendered = strings.ReplaceAll(rendered, replacement.oldValue, replacement.newValue)
	}
	return rendered
}

func startTestServer(t *testing.T) *testServer {
	t.Helper()
	bin := os.Getenv("NATS_SERVER_BIN")
	if bin == "" {
		t.Skip("NATS_SERVER_BIN is not set")
	}
	if info, err := os.Stat(bin); err != nil || info.IsDir() {
		t.Fatalf("NATS_SERVER_BIN %q is not an executable file: %v", bin, err)
	}

	dir := t.TempDir()
	ca := newTestCA(t, "trasgo-nats-test-ca")
	otherCA := newTestCA(t, "unrelated-ca")

	caFile := filepath.Join(dir, "ca.crt")
	otherCAFile := filepath.Join(dir, "other-ca.crt")
	if err := os.WriteFile(caFile, ca.certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherCAFile, otherCA.certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := issueServerCert(t, dir, ca)

	storeDir := filepath.Join(dir, "jetstream")
	clientPort := freeLoopbackPort(t)
	monitorPort := freeLoopbackPort(t)
	coordPass, workerPass := numberLikePasswords(t)

	confText := renderServerConfig(
		t, certFile, keyFile, storeDir,
		clientPort, monitorPort,
		coordPass, workerPass,
	)
	cfgPath := filepath.Join(dir, "nats-server.conf")
	if err := os.WriteFile(cfgPath, []byte(confText), 0o600); err != nil {
		t.Fatal(err)
	}
	secretsPath := filepath.Join(dir, "nats-secrets.conf")
	secrets := renderServerSecrets(coordPass, workerPass)
	if err := os.WriteFile(secretsPath, []byte(secrets), 0o600); err != nil {
		t.Fatal(err)
	}

	logs := &lockedBuffer{}
	cmd := exec.Command(bin, "-c", cfgPath)
	cmd.Stdout = logs
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start nats-server: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-waitCh:
		case <-time.After(5 * time.Second):
		}
	}
	t.Cleanup(stop)

	deadline := time.Now().Add(10 * time.Second)
	addr := fmt.Sprintf("127.0.0.1:%d", clientPort)
	for {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("nats-server did not become ready on %s: %v\nlogs:\n%s", addr, err, logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	return &testServer{
		clientPort:  clientPort,
		monitorPort: monitorPort,
		cfgPath:     cfgPath,
		caFile:      caFile,
		otherCAFile: otherCAFile,
		coordPass:   coordPass,
		workerPass:  workerPass,
		logs:        logs,
	}
}

func (s *testServer) coordinatorConfig(caFile string) natsconn.Config {
	return natsconn.Config{
		URL:      fmt.Sprintf("nats://127.0.0.1:%d", s.clientPort),
		User:     "coordinator",
		Password: s.coordPass,
		CAFile:   caFile,
	}
}

func (s *testServer) workerConfig(caFile string) natsconn.Config {
	return natsconn.Config{
		URL:      fmt.Sprintf("nats://127.0.0.1:%d", s.clientPort),
		User:     "worker",
		Password: s.workerPass,
		CAFile:   caFile,
	}
}

func connectWithConfig(
	cfg natsconn.Config,
	name, inboxPrefix string,
	extra ...nats.Option,
) (*nats.Conn, error) {
	options, err := natsconn.Options(cfg, name, inboxPrefix)
	if err != nil {
		return nil, err
	}
	connectOptions := []nats.Option{
		nats.Name(name),
		nats.Timeout(3 * time.Second),
	}
	connectOptions = append(connectOptions, options...)
	connectOptions = append(connectOptions, extra...)
	return nats.Connect(cfg.URL, connectOptions...)
}

func mustConnectCoordinator(t *testing.T, s *testServer) *nats.Conn {
	t.Helper()
	nc, err := connectWithConfig(
		s.coordinatorConfig(s.caFile),
		"coordinator",
		natsconn.CoordinatorInboxPrefix,
	)
	if err != nil {
		t.Fatalf("coordinator connect error = %v", err)
	}
	t.Cleanup(nc.Close)
	return nc
}

func mustConnectWorker(t *testing.T, s *testServer, extra ...nats.Option) *nats.Conn {
	t.Helper()
	nc, err := connectWithConfig(
		s.workerConfig(s.caFile),
		"worker-01",
		natsconn.WorkerInboxPrefix,
		extra...,
	)
	if err != nil {
		t.Fatalf("worker connect error = %v", err)
	}
	t.Cleanup(nc.Close)
	return nc
}

func isPermissionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, nats.ErrPermissionViolation) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "permission") || strings.Contains(msg, "authorization")
}

func expectPermissionError(t *testing.T, label string, nc *nats.Conn, op func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := op(ctx)
	if isPermissionError(err) {
		return
	}
	if last := nc.LastError(); isPermissionError(last) {
		return
	}
	t.Fatalf(
		"%s: error = %v (last NATS error = %v), want permissions/authorization error",
		label,
		err,
		nc.LastError(),
	)
}

func fetchOne(t *testing.T, broker jetstream.Consumer, wait time.Duration) jetstream.Msg {
	t.Helper()
	deadline := time.Now().Add(wait)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("timed out after %s waiting for a JetStream message", wait)
		}
		batch, err := broker.Fetch(1, jetstream.FetchMaxWait(remaining))
		if err != nil {
			t.Fatalf("Fetch() error = %v", err)
		}
		var got jetstream.Msg
		for msg := range batch.Messages() {
			got = msg
		}
		if err := batch.Error(); err != nil {
			t.Fatalf("Fetch() batch error = %v", err)
		}
		if got != nil {
			return got
		}
	}
}

func decodeJobID(t *testing.T, msg jetstream.Msg) string {
	t.Helper()
	var job messaging.JobMessage
	if err := json.Unmarshal(msg.Data(), &job); err != nil {
		t.Fatalf("decode job message error = %v", err)
	}
	return job.JobID
}

func TestNATSTLSAuthorization(t *testing.T) {
	srv := startTestServer(t)

	t.Run("valid TLS and coordinator credentials connect", func(t *testing.T) {
		nc := mustConnectCoordinator(t, srv)
		if !nc.IsConnected() {
			t.Fatal("coordinator connection is not connected")
		}
	})

	t.Run("unknown CA is rejected", func(t *testing.T) {
		cfg := srv.coordinatorConfig(srv.otherCAFile)
		nc, err := connectWithConfig(cfg, "coordinator", natsconn.CoordinatorInboxPrefix)
		if err == nil {
			nc.Close()
			t.Fatal("connect with unrelated CA succeeded, want TLS rejection")
		}
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, "x509") &&
			!strings.Contains(msg, "certificate") &&
			!strings.Contains(msg, "authority") &&
			!strings.Contains(msg, "tls") {
			t.Fatalf("connect error = %v, want TLS certificate error", err)
		}
	})

	t.Run("wrong server identity is rejected", func(t *testing.T) {
		cfg := srv.coordinatorConfig(srv.caFile)
		caPEM, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			t.Fatal(err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			t.Fatal("AppendCertsFromPEM() failed")
		}
		// natsconn.Options derives ServerName from the URL host, which is
		// 127.0.0.1 here and is present in the server certificate SANs. Force a
		// different expected identity to exercise hostname verification.
		tlsConfig := &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
			ServerName: "wrong.example",
		}
		options := []nats.Option{
			nats.Name("wrong-identity"),
			nats.Timeout(3 * time.Second),
			nats.Secure(tlsConfig),
			nats.UserInfo(cfg.User, cfg.Password),
			nats.CustomInboxPrefix(natsconn.CoordinatorInboxPrefix),
		}
		nc, err := nats.Connect(cfg.URL, options...)
		if err == nil {
			nc.Close()
			t.Fatal("connect with wrong server identity succeeded, want TLS rejection")
		}
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, "x509") &&
			!strings.Contains(msg, "certificate") &&
			!strings.Contains(msg, "wrong.example") &&
			!strings.Contains(msg, "tls") {
			t.Fatalf("connect error = %v, want TLS identity error", err)
		}
	})

	t.Run("wrong password is rejected", func(t *testing.T) {
		cfg := srv.coordinatorConfig(srv.caFile)
		cfg.Password = "wrong-password"
		nc, err := connectWithConfig(cfg, "coordinator", natsconn.CoordinatorInboxPrefix)
		if err == nil {
			nc.Close()
			t.Fatal("connect with wrong password succeeded, want authorization rejection")
		}
		if !isPermissionError(err) && !strings.Contains(strings.ToLower(err.Error()), "auth") {
			t.Fatalf("connect error = %v, want authorization violation", err)
		}
	})

	t.Run("coordinator creates topology and publishes a job", func(t *testing.T) {
		nc := mustConnectCoordinator(t, srv)
		js, err := jetstream.New(nc)
		if err != nil {
			t.Fatalf("jetstream.New() error = %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := messaging.EnsureTopology(ctx, js); err != nil {
			t.Fatalf("EnsureTopology() error = %v", err)
		}
		publisher := messaging.NewPublisher(js)
		if err := publisher.PublishJob(ctx, testJobID); err != nil {
			t.Fatalf("PublishJob() error = %v", err)
		}
	})

	t.Run("worker fetches, naks and double-acks with its permissions", func(t *testing.T) {
		nc := mustConnectWorker(t, srv)
		js, err := jetstream.New(nc)
		if err != nil {
			t.Fatalf("jetstream.New() error = %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		broker, err := js.Consumer(ctx, messaging.StreamName, messaging.ConsumerName)
		if err != nil {
			t.Fatalf("Consumer() lookup error = %v", err)
		}

		first := fetchOne(t, broker, 5*time.Second)
		if got := decodeJobID(t, first); got != testJobID {
			t.Fatalf("first job ID = %q, want %q", got, testJobID)
		}
		if err := first.InProgress(); err != nil {
			t.Fatalf("InProgress() error = %v", err)
		}
		if err := first.NakWithDelay(150 * time.Millisecond); err != nil {
			t.Fatalf("NakWithDelay() error = %v", err)
		}

		second := fetchOne(t, broker, 5*time.Second)
		if got := decodeJobID(t, second); got != testJobID {
			t.Fatalf("second job ID = %q, want %q", got, testJobID)
		}
		if err := second.Nak(); err != nil {
			t.Fatalf("Nak() error = %v", err)
		}

		third := fetchOne(t, broker, 5*time.Second)
		if got := decodeJobID(t, third); got != testJobID {
			t.Fatalf("third job ID = %q, want %q", got, testJobID)
		}
		if err := third.DoubleAck(ctx); err != nil {
			t.Fatalf("DoubleAck() error = %v", err)
		}
	})

	t.Run("worker denied mutations and topology unchanged", func(t *testing.T) {
		coordNC := mustConnectCoordinator(t, srv)
		coordJS, err := jetstream.New(coordNC)
		if err != nil {
			t.Fatalf("coordinator jetstream.New() error = %v", err)
		}
		setupCtx, setupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer setupCancel()
		beforeStream, err := coordJS.Stream(setupCtx, messaging.StreamName)
		if err != nil {
			t.Fatalf("coordinator Stream() error = %v", err)
		}
		beforeStreamInfo, err := beforeStream.Info(setupCtx)
		if err != nil {
			t.Fatalf("coordinator Stream.Info() error = %v", err)
		}
		beforeConsumer, err := coordJS.Consumer(setupCtx, messaging.StreamName, messaging.ConsumerName)
		if err != nil {
			t.Fatalf("coordinator Consumer() error = %v", err)
		}
		beforeConsumerInfo, err := beforeConsumer.Info(setupCtx)
		if err != nil {
			t.Fatalf("coordinator Consumer.Info() error = %v", err)
		}

		t.Run("publish worker.jobs.pending", func(t *testing.T) {
			nc := mustConnectWorker(t, srv)
			err := nc.Publish(messaging.Subject, []byte(`{"version":1,"job_id":"denied"}`))
			if err == nil {
				err = nc.FlushTimeout(2 * time.Second)
			}
			if !isPermissionError(err) {
				err = nc.LastError()
			}
			if !isPermissionError(err) {
				t.Fatalf("publish to %s error = %v, want permissions violation", messaging.Subject, err)
			}
		})

		t.Run("CreateOrUpdateStream", func(t *testing.T) {
			nc := mustConnectWorker(t, srv)
			js, err := jetstream.New(nc)
			if err != nil {
				t.Fatal(err)
			}
			expectPermissionError(t, "CreateOrUpdateStream", nc, func(ctx context.Context) error {
				_, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
					Name:      messaging.StreamName,
					Subjects:  []string{messaging.Subject},
					Retention: jetstream.WorkQueuePolicy,
					Storage:   jetstream.FileStorage,
					Replicas:  1,
				})
				return err
			})
		})

		t.Run("CreateOrUpdateConsumer", func(t *testing.T) {
			nc := mustConnectWorker(t, srv)
			js, err := jetstream.New(nc)
			if err != nil {
				t.Fatal(err)
			}
			expectPermissionError(t, "CreateOrUpdateConsumer", nc, func(ctx context.Context) error {
				_, err := js.CreateOrUpdateConsumer(ctx, messaging.StreamName, jetstream.ConsumerConfig{
					Durable:       messaging.ConsumerName,
					FilterSubject: messaging.Subject,
					AckPolicy:     jetstream.AckExplicitPolicy,
				})
				return err
			})
		})

		t.Run("DeleteConsumer", func(t *testing.T) {
			nc := mustConnectWorker(t, srv)
			js, err := jetstream.New(nc)
			if err != nil {
				t.Fatal(err)
			}
			expectPermissionError(t, "DeleteConsumer", nc, func(ctx context.Context) error {
				return js.DeleteConsumer(ctx, messaging.StreamName, messaging.ConsumerName)
			})
		})

		t.Run("DeleteStream", func(t *testing.T) {
			nc := mustConnectWorker(t, srv)
			js, err := jetstream.New(nc)
			if err != nil {
				t.Fatal(err)
			}
			expectPermissionError(t, "DeleteStream", nc, func(ctx context.Context) error {
				return js.DeleteStream(ctx, messaging.StreamName)
			})
		})

		afterCtx, afterCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer afterCancel()
		afterStream, err := coordJS.Stream(afterCtx, messaging.StreamName)
		if err != nil {
			t.Fatalf("after denied ops coordinator Stream() error = %v", err)
		}
		afterStreamInfo, err := afterStream.Info(afterCtx)
		if err != nil {
			t.Fatalf("after denied ops coordinator Stream.Info() error = %v", err)
		}
		afterConsumer, err := coordJS.Consumer(afterCtx, messaging.StreamName, messaging.ConsumerName)
		if err != nil {
			t.Fatalf("after denied ops coordinator Consumer() error = %v", err)
		}
		afterConsumerInfo, err := afterConsumer.Info(afterCtx)
		if err != nil {
			t.Fatalf("after denied ops coordinator Consumer.Info() error = %v", err)
		}
		if !reflect.DeepEqual(beforeStreamInfo.Config, afterStreamInfo.Config) ||
			!beforeStreamInfo.Created.Equal(afterStreamInfo.Created) ||
			beforeStreamInfo.State.Msgs != afterStreamInfo.State.Msgs {
			t.Fatalf(
				"stream topology changed after denied worker operations: before=%+v after=%+v",
				beforeStreamInfo,
				afterStreamInfo,
			)
		}
		if !reflect.DeepEqual(beforeConsumerInfo.Config, afterConsumerInfo.Config) ||
			!beforeConsumerInfo.Created.Equal(afterConsumerInfo.Created) {
			t.Fatalf(
				"consumer topology changed after denied worker operations: before=%+v after=%+v",
				beforeConsumerInfo,
				afterConsumerInfo,
			)
		}
	})

	t.Run("worker cannot subscribe to coordinator inbox", func(t *testing.T) {
		nc := mustConnectWorker(t, srv, nats.PermissionErrOnSubscribe(true))
		sub, err := nc.SubscribeSync(natsconn.CoordinatorInboxPrefix + ".>")
		if err == nil {
			flushErr := nc.FlushTimeout(2 * time.Second)
			if isPermissionError(flushErr) {
				err = flushErr
			} else {
				_, nextErr := sub.NextMsg(2 * time.Second)
				if nextErr != nil {
					err = nextErr
				} else {
					err = nc.LastError()
				}
			}
		}
		if !isPermissionError(err) {
			t.Fatalf(
				"subscribe to %s.> error = %v (last NATS error = %v), want permissions violation",
				natsconn.CoordinatorInboxPrefix,
				err,
				nc.LastError(),
			)
		}
	})

	t.Run("monitoring is bound to loopback only", func(t *testing.T) {
		data, err := os.ReadFile(srv.cfgPath)
		if err != nil {
			t.Fatalf("read rendered config: %v", err)
		}
		seenListen := false
		seenHTTP := false
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "listen:") {
				seenListen = true
				if !strings.HasPrefix(trimmed, fmt.Sprintf("listen: 127.0.0.1:%d", srv.clientPort)) {
					t.Fatalf("unexpected client listen line %q", trimmed)
				}
			}
			if strings.HasPrefix(trimmed, "http:") {
				seenHTTP = true
				if !strings.HasPrefix(trimmed, fmt.Sprintf("http: 127.0.0.1:%d", srv.monitorPort)) {
					t.Fatalf("unexpected monitoring listen line %q", trimmed)
				}
			}
		}
		if !seenListen || !seenHTTP {
			t.Fatalf("rendered config missing listen/http lines: listen=%v http=%v", seenListen, seenHTTP)
		}

		client := &http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/varz", srv.monitorPort))
		if err != nil {
			t.Fatalf("monitoring GET error = %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("monitoring GET status = %d, want 200", resp.StatusCode)
		}
	})
}

// TestReferenceConfigAcceptsNumberLikePasswords is the regression test for
// passwords that start with digits: the reference configuration reads them
// from nats-secrets.conf as quoted strings, so both identities authenticate.
func TestReferenceConfigAcceptsNumberLikePasswords(t *testing.T) {
	s := startTestServer(t)
	if s.coordPass[0] < '0' || s.coordPass[0] > '9' ||
		s.workerPass[0] < '0' || s.workerPass[0] > '9' {
		t.Fatalf("test passwords must start with a digit")
	}

	coordinator := mustConnectCoordinator(t, s)
	worker := mustConnectWorker(t, s)
	if !coordinator.IsConnected() || !worker.IsConnected() {
		t.Fatal("coordinator and worker must be connected")
	}

	wrong := s.workerConfig(s.caFile)
	wrong.Password = s.coordPass
	if _, err := connectWithConfig(wrong, "worker-01", natsconn.WorkerInboxPrefix); err == nil {
		t.Fatal("worker connected with the coordinator password")
	}
}
