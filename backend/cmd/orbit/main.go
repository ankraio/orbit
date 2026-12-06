package main

import (
	"context"
	"github.com/ankraio/orbit/internal/app"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func env(k, d string) string {
	if s := os.Getenv(k); s != "" {
		return s
	}
	return d
}

// wholeNumber reads a non-negative integer setting and stops Orbit when it is anything else.
func wholeNumber(key, fallback string) int {
	value, parseError := strconv.Atoi(env(key, fallback))
	if parseError != nil || value < 0 {
		slog.Error(key + " must be a whole number of zero or more")
		os.Exit(1)
	}
	return value
}
func main() {
	password := os.Getenv("ORBIT_ADMIN_PASSWORD")
	if len(password) < 16 {
		slog.Error("ORBIT_ADMIN_PASSWORD must have at least 16 characters")
		os.Exit(1)
	}
	origin := env("ORBIT_ORIGIN", "http://localhost:8080")
	if u, e := url.Parse(origin); e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		slog.Error("Invalid ORBIT_ORIGIN")
		os.Exit(1)
	}
	memberAgentLimit := wholeNumber("ORBIT_MEMBER_AGENT_LIMIT", "1")
	memberComputerLimit := wholeNumber("ORBIT_MEMBER_COMPUTER_LIMIT", "3")
	memberIdleMinutes := wholeNumber("ORBIT_MEMBER_IDLE_MINUTES", "20")
	var trustedProxies []netip.Prefix
	for _, cidr := range strings.Split(os.Getenv("ORBIT_TRUSTED_PROXY_CIDRS"), ",") {
		if cidr = strings.TrimSpace(cidr); cidr == "" {
			continue
		}
		prefix, parseError := netip.ParsePrefix(cidr)
		if parseError != nil {
			slog.Error("ORBIT_TRUSTED_PROXY_CIDRS must be a comma-separated list of CIDR blocks", "value", cidr)
			os.Exit(1)
		}
		trustedProxies = append(trustedProxies, prefix.Masked())
	}
	signup := env("ORBIT_SIGNUP", "off")
	if signup != "on" && signup != "off" {
		slog.Error("ORBIT_SIGNUP must be on or off")
		os.Exit(1)
	}
	s, e := app.OpenStore(env("ORBIT_DB", ".data/orbit.db"))
	if e != nil {
		slog.Error("Cannot open store", "error", e)
		os.Exit(1)
	}
	defer s.Close()
	a := app.New(s, app.Config{Password: password, Origin: origin, FrontendURL: env("FRONTEND_URL", "http://127.0.0.1:3000"), OrgID: os.Getenv("ANKRA_ORG_ID"), ClusterID: os.Getenv("ANKRA_CLUSTER_ID"), AnkraURL: env("ANKRA_BASE_URL", "https://platform.ankra.app"), AnkraToken: os.Getenv("ANKRA_API_TOKEN"), RuntimeMode: env("ORBIT_RUNTIME_MODE", "connect"), RuntimeImage: env("ORBIT_RUNTIME_IMAGE", "orbit-desktop:0.1.6"), ModelBaseURL: os.Getenv("OPENAI_BASE_URL"), ModelKey: os.Getenv("OPENAI_API_KEY"), Model: os.Getenv("LLM_MODEL"), ModelContextLength: os.Getenv("ORBIT_MODEL_CONTEXT_LENGTH"), RuntimeNamespace: env("ORBIT_RUNTIME_NAMESPACE", "orbit-computers"), RuntimeStorageClass: os.Getenv("ORBIT_RUNTIME_STORAGE_CLASS"), RuntimeStorageSize: env("ORBIT_RUNTIME_STORAGE_SIZE", "4Gi"), RuntimePullSecretFile: os.Getenv("ORBIT_RUNTIME_PULL_SECRET_FILE"), OIDCIssuer: os.Getenv("ORBIT_OIDC_ISSUER"), OIDCClientID: os.Getenv("ORBIT_OIDC_CLIENT_ID"), OIDCClientSecret: os.Getenv("ORBIT_OIDC_CLIENT_SECRET"), AdminEmails: os.Getenv("ORBIT_ADMIN_EMAILS"), AdminEmailDomains: os.Getenv("ORBIT_ADMIN_EMAIL_DOMAINS"), LocalModel: os.Getenv("ORBIT_LOCAL_MODEL") == "true", SignupEnabled: signup == "on", MemberAgentLimit: memberAgentLimit,
		MemberComputerLimit: memberComputerLimit, MemberIdle: time.Duration(memberIdleMinutes) * time.Minute, TrustedProxies: trustedProxies})
	if e = a.Seed(); e != nil {
		slog.Error("Cannot seed workspace", "error", e)
		os.Exit(1)
	}
	server := &http.Server{Addr: env("ORBIT_BIND", "127.0.0.1") + ":" + env("PORT", "8080"), Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go a.RunReaper(ctx)
	go func() {
		<-ctx.Done()
		ctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		_ = server.Shutdown(ctx)
	}()
	slog.Info("Orbit listening", "address", server.Addr)
	if e = server.ListenAndServe(); e != nil && e != http.ErrServerClosed {
		slog.Error("server failed", "error", e)
		os.Exit(1)
	}
}
