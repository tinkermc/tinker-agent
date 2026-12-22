package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
	"github.com/tinkermc/tinker-agent/internal/api"
	"github.com/tinkermc/tinker-agent/internal/mc"
)

// Command-line flags. The installers use these; running the Agent by
// hand with no flags still works and uses the defaults below.
var (
	configFile  = flag.String("config", "", "read settings (KEY=VALUE lines) from this file")
	logFile     = flag.String("log", "", "also write the log to this file")
	showVersion = flag.Bool("version", false, "print the version and exit")
	asService   = flag.Bool("service", false, "run as a Windows service (the Windows installer sets this)")
)

func main() {
	flag.Parse()
	if *showVersion {
		fmt.Println(api.Version)
		return
	}
	if *configFile != "" {
		if err := loadConfig(*configFile); err != nil {
			log.Fatalf("can't read settings: %v", err)
		}
	}
	if *logFile != "" {
		closeLog, err := openLog(*logFile)
		if err != nil {
			log.Fatalf("can't open log file: %v", err)
		}
		defer closeLog()
	}
	if *asService {
		if err := runService(run); err != nil {
			log.Fatal(err)
		}
		return
	}

	// Wait until someone stops the Agent (Ctrl+C, systemctl stop, launchctl, or tray Quit).
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := runWithTray(ctx, cancel, env("TINKER_LISTEN", ":7122"), run); err != nil {
		log.Fatal(err)
	}
}

// run starts the Agent and blocks until ctx is cancelled, then stops
// every Minecraft server so worlds are saved.
func run(ctx context.Context) error {
	// ---- Settings. The installers write these to the config file.
	// On your own computer, the defaults are used. ----
	home, _ := os.UserHomeDir()
	root := env("TINKER_DATA_DIR", filepath.Join(home, "tinker", "servers"))
	listen := env("TINKER_LISTEN", ":7122")
	token := os.Getenv("TINKER_TOKEN") // the password Dash must send
	java := env("TINKER_JAVA", "java")
	origins := strings.Split(env("TINKER_ALLOWED_ORIGINS",
		"http://tauri.localhost,https://tauri.localhost,tauri://localhost,http://localhost:1420"), ",")

	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	manager := mc.NewManager(root, java)

	server := connect.NewServer()
	tinkerv1connect.RegisterAgentServiceHandler(server, &api.Agent{})
	tinkerv1connect.RegisterServerServiceHandler(server, &api.Servers{Manager: manager})
	tinkerv1connect.RegisterFileServiceHandler(server, mc.NewFileService(root))

	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)

	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)

	// Every request goes through: CORS check → password check → your code.
	srv := &http.Server{Addr: listen, Handler: withCORS(origins, withToken(token, mux)), Protocols: p}

	if token == "" {
		log.Printf("WARNING: no TINKER_TOKEN set, so anyone on your network can control this Agent")
	}
	log.Printf("tinker-agent %s listening on %s (servers in %s)", api.Version, listen, root)

	// Run the web server in the background...
	failed := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()

	// ...and wait until we're told to stop (or the port can't be used).
	select {
	case <-ctx.Done():
	case err := <-failed:
		return fmt.Errorf("can't listen on %s: %w", listen, err)
	}

	log.Printf("shutting down: stopping Minecraft servers so worlds are saved…")
	manager.StopAll(60 * time.Second)
	shutdownCtx, done := context.WithTimeout(context.Background(), 2*time.Second)
	defer done()
	_ = srv.Shutdown(shutdownCtx)
	log.Printf("bye")
	return nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// loadConfig reads KEY=VALUE lines (the same format as the systemd
// EnvironmentFile) and sets them as environment variables. Lines that
// start with # are comments. Values in the file win over the environment.
func loadConfig(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\uFEFF"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("%s line %d: expected KEY=VALUE", path, n)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' && value[len(value)-1] == '"' ||
			value[0] == '\'' && value[len(value)-1] == '\'') {
			value = value[1 : len(value)-1]
		}
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("%s line %d: %w", path, n, err)
		}
	}
	return scanner.Err()
}

// openLog sends the log to stderr and to path. A log over 10 MB is
// moved to path.1 first, so it can't fill the disk.
func openLog(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if st, err := os.Stat(path); err == nil && st.Size() > 10<<20 {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	var out io.Writer = f
	if os.Stderr != nil {
		if _, err := os.Stderr.Stat(); err == nil {
			out = io.MultiWriter(os.Stderr, f)
		}
	}
	log.SetOutput(out)
	return func() { _ = f.Close() }, nil
}

// withToken rejects any request that doesn't send
// "Authorization: Bearer <token>". Dash adds this header for you.
func withToken(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.Method != http.MethodOptions {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":"unauthenticated","message":"wrong or missing token"}`))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// withCORS lets the Dash app (and only Dash) call the Agent. Dash runs
// inside a web view, and web views block calls to other addresses
// unless the server says "this app is allowed".
func withCORS(allowed []string, next http.Handler) http.Handler {
	ok := map[string]bool{}
	for _, o := range allowed {
		ok[strings.TrimSpace(o)] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		h := w.Header()
		if origin != "" && ok[origin] {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Add("Vary", "Origin")
			h.Set("Access-Control-Expose-Headers",
				"Grpc-Status, Grpc-Message, Grpc-Status-Details-Bin, Connect-Content-Encoding, Content-Encoding")
		}
		// A "preflight" is the web view asking "may I?" before the real call.
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			if origin != "" && ok[origin] {
				h.Set("Access-Control-Allow-Methods", "GET, POST")
				h.Set("Access-Control-Allow-Headers",
					"Authorization, Content-Type, Connect-Protocol-Version, Connect-Timeout-Ms, "+
						"Connect-Accept-Encoding, Connect-Content-Encoding, Grpc-Timeout, X-Grpc-Web, X-User-Agent")
				h.Set("Access-Control-Max-Age", "7200")
				// Newer web views also ask before talking to home-network addresses.
				if r.Header.Get("Access-Control-Request-Private-Network") == "true" {
					h.Set("Access-Control-Allow-Private-Network", "true")
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
