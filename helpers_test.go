package quietmetrics_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	quietmetrics "github.com/Quiet-Metrics/laravel-go-metrics"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

const (
	publicKey = "qm_pub_test"
	secretKey = "qm_sec_test"
)

// collector est un point de collecte local, qui vérifie chaque signature.
type collector struct {
	*httptest.Server

	mu   sync.Mutex
	hits []map[string]any
}

func newCollector(t testing.TB) *collector {
	t.Helper()
	c := &collector{}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(secretKey))
		mac.Write([]byte(r.Header.Get("X-QM-Timestamp") + "." + string(body)))
		if r.Header.Get("X-QM-Signature") != hex.EncodeToString(mac.Sum(nil)) {
			t.Errorf("the signature doesn't match the body %s", body)
		}
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("got %s %s", r.Method, r.Header.Get("Content-Type"))
		}
		// La plateforme écarte un client HTTP comme un robot.
		if agent, sent := r.Header["User-Agent"]; sent {
			t.Errorf("the hit names an HTTP client: %q", agent)
		}
		var hit map[string]any
		if err := json.Unmarshal(body, &hit); err != nil {
			t.Errorf("%s: %v", body, err)
		}
		c.mu.Lock()
		c.hits = append(c.hits, hit)
		c.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(c.Close)

	return c
}

// take rend les hits reçus depuis le dernier appel.
func (c *collector) take() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	hits := c.hits
	c.hits = nil

	return hits
}

// one rend l'unique hit reçu depuis le dernier appel.
func (c *collector) one(t testing.TB) map[string]any {
	t.Helper()
	hits := c.take()
	if len(hits) != 1 {
		t.Fatalf("got %d hits, want 1: %v", len(hits), hits)
	}

	return hits[0]
}

func (c *collector) none(t testing.TB, what string) {
	t.Helper()
	if hits := c.take(); len(hits) != 0 {
		t.Errorf("%s: got %v, want nothing", what, hits)
	}
}

// options décrit une application dont tout le groupe web est mesuré.
func options(configure ...func(cfg *quietmetrics.Config)) laravel.Options {
	page := func(*web.Request) *web.Response { return web.HTML("<h1>Page</h1>") }

	return laravel.Options{
		Packages: []laravel.Package{quietmetrics.New(configure...)},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.TrustedProxies = []string{"10.0.0.0/8"}
			m.Web.Prepend(quietmetrics.TrackPageview{})
		},
		Views: fstest.MapFS{"proof.html": {Data: []byte("{{quietMetricsProof}}|{{quietMetricsProof}}")}},
		Routes: laravel.Routes{
			Web: func(route *routing.Router, _ *config.Config) {
				route.Get("/", page)
				route.Get("/pricing/{plan}", page)
				route.Post("/form", page)
				route.Get("/twice", page).Middleware(quietmetrics.TrackPageview{})
				route.Get("/proof", func(*web.Request) *web.Response { return web.View("proof", nil) })
				route.Get("/json", func(*web.Request) *web.Response { return web.JSON(map[string]int{"a": 1}) })
				route.Get("/redirect", func(*web.Request) *web.Response { return web.Redirect("/") })
				route.Get("/empty", func(*web.Request) *web.Response { return web.HTML("").WithStatus(http.StatusNoContent) })
				route.Get("/download", func(*web.Request) *web.Response {
					return web.HTML("x").WithHeader("Content-Disposition", `attachment; filename="a.html"`)
				})
				route.Get("/boom", func(*web.Request) *web.Response { panic("boom") })
				route.Timeout(20*time.Millisecond).Get("/slow", func(r *web.Request) *web.Response {
					<-r.Done()
					quietmetrics.ProofTag(r)

					return nil
				})
				route.Get("/event", func(r *web.Request) *web.Response {
					quietmetrics.Event(r, "signup", quietmetrics.Props{"plan": "pro"})

					return web.JSON("ok")
				})
				route.Fallback(func(*web.Request) *web.Response { return web.Abort(http.StatusNotFound) })
			},
			Bare: func(route *routing.Router, _ *config.Config) { route.Get("/untracked", page) },
		},
	}
}

// newApp installe le paquet, relié au point de collecte endpoint.
func newApp(t testing.TB, endpoint string, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	return laraveltest.New(t, options(), append([]laraveltest.Option{env(
		"QUIET_METRICS_PUBLIC_KEY", publicKey, "QUIET_METRICS_SECRET_KEY", secretKey, "QUIET_METRICS_ENDPOINT", endpoint,
	)}, with...)...)
}

func env(pairs ...string) laraveltest.Option {
	vars := map[string]string{}
	for i := 0; i < len(pairs); i += 2 {
		vars[pairs[i]] = pairs[i+1]
	}

	return laraveltest.Env(vars)
}
